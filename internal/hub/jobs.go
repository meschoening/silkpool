package hub

import (
	"context"
	"slices"
	"time"

	"github.com/meschoening/silkpool/internal/github"
	"github.com/meschoening/silkpool/internal/hubstore"
)

// The waiting jobs: the jobs GitHub holds queued in the Hub's targets,
// which the loop reads by polling, as #384 decided, through the Actions:
// read every connection's App already has, so no App needs a webhook or
// another permission. It keeps them in memory only: they're GitHub's,
// not the Hub's, so they're never stored or written to history, and a
// restarted Hub reads them again as it starts.
//
// Each connection's targets are read together, every JobsEvery at most,
// and less often when a read costs more requests than JobsBudget allows
// for that time, as an organization target that serves many repositories
// can: the next read then waits until the last one's requests fit the
// budget. A target that's lost isn't read.

// JobsEvery is the least time between two reads of a connection's
// waiting jobs, which lists a job within JobsEvery and JobsCheck of
// GitHub queuing it, while the budget allows.
const JobsEvery = 30 * time.Second

// JobsCheck is how often the loop looks for a connection whose next read
// of its waiting jobs is due.
const JobsCheck = 5 * time.Second

// JobsBudget is how many requests an hour the reads of one connection's
// waiting jobs may take: a quarter of the 5,000 an hour GitHub allows an
// installation, so the rest stays for mints, DELETEs and the other
// polls.
const JobsBudget = 1250

// jobsWait returns how long the next read of a connection's waiting jobs
// waits after the last one began, which took requests.
func jobsWait(requests int) time.Duration {
	return max(JobsEvery, time.Duration(requests)*time.Hour/JobsBudget)
}

// ReadJobs asks GitHub for the jobs queued in each target of the
// connection with Account that isn't lost, and returns one JobsRead.
type ReadJobs struct{ Account string }

// JobsRead is what came of a ReadJobs: each target's read, and the
// requests they took together. The loop keeps it, rather than applying
// it.
type JobsRead struct {
	Account  string
	Targets  []TargetRead
	Requests int
}

// A TargetRead is one target's read: the jobs GitHub listed, oldest
// first, or why it couldn't list them.
type TargetRead struct {
	Target string
	Jobs   []github.QueuedJob
	Failed string
}

// TargetJobs are a target's waiting jobs, as the Hub last read them.
type TargetJobs struct {
	Target string
	// Read is when GitHub last listed them, or zero if it never has since
	// the Hub started, and Jobs what it listed, oldest first.
	Read time.Time
	Jobs []github.QueuedJob
	// Failed is why the last read since then failed, and FailedAt when, or
	// both are zero.
	Failed   string
	FailedAt time.Time
}

// Jobs returns the waiting jobs of each of the Hub's targets, in the
// order the Hub holds the targets, read on the loop's goroutine. A
// target the Hub hasn't read yet has a zero Read and no Jobs.
func (h *Hub) Jobs(ctx context.Context) ([]TargetJobs, error) {
	var out []TargetJobs
	if !h.query(ctx, func() {
		for _, t := range h.store.Hub().Targets {
			tj := h.waiting[t.Key]
			tj.Target = t.Key
			tj.Jobs = slices.Clone(tj.Jobs)
			out = append(out, tj)
		}
	}) {
		return nil, ErrStopped
	}
	return out, nil
}

// ReadJobsNow reads every connection's waiting jobs now, whatever their
// next read's time, and waits until they're kept. A connection whose read
// is out is read again once it's back, and that read is the one waited
// for, so every read waited for began after the call. Tests use it,
// rather than wait for the next read.
func (h *Hub) ReadJobsNow(ctx context.Context) error {
	var reads []chan struct{}
	if !h.query(ctx, func() {
		for _, account := range h.jobsDue(true) {
			if h.readingJobs[account] {
				h.jobsAgain[account] = true
			} else {
				h.beginJobs(account)
			}
			ch := make(chan struct{})
			h.jobsKept[account] = append(h.jobsKept[account], ch)
			reads = append(reads, ch)
		}
	}) {
		return ErrStopped
	}
	for _, ch := range reads {
		select {
		case <-ch:
		case <-h.done:
			return ErrStopped
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// readJobs begins a read of the waiting jobs of each connection whose
// next read is due and isn't out.
func (h *Hub) readJobs() {
	for _, account := range h.jobsDue(false) {
		if !h.readingJobs[account] {
			h.beginJobs(account)
		}
	}
}

// jobsDue returns the connections that have a target that isn't lost
// and whose next read of their waiting jobs is due, or, with all, every
// one that has one.
func (h *Hub) jobsDue(all bool) []string {
	if h.c.GitHub == nil {
		return nil
	}
	state, at := h.store.Hub(), h.c.Now()
	var due []string
	for _, c := range state.Connections {
		has := slices.ContainsFunc(state.Targets, func(t hubstore.Target) bool {
			return t.Connection == c.Account && state.Pool.Targets[t.Key].Lost.IsZero()
		})
		if has && (all || !at.Before(h.nextJobs[c.Account])) {
			due = append(due, c.Account)
		}
	}
	return due
}

// beginJobs begins a read of a connection's waiting jobs.
func (h *Hub) beginJobs(account string) {
	h.readingJobs[account] = true
	h.jobsBegan[account] = h.c.Now()
	h.github(ReadJobs{Account: account})
}

// keepJobs keeps what came of a read of a connection's waiting jobs, and
// sets when its next read is due. A target whose read failed keeps the
// jobs it last listed, with the failure beside them. If ReadJobsNow asked
// for another read while it was out, that one begins now.
func (h *Hub) keepJobs(r JobsRead) {
	at := h.c.Now()
	delete(h.readingJobs, r.Account)
	h.nextJobs[r.Account] = h.jobsBegan[r.Account].Add(jobsWait(r.Requests))
	for _, t := range r.Targets {
		tj := h.waiting[t.Target]
		tj.Target = t.Target
		if t.Failed != "" {
			tj.Failed, tj.FailedAt = t.Failed, at
		} else {
			tj = TargetJobs{Target: t.Target, Read: at, Jobs: t.Jobs}
		}
		h.waiting[t.Target] = tj
	}
	// A target the Hub no longer holds is forgotten.
	held := h.store.Hub().Targets
	for key := range h.waiting {
		if !slices.ContainsFunc(held, func(t hubstore.Target) bool { return t.Key == key }) {
			delete(h.waiting, key)
		}
	}
	if h.jobsAgain[r.Account] {
		delete(h.jobsAgain, r.Account)
		h.beginJobs(r.Account)
		return
	}
	for _, ch := range h.jobsKept[r.Account] {
		close(ch)
	}
	delete(h.jobsKept, r.Account)
}
