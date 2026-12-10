package wording

import (
	"fmt"
	"strings"

	"github.com/meschoening/silkpool/internal/availability"
)

// The cache's words are from "Offer an opt-in cache folder that outlives
// jobs, per node and target" (#381): the Cache line the CLI's status and
// the dashboard's node page show, the settings a refused command
// recalls, and history's lines for its commands.

// Cache is the node's Cache line: off, or on with what it holds of its
// cap and when that was measured, then whether an empty waits for every
// slot to be idle and why the agent's last tidy failed. "Cache: 12.3 GB
// of 50 GB, measured at 2:54 PM". The times are the View's Clock's.
func (v View) Cache() string {
	n := v.Node
	c := n.Availability.Cache
	if !c.On {
		return "Cache: off · jobs keep nothing between them"
	}
	line := fmt.Sprintf("Cache: on · %s cap · not measured yet", gbs(c.Cap))
	if !n.Cache.Measured.IsZero() {
		line = fmt.Sprintf("Cache: %s of %s, measured %s", Size(n.Cache.Size), gbs(c.Cap), v.Clock.At(n.Cache.Measured))
	}
	if n.Cache.Emptying() {
		line += ". Emptying once every slot is idle."
	}
	if n.Cache.Error != "" {
		if !n.Cache.Emptying() {
			line += "."
		}
		line += " " + Sentence("couldn't tidy it: "+n.Cache.Error)
	}
	return line
}

// CacheSetting is a cache's setting in words: "off", "on, with a 50 GB
// cap", or, in a folder the operator chose, "on, with a 50 GB cap, in
// D:\Silkpool cache".
func CacheSetting(c availability.Cache) string {
	if !c.On {
		return "off"
	}
	s := fmt.Sprintf("on, with a %s cap", gbs(c.Cap))
	if c.Folder != "" {
		s += ", in " + c.Folder
	}
	if c.Containers {
		s += ", and containers on"
	}
	return s
}

// Containers is a Linux node's Containers line (#380): on, keeping their
// images in the cache, or off. The CLI and the dashboard show it for a
// Linux node alone.
func (v View) Containers() string {
	if v.Node.Availability.Cache.Containers {
		return "Containers: on · jobs may run them, with their images kept in the cache"
	}
	if !v.Node.Availability.Cache.On {
		return "Containers: off · they need the cache on"
	}
	return "Containers: off · jobs can't run them"
}

// ContainersOnConfirm asks for turning containers on's confirmation, which
// loosens what the slots' engines may do.
func (v View) ContainersOnConfirm() string {
	return fmt.Sprintf("Turn containers on for %s? Its jobs may then run container jobs, service containers and docker build, through a Podman engine of each slot's own, which needs Podman and a docker command installed. Each engine runs with a looser sandbox than its job's, and the images it pulls or builds are kept in the cache, where any later job of the same repository may run them.", v.Name)
}

// CacheIn is where a cache lives: "in D:\Silkpool cache", or, for the
// OS's default, "in Silkpool's folder".
func CacheIn(c availability.Cache) string {
	if c.Folder == "" {
		return "in Silkpool's folder"
	}
	return "in " + c.Folder
}

// CacheKept says where the node's cache lives, while it's on, or "":
// "Kept in D:\Silkpool cache."
func (v View) CacheKept() string {
	c := v.Node.Availability.Cache
	if !c.On {
		return ""
	}
	return Sentence("kept " + CacheIn(c))
}

// Size is a size on disk, in GB of 2³⁰ bytes as the cap counts them:
// "empty", "0.4 GB", "12.3 GB", or a whole "120 GB" from 100 GB up.
func Size(bytes int64) string {
	switch gb := float64(bytes) / float64(availability.GB); {
	case bytes <= 0:
		return "empty"
	case gb < 0.1:
		return "under 0.1 GB"
	case gb < 100:
		return fmt.Sprintf("%.1f GB", gb)
	default:
		return fmt.Sprintf("%.0f GB", gb)
	}
}

// kept is what the node's cache holds, as a confirmation names it:
// "what its jobs kept, 12.3 GB," or, before it's measured or while it's
// empty, "what its jobs kept".
func (v View) kept() string {
	if c := v.Node.Cache; !c.Measured.IsZero() && c.Size > 0 {
		return "what its jobs kept, " + Size(c.Size) + ","
	}
	return "what its jobs kept"
}

// EmptyCacheConfirm asks for Empty cache's confirmation: "Empty
// build-pc's cache? What its jobs kept, 12.3 GB, is deleted once every
// slot is idle, and the next jobs start without it." A folder the
// operator chose is named: "Empty build-pc's cache in D:\Silkpool
// cache?"
func (v View) EmptyCacheConfirm() string {
	in := ""
	if f := v.Node.Availability.Cache.Folder; f != "" {
		in = " in " + f
	}
	return fmt.Sprintf("Empty %s's cache%s? %s is deleted once every slot is idle, and the next jobs start without it.", v.Name, in, "W"+strings.TrimPrefix(v.kept(), "w"))
}

// CacheOffConfirm asks for turning the cache off's confirmation: "Turn
// build-pc's cache off? Its folder, with what its jobs kept, 12.3 GB,
// is deleted once every slot is idle, and later jobs keep nothing
// between them." A folder the operator chose is named: "Its folder,
// D:\Silkpool cache, with …"
func (v View) CacheOffConfirm() string {
	folder := "Its folder,"
	if f := v.Node.Availability.Cache.Folder; f != "" {
		folder = "Its folder, " + f + ","
	}
	return fmt.Sprintf("Turn %s's cache off? %s with %s is deleted once every slot is idle, and later jobs keep nothing between them.", v.Name, folder, strings.TrimSuffix(v.kept(), ",")+",")
}
