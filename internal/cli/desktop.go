package cli

import (
	"context"
	"fmt"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/control"
	"github.com/meschoening/silkpool/internal/wording"
)

// Desktop jobs are from "Let a Mac node offer slots in a signed-in
// desktop session, for jobs that open windows" (#382), recorded as ADR
// 0022, and set up only at the node itself, which the CLI is (ADR
// 0026): turning them on here names the desktop account, which the Hub
// may then turn them on and off as, and forget forgets it. The node
// refuses naming or forgetting the account, or running desktop jobs
// without asking, from the Hub. An administrator may turn them on as
// their own account; any other account needs root, which the control
// channel checks.

// desktopUsage is every form of desktop.
const desktopUsage = `silkpool desktop [--json]
       silkpool desktop on [--account <name>] [--revision N] [--json]
       silkpool desktop off [--json]
       silkpool desktop forget [--json]
       silkpool desktop auto on [--revision N] [--json]
       silkpool desktop auto off [--json]
       silkpool desktop approve [--json]
       silkpool desktop deny [--json]`

// desktopJSON is a read of desktop jobs as --json prints it: the
// settings, as slot-limit's read has them, with who is signed in at the
// console, whose account desktop on names by default.
type desktopJSON struct {
	settingsJSON
	Console string `json:"console"`
}

// runDesktop shows the node's desktop jobs, or turns them on or off,
// turns running them without asking on or off, or answers the desktop
// job that waits.
func runDesktop(ctx context.Context, s *session, args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "on":
			return desktopOn(ctx, s, args[1:])
		case "off":
			return desktopSet(ctx, s, "off", "silkpool desktop off [--json]", args[1:], func(int64) availability.Event { return availability.SetDesktop{} })
		case "forget":
			return desktopSet(ctx, s, "forget", "silkpool desktop forget [--json]", args[1:], func(int64) availability.Event { return availability.ForgetDesktop{} })
		case "auto":
			if len(args) > 1 && args[1] == "on" {
				return desktopSet(ctx, s, "auto on", "silkpool desktop auto on [--revision N] [--json]", args[2:], func(b int64) availability.Event {
					return availability.SetDesktopAuto{Base: b, On: true}
				})
			}
			if len(args) > 1 && args[1] == "off" {
				return desktopSet(ctx, s, "auto off", "silkpool desktop auto off [--json]", args[2:], func(int64) availability.Event { return availability.SetDesktopAuto{} })
			}
			fs := s.flags("desktop auto", "silkpool desktop auto on|off [--revision N] [--json]")
			return s.usage(fs, "")
		case "approve":
			return desktopAnswer(ctx, s, true, args[1:])
		case "deny":
			return desktopAnswer(ctx, s, false, args[1:])
		}
	}
	fs := s.flags("desktop", desktopUsage)
	r, code := s.begin(ctx, func() (int, bool) { _, code, ok := s.parse(fs, args, 0); return code, ok })
	if code != ExitOK {
		return code
	}
	if s.json {
		a := r.status.Node.Availability
		s.printJSON(desktopJSON{settingsJSON: settingsJSON{Revision: a.Revision, Settings: a}, Console: r.node.Console})
		return ExitOK
	}
	fmt.Fprintln(s.env.Stdout, r.view.Desktop())
	return ExitOK
}

// desktopOn turns desktop jobs on as the account --account names, or as
// whoever is signed in at the console, based on the revision the CLI
// reads, or the one --revision gives, since it lets jobs run as a person.
func desktopOn(ctx context.Context, s *session, args []string) int {
	fs := s.flags("desktop on", "silkpool desktop on [--account <name>] [--revision N] [--json]")
	account := fs.String("account", "", "")
	rev := revisionFlag(fs)
	r, code := s.begin(ctx, func() (int, bool) { _, code, ok := s.parse(fs, args, 0); return code, ok })
	if code != ExitOK {
		return code
	}
	if *account == "" {
		*account = r.node.Console
	}
	if *account == "" {
		if !s.json {
			fmt.Fprintln(s.env.Stderr, wording.DesktopAccountless)
		}
		return s.refusedJSON(&control.Error{Code: "no-console", Message: wording.DesktopAccountless})
	}
	b, given := base(r, *rev)
	return s.desktopCommand(ctx, r, availability.SetDesktop{Base: b, On: true, Account: *account}, given)
}

// desktopSet sends the desktop command form makes, which is based on the
// revision the CLI reads, or the one --revision gives, where usage takes
// it.
func desktopSet(ctx context.Context, s *session, form, usage string, args []string, event func(base int64) availability.Event) int {
	fs := s.flags("desktop "+form, usage)
	var rev *int64
	if form == "auto on" {
		rev = revisionFlag(fs)
	}
	r, code := s.begin(ctx, func() (int, bool) { _, code, ok := s.parse(fs, args, 0); return code, ok })
	if code != ExitOK {
		return code
	}
	var b int64
	given := false
	if rev != nil {
		b, given = base(r, *rev)
	}
	return s.desktopCommand(ctx, r, event(b), given)
}

// desktopCommand sends e, and once it applies, prints the Desktop jobs
// line as the reply leaves them, and, for turning them off, what that
// leaves: the desktop account, which the Hub can turn them on again as,
// and how to forget it (ADR 0026), or, for forget, what that did.
func (s *session) desktopCommand(ctx context.Context, r read, e availability.Event, given bool) int {
	_, left, code := s.command(ctx, r, e, given)
	if code != ExitOK || s.json {
		return code
	}
	// The settings come from the reply, which says what the command left:
	// a later read could find another change first. Who's signed in at
	// the console comes from a read after it, as the slot waits on it
	// now; if that read fails once the command has applied, the words
	// leave the console out rather than guess.
	v := r.view
	v.Node.Availability = left
	v.Node.Console = left.Desktop.Account
	if st, err := s.client.Status(ctx); err == nil {
		if now, err := decode(st); err == nil {
			v.Node.Console = now.node.Console
		}
	}
	fmt.Fprintln(s.env.Stdout, v.Desktop())
	switch e := e.(type) {
	case availability.SetDesktop:
		if line := wording.DesktopOffLeaves(left.Desktop.Account); !e.On && line != "" {
			fmt.Fprintln(s.env.Stdout, line)
		}
	case availability.ForgetDesktop:
		fmt.Fprintln(s.env.Stdout, wording.DesktopForgotten)
	}
	return ExitOK
}

// desktopAnswer approves or denies the desktop job that waits for the
// operator's approval, as the tray's Approve and Deny do.
func desktopAnswer(ctx context.Context, s *session, approve bool, args []string) int {
	form := "deny"
	if approve {
		form = "approve"
	}
	fs := s.flags("desktop "+form, "silkpool desktop "+form+" [--json]")
	r, code := s.begin(ctx, func() (int, bool) { _, code, ok := s.parse(fs, args, 0); return code, ok })
	if code != ExitOK {
		return code
	}
	x, ok := r.view.DesktopWaiting()
	if !ok {
		if s.json {
			s.printJSON(map[string]any{"applied": true, "answered": 0})
		} else {
			fmt.Fprintln(s.env.Stdout, "No desktop job waits for your approval.")
		}
		return ExitOK
	}
	id := s.env.NewID()
	reply, code := s.send(ctx, func(c *control.Client) (control.Reply, error) { return c.Answer(ctx, id, x.ID, approve) })
	if code != ExitOK {
		return code
	}
	if s.json {
		s.printJSON(toJSON(reply))
	}
	if reply.Refused != nil {
		if !s.json {
			fmt.Fprintln(s.env.Stderr, wording.Sentence(reply.Refused.Message))
		}
		return ExitRefused
	}
	if !s.json {
		fmt.Fprintln(s.env.Stdout, wording.Answered(x.Detail, r.node.Availability.Desktop.Account, approve))
	}
	return ExitOK
}
