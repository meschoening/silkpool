package agentos

import (
	"context"
	"time"
)

// DefaultDriveSettle is how long the volumes must go without a change
// before the drives are checked, and DefaultDriveSettleMost the longest
// that waits after a change. A drive plugged in arrives as a burst of
// changes, one for each of its volumes and each letter they get, and a
// USB hub's drives come together: the OS checks once for the burst,
// within a few seconds of its start (#513).
const (
	DefaultDriveSettle     = 2 * time.Second
	DefaultDriveSettleMost = 5 * time.Second
)

// WatchDrives watches the machine's volumes, if the OS can
// (Config.WatchDrives), until the OS stops, and calls check once their
// changes have settled after each: the agent's own check of the drives
// (agent.Agent.CheckDrives), which takes the guards off a drive allowed
// for jobs, guards the others, and applies what it found, so an open
// drive's notice is raised and cleared then, not at the next slot's
// preparation (ADR 0027). It checks once as the watch begins, for a
// drive that arrived before it, and changes while it checks lead to one
// check more. Nothing it does stops a runner, listening or running a job.
//
// A watch that can't start is logged, and the drives are looked at as a
// slot is prepared, and with each other exposure check, as without one:
// nothing fails a slot for it. A check that fails is logged once until one succeeds or
// fails otherwise.
func (o *OS) WatchDrives(check func(ctx context.Context) error) {
	if o.c.WatchDrives == nil {
		return
	}
	o.tasks.Go(func() { o.watchDrives(check) })
}

func (o *OS) watchDrives(check func(ctx context.Context) error) {
	changes := make(chan struct{}, 1)
	stop, err := o.c.WatchDrives(func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	})
	if err != nil {
		o.log.Warn("can't watch the drives as they arrive, leave or change, so they're looked at only as a slot is prepared, or with another exposure check", "err", scrubbed(err))
		return
	}
	defer stop()
	// A drive that arrived before the watch began is checked too: no OS
	// tells of an arrival from before.
	select {
	case changes <- struct{}{}:
	default:
	}
	failing := ""
	for {
		select {
		case <-changes:
		case <-o.ctx.Done():
			return
		}
		if !o.settle(changes) {
			return
		}
		err := check(o.ctx)
		switch {
		case o.ctx.Err() != nil:
			return
		case err == nil:
			failing = ""
		case scrubbed(err) != failing:
			failing = scrubbed(err)
			o.log.Warn("couldn't check the drives after a change to them", "err", failing)
		}
	}
}

// settle waits until no change has come through changes for
// DriveSettle, or DriveSettleMost has passed, and reports false if the
// OS stops first.
func (o *OS) settle(changes <-chan struct{}) bool {
	most := time.NewTimer(o.c.DriveSettleMost)
	defer most.Stop()
	quiet := time.NewTimer(o.c.DriveSettle)
	defer quiet.Stop()
	for {
		select {
		case <-changes:
			quiet.Reset(o.c.DriveSettle)
		case <-quiet.C:
			return true
		case <-most.C:
			return true
		case <-o.ctx.Done():
			return false
		}
	}
}
