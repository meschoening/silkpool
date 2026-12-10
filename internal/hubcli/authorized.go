package hubcli

import (
	"context"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/meschoening/silkpool/internal/hubops"
	"github.com/meschoening/silkpool/internal/hubsocket"
)

// runAuthorized shows each GitHub connection's authorized users, or
// runs add or remove on one's (ADR 0021).
func runAuthorized(ctx context.Context, s *session, args []string) int {
	if len(args) > 0 && (args[0] == "add" || args[0] == "remove") {
		return runAuthorizedChange(ctx, s, args[0], args[1:])
	}
	fs := s.flags("authorized", "silkpool-hub authorized [add|remove [--connection <account>] <login>...] [--json]")
	if _, code, ok := s.parse(fs, args, 0, 0); !ok {
		return code
	}
	var l struct {
		Connections []hubops.AuthorizedUsers
	}
	if code := s.ask(ctx, hubsocket.Request{Op: "authorized"}, &l); code != ExitOK || s.json {
		return code
	}
	if len(l.Connections) == 0 {
		s.out("The Hub has no GitHub connection yet: setup in the dashboard connects the first.")
		return ExitOK
	}
	tw := tabwriter.NewWriter(s.env.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "GitHub connection\tAuthorized users")
	for _, c := range l.Connections {
		users := strings.Join(c.Logins, ", ")
		if users == "" {
			users = "None yet, so its nodes take no jobs. The operator is added when they first sign in."
		}
		fmt.Fprintf(tw, "%s\t%s\n", c.Connection, users)
	}
	tw.Flush()
	s.out("")
	s.out("Only these GitHub users' jobs run on the nodes serving each connection's targets. Change a list with: silkpool-hub authorized add|remove [--connection <account>] <login>...")
	return ExitOK
}

// runAuthorizedChange adds logins to a connection's authorized users,
// or removes them.
func runAuthorizedChange(ctx context.Context, s *session, verb string, args []string) int {
	fs := s.flags("authorized "+verb, "silkpool-hub authorized "+verb+" [--connection <account>] <login>... [--json]")
	connection := fs.String("connection", "", "")
	rest, code, ok := s.parse(fs, args, 1, -1)
	if !ok {
		return code
	}
	var r hubops.AuthorizedUsers
	if code := s.ask(ctx, hubsocket.Request{Op: "authorized." + verb, Connection: *connection, Logins: rest}, &r); code != ExitOK || s.json {
		return code
	}
	users := strings.Join(r.Logins, ", ")
	if !r.Changed {
		s.out("The authorized users of %s are %s already.", r.Connection, users)
		return ExitOK
	}
	s.out("The authorized users of %s are now %s. Each node serving its targets checks the new list from its next job, and jobs running already finish.", r.Connection, users)
	return ExitOK
}
