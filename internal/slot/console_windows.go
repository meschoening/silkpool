package slot

import "errors"

// consoleDevice names no file on Windows, whose slots run no desktop
// jobs (ADR 0022).
const consoleDevice = ""

// consoleUID refuses: only a Mac's desktop slot asks who's at the
// console.
func consoleUID(string) (int, error) {
	return 0, errors.New("only a Mac's slots run desktop jobs so far")
}
