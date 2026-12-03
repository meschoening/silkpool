package lifecycle

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// LockPath is the name of the session's tray-app lock on Windows: a
// named mutex in the session's own namespace, Local\, so each session
// signed in at the machine has its own tray app, as it has its own
// notification area (#387).
func LockPath() (string, error) { return `Local\io.github.meschoening.silkpool.tray`, nil }

// askSuffix names the event that asks the lock's holder to show its
// panel, beside the mutex: the two can't share a name.
const askSuffix = ".show"

// Take takes the lock named path, the session's (LockPath), for as long
// as the process runs, trying again until wait is up, and fails with
// ErrTaken if another process still holds it then. The lock is the named
// mutex's existence: the first to make it holds it, and it goes with the
// last handle to it, so with the process, however that ends. A Lock it
// returns with an error is held, but nothing can ask it to show its
// panel (Ask). Whatever holds the Lock keeps it until Release.
func Take(path string, wait time.Duration) (*Lock, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	var mutex windows.Handle
	for {
		mutex, err = windows.CreateMutex(nil, false, name)
		if err == nil {
			break
		}
		// One made by an elevated app of the account's, whose default
		// security an unelevated one can't open, is taken too.
		if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return nil, fmt.Errorf("making the mutex %s: %w", path, err)
		}
		if mutex != 0 {
			windows.CloseHandle(mutex)
		}
		if !time.Now().Before(deadline) {
			return nil, ErrTaken
		}
		time.Sleep(100 * time.Millisecond)
	}
	l := &Lock{mutex: mutex}
	if err := l.listen(path + askSuffix); err != nil {
		return l, fmt.Errorf("tray apps opened by hand can't ask this one to show its panel: %w", err)
	}
	return l, nil
}

// listen makes the event named name, which Ask sets, and passes each
// time it's set to the Lock's asks, until Release.
func (l *Lock) listen(name string) error {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	// An Ask still holding the last holder's event opens it again: it's
	// this lock's now.
	ask, err := windows.CreateEvent(nil, 0, 0, n)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return fmt.Errorf("making the event %s: %w", name, err)
	}
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(ask)
		return err
	}
	l.asks, l.stop, l.done = make(chan struct{}, 1), stop, make(chan struct{})
	go func() {
		defer close(l.done)
		defer windows.CloseHandle(ask)
		for {
			got, err := windows.WaitForMultipleObjects([]windows.Handle{ask, stop}, false, windows.INFINITE)
			if err != nil || got != windows.WAIT_OBJECT_0 {
				return
			}
			select {
			case l.asks <- struct{}{}:
			default: // an ask the app hasn't taken yet covers this one
			}
		}
	}()
	return nil
}

// Ask asks the app holding the lock named path to show its panel, as a
// click on its icon does, and lets it take the foreground from this
// process, which the shell let take it as it started it.
func Ask(path string) error {
	n, err := windows.UTF16PtrFromString(path + askSuffix)
	if err != nil {
		return err
	}
	ask, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, n)
	if err != nil {
		return fmt.Errorf("opening the event %s: %w", path+askSuffix, err)
	}
	defer windows.CloseHandle(ask)
	allowSetForegroundWindow.Call(asfwAny)
	return windows.SetEvent(ask)
}

// allowSetForegroundWindow lets the process it names, or any with
// asfwAny, take the foreground, as the one calling it may.
var allowSetForegroundWindow = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow")

const asfwAny = ^uintptr(0) // ASFW_ANY, (DWORD)-1

// A Lock is the session's tray-app lock, held.
type Lock struct {
	mutex windows.Handle
	asks  chan struct{}
	// stop ends the listener, which closes done once it has.
	stop windows.Handle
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

// Release lets the lock go, as the process's exit does.
func (l *Lock) Release() error {
	var err error
	l.once.Do(func() {
		if l.done != nil {
			windows.SetEvent(l.stop)
			<-l.done
			windows.CloseHandle(l.stop)
		}
		err = windows.CloseHandle(l.mutex)
	})
	return err
}
