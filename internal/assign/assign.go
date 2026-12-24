// Package assign is the pure core that shares the Hub's nodes across its
// targets: it chooses the target each slot's next runner is minted in,
// and the idle slots that move to where a job waits. The decisions behind
// it are in "Share every node across the Hub's repositories" (#518),
// recorded as ADR 0028.
//
// A slot's runner registers in one target, and GitHub hands it only jobs
// of that target. So the Hub, which reads the jobs waiting in every
// target, gives a slot that needs a runner one in the target of the
// oldest waiting job it can run that nothing else covers (Choose), and
// moves an idle slot when a job waits elsewhere (Moves). While nothing
// waits, a slot stays where it last listened.
//
// Everything here is a function of a State and the time: the Hub's nodes
// and registration records, and the waiting jobs as it last read them.
// Nothing reads the clock, sleeps or does I/O. The Hub's loop (package
// hub) keeps the Queue, in memory only, and carries out what comes back.
package assign

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/github"
	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/pool"
	"github.com/meschoening/silkpool/internal/registration"
	"github.com/meschoening/silkpool/internal/runnerapp"
)

// Patience is how long a runner may listen without getting a waiting job
// it could take before it no longer counts as covering the job, and how
// long a slot may be between runners before it no longer counts as about
// to have one.
const Patience = 2 * time.Minute

// A State is what a choice is made from. It's read-only.
type State struct {
	Pool    pool.Pool
	Records registration.Records
	// Labels are each node's custom labels, by node ID, and PoolLabel the
	// label every runner of the Hub carries.
	Labels    map[string][]string
	PoolLabel string
	Queue     Queue
}

// A Queue is what the Hub knows of the jobs waiting in its targets. It's
// GitHub's, not the Hub's, so it's never stored.
type Queue struct {
	// Reads are the targets' latest reads.
	Reads []Read
	// Taken are the runners that took a job, each until a read of its
	// target that began after it did (Took).
	Taken []Taken
	// Tried holds each job that a runner listening in a target could have
	// taken, but didn't get within Patience, with when that was up (Try).
	Tried map[Attempt]time.Time
}

// A Read is the jobs waiting in one target, as the Hub last read them.
type Read struct {
	Target string
	// Began is when the read began: a job taken after it may still be
	// among Jobs.
	Began time.Time
	Jobs  []github.QueuedJob
}

// A Taken is a runner that took a job at At, in Target: it accounts for
// one of the jobs a read that began before then listed there.
type Taken struct {
	Target string
	Node   string
	Slot   int
	At     time.Time
}

// An Attempt names a waiting job in one of the targets it's listed under.
type Attempt struct {
	Job    Job
	Target string
}

// A Job names a job on GitHub: its repository, and its ID.
type Job struct {
	Repository string
	ID         int64
}

// waiting is a waiting job, once, however many targets list it.
type waiting struct {
	Job
	queued time.Time
	labels []string
	// targets are those that list it, in the order of the Hub's list.
	targets []string
}

// OSArch returns the OS and architecture labels of a platform Silkpool
// supports, or empty ones for none and for any other.
func OSArch(p runnerapp.Platform) (string, string) {
	if !slices.Contains(runnerapp.Platforms, p) {
		return "", ""
	}
	osPart, arch, _ := strings.Cut(string(p), "-")
	return map[string]string{"linux": "linux", "win": "windows", "osx": "macos"}[osPart], arch
}

// DesktopOn reports whether n's desktop jobs are on, as it last reported.
func DesktopOn(n pool.Node) bool {
	return n.Mirror.Enrolled && n.Mirror.Availability.Desktop.On
}

// HasLabel reports whether labels holds label, ignoring case and spaces
// around it, as GitHub matches runs-on.
func HasLabel(labels []string, label string) bool {
	label = strings.TrimSpace(label)
	return slices.ContainsFunc(labels, func(l string) bool { return strings.EqualFold(strings.TrimSpace(l), label) })
}

// Waits reports whether a job whose runs-on labels are labels waits for
// the pool: it names the pool label, or the desktop label (ADR 0022).
func Waits(poolLabel string, labels []string) bool {
	return HasLabel(labels, poolLabel) || HasLabel(labels, github.DesktopLabel(poolLabel))
}

// SlotsFor returns the slots of n that could take a job waiting in target
// on labels, by number: those within its slot limit, if n serves target
// and isn't removed or being removed, and their runners carry every one
// of labels, ignoring case. A node whose platform the Hub doesn't know
// has no runners, so it takes nothing. While a node's desktop jobs are
// on, its desktop slot's runners carry the desktop label and its platform
// alone, and its other slots' the pool label's (ADR 0022): a desktop job,
// which asks for the desktop label, can be taken only by a desktop slot,
// and an ordinary job never.
func (s State) SlotsFor(n pool.Node, target string, labels []string) []int {
	if _, held := s.Pool.Targets[target]; !held || n.Excludes(target) || !n.Removed.IsZero() || n.Removing {
		return nil
	}
	var slots []int
	for slot := 1; slot <= slotLimit(n); slot++ {
		if s.carries(n, slot, labels) {
			slots = append(slots, slot)
		}
	}
	return slots
}

// carries reports whether the runners of n's slot number slot carry every
// one of labels.
func (s State) carries(n pool.Node, slot int, labels []string) bool {
	osName, arch := OSArch(n.Platform)
	if osName == "" {
		return false
	}
	has := append([]string{s.PoolLabel, osName, arch}, s.Labels[n.ID]...)
	if DesktopOn(n) {
		desktop := github.DesktopLabel(s.PoolLabel)
		if HasLabel(labels, desktop) != (slot == node.DesktopSlot) {
			return false
		}
		if slot == node.DesktopSlot {
			has = []string{desktop, osName, arch}
		}
	}
	return !slices.ContainsFunc(labels, func(l string) bool { return !HasLabel(has, l) })
}

// slotLimit returns n's slot limit as it last reported it, or 1 if it
// never has: a slot past it runs nothing. What the node reported is held
// to the limits a slot limit can have.
func slotLimit(n pool.Node) int {
	if !n.Mirror.Enrolled {
		return 1
	}
	return min(max(n.Mirror.Availability.SlotLimit, 1), availability.MaxSlotLimit)
}

// jobs returns the waiting jobs of the targets the Hub serves, oldest
// first, each once with every such target that lists it.
func (s State) jobs() []waiting {
	var out []waiting
	at := map[Job]int{}
	for _, key := range s.Pool.Held() {
		i := slices.IndexFunc(s.Queue.Reads, func(r Read) bool { return r.Target == key })
		if i < 0 || !s.Pool.Targets[key].Served() {
			continue
		}
		for _, j := range s.Queue.Reads[i].Jobs {
			if !Waits(s.PoolLabel, j.Labels) {
				continue
			}
			id := Job{j.Repository, j.ID}
			if k, ok := at[id]; ok {
				out[k].targets = append(out[k].targets, key)
				continue
			}
			at[id] = len(out)
			out = append(out, waiting{Job: id, queued: j.Queued, labels: j.Labels, targets: []string{key}})
		}
	}
	slices.SortStableFunc(out, func(a, b waiting) int { return a.queued.Compare(b.queued) })
	return out
}

// tried returns when a runner in target last listened for j in vain for
// Patience, or zero if none has.
func (s State) tried(j waiting, target string) time.Time {
	return s.Queue.Tried[Attempt{j.Job, target}]
}

// A turn is when a job is served beside the others: every job of one turn
// comes before those of the next, and each turn's go oldest first.
type turn int

const (
	// untried: no runner has listened for the job in vain for Patience.
	untried turn = iota
	// moreToTry: one has, but the job has a target left to try.
	moreToTry
	// exhausted: it's been tried in every target it could be served in.
	exhausted
	turns
)

// turnOf returns j's turn.
func (c *choice) turnOf(j waiting) turn {
	switch {
	case !slices.ContainsFunc(j.targets, func(t string) bool { return !c.tried(j, t).IsZero() }):
		return untried
	case c.left(j):
		return moreToTry
	}
	return exhausted
}

// left reports whether j has a target left to try: one it's untried in,
// open now, that a node taking part serves and could run it for. Until
// there's none, a runner that listened for it in vain elsewhere doesn't
// cover it.
func (c *choice) left(j waiting) bool {
	return slices.ContainsFunc(j.targets, func(t string) bool {
		return c.tried(j, t).IsZero() && c.open(t) && slices.ContainsFunc(c.Pool.Nodes, func(n pool.Node) bool {
			return takesPart(n) && len(c.SlotsFor(n, t, j.labels)) > 0
		})
	})
}

// Try returns s's Tried brought up to date at now: a runner that listens
// where a job waits, and could take it, but hasn't got it within Patience
// has tried it there. A job that no longer waits is forgotten.
func (s State) Try(now time.Time) map[Attempt]time.Time {
	out := map[Attempt]time.Time{}
	c := newChoice(s, now)
	for _, j := range s.jobs() {
		for _, t := range j.targets {
			last := s.tried(j, t)
			for _, r := range c.runners {
				if up := r.until(j); r.rec.Target == t && !c.settled(r) && !up.IsZero() && !now.Before(up) && up.After(last) && s.carries(r.node, r.rec.Slot, j.labels) {
					last = up
				}
			}
			if !last.IsZero() {
				out[Attempt{j.Job, t}] = last
			}
		}
	}
	return out
}

// Took returns s's Taken brought up to date, with the runners of after,
// the records as they became at now, that before's didn't show holding a
// job. One is forgotten once its target has been read since.
func (s State) Took(before, after registration.Records, now time.Time) []Taken {
	out := slices.DeleteFunc(slices.Clone(s.Queue.Taken), func(t Taken) bool { return !s.unread(t) })
	busy := map[string]bool{}
	for _, rec := range before.Runners {
		busy[rec.Name] = !rec.JobSince.IsZero()
	}
	for _, rec := range after.Runners {
		if !rec.JobSince.IsZero() && !busy[rec.Name] {
			out = append(out, Taken{Target: rec.Target, Node: rec.Node, Slot: rec.Slot, At: now})
		}
	}
	return out
}

// unread reports whether the last read of t's target began before t took
// its job, so may still list it.
func (s State) unread(t Taken) bool {
	return slices.ContainsFunc(s.Queue.Reads, func(r Read) bool { return r.Target == t.Target && !r.Began.After(t.At) })
}

// A NoTarget is why a slot gets no runner in any target: the failure its
// node shows.
type NoTarget struct {
	Reason node.Reason
	Detail string
}

func (e NoTarget) Error() string { return e.Detail }

// Choose returns the target the Hub mints a runner in for slot number
// slot of the node id, which asked for one. It's the target of the oldest
// waiting job the slot can run that no other runner covers, a job no
// runner has tried yet coming before one some have. With none, it's the
// target the slot last listened in, or the first on the Hub's list that
// the node serves. A target that's lost or refused, or whose account has
// no list of authorized users, gets none, and one whose mints fail waits
// for its backoff while there's another, and longer for the slot its
// latest failed for: that one tries the targets that don't fail first. With no
// target left, it fails with a NoTarget.
func (s State) Choose(id string, slot int, now time.Time) (string, error) {
	c := newChoice(s, now)
	i := slices.IndexFunc(s.Pool.Nodes, func(n pool.Node) bool { return n.ID == id })
	if i < 0 {
		return "", NoTarget{node.HubUnreachable, "The Hub holds no such node."}
	}
	n := s.Pool.Nodes[i]
	var usable []string
	for _, t := range s.Pool.Serves(n) {
		if c.usable(t) {
			usable = append(usable, t)
		}
	}
	if len(usable) == 0 {
		return "", s.noTarget(n)
	}
	c.cover(onlyRunners)
	at := s.Records.Slots[registration.SlotKey{Node: id, Slot: slot}]
	passes := []func(target string) bool{func(string) bool { return false }}
	if at.Failed {
		// A failing target's backoff is up by the time the slot asks again, so
		// it would have the slot each time: the slot goes to the targets that
		// don't fail first, and with none, to the open one due longest ago.
		due := ""
		if open := slices.DeleteFunc(slices.Clone(usable), func(t string) bool { return !c.open(t) }); len(open) > 0 {
			due = s.dueFirst(open)
		}
		passes = []func(target string) bool{
			func(t string) bool { return s.Records.Mints[t].Failed > 0 },
			func(t string) bool { return t != due },
		}
	}
	for _, skip := range passes {
		for turn := range turns {
			for k := range c.jobs {
				if c.turn[k] != turn || c.by[k] != nil {
					continue
				}
				if t := c.openIn(n, slot, k, skip); t != "" {
					return t, nil
				}
			}
		}
		if slices.Contains(usable, at.Listened) && !skip(at.Listened) && c.open(at.Listened) {
			return at.Listened, nil
		}
		for _, t := range usable {
			if !skip(t) && c.open(t) {
				return t, nil
			}
		}
	}
	// Every one backs off, as when GitHub can't be reached: the slot's own
	// backoff paces them.
	return s.dueFirst(usable), nil
}

// dueFirst returns which of targets may be tried again first, after its
// latest mint failed, or one whose mints don't fail.
func (s State) dueFirst(targets []string) string {
	return slices.MinFunc(targets, func(a, b string) int {
		return s.Records.Mints[a].RetryAt.Compare(s.Records.Mints[b].RetryAt)
	})
}

// noTarget says why none of the targets n serves gets a runner.
func (s State) noTarget(n pool.Node) NoTarget {
	serves := s.Pool.Serves(n)
	if len(serves) == 0 {
		return NoTarget{node.GitHubRefused, "This node serves none of the Hub's targets."}
	}
	var stopped []string
	for _, key := range serves {
		switch t := s.Pool.Targets[key]; {
		case !t.Refused.IsZero():
			stopped = append(stopped, key+" may serve a public repository")
		case !t.Lost.IsZero():
			stopped = append(stopped, "the Hub can't see "+key+" on GitHub")
		default:
			return NoTarget{node.VersionMismatch, node.NoListDetail}
		}
	}
	return NoTarget{node.GitHubRefused, fmt.Sprintf("The Hub serves none of this node's targets now: %s.", strings.Join(stopped, ", and "))}
}

// A Move is an idle slot to move to where a job waits: the Hub retires
// Runner, which listens in From, and the slot's next runner is minted as
// Choose has it then, in To unless something has changed.
type Move struct {
	Node     string
	Slot     int
	Runner   string
	From, To string
	Job      Job
}

// Moves returns the slots to move now, one for each waiting job nothing
// covers, oldest first, while there's an idle slot that could run it. A
// job is covered by a runner that listens in its target, or is on its way
// there, and could take it, or by a slot between runners, whose next one
// it gets. A slot whose runner covers a job where it is isn't moved.
func (s State) Moves(now time.Time) []Move {
	c := newChoice(s, now)
	if len(c.jobs) == 0 {
		return nil
	}
	c.cover(runnersAndSlots)
	return c.moves
}
