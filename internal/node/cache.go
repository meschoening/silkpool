package node

import (
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/meschoening/silkpool/internal/availability"
)

// A node's cache is in "Offer an opt-in cache folder that outlives jobs,
// per node and target" (#381), which amends ADR 0005. Package
// availability keeps the setting the operator chose. The node tells the
// agent what the slots get, the setting with the targets it serves, as
// one ApplyCache, and the agent brings the folders in line once every
// slot is idle: there's one for each target served, which the target's
// slots share, and a folder of a target the node no longer serves is
// deleted before any other target's next job. The cache is deleted once
// it's off, emptied when the operator asks, and evicted down to its cap.
// The agent reports what it did as CacheTidied.

// ErrCacheOff refuses EmptyCache while the node's cache is off: there's
// nothing to empty.
var ErrCacheOff = errors.New("the node's cache is off: there's nothing to empty")

// ErrContainersNeedCache refuses turning containers on while the node's
// cache is off: the slots' images are kept in it (#380).
var ErrContainersNeedCache = errors.New("the node's cache is off: containers keep their images in it, so turn it on first")

// ErrNoContainers refuses turning containers on anywhere but on Linux:
// GitHub runs container jobs on Linux runners alone (#380).
var ErrNoContainers = errors.New("only a Linux node's slots run containers: GitHub runs container jobs on Linux runners alone")

// ErrNoCrun refuses turning containers on on a Linux machine without
// crun: the slots' engines run their containers without cgroups of
// their own, which Podman does only with crun, not runc (#432). The agent
// looks for it as it starts.
var ErrNoCrun = errors.New("this machine has no crun, which the slots' engines run containers with. Install it (`sudo apt install crun` on Ubuntu and Debian, `sudo dnf install crun` on Fedora and RHEL), restart Silkpool with `sudo systemctl restart silkpool`, then turn containers on again")

// A Cache is what the node knows of its cache folder, beside the setting
// in Availability.Cache.
type Cache struct {
	// Empties counts the EmptyCache commands the node has applied, and
	// Emptied the ones the agent has carried out, as it last reported.
	// While Empties is ahead, the cache is emptied once every slot is
	// idle.
	Empties, Emptied int64
	// Size is how much the folder held, in bytes, when the agent last
	// measured it, at Measured, or zero if it hasn't since the cache was
	// last turned on.
	Size     int64
	Measured time.Time
	// Error is why the agent's last tidy of the folder failed, or empty
	// if it didn't. A slot isn't given a folder another target's jobs
	// filled while it's still there.
	Error string
}

// Emptying reports whether an EmptyCache the node applied waits for
// every slot to be idle.
func (c Cache) Emptying() bool { return c.Empties > c.Emptied }

// ApplyCache tells the agent the cache the slots get: the node's
// setting, the targets it serves, each with a folder of its own, and
// how many times the operator has asked for it to be emptied. The agent
// applies one as it starts, and each time any of them changes. Every
// slot prepared after it gets this cache: a folder of a target not
// served any more is deleted first, once every slot is idle, since every
// slot runs as the one service account. A cache that's off, or a node
// without a target, has none.
//
// Targets are every target a slot of the node serves: a slot within its
// slot limit, or one above it still occupied. Target is the node's own,
// and SlotTargets the slots that serve another (TargetOf).
type ApplyCache struct {
	Cache       availability.Cache
	Targets     []string
	Target      string
	SlotTargets []SlotTarget
	Empties     int64
}

func (ApplyCache) effect() {}

// Wanted reports whether the slots get a cache: it's on, and the node
// serves a target whose jobs fill it.
func (c ApplyCache) Wanted() bool { return c.Cache.On && len(c.Targets) > 0 }

// TargetOf returns the target whose folder slot gets: the one
// SlotTargets give it, or else the node's own, or none.
func (c ApplyCache) TargetOf(slot int) string {
	for _, t := range c.SlotTargets {
		if t.Slots.Has(slot) {
			return t.Target
		}
	}
	if c.Target != "" || len(c.Targets) == 0 {
		return c.Target
	}
	return c.Targets[0]
}

// served returns the targets n's slots serve, which have a cache folder
// each while it's on, and the slots that serve another than the node's
// own (TargetOf): the slots within its slot limit, and any above it
// still occupied.
func (n Node) served() ([]string, []SlotTarget) {
	numbers := map[int]bool{}
	for i := 1; i <= n.Availability.SlotLimit; i++ {
		numbers[i] = true
	}
	for _, s := range n.Slots {
		if s.Phase != Free {
			numbers[s.Number] = true
		}
	}
	var targets []string
	var slots []SlotTarget
	for _, i := range slices.Sorted(maps.Keys(numbers)) {
		t, _ := n.TargetOf(i)
		if t == "" {
			continue
		}
		if !slices.Contains(targets, t) {
			targets = append(targets, t)
		}
		if t == n.Target {
			continue
		}
		if j := slices.IndexFunc(slots, func(s SlotTarget) bool { return s.Target == t }); j >= 0 {
			slots[j].Slots |= SlotsOf(i)
		} else {
			slots = append(slots, SlotTarget{Slots: SlotsOf(i), Target: t})
		}
	}
	return targets, slots
}

// CacheTidied reports that the agent brought the cache folder in line
// with the latest ApplyCache, while every slot was idle: Size is what it
// holds now, in bytes, or zero if there's none, and Emptied the empties
// carried out through. Error is why the tidy failed, if it did: what it
// reports of the folder is then as far as it got.
type CacheTidied struct {
	Size    int64
	Emptied int64
	Error   string
}

func (CacheTidied) event() {}

// cache tells the agent the cache the slots get, as one ApplyCache,
// whenever the setting, the target or the empties asked for change, and
// as the agent starts while the cache is on or the agent found a folder,
// since the agent keeps nothing of the setting. While the cache is off,
// the target doesn't matter to it. A node that enrolls has its cache
// off, and the wipe before it deleted any folder. It comes before any
// PrepareSlot of the same Apply, so the slot gets the cache that's now
// wanted.
func (a *applying) cache(e Event, before Node) {
	n := a.n
	s, started := e.(Started)
	started = started && (n.Availability.Cache.On || s.Cache)
	if !n.Availability.Cache.On {
		// A cache that's off has no size and nothing left to empty.
		n.Cache = Cache{Empties: n.Cache.Empties, Emptied: n.Cache.Empties}
	}
	on := n.Availability.Cache.On
	targets, slots := n.served()
	was, wasSlots := before.served()
	retargeted := n.Target != before.Target || !slices.Equal(targets, was) || !slices.Equal(slots, wasSlots)
	changed := n.Availability.Cache != before.Availability.Cache ||
		on && (retargeted || n.Cache.Empties != before.Cache.Empties)
	if changed || started {
		a.emit(ApplyCache{Cache: n.Availability.Cache, Targets: targets, Target: n.Target, SlotTargets: slots, Empties: n.Cache.Empties})
	}
}

// cacheTidied records what the agent reports of the cache folder.
func (a *applying) cacheTidied(e CacheTidied) {
	c := &a.n.Cache
	if a.n.Availability.Cache.On {
		c.Size, c.Measured, c.Error = e.Size, a.now, e.Error
	}
	c.Emptied = min(max(c.Emptied, e.Emptied), c.Empties)
}

// emptyCache counts an EmptyCache command, which the cache's next tidy
// carries out.
func (a *applying) emptyCache() { a.n.Cache.Empties++ }
