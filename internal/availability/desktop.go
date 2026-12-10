package availability

import (
	"fmt"
	"regexp"
)

// A node's desktop jobs are in "Let a Mac node offer slots in a
// signed-in desktop session, for jobs that open windows" (#382), recorded
// as ADR 0022. They sit beside the cache, under the same revision: what
// the operator set, which package node hands to the slots.

// A Desktop is a node's desktop jobs, as the operator set them: off on a
// new node. While they're on, one of the node's slots, inside its slot
// limit, runs jobs that open windows as Account, in that account's own
// signed-in session, rather than as the service account.
type Desktop struct {
	On bool
	// Account is the name of the OS account whose session desktop jobs
	// run in, while they're on.
	Account string
	// Auto runs desktop jobs without asking: while it's off, each one
	// waits for the operator's approval before its first step.
	Auto bool
}

// SetDesktop turns desktop jobs on as Account, or changes the account,
// or turns them off, which also turns Auto off. Turning them on lets jobs
// run as a person, so it's refused unless Base is the node's current
// revision and Account is an account's name. Turning them off always
// applies. Where it may come from is the node's to check: only the node
// itself may turn them on (ADR 0022).
type SetDesktop struct {
	Base    int64
	On      bool
	Account string
}

// SetDesktopAuto turns running desktop jobs without asking on or off
// (Desktop.Auto). Turning it on is refused unless Base is the node's
// current revision. While desktop jobs are off it changes nothing.
type SetDesktopAuto struct {
	Base int64
	On   bool
}

func (SetDesktop) event()     {}
func (SetDesktopAuto) event() {}

// accountName is an account's short name as macOS and Linux allow one:
// it starts with a letter, a digit or an underscore, and holds letters,
// digits, underscores, dots and hyphens, at most 255 of them.
var accountName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,254}$`)

// apply returns d as e leaves it, or the reason e is refused.
func (d Desktop) apply(e Event, rev int64) (Desktop, error) {
	switch e := e.(type) {
	case SetDesktop:
		if !e.On {
			return Desktop{}, nil
		}
		if !accountName.MatchString(e.Account) {
			return d, fmt.Errorf("%w: desktop jobs need the name of the account whose session they run in", ErrInvalid)
		}
		if e.Base != rev {
			return d, ErrStale
		}
		return Desktop{On: true, Account: e.Account, Auto: d.On && d.Account == e.Account && d.Auto}, nil
	case SetDesktopAuto:
		if e.On && e.Base != rev {
			return d, ErrStale
		}
		if !d.On {
			return d, nil
		}
		d.Auto = e.On
	}
	return d, nil
}
