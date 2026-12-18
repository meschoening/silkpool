package slot

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/meschoening/silkpool/internal/node"
)

// Progress hears how a slot's preparation goes, as the agent's watchdog
// on it needs (#492): each step as it starts, each wait for every slot
// to be idle as it starts, as what it waits on changes, and as it ends,
// and each time the preparation blocks in its wait. Ready and
// ReadyDesktop tell the Progress their context carries (WithProgress),
// if any.
//
// The node drains from a wait's start to its end. The watchdog doesn't
// count the time the preparation is blocked in a wait (Blocked), but
// counts it again from the next step (Step): in a wait, the clean or the
// cache's tidy it tries each time it's woken is its work.
type Progress interface {
	// Step reports that the preparation started a step, named as the
	// PreparationStuck failure names it, such as "the exposure check",
	// and so works, and isn't blocked, from now.
	Step(step string)
	// Waiting reports that the preparation waits for every slot to be
	// idle, for why, on the slots holding runners, none once every slot
	// is idle and the clean or the tidy runs, or, with why zero, that its
	// wait has ended.
	Waiting(why node.WaitReason, on node.SlotSet)
	// Blocked reports that the preparation is blocked in its wait, until
	// its next step or its wait's end.
	Blocked()
}

// The steps of a slot's preparation, as Progress names them.
const (
	StepAccount    = "the service account's check"
	StepFolders    = "the slot's folders"
	StepSurvey     = "the survey of the shared places"
	StepClean      = "the service account's clean"
	StepCache      = "the cache's folder"
	StepContainers = "the container engine's check"
	StepExposure   = "the exposure check"
	StepDesktop    = "the desktop slot's setup"
)

type progressKey struct{}

// WithProgress returns ctx carrying p, which a slot's preparation under
// it tells how it goes.
func WithProgress(ctx context.Context, p Progress) context.Context {
	return context.WithValue(ctx, progressKey{}, p)
}

// ProgressOf returns the Progress ctx carries, if any, which a slot's
// preparation under it tells how it goes.
func ProgressOf(ctx context.Context) (Progress, bool) {
	p, ok := ctx.Value(progressKey{}).(Progress)
	return p, ok
}

// startStep tells ctx's Progress, if any, that the preparation started step.
func startStep(ctx context.Context, step string) {
	if p, ok := ProgressOf(ctx); ok {
		p.Step(step)
	}
}

// A waiter is one part of a slot's preparation's wait for every slot to
// be idle: the clean's (cleanFirst) or the cache's (cacheFor), in step.
// It tells the preparation's Progress as the wait starts, as the slots
// holding runners change, as it blocks and as it's woken, to try the
// clean again, and as it ends (done), once the clean has run.
type waiter struct {
	s    *Slots
	ctx  context.Context
	why  node.WaitReason
	step string

	// mu is held as the waiter tells the Progress, which the clean also
	// does, on another slot's preparation, once it finds every slot idle.
	mu      sync.Mutex
	on      node.SlotSet
	waiting bool
}

// waits are the waiters whose waits are under way, which the clean tells
// once it finds every slot idle (idle), and how many times it has.
type waits struct {
	mu    sync.Mutex
	on    map[*waiter]struct{}
	idles uint64
}

func (s *Slots) waiter(ctx context.Context, why node.WaitReason, step string) *waiter {
	return &waiter{s: s, ctx: ctx, why: why, step: step}
}

// wait blocks until woken, by a slot's reset or a clean, or holdPoll has
// passed, or the preparation is stopped, telling the Progress which
// slots hold runners first. Once woken, the preparation works again: it
// looks again which slots hold runners, and tries the clean, which the
// watchdog bounds. The wait lasts until done, so the node keeps draining
// until the clean has the slots' lock and has run.
func (w *waiter) wait(woken <-chan struct{}) error {
	w.holding()
	if p, ok := ProgressOf(w.ctx); ok {
		p.Blocked()
	}
	select {
	case <-woken:
	case <-time.After(holdPoll):
	case <-w.ctx.Done():
		return w.ctx.Err()
	}
	startStep(w.ctx, w.step)
	w.holding()
	return nil
}

// holding tells the Progress which slots hold runners, if that has
// changed or the wait has just begun. If it can't read them, it keeps
// those it last read. If the clean has found every slot idle since it
// began to read, what it read may be older, so it tells none.
func (w *waiter) holding() {
	idles := w.s.waits.idled()
	recorded, err := w.s.Recorded()
	w.mu.Lock()
	defer w.mu.Unlock()
	on := w.on
	if err == nil {
		on = node.SlotsOf(slices.Collect(maps.Keys(recorded))...)
	}
	if w.s.waits.join(w, idles) {
		on = 0
	}
	w.tell(on)
}

// tell tells the Progress the wait is on the slots on, unless it has
// already. Its caller holds w.mu.
func (w *waiter) tell(on node.SlotSet) {
	if w.waiting && on == w.on {
		return
	}
	w.waiting, w.on = true, on
	if p, ok := ProgressOf(w.ctx); ok {
		p.Waiting(w.why, on)
	}
}

// join adds w to the waits under way, if it isn't already, and reports
// whether the clean has found every slot idle since it had done so
// idles times. Either the clean finds w among them, or w learns the
// clean found every slot idle.
func (ws *waits) join(w *waiter, idles uint64) bool {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.on == nil {
		ws.on = map[*waiter]struct{}{}
	}
	ws.on[w] = struct{}{}
	return ws.idles != idles
}

func (ws *waits) remove(w *waiter) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	delete(ws.on, w)
}

func (ws *waits) idled() uint64 {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	return ws.idles
}

// idle tells every wait under way that no slot holds a runner, as the
// clean has found under the slots' lock, whichever slot's preparation or
// reset runs it.
func (ws *waits) idle() {
	ws.mu.Lock()
	ws.idles++
	waiting := slices.Collect(maps.Keys(ws.on))
	ws.mu.Unlock()
	for _, w := range waiting {
		w.mu.Lock()
		if w.waiting {
			w.tell(0)
		}
		w.mu.Unlock()
	}
}

// done tells the Progress the wait has ended, if there was one.
func (w *waiter) done() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.waiting {
		return
	}
	w.waiting = false
	w.s.waits.remove(w)
	if p, ok := ProgressOf(w.ctx); ok {
		p.Waiting(0, 0)
	}
}
