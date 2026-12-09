package appnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
	"gopkg.in/yaml.v3"
)

const registryLimit = 4 << 20

func noSymlink(path string) error {
	for path != filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("application network path contains symlink: %s", path)
		}
		path = filepath.Dir(path)
	}
	return nil
}

func openPrivate(path string, flags int) (*os.File, error) {
	if err := noSymlink(path); err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		_ = file.Close()
		return nil, fmt.Errorf("application network artifact must be a private regular file: %s", path)
	}
	return file, nil
}

func (s Store) lock(ctx context.Context) (func(), error) {
	if !filepath.IsAbs(s.Root) {
		return nil, errors.New("application network store needs an absolute root")
	}
	if err := noSymlink(s.Root); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.Root, 0o700); err != nil {
		return nil, err
	}
	file, err := openPrivate(filepath.Join(s.Root, ".lock"), unix.O_RDWR|unix.O_CREAT)
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return nil, err
		}
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() { _ = unix.Flock(int(file.Fd()), unix.LOCK_UN); _ = file.Close() }, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) {
			_ = file.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (s Store) read() (map[string]Plan, error) {
	file, err := openPrivate(filepath.Join(s.Root, "assignments.json"), unix.O_RDONLY)
	if os.IsNotExist(err) {
		return map[string]Plan{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, registryLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > registryLimit {
		return nil, errors.New("application network registry exceeds 4 MiB")
	}
	plans := map[string]Plan{}
	if err := json.Unmarshal(data, &plans); err != nil {
		return nil, err
	}
	if plans == nil {
		return nil, errors.New("application network registry must be an object")
	}
	claimed := map[int]bool{}
	for id, plan := range plans {
		if id == "" || id != plan.SessionID || !filepath.IsAbs(plan.EnvRoot) || plan.ID == "" {
			return nil, errors.New("application network registry has invalid environment identity")
		}
		for _, endpoint := range plan.Endpoints {
			if endpoint.Host != "127.0.0.1" || endpoint.Port < 1 || endpoint.Port > 65535 || claimed[endpoint.Port] {
				return nil, errors.New("application network registry has invalid or duplicate ports")
			}
			claimed[endpoint.Port] = true
		}
	}
	return plans, nil
}

func (s Store) write(plans map[string]Plan) error {
	data, err := json.Marshal(plans)
	if err != nil {
		return err
	}
	if len(data) > registryLimit {
		return errors.New("application network registry exceeds 4 MiB")
	}
	file, err := os.CreateTemp(s.Root, ".assignments-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(s.Root, "assignments.json"))
}

func environmentPresent(root, id string) (bool, error) {
	path := filepath.Join(root, ".xwing")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("application environment manifest must be a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	var identity struct {
		ID     string `yaml:"id"`
		Status string `yaml:"status"`
	}
	if err := yaml.NewDecoder(io.LimitReader(file, registryLimit)).Decode(&identity); err != nil {
		return false, err
	}
	if identity.ID != id {
		return false, errors.New("application environment identity differs from its network plan")
	}
	return identity.Status != "archived", nil
}
