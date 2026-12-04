package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func resolveStateDir(explicit string) (string, error) {
	selected := strings.TrimSpace(explicit)
	if selected == "" {
		selected = strings.TrimSpace(os.Getenv("WIP_SERVER_STATE_DIR"))
	}
	if selected == "" {
		if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
			selected = filepath.Join(xdg, "wip-server")
		} else if home, err := os.UserHomeDir(); err == nil && home != "" {
			selected = filepath.Join(home, ".local", "state", "wip-server")
		} else {
			return "", errors.New("state directory is unset; pass --state-dir or set WIP_SERVER_STATE_DIR")
		}
	}
	absolute, err := filepath.Abs(selected)
	if err != nil {
		return "", fmt.Errorf("resolve state directory: %w", err)
	}
	return absolute, nil
}

func requirePrivateDir(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("state directory is unavailable: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("state path %q is not a directory", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("state directory %q is accessible by group or others (%04o); use owner-private permissions such as 0700", path, info.Mode().Perm())
	}
	return nil
}

func directoryEntries(path string) ([]fs.DirEntry, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("inspect state directory: %w", err)
	}
	return entries, nil
}

type ownershipLock struct {
	file *os.File
}

func acquireInitialOwnership(path string) (*ownershipLock, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, errors.New("state ownership lock already exists; init refuses to overwrite existing or incomplete state")
		}
		return nil, fmt.Errorf("create initial ownership lock: %w", err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("acquire initial ownership lock: %w", err)
	}
	return &ownershipLock{file: file}, nil
}

func acquireOwnership(path string, create bool) (*ownershipLock, error) {
	flags := os.O_RDWR
	if create {
		flags |= os.O_CREATE
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open ownership lock: %w", err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, errors.New("another wip-server process owns this state directory")
		}
		return nil, fmt.Errorf("acquire ownership lock: %w", err)
	}
	return &ownershipLock{file: file}, nil
}

func (l *ownershipLock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	return l.file.Close()
}
