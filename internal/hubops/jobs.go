package hubops

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/github"
	"github.com/meschoening/silkpool/internal/hub"
	"github.com/meschoening/silkpool/internal/hubstore"
	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/pool"
	"github.com/meschoening/silkpool/internal/wording"
)

// The waiting jobs, from #384: the jobs GitHub holds queued in the Hub's
// targets whose runs-on names the pool label, or the desktop label
// (ADR 0022), each with the nodes that
// could take it, so the operator, or a script of theirs reading
// `silkpool-hub jobs --watch --json`, can wake one. The Hub only shows
// them: it never runs anything to wake a node.

// A Job is a waiting job, as jobs lists it.
type Job struct {
	// Target is the Hub's target it waits in, and Repository the
	// repository its workflow runs in, owner/name.
	Target     string `json:"target"`
	Repository string `json:"repository"`
	// Workflow is its workflow's name, Run its run's ID and RunAttempt
	// the run's attempt.
	Workflow   string `json:"workflow"`
	Run        int64  `json:"run"`
	RunAttempt int    `json:"run_attempt"`
	// ID is the job's ID on GitHub, and Name its name.
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// RunsOn are its runs-on labels, as GitHub lists them.
	RunsOn []string `json:"runs_on"`
	// Queued is when GitHub queued it.
	Queued time.Time `json:"queued"`
	// URL is its page on GitHub.
	URL string `json:"url"`
	// Nodes are the nodes that could take it, in the order they
	// enrolled: those with a slot within their slot limit that uses its
	// target, and whose runners carry every label it asks for.
	Nodes []JobNode `json:"nodes"`
}

// A JobNode is a node that could take a waiting job, and what keeps it
// from taking it now, if anything: its intent, its state and its
// connection.
type JobNode struct {
	Name string `json:"name"`
	// Intent is "On duty", "Paused" or "Paused indefinitely", and
	// ResumeAt when a Paused node goes back on duty, if it does, as the
	// node last reported them. Both are empty if it never has.
	Intent   string    `json:"intent,omitempty"`
	ResumeAt time.Time `json:"resume_at,omitzero"`
	// State is its state as it last reported it, or empty if it never
	// has, and Connected whether it's connected now.
	State     string `json:"state,omitempty"`
	Connected bool   `json:"connected"`
}

// A TargetRead is when the Hub last read a target's waiting jobs, and
// why its last read failed, if it did.
type TargetRead struct {
	Target string `json:"target"`
	// Read is when GitHub last listed the target's jobs, or zero if it
	// hasn't since the Hub started.
	Read time.Time `json:"read,omitzero"`
	// Failed is why the read since then failed, and FailedAt when: the
	// jobs listed are those Read found. Both are empty after a read that
	// didn't fail.
	Failed   string    `json:"failed,omitempty"`
	FailedAt time.Time `json:"failed_at,omitzero"`
	// Lost is when it became a lost target, and Refused when it became a
	// refused target, which the Hub doesn't read.
	Lost    time.Time `json:"lost,omitzero"`
	Refused time.Time `json:"refused,omitzero"`
}

// JobList is jobs's reply.
type JobList struct {
	// Jobs are the waiting jobs that name the pool label, oldest first.
	Jobs []Job `json:"jobs"`
	// Targets are each target's last read, in the order they were
	// added.
	Targets   []TargetRead `json:"targets"`
	PoolLabel string       `json:"pool_label"`
}

// Jobs lists the jobs waiting in the Hub's targets for a runner with the
// pool label, as the Hub last read them, with the nodes that could take
// each. It reads nothing from GitHub itself.
func (o *Ops) Jobs(ctx context.Context) (JobList, error) {
	h, err := o.state(ctx)
	if err != nil {
		return JobList{}, err
	}
	reads, err := o.c.Hub.Jobs(ctx)
	if err != nil {
		return JobList{}, err
	}
	return jobList(h, reads), nil
}

// jobList returns the waiting jobs of reads, read when the Hub's state
// was h.
func jobList(h hubstore.Hub, reads []hub.TargetJobs) JobList {
	out := JobList{Jobs: []Job{}, Targets: []TargetRead{}, PoolLabel: h.Settings.PoolLabel}
	for _, r := range reads {
		tr := TargetRead{Target: r.Target, Failed: r.Failed}
		if !r.Read.IsZero() {
			tr.Read = r.Read.UTC()
		}
		if !r.FailedAt.IsZero() {
			tr.FailedAt = r.FailedAt.UTC()
		}
		pt := h.Pool.Targets[r.Target]
		if !pt.Lost.IsZero() {
			tr.Lost = pt.Lost.UTC()
		}
		if !pt.Refused.IsZero() {
			tr.Refused = pt.Refused.UTC()
		}
		out.Targets = append(out.Targets, tr)
		if !pt.Served() {
			// The Hub doesn't serve a lost or refused target, so what it
			// last read there waits for nothing it could wake.
			continue
		}
		for _, j := range r.Jobs {
			if !hasLabel(j.Labels, h.Settings.PoolLabel) && !hasLabel(j.Labels, github.DesktopLabel(h.Settings.PoolLabel)) {
				continue
			}
			out.Jobs = append(out.Jobs, Job{
				Target: r.Target, Repository: j.Repository, Workflow: j.Workflow, Run: j.Run, RunAttempt: j.RunAttempt,
				ID: j.ID, Name: j.Name, RunsOn: slices.Clone(j.Labels), Queued: j.Queued.UTC(), URL: j.URL,
				Nodes: takers(h, r.Target, j.Labels),
			})
		}
	}
	slices.SortStableFunc(out.Jobs, func(a, b Job) int { return a.Queued.Compare(b.Queued) })
	return out
}

// takers returns the nodes that could take a job waiting in target on
// labels: those that aren't removed or being removed, have a slot within
// their slot limit that uses target, and
// whose runners carry every one of labels, ignoring case. A node whose
// platform the Hub doesn't know has no runners, so it takes nothing.
// While a node's desktop jobs are on, its desktop slot's runners carry
// the desktop label and its platform alone, and its other slots' the
// pool label's (ADR 0022): a desktop job, which asks for the desktop
// label, can be taken only by a desktop slot, and an ordinary job never.
func takers(h hubstore.Hub, target string, labels []string) []JobNode {
	out := []JobNode{}
	for _, n := range h.Pool.Nodes {
		if !n.Removed.IsZero() || n.Removing {
			continue
		}
		osName, arch := osArch(n.Platform)
		if osName == "" {
			continue
		}
		carries := append([]string{h.Settings.PoolLabel, osName, arch}, h.Labels[n.ID]...)
		takes := runsFor(n, target, func(slot int) bool { return !desktopOn(n) || slot != node.DesktopSlot })
		if desktopOn(n) && hasLabel(labels, github.DesktopLabel(h.Settings.PoolLabel)) {
			carries = []string{github.DesktopLabel(h.Settings.PoolLabel), osName, arch}
			takes = runsFor(n, target, func(slot int) bool { return slot == node.DesktopSlot })
		}
		if takes && !slices.ContainsFunc(labels, func(l string) bool { return !hasLabel(carries, l) }) {
			out = append(out, jobNodeOf(n))
		}
	}
	return out
}

// runsFor reports whether a slot of n that mine holds, within its slot
// limit, as it last reported it, or one slot if it never has, registers
// its runners in target: a slot past the limit runs nothing. What the
// node reported is held to the limits a slot limit can have.
func runsFor(n pool.Node, target string, mine func(slot int) bool) bool {
	limit := 1
	if n.Mirror.Enrolled {
		limit = min(max(n.Mirror.Availability.SlotLimit, 1), availability.MaxSlotLimit)
	}
	for slot := 1; slot <= limit; slot++ {
		if mine(slot) && n.TargetOf(slot) == target {
			return true
		}
	}
	return false
}

// jobNodeOf returns n as a waiting job lists it.
func jobNodeOf(n pool.Node) JobNode {
	out := JobNode{Name: n.Name, Connected: n.Connected}
	if n.Mirror.Enrolled {
		a := n.Mirror.Availability
		out.Intent = a.Intent.String()
		if !a.ResumeAt.IsZero() {
			out.ResumeAt = a.ResumeAt.UTC()
		}
		out.State = wording.View{Node: n.Mirror, Name: n.Name}.State()
	}
	return out
}

// hasLabel reports whether labels holds label, ignoring case and spaces
// around it, as GitHub matches runs-on.
func hasLabel(labels []string, label string) bool {
	label = strings.TrimSpace(label)
	return slices.ContainsFunc(labels, func(l string) bool { return strings.EqualFold(strings.TrimSpace(l), label) })
}
