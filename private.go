package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func ownedPrivate(st os.FileInfo, mode os.FileMode) bool {
	stat, ok := st.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && st.Mode() == mode && (st.IsDir() || stat.Nlink == 1)
}

func privateDirectory(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	st, err := os.Lstat(path)
	return err == nil && ownedPrivate(st, os.ModeDir|0700)
}

// Validate the opened file itself. Never read special files, hard links or
// symlinks as configuration or icons.
func privateFile(path string, limit int64) ([]byte, error) {
	bad := errors.New("use an absolute path to an owner-only regular file (0600)")
	if !filepath.IsAbs(path) {
		return nil, bad
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, bad
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !ownedPrivate(st, 0600) {
		return nil, bad
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, bad
	}
	return data, nil
}
