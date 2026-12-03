// Package lifecycle is when the tray app quits or relaunches itself,
// from what it reads of the agent, as "Define how each binary is
// packaged, installed, upgraded and signed per OS" has it:
//
//   - started at sign-in in an account that isn't an administrator, it
//     exits at once and shows nothing; opened by hand there, it shows
//     the "needs an administrator account" state;
//   - when the agent's version changes, it relaunches itself from the new
//     binary;
//   - one tray app runs in an account's session: started while another
//     runs, it exits at once, so an upgrade, which starts the sign-in
//     entry's app as one opened by hand relaunches itself, leaves one
//     (#379), and opening the app again from the Start menu, Finder or
//     its binary adds none (#387);
//   - opened by hand, as from the Start menu, it shows its panel, or,
//     while another runs, asks that one to show its own and exits.
//
// The sign-in entries, the Run entry on Windows and the LaunchAgent on
// macOS, start it with --sign-in, SignInFlag. It exits 0 when it quits, so the
// LaunchAgent, which starts it again only after a failure, leaves it be.
//
// It doesn't import Wails, so its tests run in the default lane.
package lifecycle

import (
	"errors"
	"fmt"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/meschoening/silkpool/internal/cli"
	"github.com/meschoening/silkpool/internal/control"
)

// SignInFlag is the flag the sign-in entries start the app with, by its
// name.
const SignInFlag = "sign-in"

// RelaunchedFlag is the flag a relaunch starts the app with, by its
// name, so that it waits for the app it replaces to quit (TakeForApp).
const RelaunchedFlag = "relaunched"

// RelaunchWait is how long a relaunched app waits for the app it
// replaces to let the account's lock go, which it does as it quits, just
// after it has started the relaunch.
const RelaunchWait = time.Minute

// ErrTaken is Take's failure while another tray app holds the account's
// lock.
var ErrTaken = errors.New("another Silkpool tray app runs in this account")

// ErrHandedOff is TakeForApp's failure for an app opened by hand while
// another holds the lock, once it has asked that one to show its panel.
var ErrHandedOff = fmt.Errorf("%w, which was asked to show its panel", ErrTaken)

// ByHand reports whether the app was opened by hand, as from the Start
// menu, Finder or its binary: started neither by the sign-in entries,
// which the installers start it through too, nor by a relaunch.
func ByHand(signIn, relaunched bool) bool { return !signIn && !relaunched }

// TakeForApp takes the account's lock at path for the app, started at
// sign-in or relaunched as the flags say, which quits at once with
// ErrTaken: one tray app runs in an account's session, the first to take
// the lock. An app started at sign-in or by an installer takes it only
// if it's free, and quits showing nothing. So does one opened by hand,
// but it asks the app running to show its panel first, failing with
// ErrHandedOff, so opening Silkpool again shows the one that runs
// (#387). One relaunched waits up to RelaunchWait for it, since the app
// it replaces holds it until it quits, after starting the relaunch. So
// after an upgrade one runs, whether the old one was the sign-in entry's
// or opened by hand: the sign-in entry's new one and the relaunch each
// take the lock only if the other hasn't.
func TakeForApp(path string, signIn, relaunched bool) (*Lock, error) {
	var wait time.Duration
	if relaunched {
		wait = RelaunchWait
	}
	lock, err := Take(path, wait)
	if !errors.Is(err, ErrTaken) || !ByHand(signIn, relaunched) {
		return lock, err
	}
	if err := Ask(path); err != nil {
		return nil, errors.Join(ErrTaken, fmt.Errorf("can't ask it to show its panel: %w", err))
	}
	return nil, ErrHandedOff
}

// RelaunchArgs are the arguments a relaunch starts the app with: args,
// those it was started with, and RelaunchedFlag, once.
func RelaunchArgs(args []string) []string {
	var out []string
	for _, a := range args {
		name, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if strings.HasPrefix(a, "-") && name == RelaunchedFlag {
			continue
		}
		out = append(out, a)
	}
	return append(out, "--"+RelaunchedFlag)
}

// An Action is what the app does on a reading, beyond showing it.
type Action int

const (
	// Show shows the reading.
	Show Action = iota
	// Quit exits at once, showing nothing.
	Quit
	// Relaunch starts the app again from its binary, which an upgrade
	// has replaced, and exits.
	Relaunch
)

// A Lifecycle decides, from each reading in turn, whether the app shows
// it, quits or relaunches.
type Lifecycle struct {
	// SignIn reports that the app was started at sign-in, not opened by
	// hand.
	SignIn bool
	// version is the agent's version as last read.
	version string
}

// Next returns what the app does on r. It quits if it was started at
// sign-in and the agent refused the account as no administrator's. It
// relaunches once the agent's version is another than it read before,
// as after an upgrade restarts the agent: the installer has replaced the
// app's binary too, since every binary in a release carries the same
// version. A version it reads at first, even another than the app's, is
// no change: the binary on disk can't be newer than the agent it came
// with, so relaunching from it would change nothing, over and over.
func (l *Lifecycle) Next(r cli.Reading) Action {
	if l.SignIn && errors.As(r.Err, new(control.NotAdmin)) {
		return Quit
	}
	if r.Version == "" {
		return Show
	}
	before := l.version
	l.version = r.Version
	if before != "" && before != r.Version {
		return Relaunch
	}
	return Show
}

// Command is the command that starts the app again from exe, the binary
// it was started from, with args, on goos. An upgrade replaces the
// binary at that path: on Windows the installer renames the running exe
// aside and puts the new one there. On macOS a binary inside an app
// bundle is started through open, as its own app, so it isn't part of
// the old app's launchd job, whose processes launchd ends with it.
func Command(goos, exe string, args []string) *exec.Cmd {
	if goos == "darwin" {
		if bundle, ok := appBundle(exe); ok {
			open := []string{"-n", bundle}
			if len(args) > 0 {
				open = append(append(open, "--args"), args...)
			}
			return exec.Command("/usr/bin/open", open...)
		}
	}
	return exec.Command(exe, args...)
}

// appBundle returns the app bundle exe is the binary of, as in
// /Applications/Silkpool.app/Contents/MacOS/Silkpool, if it's in one.
// exe is a macOS path, split at its slashes on any OS, since the tests
// run on Windows too.
func appBundle(exe string) (string, bool) {
	macOS := path.Dir(exe)
	contents := path.Dir(macOS)
	bundle := path.Dir(contents)
	if path.Base(macOS) != "MacOS" || path.Base(contents) != "Contents" || !strings.HasSuffix(bundle, ".app") {
		return "", false
	}
	return bundle, true
}
