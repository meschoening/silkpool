//go:build unix

package lifecycle

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
// behind holds nothing. Its holder listens beside it, on a Unix socket,
// for apps opened by hand asking it to show its panel (Ask). A Lock it
// returns with an error is held, but nothing can ask it. Whatever holds
// the Lock keeps it: one the garbage collector finds unreachable closes,
// which lets it go.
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
			l := &Lock{f: f}
			if err := l.listen(socketPath(path)); err != nil {
				return l, fmt.Errorf("tray apps opened by hand can't ask this one to show its panel: %w", err)
			}
			return l, nil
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

// socketPath is where the holder of the lock at path listens: beside
// it, as tray.sock beside tray.lock.
func socketPath(path string) string {
	return strings.TrimSuffix(path, filepath.Ext(path)) + ".sock"
}

// listen listens on a Unix socket at path, in the lock's folder, which
// only the account can reach, and passes each connection to the Lock's
// asks, until Release. A socket left there by a holder that's gone is
// stale, since this one holds the lock now.
func (l *Lock) listen(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	l.ln, l.asks, l.done = ln, make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(l.done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
			select {
			case l.asks <- struct{}{}:
			default: // an ask the app hasn't taken yet covers this one
			}
		}
	}()
	return nil
}

// Ask asks the app holding the lock at path to show its panel, as a
// click on its icon does.
func Ask(path string) error {
	c, err := net.Dial("unix", socketPath(path))
	if err != nil {
		return err
	}
	return c.Close()
}

// A Lock is the account's tray-app lock, held.
type Lock struct {
	f    *os.File
	ln   net.Listener
	asks chan struct{}
	// done is closed once the listener has stopped.
	done chan struct{}
	once sync.Once
}

// Asks receives each time an app opened by hand asks this one to show
// its panel (Ask). It's nil, and never receives, for a nil Lock or one
// nothing can ask.
func (l *Lock) Asks() <-chan struct{} {
	if l == nil {
		return nil
	}
	return l.asks
}

// Release lets the lock go, as the process's exit does, and stops
// listening for asks, removing the socket.
func (l *Lock) Release() error {
	var err error
	l.once.Do(func() {
		if l.ln != nil {
			l.ln.Close()
			<-l.done
		}
		err = l.f.Close()
	})
	return err
}
