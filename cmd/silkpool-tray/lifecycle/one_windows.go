package lifecycle

import "time"

// LockPath is nothing on Windows, where the tray app takes no lock: an
// upgrade's relaunch there replaces the old tray app, and the installer
// starts one only if none is open.
func LockPath() (string, error) { return "", nil }

// Take takes nothing on Windows, and never fails: every tray app started
// runs.
func Take(string, time.Duration) (*Lock, error) { return &Lock{}, nil }

// A Lock is nothing on Windows.
type Lock struct{}

// Release does nothing on Windows.
func (*Lock) Release() error { return nil }
