package apprun

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

type captureWriter struct {
	mu       sync.Mutex
	path     string
	file     *os.File
	size     int64
	sequence uint64
	limit    int64
}

func newCaptureWriter(path string) (*captureWriter, error) {
	f, err := openPrivate(path, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL)
	if err != nil {
		return nil, err
	}
	return &captureWriter{path: path, file: f, limit: MaxLogFileBytes}, nil
}

func (w *captureWriter) capture(stream string, reader io.Reader) error {
	buffer := bufio.NewReaderSize(reader, MaxLogTextBytes)
	for {
		line, err := buffer.ReadSlice('\n')
		if len(line) > 0 {
			if writeErr := w.append(stream, line); writeErr != nil {
				return writeErr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
	}
}

func (w *captureWriter) append(stream string, data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sequence++
	record := LogRecord{Sequence: w.sequence, Time: time.Now().UTC(), Stream: stream}
	if utf8.Valid(data) {
		record.Text = string(data)
	} else {
		record.Encoding, record.Data = "base64", base64.StdEncoding.EncodeToString(data)
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	if w.size+int64(len(encoded)) > w.limit {
		if err := w.file.Close(); err != nil {
			return err
		}
		if err := os.Rename(w.path, w.path+".1"); err != nil {
			return err
		}
		w.file, err = openPrivate(w.path, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL)
		if err != nil {
			return err
		}
		w.size = 0
	}
	n, err := w.file.Write(encoded)
	w.size += int64(n)
	return err
}

func (w *captureWriter) close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	return w.file.Close()
}
