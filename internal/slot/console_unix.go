//go:build unix

package slot

import "syscall"

// consoleDevice is the console's device, whose owner is the account signed
// in at the console.
const consoleDevice = "/dev/console"

// consoleUID returns the UID of the console's owner: the account signed
// in at the console, or root at the login window.
func consoleUID(path string) (int, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, err
	}
	return int(st.Uid), nil
}
