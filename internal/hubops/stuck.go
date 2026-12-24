package hubops

import (
	"slices"
	"time"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/hubstore"
	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/wording"
)

// The warning that a waiting job is stuck, from #522: it has waited a
// while, and no node can take it now, because each that could is stuck
// or because none matches it. It's a condition, worked out each time the
// waiting jobs are listed, so it's never stored and clears itself. The
// CLI's jobs, the Targets page and the Nodes page all say what's here.

const (
	// stuckAfter is how long a job waits before it can be stuck, which a
	// slot between jobs or a short retry doesn't reach.
	stuckAfter = 5 * time.Minute
	// startWithin is how long a node that isn't connected has to connect,
	// from when the job was queued and from when it was last seen,
	// whichever is later. A VM started on demand may have been off for
	// hours when the job arrives.
	startWithin = 15 * time.Minute
)

// The reasons a waiting job is stuck: StuckNodes, that a node that could
// take it is stuck, and none of the others can take it, and NoNode, that
// no node matches it.
const (
	StuckNodes = "stuck-nodes"
	NoNode     = "no-node"
)

// A Stuck says why no node can take a waiting job. It holds no elapsed
// time, so it changes only when the reason does: jobs --watch prints the
// list again whenever it changes.
type Stuck struct {
	// Reason is StuckNodes or NoNode.
	Reason string `json:"reason"`
	// Nodes are the stuck nodes that could take it, in the order they
	// enrolled, for StuckNodes.
	Nodes []StuckNode `json:"nodes,omitempty"`
}

// A StuckNode is a node that could take a waiting job, but is stuck: it's
// connected and Degraded, with Failure, or isn't connected, with Seen.
type StuckNode struct {
	Name string `json:"name"`
	// Failure is the title of the failure of a slot that could take the
	// job: the one that has lasted longest.
	Failure string `json:"failure,omitempty"`
	// Seen is when the node was last seen.
	Seen time.Time `json:"seen,omitzero"`
}

// markStuck sets Stuck on each of jobs, a list's rows, that's stuck at
// now. A job listed under several targets is judged once, by its
// repository and ID, across the nodes of them all, so its rows agree.
func markStuck(h hubstore.Hub, jobs []Job, now time.Time) {
	type id struct {
		repository string
		job        int64
	}
	rows := map[id][]int{}
	for i, j := range jobs {
		k := id{j.Repository, j.ID}
		rows[k] = append(rows[k], i)
	}
	for _, is := range rows {
		var targets []string
		for _, i := range is {
			targets = append(targets, jobs[i].Target)
		}
		stuck := stuckOf(h, targets, jobs[is[0]], now)
		for _, i := range is {
			jobs[i].Stuck = stuck
		}
	}
}

// stuckOf returns why j, waiting in targets, is stuck at now, or nil if
// it isn't: it hasn't waited long enough, a node can take it or may be
// starting to, or only paused nodes, and ones that have never reported,
// could.
func stuckOf(h hubstore.Hub, targets []string, j Job, now time.Time) *Stuck {
	waited := now.Sub(j.Queued)
	if waited < stuckAfter {
		return nil
	}
	matched := false
	var nodes []StuckNode
	for _, n := range h.Pool.Nodes {
		var slots []int
		for _, t := range targets {
			slots = append(slots, assigning(h).SlotsFor(n, t, j.RunsOn)...)
		}
		if len(slots) == 0 {
			continue
		}
		slices.Sort(slots)
		slots = slices.Compact(slots)
		matched = true
		switch {
		case !n.Mirror.Enrolled || n.Mirror.Availability.Intent != availability.OnDuty:
			// It neither raises the warning nor hides another's.
		case !n.Connected && (waited < startWithin || now.Sub(n.Seen) < startWithin):
			return nil
		case !n.Connected:
			nodes = append(nodes, StuckNode{Name: n.Name, Seen: n.Seen.UTC()})
		default:
			failure, ok := failureOf(n.Mirror, slots)
			if !ok {
				return nil
			}
			title, _ := wording.Reason(failure)
			nodes = append(nodes, StuckNode{Name: n.Name, Failure: title})
		}
	}
	switch {
	case !matched:
		return &Stuck{Reason: NoNode}
	case len(nodes) == 0:
		return nil
	}
	return &Stuck{Reason: StuckNodes, Nodes: nodes}
}

// failureOf returns the failure that has lasted longest among the slots
// of n numbered slots, if every one of them is Degraded.
func failureOf(n node.Node, slots []int) (node.Failure, bool) {
	degraded := slices.DeleteFunc(n.DegradedSlots(), func(s node.Slot) bool { return !slices.Contains(slots, s.Number) })
	if len(degraded) < len(slots) {
		return node.Failure{}, false
	}
	return degraded[0].Failure, true
}

// words are s's nodes as package wording takes them: none for NoNode.
func (s Stuck) words() []wording.StuckNode {
	var out []wording.StuckNode
	for _, n := range s.Nodes {
		out = append(out, wording.StuckNode(n))
	}
	return out
}

// StuckLine says that no node can take j now, and why, or is empty if j
// isn't stuck.
func (j Job) StuckLine(c wording.Clock) string {
	if j.Stuck == nil {
		return ""
	}
	return c.StuckJob(j.Stuck.words())
}

// StuckLines sum up the list's stuck jobs, for the Nodes page: a line for
// the jobs of one repository that are stuck for the same reason, with
// their count and the oldest one's wait, the oldest job's line first. A
// job listed under several targets counts once.
func (l JobList) StuckLines(c wording.Clock) []string {
	// Jobs are listed oldest first, so a line's first job is its oldest.
	var lines [][]Job
	for _, j := range l.Jobs {
		if j.Stuck == nil {
			continue
		}
		i := slices.IndexFunc(lines, func(line []Job) bool {
			return line[0].Repository == j.Repository && line[0].Stuck.Reason == j.Stuck.Reason && slices.Equal(line[0].Stuck.Nodes, j.Stuck.Nodes)
		})
		switch {
		case i < 0:
			lines = append(lines, []Job{j})
		case !slices.ContainsFunc(lines[i], func(o Job) bool { return o.ID == j.ID }):
			lines[i] = append(lines[i], j)
		}
	}
	var out []string
	for _, line := range lines {
		out = append(out, c.StuckJobs(len(line), line[0].Repository, line[0].Stuck.words(), line[0].Queued))
	}
	return out
}
