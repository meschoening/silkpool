package hubops

import (
	"context"
	"slices"
	"time"

	"github.com/meschoening/silkpool/internal/assign"
	"github.com/meschoening/silkpool/internal/hub"
	"github.com/meschoening/silkpool/internal/hubstore"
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
	// enrolled: every one that serves its target, and whose runners carry
	// every label it asks for.
	Nodes []JobNode `json:"nodes"`
	// Stuck says that no node can take it now, and why, once it has
	// waited long enough to say so, or is nil.
	Stuck *Stuck `json:"stuck,omitempty"`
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
	return jobList(h, reads, o.c.Now()), nil
}

// jobList returns the waiting jobs of reads, read when the Hub's state
// was h, and which of them are stuck at now.
func jobList(h hubstore.Hub, reads []hub.TargetJobs, now time.Time) JobList {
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
			if !assign.Waits(h.Settings.PoolLabel, j.Labels) {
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
	markStuck(h, out.Jobs, now)
	return out
}

// assigning returns the part of h that says which slots could take a
// waiting job, as the Hub's own choice of a slot's target has it.
func assigning(h hubstore.Hub) assign.State {
	return assign.State{Pool: h.Pool, Labels: h.Labels, PoolLabel: h.Settings.PoolLabel}
}

// takers returns the nodes that could take a job waiting in target on
// labels: those with a slot that could (assign.State.SlotsFor).
func takers(h hubstore.Hub, target string, labels []string) []JobNode {
	out := []JobNode{}
	for _, n := range h.Pool.Nodes {
		if len(assigning(h).SlotsFor(n, target, labels)) > 0 {
			out = append(out, jobNodeOf(n))
		}
	}
	return out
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
