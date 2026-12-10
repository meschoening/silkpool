package availability

import (
	"fmt"
	"path/filepath"
	"strings"
)

// A node's cache is in "Offer an opt-in cache folder that outlives jobs,
// per node and target" (#381), which amends ADR 0005. It sits beside the
// budget, under the same revision: what the operator set, which package
// node hands to the slots.

// exampleFolder is a full path on the node's OS, for a refusal's words.
var exampleFolder = func() string {
	if filepath.Separator == '\\' {
		return `D:\Silkpool cache`
	}
	return "/var/cache/silkpool"
}()

// DefaultCacheCap is the cap a cache gets when the operator turns it on
// without one.
const DefaultCacheCap = 50 * GB

// A Cache is a node's cache folder, which outlives jobs: a folder for
// each target the node serves, which every slot serving that target
// shares, and its jobs find as SILKPOOL_CACHE. It's off on a new node.
type Cache struct {
	On bool
	// Cap is the most the folder may hold, in bytes, a whole number of
	// GB, while it's on. Past it, the oldest entries are evicted once
	// every slot is idle.
	Cap int64
	// Folder is the folder the cache lives in, which Silkpool makes and
	// deletes, as an absolute path on the node, or empty for the OS's
	// default, in Silkpool's own folder.
	Folder string
	// Containers lets a Linux node's slots run container jobs, service
	// containers and docker build, with an image store in each target's
	// folder (#380). It needs the cache, so it's off whenever the cache is.
	Containers bool
}

// SetCache turns the cache on with the cap Cap, in Folder, or changes
// the cap or the folder of a cache that's on. It's refused unless Base
// is the node's current revision, since what jobs keep is at stake, Cap
// is a whole number of GB, at least 1, and Folder is empty or an
// absolute, clean path. Whether the node can use the folder is the
// agent's to find.
type SetCache struct {
	Base   int64
	Cap    int64
	Folder string
}

// TurnOffCache turns the cache off, which deletes the folder once every
// slot is idle. It always applies.
type TurnOffCache struct{}

// EmptyCache asks the agent to empty the cache once every slot is idle.
// It changes no setting, so it never raises the revision, and the node
// refuses it while the cache is off.
type EmptyCache struct{}

// SetContainers turns a cache's containers on or off (Cache.Containers).
// Turning them on loosens the sandbox of the unit each slot's engine runs
// in, so it's refused unless Base is the node's current revision. The
// node refuses it while the cache is off.
type SetContainers struct {
	Base int64
	On   bool
}

func (SetCache) event()      {}
func (TurnOffCache) event()  {}
func (EmptyCache) event()    {}
func (SetContainers) event() {}

// apply returns c as e leaves it, or the reason e is refused: a cap that
// isn't a whole number of GB, at least 1, or a change based on another
// revision than rev. A cache's containers stay as they are while its cap
// or folder changes, and go with it when it's turned off.
func (c Cache) apply(e Event, rev int64) (Cache, error) {
	switch e := e.(type) {
	case SetCache:
		if e.Cap < GB || e.Cap%GB != 0 {
			return c, fmt.Errorf("%w: a cache's cap is a whole number of GB, at least 1", ErrInvalid)
		}
		if e.Folder != "" && (!filepath.IsAbs(e.Folder) || filepath.Clean(e.Folder) != e.Folder || strings.ContainsAny(e.Folder, "\r\n")) {
			return c, fmt.Errorf("%w: a cache's folder is a full path, such as %s", ErrInvalid, exampleFolder)
		}
		if e.Base != rev {
			return c, ErrStale
		}
		return Cache{On: true, Cap: e.Cap, Folder: e.Folder, Containers: c.On && c.Containers}, nil
	case TurnOffCache:
		return Cache{}, nil
	case SetContainers:
		if e.On && e.Base != rev {
			return c, ErrStale
		}
		if !c.On {
			return c, nil
		}
		c.Containers = e.On
	}
	return c, nil
}
