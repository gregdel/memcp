package store

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/gregdel/memcp/internal/vpath"
)

const lockName = ".lock"

// lockStore serializes cooperating memcp writers across tools and processes.
// Closing the returned file releases the lock. Never remove the lock file:
// another process may already be waiting on its inode.
func (s *Store) lockStore(createRoot bool) (*os.File, error) {
	if createRoot {
		if err := os.MkdirAll(s.R.Root, 0o700); err != nil {
			return nil, err
		}
	}
	lock, err := os.OpenFile(filepath.Join(s.R.Root, lockName), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

// lockTarget is for mutations that require an existing source. When the store
// is absent it still validates the path, but returns no lock and callers must
// not access or modify the target, even if a concurrent writer creates it.
func (s *Store) lockTarget(command, path string) (vpath.Target, *os.File, error) {
	lock, err := s.lockStore(false)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return vpath.Target{}, nil, failed(command, path)
	}
	t, err := s.resolve(path)
	if err != nil && lock != nil {
		lock.Close()
		lock = nil
	}
	return t, lock, err
}
