package node

import (
	"fmt"
	"time"
)

// Two parts of a slot's preparation wait until every slot on the
// machine is idle, since every slot runs as the one service account
// (ADR 0005): the account-wide clean, once it has been due for the slot
// layer's CleanWithin, and the tidy of a folder in the cache of a target
// the node no longer serves. A slot holding a runner is busy, idle or
// not, so while a slot waits the node drains (#492): every runner with
// no job is retired, a runner with a job finishes it, and no slot gets a
// runner until the wait has ended. A wait therefore lasts only as long
// as the longest job running when it began. It's shown as the slot's
// own state, and never counts toward Degraded.

// A WaitReason is why a slot being prepared waits for every slot to be
// idle.
type WaitReason int

const (
	// WaitsForClean waits to run the service account's clean.
	WaitsForClean WaitReason = iota + 1
	// WaitsForCache waits to delete a folder in the cache of a target the
	// node no longer serves, which a runner could read.
	WaitsForCache
)

func (r WaitReason) String() string {
	switch r {
	case WaitsForClean:
		return "the service account's clean"
	case WaitsForCache:
		return "a cache folder of a target no longer served"
	}
	return fmt.Sprintf("WaitReason(%d)", int(r))
}

// A Wait is a slot's wait, while it's being prepared, for every slot to
// be idle. The zero Wait is none.
type Wait struct {
	For WaitReason
	// On are the slots whose runners it waits on, as the agent last said.
	On SlotSet
	// Since is when the wait began.
	Since time.Time
}

// SlotWaiting reports that a slot being prepared waits for every slot to be
// idle, For why and On which slots, or, with For zero, that its wait has
// ended. The agent reports it as the wait starts, again when what it
// waits on changes, and as it ends.
type SlotWaiting struct {
	Slot int
	For  WaitReason
	On   SlotSet
}

func (SlotWaiting) event() {}

// waits reports whether a slot of n waits for every slot to be idle.
func (n Node) waits() bool {
	for _, s := range n.Slots {
		if s.Wait.For != 0 {
			return true
		}
	}
	return false
}

// waiting records what e reports of its slot's wait. A wait that goes on
// for another reason keeps its start.
func (a *applying) waiting(e SlotWaiting) {
	s := a.slot(e.Slot, Preparing)
	switch {
	case s == nil:
	case e.For == 0:
		s.Wait = Wait{}
	case s.Wait.For == 0:
		s.Wait = Wait{For: e.For, On: e.On, Since: a.now}
	default:
		s.Wait.For, s.Wait.On = e.For, e.On
	}
}
