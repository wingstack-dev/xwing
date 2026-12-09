package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	serveLogBytes     = 1 << 20
	serveLogLineBytes = 64 << 10
)

func serveLogs(ctx context.Context, o serveOptions) error {
	path := filepath.Join(serveRoot(), "server.log")
	emit := func(line string) error {
		if wantJSON(o.output) {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "log", "tool": "xwing", "service": "dashboard", "line": line})
		}
		_, err := fmt.Fprintln(os.Stdout, line)
		return err
	}
	f, err := os.Open(path)
	for errors.Is(err, os.ErrNotExist) && o.follow {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(200 * time.Millisecond):
		}
		f, err = os.Open(path)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	offset := info.Size()
	if o.limit > 0 {
		start := int64(0)
		if offset > serveLogBytes {
			start = offset - serveLogBytes
			fmt.Fprintln(os.Stderr, "xwing: log history truncated to 1 MiB")
		}
		data := make([]byte, offset-start)
		n, readErr := f.ReadAt(data, start)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		data = data[:n]
		text := string(data)
		if start > 0 {
			if i := strings.IndexByte(text, '\n'); i >= 0 {
				text = text[i+1:]
			} else {
				text = ""
			}
		}
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		if text == "" {
			lines = nil
		}
		if len(lines) > o.limit {
			lines = lines[len(lines)-o.limit:]
		}
		for _, line := range lines {
			if len(line) > serveLogLineBytes {
				line = line[:serveLogLineBytes]
				fmt.Fprintln(os.Stderr, "xwing: log line truncated to 64 KiB")
			}
			if err = emit(line); err != nil {
				return err
			}
		}
	}
	if !o.follow {
		return nil
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	pending := make([]byte, 0, serveLogLineBytes)
	dropping := false
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		current, statErr := os.Stat(path)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return statErr
		}
		if !os.SameFile(info, current) {
			next, openErr := os.Open(path)
			if openErr != nil {
				return openErr
			}
			f.Close()
			f = next
			info = current
			offset = 0
			pending = pending[:0]
			dropping = false
		} else if current.Size() < offset {
			offset = 0
			pending = pending[:0]
			dropping = false
		}
		chunk := make([]byte, 64*1024)
		n, readErr := f.ReadAt(chunk, offset)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		offset += int64(n)
		for _, b := range chunk[:n] {
			if b == '\n' {
				if !dropping {
					if err = emit(string(pending)); err != nil {
						return err
					}
				}
				pending = pending[:0]
				dropping = false
				continue
			}
			if dropping {
				continue
			}
			pending = append(pending, b)
			if len(pending) == serveLogLineBytes {
				if err = emit(string(pending)); err != nil {
					return err
				}
				fmt.Fprintln(os.Stderr, "xwing: log line truncated to 64 KiB")
				pending = pending[:0]
				dropping = true
			}
		}
	}
}
