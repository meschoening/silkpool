package cli

import (
	"context"
	"fmt"

	"github.com/meschoening/silkpool/internal/availability"
)

// Containers are from "Let Linux slots run container jobs, service
// containers and docker build" (#380). They're a setting of the cache,
// which keeps their images, so they share its JSON.

// containersUsage is every form of containers.
const containersUsage = `silkpool containers [--json]
       silkpool containers on [--revision N] [--json]
       silkpool containers off [--json]`

// runContainers shows whether the node's slots run containers, or turns
// them on or off. Turning them on is based on the revision the CLI
// reads, or the one --revision gives, since it loosens the sandbox the
// slots' engines run in. The node refuses it while the cache is off, and
// anywhere but on Linux.
func runContainers(ctx context.Context, s *session, args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "on":
			return containersSet(ctx, s, true, args[1:])
		case "off":
			return containersSet(ctx, s, false, args[1:])
		}
	}
	fs := s.flags("containers", containersUsage)
	r, code := s.begin(ctx, func() (int, bool) { _, code, ok := s.parse(fs, args, 0); return code, ok })
	if code != ExitOK {
		return code
	}
	if s.json {
		a := r.status.Node.Availability
		s.printJSON(cacheJSON{settingsJSON: settingsJSON{Revision: a.Revision, Settings: a}, Cache: r.status.Node.Cache})
		return ExitOK
	}
	fmt.Fprintln(s.env.Stdout, r.view.Containers())
	return ExitOK
}

// containersSet sends on's or off's command, and once it applies, prints
// the Containers line as the node now reads.
func containersSet(ctx context.Context, s *session, on bool, args []string) int {
	form, usage := "off", "silkpool containers off [--json]"
	var rev *int64
	fs := s.flags("containers "+form, usage)
	if on {
		form, usage = "on", "silkpool containers on [--revision N] [--json]"
		fs = s.flags("containers "+form, usage)
		rev = revisionFlag(fs)
	}
	r, code := s.begin(ctx, func() (int, bool) { _, code, ok := s.parse(fs, args, 0); return code, ok })
	if code != ExitOK {
		return code
	}
	e := availability.SetContainers{On: on}
	given := false
	if on {
		e.Base, given = base(r, *rev)
	}
	if _, _, code := s.command(ctx, r, e, given); code != ExitOK || s.json {
		return code
	}
	after, code := s.readStatus(ctx)
	if code != ExitOK {
		return code
	}
	fmt.Fprintln(s.env.Stdout, after.view.Containers())
	return ExitOK
}
