package hub

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/meschoening/silkpool/internal/github"
	"github.com/meschoening/silkpool/internal/hubstore"
	"github.com/meschoening/silkpool/internal/registration"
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
// budget. A target that's lost or refused isn't read.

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

// Spent tells the Hub that GitHub work other than a read of the waiting
// jobs, the backstop's lookups and cancels (ADR 0024), took Requests of
// the connection with Account's budget for reading jobs. The next read of
// its waiting jobs waits as long as they'd take of JobsBudget, so the two
// together keep to it. Carry returns it beside the work's own event, and
// the Hub keeps it, rather than applying it.
type Spent struct {
	Account  string
	Requests int
}

// spend puts the next read of a connection's waiting jobs off by the
// share of JobsBudget that requests took.
func (h *Hub) spend(s Spent) {
	if h.readingJobs[s.Account] {
		// The read out sets the next when it ends, from its own start.
		h.spentReading[s.Account] += time.Duration(s.Requests) * time.Hour / JobsBudget
		return
	}
	at := h.c.Now()
	if next := h.nextJobs[s.Account]; next.After(at) {
		at = next
	}
	h.nextJobs[s.Account] = at.Add(time.Duration(s.Requests) * time.Hour / JobsBudget)
}

// The backstop's lookups of stranded jobs (ADR 0024) keep to the
// connection's budget for reading jobs, as its reads of the waiting jobs
// do: a connection's lookups go one at a time, and only while what it
// has spent reaches no further ahead than JobsEvery. Each one's requests
// then put its next read off (Spent). A lookup never goes while a read
// of the waiting jobs is out, nor a scheduled read while a lookup is,
// though ReadJobsNow's, which tests and the CLI ask for, reads at once;
// and they take turns: at most one lookup
// goes between two reads, so neither keeps the other from going, unless
// the connection has nothing to read, as once its last target is removed. A
// lookup that can't go yet waits its turn, and the loop tries again
// every JobsCheck, and as a read or a lookup ends. One whose record is
// gone, or no longer looking, by its turn is dropped. A lookup for a
// target the Hub doesn't hold goes at once, and fails.

// lookUp has GitHub carry out a lookup once the connection's budget
// allows it.
func (h *Hub) lookUp(eff registration.FindJob) {
	t, ok := h.store.Hub().Target(eff.Target)
	if !ok {
		h.github(eff)
		return
	}
	account := t.Connection
	// A runner waits once: the newest lookup takes the place of one still
	// waiting, as from before its node reconnected.
	if i := slices.IndexFunc(h.lookups[account], func(w registration.FindJob) bool { return w.Runner == eff.Runner }); i >= 0 {
		h.lookups[account][i] = eff
	} else {
		h.lookups[account] = append(h.lookups[account], eff)
	}
	h.nextLookup(account)
}

// nextLookup begins a connection's next lookup, if the budget allows it.
func (h *Hub) nextLookup(account string) {
	waiting := h.lookups[account]
	for len(waiting) > 0 && !h.looking(waiting[0].Runner) {
		waiting = waiting[1:]
	}
	h.lookups[account] = waiting
	if len(waiting) == 0 {
		delete(h.lookups, account)
		return
	}
	if h.lookingUp[account] != "" || h.readingJobs[account] || h.lookedUpOnce[account] && h.reads(account) || h.nextJobs[account].After(h.c.Now().Add(JobsEvery)) {
		return
	}
	h.lookedUpOnce[account] = true
	h.lookups[account] = waiting[1:]
	if len(h.lookups[account]) == 0 {
		delete(h.lookups, account)
	}
	h.lookingUp[account] = waiting[0].Runner
	h.github(waiting[0])
}

// looking reports whether runner's record is still looking for its
// stranded job.
func (h *Hub) looking(runner string) bool {
	return slices.ContainsFunc(h.store.Hub().Records.Runners, func(r registration.Record) bool {
		return r.Name == runner && r.Stranding == registration.Finding
	})
}

// nextLookups begins each connection's next lookup the budget allows.
func (h *Hub) nextLookups() {
	for _, account := range slices.Sorted(maps.Keys(h.lookups)) {
		h.nextLookup(account)
	}
}

// lookedUp ends a lookup, once what came of it is applied, and begins
// the connection's next one the budget allows.
func (h *Hub) lookedUp(w registration.FindJob) {
	for account, runner := range h.lookingUp {
		if runner == w.Runner {
			delete(h.lookingUp, account)
			// A read that fell due while it was out begins first.
			h.readJobs()
			return
		}
	}
}

// ReadJobs asks GitHub for the jobs queued in each target of the
// connection with Account that's neither lost nor refused, and returns
// one JobsRead.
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
	// the Hub started, Began when that read began, and Jobs what it
	// listed, oldest first.
	Read, Began time.Time
	Jobs        []github.QueuedJob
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
		if !h.readingJobs[account] && h.lookingUp[account] == "" {
			h.beginJobs(account)
		}
	}
	h.nextLookups()
}

// jobsDue returns the connections that have a target the Hub serves,
// neither lost nor refused, and whose next read of their waiting jobs is due, or, with all, every
// one that has one.
func (h *Hub) jobsDue(all bool) []string {
	if h.c.GitHub == nil {
		return nil
	}
	at := h.c.Now()
	var due []string
	for _, c := range h.store.Hub().Connections {
		if h.reads(c.Account) && (all || !at.Before(h.nextJobs[c.Account])) {
			due = append(due, c.Account)
		}
	}
	return due
}

// reads reports whether the connection has a target whose waiting jobs the
// Hub reads: one it serves, neither lost nor refused.
func (h *Hub) reads(account string) bool {
	state := h.store.Hub()
	return slices.ContainsFunc(state.Targets, func(t hubstore.Target) bool {
		return t.Connection == account && state.Pool.Targets[t.Key].Served()
	})
}

// beginJobs begins a read of a connection's waiting jobs.
func (h *Hub) beginJobs(account string) {
	h.readingJobs[account] = true
	h.jobsBegan[account] = h.c.Now()
	delete(h.lookedUpOnce, account)
	h.github(ReadJobs{Account: account})
}

// keepJobs keeps what came of a read of a connection's waiting jobs, and
// sets when its next read is due. A target whose read failed keeps the
// jobs it last listed, with the failure beside them. If ReadJobsNow asked
// for another read while it was out, that one begins now.
func (h *Hub) keepJobs(r JobsRead) {
	at := h.c.Now()
	delete(h.readingJobs, r.Account)
	h.nextJobs[r.Account] = h.jobsBegan[r.Account].Add(jobsWait(r.Requests) + h.spentReading[r.Account])
	delete(h.spentReading, r.Account)
	for _, t := range r.Targets {
		tj := h.waiting[t.Target]
		tj.Target = t.Target
		if t.Failed != "" {
			tj.Failed, tj.FailedAt = t.Failed, at
		} else {
			tj = TargetJobs{Target: t.Target, Read: at, Began: h.jobsBegan[r.Account], Jobs: t.Jobs}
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
	h.nextLookup(r.Account)
	for _, ch := range h.jobsKept[r.Account] {
		close(ch)
	}
	delete(h.jobsKept, r.Account)
}
