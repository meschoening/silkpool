//go:build unix

package lifecycle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// LockPath is where an account's tray app holds its lock: in the
// account's caches folder, ~/Library/Caches on a Mac, in a folder named
// by the app's bundle identifier.
func LockPath() (string, error) {
	caches, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(caches, "io.github.meschoening.silkpool", "tray.lock"), nil
}

// Take takes the lock at path, the account's (LockPath), for as long as
// the process runs, trying again until wait is up, and fails with
// ErrTaken if another process still holds it then. It's flock(2)'s, so
// it goes with the process, however that ends, and a lock file left
// behind holds nothing. Whatever holds the Lock it returns keeps it: one
// the garbage collector finds unreachable closes, which lets it go.
func Take(path string, wait time.Duration) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		switch {
		case err == nil:
			return &Lock{f: f}, nil
		case errors.Is(err, syscall.EINTR):
			continue
		case !errors.Is(err, syscall.EWOULDBLOCK):
			f.Close()
			return nil, fmt.Errorf("locking %s: %w", path, err)
		case !time.Now().Before(deadline):
			f.Close()
			return nil, ErrTaken
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// A Lock is the account's tray-app lock, held.
type Lock struct{ f *os.File }

// Release lets the lock go, as the process's exit does.
func (l *Lock) Release() error { return l.f.Close() }
