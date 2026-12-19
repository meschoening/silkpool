package availability

import (
	"fmt"
	"regexp"
)

// A node's desktop jobs are in "Let a Mac node offer slots in a
// signed-in desktop session, for jobs that open windows" (#382), recorded
// as ADR 0022. They sit beside the cache, under the same revision: what
// the operator set, which package node hands to the slots.

// A Desktop is a node's desktop jobs, as the operator set them: off,
// with no desktop account, on a new node. While they're on, one of the
// node's slots, inside its slot limit, runs jobs that open windows as
// Account, in that account's own signed-in session, rather than as the
// service account.
//
// Account is the node's desktop account (ADR 0026): the OS account it
// named for desktop jobs, which it keeps while they're off, so they can
// be turned on again as it from anywhere. Only the node itself names,
// changes or forgets it.
type Desktop struct {
	On bool
	// Account is the name of the OS account whose session desktop jobs
	// run in while they're on, or empty while the node has no desktop
	// account.
	Account string
	// Auto runs desktop jobs without asking: while it's off, each one
	// waits for the operator's approval before its first step. It's kept
	// while desktop jobs are off, as Account is.
	Auto bool
}

// SetDesktop turns desktop jobs on as Account, which names it the
// desktop account, or turns them off. Turning them on lets jobs run as a
// person, so it's refused unless Base is the node's current revision and
// Account is an account's name. Turning them on as another account than
// the desktop account turns Auto off. Turning them off always applies,
// and keeps the desktop account and Auto. Where it may come from is the
// node's to check: only the node itself may name the desktop account, so
// a turn-on from anywhere else is the node's to give the desktop account
// it has (ADR 0026).
type SetDesktop struct {
	Base    int64
	On      bool
	Account string
}

// SetDesktopAuto turns running desktop jobs without asking on or off
// (Desktop.Auto). Turning it on is refused unless Base is the node's
// current revision. While the node has no desktop account it changes
// nothing.
type SetDesktopAuto struct {
	Base int64
	On   bool
}

// ForgetDesktop forgets the node's desktop account: it turns desktop
// jobs off and Auto with them, and leaves nothing to turn on again
// until the node names an account again. With Account, the account a
// surface showed, it's refused while the desktop account is another, as
// one changed since; without, it always applies. Only the node itself
// may forget it (ADR 0026).
type ForgetDesktop struct{ Account string }

func (SetDesktop) event()     {}
func (SetDesktopAuto) event() {}
func (ForgetDesktop) event()  {}

// accountName is an account's short name as macOS and Linux allow one:
// it starts with a letter, a digit or an underscore, and holds letters,
// digits, underscores, dots and hyphens, at most 255 of them.
var accountName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,254}$`)

// apply returns d as e leaves it, or the reason e is refused.
func (d Desktop) apply(e Event, rev int64) (Desktop, error) {
	switch e := e.(type) {
	case SetDesktop:
		if !e.On {
			d.On = false
			return d, nil
		}
		if !accountName.MatchString(e.Account) {
			return d, fmt.Errorf("%w: desktop jobs need the name of the account whose session they run in", ErrInvalid)
		}
		if e.Base != rev {
			return d, ErrStale
		}
		return Desktop{On: true, Account: e.Account, Auto: d.Account == e.Account && d.Auto}, nil
	case SetDesktopAuto:
		if e.On && e.Base != rev {
			return d, ErrStale
		}
		if d.Account == "" {
			return d, nil
		}
		d.Auto = e.On
	case ForgetDesktop:
		if e.Account != "" && e.Account != d.Account {
			return d, ErrStale
		}
		return Desktop{}, nil
	}
	return d, nil
}
