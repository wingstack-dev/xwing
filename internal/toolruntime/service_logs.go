package toolruntime

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

const (
	serviceLogWindow = 1 << 20
	serviceLogLine   = 16 << 10
)

type serviceLogRecord struct {
	Line      string
	Truncated bool
}

func appendServiceLog(line *serviceLogRecord, part []byte) {
	remaining := serviceLogLine - len(line.Line)
	take := len(part)
	if take > remaining {
		take = remaining
		line.Truncated = true
	}
	line.Line += string(part[:take])
}

func streamServiceLog(ctx context.Context, path string, limit int, follow bool, write func(serviceLogRecord) error) error {
	if limit == 0 && !follow {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := openServiceArtifact(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("log is not a regular file: %s", path)
	}
	position := info.Size()
	pending := serviceLogRecord{}
	if limit > 0 {
		start := max(int64(0), info.Size()-serviceLogWindow)
		if _, err = f.Seek(start, io.SeekStart); err != nil {
			return err
		}
		data, e := io.ReadAll(io.LimitReader(f, info.Size()-start))
		if e != nil {
			return e
		}
		lines := bytes.Split(bytes.TrimSuffix(data, []byte{'\n'}), []byte{'\n'})
		if len(data) == 0 {
			lines = nil
		}
		prefixOmitted := start > 0
		if prefixOmitted && len(lines) <= limit {
			return fmt.Errorf("log tail exceeds 1 MiB; reduce --limit or inspect %s", path)
		}
		if prefixOmitted && len(lines) > 1 {
			lines = lines[1:]
			prefixOmitted = false
		}
		if len(lines) > limit {
			lines = lines[len(lines)-limit:]
			prefixOmitted = false
		}
		for i, raw := range lines {
			if e = ctx.Err(); e != nil {
				return e
			}
			line := serviceLogRecord{}
			if i == 0 && prefixOmitted {
				appendServiceLog(&line, []byte("[earlier line bytes omitted] "))
				line.Truncated = true
			}
			appendServiceLog(&line, raw)
			if follow && i == len(lines)-1 && !bytes.HasSuffix(data, []byte{'\n'}) {
				pending = line
				continue
			}
			if e = write(line); e != nil {
				return e
			}
		}
	}
	if !follow {
		return nil
	}
	if _, err = f.Seek(position, io.SeekStart); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(f, serviceLogLine)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		part, readErr := reader.ReadSlice('\n')
		position += int64(len(part))
		appendServiceLog(&pending, bytes.TrimSuffix(part, []byte{'\n'}))
		if readErr == nil {
			if err = write(pending); err != nil {
				return err
			}
			pending = serviceLogRecord{}
			continue
		}
		if errors.Is(readErr, bufio.ErrBufferFull) {
			continue
		}
		if !errors.Is(readErr, io.EOF) {
			return readErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		current, statErr := os.Stat(path)
		if statErr != nil {
			return statErr
		}
		if !os.SameFile(info, current) {
			return fmt.Errorf("log was rotated; restart serve logs --follow: %s", path)
		}
		if current.Size() < position {
			if _, err = f.Seek(0, io.SeekStart); err != nil {
				return err
			}
			reader.Reset(f)
			pending = serviceLogRecord{}
			position = 0
		}
	}
}
