// Package lockfile holds an exclusive flock on a file while a process needs it. The kernel drops
// the lock when the process exits, however it exits, so a lock file left on disk is never stale.
package lockfile

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// ErrHeld is returned by Lock when another process holds the lock.
var ErrHeld = errors.New("lock held by another process")

// Lock creates path if needed and takes its lock without waiting. Closing the file releases it.
func Lock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	if err := flock(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Held reports whether another process holds path's lock. It never creates path.
func Held(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = flock(f)
	if errors.Is(err, ErrHeld) {
		return true, nil
	}
	return false, err
}

func flock(f *os.File) error {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return ErrHeld
	}
	return err
}
