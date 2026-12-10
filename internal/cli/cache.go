package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/store"
	"github.com/meschoening/silkpool/internal/wording"
)

// The cache is from "Offer an opt-in cache folder that outlives jobs,
// per node and target" (#381).

// cacheUsage is every form of cache.
const cacheUsage = `silkpool cache [--json]
       silkpool cache on [--cap <n>GB] [--folder <path>|default] [--revision N] [--json]
       silkpool cache off [--json]
       silkpool cache empty [--json]`

// cacheJSON is a read of the cache as --json prints it: the settings,
// as slot-limit's read has them, with what the node knows of the
// folder: its size when last measured, and the empties asked for and
// carried out.
type cacheJSON struct {
	settingsJSON
	Cache store.Cache `json:"cache"`
}

// runCache shows the cache, or turns it on, off or empties it.
func runCache(ctx context.Context, s *session, args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "on":
			return cacheOn(ctx, s, args[1:])
		case "off":
			return cacheCommand(ctx, s, "off", availability.TurnOffCache{}, args[1:])
		case "empty":
			return cacheCommand(ctx, s, "empty", availability.EmptyCache{}, args[1:])
		}
	}
	fs := s.flags("cache", cacheUsage)
	r, code := s.begin(ctx, func() (int, bool) { _, code, ok := s.parse(fs, args, 0); return code, ok })
	if code != ExitOK {
		return code
	}
	s.printCache(r)
	return ExitOK
}

// cacheOn turns the cache on, or changes its cap or its folder, based on
// the revision the CLI reads, or the one --revision gives. Without --cap
// or --folder, a cache that's on keeps its cap or its folder, and one
// that's off gets the default cap, in Silkpool's own folder. --folder
// default goes back to Silkpool's own folder. The node checks the
// folder's path, and the agent whether it can use it.
func cacheOn(ctx context.Context, s *session, args []string) int {
	fs := s.flags("cache on", "silkpool cache on [--cap <n>GB] [--folder <path>|default] [--revision N] [--json]")
	rev := revisionFlag(fs)
	capText := fs.String("cap", "", "")
	folder := fs.String("folder", "", "")
	var gb int64
	set := map[string]bool{}
	r, code := s.begin(ctx, func() (int, bool) {
		if _, code, ok := s.parse(fs, args, 0); !ok {
			return code, false
		}
		fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
		if set["cap"] {
			var ok bool
			if gb, ok = parseMemory(*capText); !ok || gb == 0 {
				return s.usage(fs, fmt.Sprintf("--cap is a whole number of GB, such as 50GB, and %q isn't one.", *capText)), false
			}
		}
		if set["folder"] && *folder == "" {
			return s.usage(fs, "--folder is a full path, or default for Silkpool's own folder."), false
		}
		return ExitOK, true
	})
	if code != ExitOK {
		return code
	}
	c := r.node.Availability.Cache
	e := availability.SetCache{Cap: availability.DefaultCacheCap}
	switch {
	case set["cap"]:
		e.Cap = gb * availability.GB
	case c.On:
		e.Cap = c.Cap
	}
	switch {
	case set["folder"] && strings.EqualFold(*folder, "default"):
	case set["folder"]:
		e.Folder = *folder
	case c.On:
		e.Folder = c.Folder
	}
	b, given := base(r, *rev)
	e.Base = b
	return s.cacheSent(ctx, r, e, given)
}

// cacheCommand sends off's or empty's command, which needs no revision.
func cacheCommand(ctx context.Context, s *session, form string, e availability.Event, args []string) int {
	fs := s.flags("cache "+form, fmt.Sprintf("silkpool cache %s [--json]", form))
	r, code := s.begin(ctx, func() (int, bool) { _, code, ok := s.parse(fs, args, 0); return code, ok })
	if code != ExitOK {
		return code
	}
	return s.cacheSent(ctx, r, e, false)
}

// cacheSent sends e and, once it applies, prints the Cache line as the
// node now reads, since the reply carries the settings, not whether an
// empty waits.
func (s *session) cacheSent(ctx context.Context, r read, e availability.Event, given bool) int {
	_, _, code := s.command(ctx, r, e, given)
	if code != ExitOK || s.json {
		return code
	}
	after, code := s.readStatus(ctx)
	if code != ExitOK {
		return code
	}
	s.cacheLines(after.view)
	return ExitOK
}

// printCache prints the cache r read, or its JSON.
func (s *session) printCache(r read) {
	if s.json {
		a := r.status.Node.Availability
		s.printJSON(cacheJSON{settingsJSON: settingsJSON{Revision: a.Revision, Settings: a}, Cache: r.status.Node.Cache})
		return
	}
	s.cacheLines(r.view)
}

// cacheLines prints v's Cache line, and where the cache is kept while
// it's on.
func (s *session) cacheLines(v wording.View) {
	fmt.Fprintln(s.env.Stdout, v.Cache())
	if kept := v.CacheKept(); kept != "" {
		fmt.Fprintln(s.env.Stdout, kept)
	}
}
