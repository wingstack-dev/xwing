package processowner

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"reflect"
)

type stdio struct {
	failed      chan error
	files       []*os.File
	childOwned  []*os.File
	parentOwned []*os.File
	output      []chan error
}

func newStdio(cmd *exec.Cmd) (*stdio, error) {
	s := &stdio{failed: make(chan error, 1)}
	input, err := s.input(cmd.Stdin)
	if err != nil {
		s.close()
		return nil, err
	}
	stdout, err := s.outputFile(cmd.Stdout)
	if err != nil {
		s.close()
		return nil, err
	}
	stderr := stdout
	if !sameWriter(cmd.Stdout, cmd.Stderr) {
		stderr, err = s.outputFile(cmd.Stderr)
	}
	if err != nil {
		s.close()
		return nil, err
	}
	s.files = []*os.File{input, stdout, stderr}
	return s, nil
}

func (s *stdio) input(reader io.Reader) (*os.File, error) {
	if file, ok := reader.(*os.File); ok {
		return file, nil
	}
	if reader == nil {
		file, err := os.Open(os.DevNull)
		if err == nil {
			s.childOwned = append(s.childOwned, file)
		}
		return file, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	s.childOwned = append(s.childOwned, read)
	s.parentOwned = append(s.parentOwned, write)
	done := make(chan error, 1)
	s.output = append(s.output, done)
	go func() {
		_, err := io.Copy(write, reader)
		if err != nil {
			select {
			case s.failed <- err:
			default:
			}
		}
		done <- err
		close(done)
		write.Close()
	}()
	return read, nil
}

func (s *stdio) outputFile(writer io.Writer) (*os.File, error) {
	if file, ok := writer.(*os.File); ok {
		return file, nil
	}
	if writer == nil {
		file, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err == nil {
			s.childOwned = append(s.childOwned, file)
		}
		return file, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	s.childOwned = append(s.childOwned, write)
	s.parentOwned = append(s.parentOwned, read)
	done := make(chan error, 1)
	s.output = append(s.output, done)
	go func() {
		_, err := io.Copy(writer, read)
		if err != nil {
			select {
			case s.failed <- err:
			default:
			}
		}
		done <- err
		close(done)
		read.Close()
	}()
	return write, nil
}

func (s *stdio) childStarted() {
	for _, file := range s.childOwned {
		file.Close()
	}
	s.childOwned = nil
}

func (s *stdio) close() {
	s.childStarted()
	for _, file := range s.parentOwned {
		file.Close()
	}
	s.parentOwned = nil
}

func (s *stdio) finish(ctx context.Context) error {
	var result error
	for _, done := range s.output {
		select {
		case err := <-done:
			result = errors.Join(result, err)
		case <-ctx.Done():
			return errors.Join(result, ctx.Err())
		}
	}
	return result
}

func sameWriter(a, b io.Writer) bool {
	return a != nil && b != nil && reflect.TypeOf(a) == reflect.TypeOf(b) && reflect.TypeOf(a).Comparable() && a == b
}
