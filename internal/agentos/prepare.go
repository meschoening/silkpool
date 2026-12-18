package agentos

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/slot"
)

// A slot's preparation is watched (#492). Its waits for every slot to be
// idle are told to the node, which drains, and logged as they start,
// every WaitLogEvery while they last, and as they end. The rest of it,
// its work, which includes the clean a wait tries each time it's woken,
// may take node.PrepareWithin: past that, the agent logs the step still
// running, stops the preparation and fails the slot with
// PreparationStuck, naming the step. The slot is retried on the usual
// backoff, but a retry while the stuck one still runs fails at once
// (stillStuck), so no two run at once.

// WaitLogEvery is how often the agent logs a slot's wait for every slot
// to be idle while it lasts, besides as it starts and as it ends.
const WaitLogEvery = 10 * time.Minute

// stuckLogAfter is how long after stopping a stuck preparation the agent
// logs that it hasn't stopped yet, while the slot's next one waits for
// it.
const stuckLogAfter = time.Minute

// The steps of a preparation outside the slots' own (slot.Progress).
const (
	stepBlocked = "the check of the machine's settings"
	stepInstall = "the wait for the runner application's install"
)

// A preparation is a slot's preparation under way, as its watchdog sees
// it: the step it's in, and its wait for every slot to be idle, if it
// waits. It's the slot.Progress the slot's Ready tells.
type preparation struct {
	o *OS
	// ctx ends once the preparation is stopped, by the OS's stop or its
	// watchdog, after which it reports nothing more.
	ctx    context.Context
	n      int
	report func(node.Event)
	// changed is poked as the preparation blocks in its wait or starts
	// working again.
	changed chan struct{}

	mu   sync.Mutex
	step string
	// why and on are its wait, while it waits, and since when it began.
	why   node.WaitReason
	on    node.SlotSet
	since time.Time
	// blocked is whether it's blocked in its wait, rather than working,
	// such as on the clean it tries each time its wait is woken.
	blocked bool
	// worked is the time it worked before it last blocked, and working
	// when it last started working again, or blocked.
	worked  time.Duration
	working time.Time
}

func (p *preparation) Step(step string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.step = step
	if p.blocked {
		p.blocked, p.working = false, time.Now()
		p.poke()
	}
}

func (p *preparation) Waiting(why node.WaitReason, on node.SlotSet) {
	p.mu.Lock()
	now, was, wasOn, since := time.Now(), p.why, p.on, p.since
	switch {
	case was == 0 && why != 0:
		p.since = now
	case why == 0:
		p.since = time.Time{}
		if p.blocked {
			p.blocked, p.working = false, now
		}
	}
	p.why, p.on = why, on
	p.poke()
	p.mu.Unlock()
	switch {
	case was == 0 && why != 0:
		p.o.log.Info("a slot's preparation waits for every slot to be idle, so the node retires every idle runner",
			"slot", p.n, "for", why.String(), "on", on.String())
	case was != 0 && why == 0:
		p.o.log.Info("a slot's wait for every slot to be idle has ended", "slot", p.n, "for", was.String(), "after", now.Sub(since).Round(time.Second))
	}
	if (why != was || on != wasOn) && p.ctx.Err() == nil {
		p.report(node.SlotWaiting{Slot: p.n, For: why, On: on})
	}
}

func (p *preparation) Blocked() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.blocked || p.why == 0 {
		return
	}
	now := time.Now()
	p.worked += now.Sub(p.working)
	p.blocked, p.working = true, now
	p.poke()
}

// poke tells the watch that the preparation has blocked or started
// working again.
func (p *preparation) poke() {
	select {
	case p.changed <- struct{}{}:
	default:
	}
}

// due returns when the preparation is next due: its wait's next log
// after last, if there's been one since the wait began, while it waits,
// and the end of its PrepareWithin, while it works or once it has worked
// that long. Either is zero when not due.
func (p *preparation) due(last time.Time) (logAt, stuckAt time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.why != 0 {
		if last.Before(p.since) {
			last = p.since
		}
		logAt = last.Add(WaitLogEvery)
	}
	if !p.blocked || p.worked >= node.PrepareWithin {
		stuckAt = p.working.Add(max(node.PrepareWithin-p.worked, 0))
	}
	return logAt, stuckAt
}

// prepare carries out PrepareSlot, and watches it (preparing). A
// preparation the OS's stop cut short reports nothing.
func (o *OS) prepare(n int, desktop string, report func(node.Event)) {
	ctx, cancel := context.WithCancel(o.ctx)
	defer cancel()
	p := &preparation{o: o, ctx: ctx, n: n, report: report, changed: make(chan struct{}, 1), working: time.Now()}
	result := make(chan node.Event, 1)
	o.tasks.Go(func() { result <- o.preparing(ctx, n, desktop, report, p) })
	var logged time.Time
	for {
		logAt, stuckAt := p.due(logged)
		var timeout <-chan time.Time
		var timer *time.Timer
		if at := earliest(logAt, stuckAt); !at.IsZero() {
			timer = time.NewTimer(time.Until(at))
			timeout = timer.C
		}
		select {
		case e := <-result:
			if e != nil && o.ctx.Err() == nil {
				report(e)
			}
			return
		case <-p.changed:
			if timer != nil {
				timer.Stop()
			}
			continue
		case <-timeout:
		}
		// The preparation may have blocked, or worked again, as the timer
		// fired.
		now := time.Now()
		logAt, stuckAt = p.due(logged)
		if !stuckAt.IsZero() && !now.Before(stuckAt) {
			p.stuck(cancel, result)
			return
		}
		if !logAt.IsZero() && !now.Before(logAt) {
			logged = p.logWait(logged, now)
		}
	}
}

// logWait logs the preparation's wait, if it still waits and its log
// after last is due by now, and returns when the log was due, or last if
// it didn't log. It holds the preparation's lock throughout, so the wait
// can't end meanwhile.
func (p *preparation) logWait(last, now time.Time) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.why == 0 {
		return last
	}
	if last.Before(p.since) {
		last = p.since
	}
	at := last.Add(WaitLogEvery)
	if now.Before(at) {
		return last
	}
	p.o.log.Info("a slot's preparation still waits for every slot to be idle", "slot", p.n, "for", p.why.String(), "on", p.on.String(), "since", p.since.UTC().Format(time.RFC3339))
	return at
}

// earliest returns the earlier of a and b, ignoring either that's zero.
func earliest(a, b time.Time) time.Time {
	switch {
	case a.IsZero():
		return b
	case b.IsZero() || a.Before(b):
		return a
	}
	return b
}

// stuck stops a preparation that has worked for PrepareWithin, and
// fails its slot, naming the step it was in. The slot's next
// preparation waits on its queue until this one has stopped, so no two
// run at once: one whose step won't stop leaves the slot failed.
func (p *preparation) stuck(cancel func(), result <-chan node.Event) {
	o := p.o
	p.mu.Lock()
	step := p.step
	p.mu.Unlock()
	o.log.Error("a slot's preparation got stuck, so it's stopped and the slot tried again", "slot", p.n, "step", step, "after", node.PrepareWithin)
	cancel()
	o.mu.Lock()
	o.stuck[p.n] = step
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		delete(o.stuck, p.n)
		o.mu.Unlock()
	}()
	if o.ctx.Err() == nil {
		p.report(node.PrepareFailed{Slot: p.n, Reason: node.PreparationStuck,
			Detail: fmt.Sprintf("It got stuck at %s, so Silkpool stopped it after %d minutes and tries again", step, int(node.PrepareWithin/time.Minute))})
	}
	select {
	case <-result:
		return
	case <-time.After(stuckLogAfter):
	}
	o.log.Warn("a slot's stuck preparation hasn't stopped, so the slot isn't prepared again until it does", "slot", p.n, "step", step)
	<-result
}

// stillStuck fails at once a preparation of slot n asked for while one
// its watchdog stopped still runs, so the slot stays failed, retried on
// its backoff, rather than wait behind it, and reports whether it did.
func (o *OS) stillStuck(n int, report func(node.Event)) bool {
	o.mu.Lock()
	step, stuck := o.stuck[n]
	o.mu.Unlock()
	if !stuck {
		return false
	}
	o.tasks.Go(func() {
		report(node.PrepareFailed{Slot: n, Reason: node.PreparationStuck,
			Detail: fmt.Sprintf("Its last preparation is still stuck at %s, so Silkpool prepares it again once that stops", step)})
	})
	return true
}

var _ slot.Progress = (*preparation)(nil)
