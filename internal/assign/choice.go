package assign

import (
	"slices"
	"time"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/pool"
	"github.com/meschoening/silkpool/internal/registration"
)

// A choice is one look at a State: its waiting jobs, what could cover
// each, and which does.
type choice struct {
	State
	now  time.Time
	jobs []waiting
	// turn is each job's turn, and hasLeft whether it has a target left to
	// try.
	turn    []turn
	hasLeft []bool
	// runners are the runners in service on nodes that take part, slots
	// the slots there between runners, and taken the runners that took a
	// job since its target was read.
	runners, slots, taken []*cover
	// by is what covers each job, by job, or nil.
	by    []*cover
	moves []Move
}

// A cover is something that can account for one waiting job.
type cover struct {
	kind coverKind
	node pool.Node
	slot int
	// rec and view are a runner's record and its slot as the node last
	// reported it.
	rec  registration.Record
	view node.Slot
	// target is a runner's, or where a taken one took its job.
	target string
	// job is the index of the job it covers, or -1. held reports that it
	// stays on that job, since its slot moves for it, or the choice has
	// gone on to a later turn's jobs.
	job  int
	held bool
}

type coverKind int

const (
	aRunner coverKind = iota
	aSlot
	aTaken
)

// newChoice looks at s at now.
func newChoice(s State, now time.Time) *choice {
	c := &choice{State: s, now: now, jobs: s.jobs()}
	c.by = make([]*cover, len(c.jobs))
	for _, j := range c.jobs {
		c.turn, c.hasLeft = append(c.turn, c.turnOf(j)), append(c.hasLeft, c.left(j))
	}
	for _, n := range s.Pool.Nodes {
		if !takesPart(n) {
			continue
		}
		for slot := 1; slot <= slotLimit(n); slot++ {
			view := viewOf(n, slot)
			at := slices.IndexFunc(s.Records.Runners, func(r registration.Record) bool {
				return r.Node == n.ID && r.Slot == slot && r.InService()
			})
			switch {
			case at >= 0:
				rec := s.Records.Runners[at]
				c.runners = append(c.runners, &cover{kind: aRunner, node: n, slot: slot, rec: rec, view: view, target: rec.Target, job: -1})
			case c.ready(n, view, s.Records.Slots[registration.SlotKey{Node: n.ID, Slot: slot}]):
				c.slots = append(c.slots, &cover{kind: aSlot, node: n, slot: slot, job: -1})
			}
		}
	}
	for _, t := range s.Queue.Taken {
		if !s.unread(t) {
			continue
		}
		if i := slices.IndexFunc(s.Pool.Nodes, func(n pool.Node) bool { return n.ID == t.Node }); i >= 0 {
			c.taken = append(c.taken, &cover{kind: aTaken, node: s.Pool.Nodes[i], slot: t.Slot, target: t.Target, job: -1})
		}
	}
	return c
}

// takesPart reports whether n's slots take part in the sharing: it's
// connected and On duty, isn't being removed, its agent can be told a
// runner's target, and none of its slots waits for every slot to be idle,
// while which it gets no runners and retires its idle ones (#492).
func takesPart(n pool.Node) bool {
	return n.Connected && !n.OneTarget && !n.Removing && n.Removed.IsZero() && n.Mirror.Enrolled &&
		n.Mirror.Availability.Intent == availability.OnDuty &&
		!slices.ContainsFunc(n.Mirror.Slots, func(s node.Slot) bool { return s.Wait.For != 0 })
}

// viewOf returns n's slot number slot as it last reported it, or a free
// one.
func viewOf(n pool.Node, slot int) node.Slot {
	for _, s := range n.Mirror.Slots {
		if s.Number == slot {
			return s
		}
	}
	return node.Slot{Number: slot}
}

// ready reports whether a slot with no runner in service is about to have
// one: it's been without for less than Patience, and nothing fails there.
// A desktop slot has none while its account isn't signed in (ADR 0022).
func (c *choice) ready(n pool.Node, view node.Slot, s registration.Slot) bool {
	if !s.Wanted || s.Since.IsZero() || c.now.Sub(s.Since) >= Patience || view.Failure.Attempts > 0 {
		return false
	}
	a := n.Mirror.Availability
	return !DesktopOn(n) || view.Number != node.DesktopSlot || n.Mirror.Console == a.Desktop.Account
}

// usable reports whether the Hub may mint runners in target at all: it
// serves it, and its account has a list of authorized users (ADR 0021).
func (c *choice) usable(target string) bool {
	t, held := c.Pool.Targets[target]
	return held && t.Served() && len(t.Authorized) > 0
}

// open reports whether a slot may be sent to target now: it's usable, and
// its mints don't back off. One whose latest mint failed gets one runner
// at a time, until one is minted, so a job that waits there takes no more
// than one slot from the others.
func (c *choice) open(target string) bool {
	b := c.Records.Mints[target]
	if !c.usable(target) || c.now.Before(b.RetryAt) {
		return false
	}
	return b.Failed == 0 || !slices.ContainsFunc(c.Records.Runners, func(r registration.Record) bool {
		return r.Target == target && (r.Phase == registration.Waiting || r.Phase == registration.Minting)
	})
}

// until returns when the runner r has listened for j for Patience, from
// when both the job waited and it listened, or zero if it doesn't listen,
// or isn't idle.
func (r *cover) until(j waiting) time.Time {
	if r.rec.ListeningSince.IsZero() || !r.rec.JobSince.IsZero() {
		return time.Time{}
	}
	from := r.rec.ListeningSince
	if j.queued.After(from) {
		from = j.queued
	}
	return from.Add(Patience)
}

// settled reports whether GitHub or the node says r's runner won't take a
// waiting job, though it's in service: it holds one, GitHub refused to
// delete it within Patience, so counts it busy, or its node is retiring
// it, or gave up on its listener.
func (c *choice) settled(r *cover) bool {
	v := r.view
	hosted := v.Phase == node.Hosting && v.Runner.Name == r.rec.Name
	return !r.rec.JobSince.IsZero() ||
		!r.rec.RefusedAt.IsZero() && c.now.Sub(r.rec.RefusedAt) < Patience ||
		hosted && (v.Runner.Retirement != node.NotRetiring || v.Runner.Late && !v.Runner.Listening) ||
		r.rec.Desktop != (DesktopOn(r.node) && r.slot == node.DesktopSlot)
}

// covers reports whether r can account for the job k where it is. While
// the job has a target left to try, a runner does until it has listened
// for Patience.
func (c *choice) covers(r *cover, k int) bool {
	j := c.jobs[k]
	switch r.kind {
	case aTaken:
		return slices.Contains(j.targets, r.target) && c.carries(r.node, r.slot, j.labels)
	case aSlot:
		t := c.openIn(r.node, r.slot, k, nil)
		return t != "" && !c.probed(t, r)
	}
	if c.settled(r) || !slices.Contains(j.targets, r.target) || !c.carries(r.node, r.slot, j.labels) {
		return false
	}
	up := r.until(j)
	return !c.hasLeft[k] || up.IsZero() || c.now.Before(up)
}

// openIn returns the target slot number slot of n would serve the job k
// in, among those the job waits in that are open and skip doesn't skip: the
// first untried one on the Hub's list, or, for a job with none left to
// try, the one tried longest ago. It returns "" if there's none.
func (c *choice) openIn(n pool.Node, slot, k int, skip func(target string) bool) string {
	j := c.jobs[k]
	if !c.carries(n, slot, j.labels) {
		return ""
	}
	best := ""
	for _, t := range j.targets {
		if skip != nil && skip(t) || n.Excludes(t) || !c.open(t) {
			continue
		}
		at := c.tried(j, t)
		if at.IsZero() {
			return t
		}
		if !c.hasLeft[k] && (best == "" || at.Before(c.tried(j, best))) {
			best = t
		}
	}
	return best
}

// probed reports whether a slot other than r's is on its way already to
// target, whose latest mint failed: it gets one at a time.
func (c *choice) probed(target string, r *cover) bool {
	return c.Records.Mints[target].Failed > 0 &&
		(slices.ContainsFunc(c.moves, func(m Move) bool { return m.To == target }) ||
			slices.ContainsFunc(c.slots, func(o *cover) bool { return o != r && o.job >= 0 && c.openIn(o.node, o.slot, o.job, nil) == target }))
}

// A reach is what may cover a job besides where runners already are.
type reach int

const (
	// onlyRunners counts the runners in the job's own targets, listening,
	// on their way, or that took one there since the read.
	onlyRunners reach = iota
	// runnersAndSlots counts the slots between runners too, and moves idle
	// ones to the jobs left.
	runnersAndSlots
)

// cover finds what covers each job, turn by turn, oldest first, each turn
// with what the ones before it left. An older job never
// goes without for a younger one, and no job is left without cover that
// some arrangement would give one, so no slot moves needlessly.
func (c *choice) cover(within reach) {
	inPlace := slices.Concat(c.taken, c.runners)
	for turn := range turns {
		var jobs []int
		for k := range c.jobs {
			if c.turn[k] == turn {
				jobs = append(jobs, k)
			}
		}
		for _, k := range jobs {
			c.assign(k, inPlace, map[*cover]bool{})
		}
		if within == runnersAndSlots {
			all := slices.Concat(inPlace, c.slots)
			for _, k := range jobs {
				if c.by[k] == nil {
					c.assign(k, all, map[*cover]bool{})
				}
			}
			for _, k := range jobs {
				if c.by[k] == nil {
					c.move(k, all)
				}
			}
		}
		for _, r := range slices.Concat(inPlace, c.slots) {
			r.held = r.held || r.job >= 0
		}
	}
}

// assign has one of covers cover the job k, moving a job another covers
// to a third if that frees one, and reports whether it did. seen holds
// the covers this search has been through.
func (c *choice) assign(k int, covers []*cover, seen map[*cover]bool) bool {
	for _, r := range covers {
		if r.held || seen[r] || !c.covers(r, k) {
			continue
		}
		seen[r] = true
		was := r.job
		r.job = k
		if was < 0 || c.assign(was, covers, seen) {
			c.by[k] = r
			return true
		}
		r.job = was
	}
	return false
}

// move moves an idle slot to the job k, if there's one: a runner that
// covers no job where it is, or whose job another can cover.
func (c *choice) move(k int, covers []*cover) {
	for _, r := range c.runners {
		if r.held || !c.idle(r) {
			continue
		}
		to := c.openIn(r.node, r.slot, k, nil)
		if to == "" || to == r.target || c.probed(to, r) {
			continue
		}
		if r.job >= 0 && !c.assign(r.job, covers, map[*cover]bool{r: true}) {
			continue
		}
		r.job, r.held, c.by[k] = k, true, r
		c.moves = append(c.moves, Move{Node: r.node.ID, Slot: r.slot, Runner: r.rec.Name, From: r.target, To: to, Job: c.jobs[k].Job})
		return
	}
}

// idle reports whether r's runner listens with no job, so its slot can
// move.
func (c *choice) idle(r *cover) bool {
	v := r.view
	return !c.settled(r) && r.rec.Phase == registration.Live && !r.rec.ListeningSince.IsZero() &&
		v.Phase == node.Hosting && v.Runner.Name == r.rec.Name && v.Runner.Listening && v.Runner.Job == ""
}
