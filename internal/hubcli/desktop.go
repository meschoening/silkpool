package hubcli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/meschoening/silkpool/internal/hubops"
	"github.com/meschoening/silkpool/internal/hubsocket"
	"github.com/meschoening/silkpool/internal/wording"
)

// Desktop jobs from the Hub's CLI are in ADR 0026: node desktop on turns
// a Mac's desktop jobs on as the desktop account the Mac has, and off
// turns them off, as the dashboard's Desktop jobs row does. Neither
// names the account, forgets it, or runs desktop jobs without asking:
// only the Mac does.

// runNodeDesktop turns a node's desktop jobs on or off, as verb says,
// then follows the command until the node replies, and says what came
// of it. Ctrl+C only stops watching.
func runNodeDesktop(verb string) command {
	return func(ctx context.Context, s *session, args []string) int {
		fs := s.flags("node desktop "+verb, "silkpool-hub node desktop "+verb+" <name> [--json]")
		rest, code, ok := s.parse(fs, args, 1, 1)
		if !ok {
			return code
		}
		// The replies are printed once the command settles, as the last
		// one, so a script reads one.
		quiet := func() any { return nil }
		var r hubops.DesktopReply
		if code := s.askShowing(ctx, hubsocket.Request{Op: "node.desktop." + verb, Name: rest[0]}, &r, quiet); code != ExitOK {
			return code
		}
		for r.State == hubops.CommandSending {
			if err := s.env.Wait(ctx); err != nil {
				return s.desktopSettled(r, true)
			}
			if code := s.followDesktop(ctx, &r); code != ExitOK {
				return code
			}
		}
		return s.desktopSettled(r, false)
	}
}

// followDesktop asks the Hub where the desktop command r is, into r.
// Ctrl+C doesn't stop the asking, which, cut off, would print its
// failure as well as what the command came to: the next wait sees it.
// The Hub answers at once, so a minute only bounds a Hub gone quiet.
// Each answer is read afresh, so a field it leaves out, as an account
// forgotten since, isn't the last answer's.
func (s *session) followDesktop(ctx context.Context, r *hubops.DesktopReply) int {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	var now hubops.DesktopReply
	if code := s.askShowing(ctx, hubsocket.Request{Op: "node.desktop.get", Node: r.NodeID, ID: r.ID}, &now, func() any { return nil }); code != ExitOK {
		return code
	}
	*r = now
	return ExitOK
}

// desktopSettled says what came of the desktop command r, once it
// settles or the operator stops watching it, or the Hub can't tell any
// more, and returns the exit code.
func (s *session) desktopSettled(r hubops.DesktopReply, stopped bool) int {
	code := ExitOK
	switch r.State {
	case hubops.CommandRefused:
		code = ExitRefused
	case hubops.CommandSending, hubops.CommandNotConfirmed, hubops.CommandNotApplied, hubops.DesktopUnknown:
		code = ExitNotConfirmed
	}
	if s.json {
		s.printJSON(r)
		return code
	}
	v := wording.View{Name: r.Node}
	switch {
	case stopped:
		s.out("%s", wording.StoppedWatchingCommand(r.Node))
	case r.State == hubops.CommandRefused:
		fmt.Fprintln(s.env.Stderr, v.RefusedBy(errors.New(r.RefusedBecause)))
	case r.State == hubops.CommandNotConfirmed:
		s.out("%s", v.NotConfirmed())
	case r.State == hubops.CommandNotApplied:
		s.out("%s", v.NotApplied())
	case r.State == hubops.DesktopUnknown:
		s.out("%s", wording.CantFollowCommand(r.Node))
	default:
		s.out("%s", r.Line)
		if r.On {
			s.out("%s", wording.HubDesktopOn(r.Account))
		}
	}
	return code
}
