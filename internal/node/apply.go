package node

import (
	"slices"
	"strings"
	"time"

	"github.com/meschoening/silkpool/internal/availability"
)

// Apply applies e to n at now. It returns the node that results and the
// effects the agent must carry out, in order, ending with a WakeAt if
// the node has something to do later.
//
// Every Apply first lets availability catch up on a resume time that has
// passed. It then records what e reports, and settles each slot against
// what the node wants of it, highest-numbered first: a slot wants a
// runner while the node is On duty and the slot is within the slot
// limit. A runner that isn't wanted is retired DELETE-first, and outside
// Emergency stop and a lost target no listener is signalled before its
// registration is deleted. A command is answered once the node has
// settled, and new outbox entries are delivered while connected.
func (n Node) Apply(e Event, now time.Time) (Node, []Effect) {
	a := &applying{n: &n, now: now, sent: n.Seq}
	if !n.Enrolled && !a.enroll(e) {
		return n, a.effects
	}
	n.Slots = slices.Clone(n.Slots)
	n.Outbox = slices.Clone(n.Outbox)
	n.Notices = slices.Clone(n.Notices)
	a.forget()
	a.prior = n.Availability
	before := n
	// Its slots are the node's own, which the event changes in place:
	// the cache's served set is taken from them now.
	before.Slots = slices.Clone(n.Slots)
	command := a.commanded(e)
	var effects []availability.Effect
	n.Availability, effects = n.Availability.Apply(command, now)
	for _, eff := range effects {
		switch eff := eff.(type) {
		case availability.Refused:
			a.replying.Refused = eff.Reason
		case availability.AutoResumed:
			a.emit(AutoResumed{At: eff.At})
			a.happened(AppliedCommand{Origin: Origin{Surface: AutoResume}, Event: availability.Resume{}})
			n.IntentSet = n.Outbox[len(n.Outbox)-1]
			a.prior.Intent, a.prior.ResumeAt = availability.OnDuty, time.Time{}
		case availability.CancelJobs:
			cancelled := a.emergencyStop()
			if a.replying != nil {
				a.replying.cancelled = cancelled
			}
		}
	}
	if _, empty := command.(availability.EmptyCache); empty && a.replying != nil && a.replying.Refused == nil {
		a.emptyCache()
	}
	installs := n.installs()
	a.record(e)
	a.approvalsDue()
	a.cache(e, before)
	a.settle()
	a.budget(e)
	a.install(installs, e)
	a.reply()
	a.episode()
	a.settleNotices()
	a.deliver()
	a.wipe()
	if at := n.deadline(); !at.IsZero() {
		a.emit(WakeAt{At: at})
	}
	return n, a.effects
}

// applying is one Apply under way.
type applying struct {
	n        *Node
	now      time.Time
	effects  []Effect
	replying *replying
	// sent is the newest outbox entry already sent on this connection.
	sent int64
	// prior is the availability the command under way applies to.
	prior availability.Node
}

func (a *applying) emit(e Effect) { a.effects = append(a.effects, e) }

// slot returns slot number if it's in phase, or nil.
func (a *applying) slot(number int, phase Phase) *Slot {
	for i := range a.n.Slots {
		if s := &a.n.Slots[i]; s.Number == number && s.Phase == phase {
			return s
		}
	}
	return nil
}

// hosting returns the slot hosting runner, or nil.
func (a *applying) hosting(runner string) *Slot {
	for i := range a.n.Slots {
		if s := &a.n.Slots[i]; s.Phase == Hosting && s.Runner.Name == runner {
			return s
		}
	}
	return nil
}

// record records what e reports.
func (a *applying) record(e Event) {
	switch e := e.(type) {
	case HubSettings:
		owner := a.n.Scope.Owner
		a.n.Target, a.n.Scope, a.n.SlotTargets = e.Target, e.Scope, e.SlotTargets
		a.wanted(e.RunnerApp)
		a.authorized(e.Authorized, owner)
	case InstallReady:
		a.installReady(e.Version)
	case InstallFailed:
		a.installFailed(e.Version, e.Reason)
	case Started:
		a.n.Connected, a.n.Machine, a.n.Console, a.n.NoFullDiskAccess = false, e.Machine, e.Console, e.NoFullDiskAccess
		a.foundInstalls(e.Installs)
		a.started(e.Alive)
		a.answersAgain()
	case Connected:
		a.n.Connected, a.sent = true, 0
		a.connected()
	case Disconnected:
		a.n.Connected = false
	case Removed:
		a.n.Connected, a.n.Removal.Heard = false, true
	case Acknowledged:
		a.acknowledged(e.Through)
	case CacheTidied:
		a.cacheTidied(e)
	case StopLostRunners:
		a.stopLost(e.Runners)
	case Console:
		a.n.Console = e.Account
	case FullDiskAccess:
		a.n.NoFullDiskAccess = !e.Granted
	case DesktopLeftovers:
		a.desktopLeftovers(e)
	case SlotWaiting:
		a.waiting(e)
	case Prepared:
		// A preparation outlives a pause, so its result decides the slot
		// and no second one starts beside it.
		s := a.slot(e.Slot, Preparing)
		if s != nil {
			s.Wait = Wait{}
		}
		switch {
		case s == nil:
		case !a.n.wants(*s):
			s.Phase, s.Failure = Free, Failure{}
		case s.Desktop != a.n.desktopOf(s.Number):
			// Desktop jobs were turned on or off as it was prepared: it's
			// prepared again for the mode the node wants now.
			s.Phase = Free
		case a.n.Unlisted:
			s.Phase = Free
			a.unlisted(s)
		case a.n.waits():
			// No slot gets a runner while another waits for every slot to
			// be idle: it's prepared again, and joins the wait (#492).
			s.Phase = Free
		case a.n.Installed == "" && a.n.Discarded:
			// The agent prepared it from the install the node discarded, as
			// it waited for that one, so no runner could start in it. While
			// the node's own install is under way, settling prepares it
			// again, to wait for that one. With none coming, it fails as a
			// slot with no install does.
			s.Phase = Free
			if !a.n.Update.Out {
				a.fail(s, RunnerAppUnavailable, "No runner application is installed yet")
			}
		default:
			s.Phase = Requesting
			a.emit(RequestRunner{Slot: s.Number, Desktop: s.Desktop != ""})
		}
	case PrepareFailed:
		if s := a.slot(e.Slot, Preparing); s != nil {
			s.Phase = Free
			a.fail(s, e.Reason, e.Detail)
		}
	case Granted:
		a.granted(e)
	case GrantFailed:
		if s := a.slot(e.Slot, Requesting); s != nil {
			s.Phase = Free
			a.fail(s, e.Reason, e.Detail)
		}
	case StartFailed:
		if s := a.hosting(e.Runner); s != nil && !s.Runner.Listening {
			a.fail(s, e.Reason, e.Detail)
			a.emit(RetireRunner{Slot: s.Number, Runner: e.Runner})
			a.reset(s)
		}
	case Listening:
		if s := a.hosting(e.Runner); s != nil {
			s.Runner.Listening = true
		}
	case JobStarted:
		if s := a.hosting(e.Runner); s != nil && s.Runner.Job == "" {
			s.Runner.Listening, s.Runner.Job, s.Runner.JobSince = true, e.Job, a.now
			if s.Runner.Retirement == ClosingAfterJob {
				// GitHub's refusal was for this job: no more asking.
				s.Runner.RetireAt, s.Runner.RefusedAt = time.Time{}, time.Time{}
			}
			a.desktopJob(s)
		}
	case WorkerStarted:
		if s := a.hosting(e.Runner); s != nil {
			s.Runner.WorkerUp = true
		}
	case JobCompleted:
		if s := a.hosting(e.Runner); s != nil && s.Runner.Job != "" && s.Runner.Retirement != Cancelling && e.Result.known() {
			s.Runner.Result = e.Result
		}
	case ListenerExited:
		if s := a.hosting(e.Runner); s != nil {
			a.exited(s, e.Code)
			if e.OutOfMemory {
				a.outOfMemory(s, e.Runner)
			}
		}
	case Retired:
		if s := a.hosting(e.Runner); s != nil {
			a.retired(s, e)
		}
	case LogsCopied:
		if s := a.slot(e.Slot, Resetting); s != nil {
			a.jobRecorded(s, e.Run, e.Refused)
		}
	case SlotReset:
		if s := a.slot(e.Slot, Resetting); s != nil {
			s.Phase = Free
			a.jobRecorded(s, Run{}, nil)
		}
	case ResetFailed:
		if s := a.slot(e.Slot, Resetting); s != nil && a.n.Removal.Force {
			s.Phase = Free
			a.jobRecorded(s, Run{}, nil)
			a.emit(NotCleanedUp(e))
		} else if s != nil {
			s.Phase = RetryingReset
			a.fail(s, SlotCantStart, e.Detail)
		}
	case SlotDeleted:
		if s := a.slot(e.Slot, DeletingSlot); s != nil {
			s.Phase, s.Failure = Deleted, Failure{}
		}
	case DeleteFailed:
		if s := a.slot(e.Slot, DeletingSlot); s != nil && a.n.Removal.Force {
			s.Phase = Deleted
			a.emit(NotCleanedUp(e))
		} else if s != nil {
			s.Phase = RetryingDelete
			a.fail(s, SlotCantStart, e.Detail)
		}
	}
}

// authorized keeps the list of authorized users the Hub sent, and has
// the agent write it where the slots' job-started hook reads it when it
// or the account the node's targets belong to, owner before, changes, so
// the file on disk always follows the Hub. The agent hands
// the slots the node's list itself as it starts.
// With no list, the node takes no runners. Once a list comes, a slot that
// waited for one prepares at once.
func (a *applying) authorized(list []string, owner string) {
	unlisted := len(list) == 0
	if unlisted == a.n.Unlisted && slices.Equal(list, a.n.Authorized) && strings.EqualFold(owner, a.n.Scope.Owner) {
		return
	}
	a.n.Authorized, a.n.Unlisted = slices.Clone(list), unlisted
	a.emit(SetAuthorized{Owner: a.n.Scope.Owner, Logins: slices.Clone(list)})
	if a.n.Unlisted {
		return
	}
	for i := range a.n.Slots {
		if s := &a.n.Slots[i]; s.Phase == Free && s.Failure.Detail == NoListDetail {
			s.Failure.RetryAt = a.now
		}
	}
}

// NoListDetail is the detail of a slot that takes no runner because the
// Hub sent the node no list of authorized users (ADR 0021). The reason is
// VersionMismatch, which every Hub reads: an older Hub is the one that
// sends none.
const NoListDetail = "The Hub sent this node no list of authorized GitHub users, so it takes no jobs. Upgrade the Hub, or set the list for this node's GitHub connection in the Hub's Settings."

// unlisted fails s for want of a list of authorized users.
func (a *applying) unlisted(s *Slot) { a.fail(s, VersionMismatch, NoListDetail) }

// fail records a failed attempt in s.
func (a *applying) fail(s *Slot, reason Reason, detail string) {
	f := &s.Failure
	if f.Attempts == 0 {
		f.Since = a.now
	}
	f.Attempts++
	f.Reason, f.Detail = reason, detail
	f.RetryAt = a.now.Add(Backoff(f.Attempts))
}

// reset starts resetting s, whose runner has ended.
func (a *applying) reset(s *Slot) {
	s.Phase, s.Runner = Resetting, Runner{}
	a.emit(ResetSlot{Slot: s.Number})
}

func (a *applying) granted(e Granted) {
	s := a.slot(e.Slot, Requesting)
	if s == nil || !a.n.wants(*s) || a.n.waits() || len(a.n.Authorized) == 0 || s.Desktop != a.n.desktopOf(s.Number) || e.Desktop != (s.Desktop != "") {
		// Never started, the registration can't take a job, so the slot
		// needn't wait for its deletion. The Hub sends its settings before
		// any grant, so a grant with no list means it has none to send. A
		// grant for another mode than the node's now, or with another
		// label than the slot asked for, as from a Hub that doesn't know
		// desktop runners, is never started as the desktop account (ADR
		// 0022). While a slot waits for every slot to be idle, no runner
		// starts: the slot is prepared again, and joins the wait.
		if s != nil {
			s.Phase = Free
			switch {
			case a.n.wants(*s) && len(a.n.Authorized) == 0:
				a.unlisted(s)
			case s.Desktop == a.n.desktopOf(s.Number) && e.Desktop != (s.Desktop != ""):
				a.fail(s, VersionMismatch, "The Hub didn't mint the desktop slot's runner with the desktop label: upgrade the Hub")
			}
		}
		a.emit(RetireRunner{Slot: e.Slot, Runner: e.Runner})
		return
	}
	containers, desktop := a.n.Availability.Cache.Containers, s.Desktop
	s.Phase, s.Runner = Hosting, Runner{Name: e.Runner, Started: a.now, Version: a.n.Installed, Containers: containers, Desktop: desktop, Hooked: true, Agent: a.n.Machine.Agent}
	a.emit(StartListener{Slot: s.Number, Runner: e.Runner, Version: a.n.Installed, Containers: containers, Desktop: desktop})
}

func (a *applying) exited(s *Slot, code int) {
	r := s.Runner
	switch {
	case r.Job != "":
		a.jobEnded(s)
	case code == ExitVersionRefused:
		a.refused(s)
	case r.Retirement == NotRetiring && !r.Late:
		// Nobody asked it to go, and it took no job.
		a.fail(s, RunnerOffline, "")
	}
	a.reset(s)
}

// retired applies the answer to a request to retire s's runner. A 422
// for a runner that has reported no job starts its JobWait, while the
// node asks again, backing off: GitHub answers 422 from the moment it
// assigns a job (#16), but can also refuse a runner that has none
// (#349). A 422 that comes once JobWait has passed stops it. Only
// GitHub's answer through the Hub does, so nothing the agent applies
// before Started, such as its own answer while it has no link, stops a
// runner whose job it hasn't told the node of yet. While the Hub can't
// answer, the runner waits for it, as an idle one being retired does.
func (a *applying) retired(s *Slot, e Retired) {
	r := &s.Runner
	if r.Retirement.signalled() || r.Retirement == ClosingAfterJob && r.Job != "" {
		// It's being stopped, or closes after the job it holds.
		return
	}
	switch {
	case e.Status == 204 || e.Status == 404 && e.TargetVisible:
		r.Retirement, r.RetireAt, r.KillAt = Stopping, time.Time{}, a.now.Add(KillAfter)
		a.emit(Interrupt{Slot: s.Number, Runner: r.Name})
	case e.Status == 422 && r.Job != "":
		r.Retirement, r.RetireAt = ClosingAfterJob, time.Time{}
	case e.Status == 422 && r.Retirement != ClosingAfterJob:
		r.Retirement, r.RefusedAt, r.RetireAttempts = ClosingAfterJob, a.now, 0
		a.askAgain(r)
	case e.Status == 422 && r.RetireAt.IsZero() && !a.now.Before(r.RefusedAt.Add(JobWait)):
		// No job reached it, so GitHub's refusal held none. It's stopped,
		// and the Hub deletes its registration once GitHub lets go.
		a.stop(s, Stopping)
	case (r.Retirement == Retiring || r.Retirement == ClosingAfterJob) && r.RetireAt.IsZero():
		a.askAgain(r)
	}
}

// askAgain schedules r's next request to retire, backing off. One
// refused with no job is asked again at the end of its JobWait at the
// latest.
func (a *applying) askAgain(r *Runner) {
	r.RetireAttempts++
	r.RetireAt = a.now.Add(Backoff(r.RetireAttempts))
	if end := r.RefusedAt.Add(JobWait); r.Retirement == ClosingAfterJob && a.now.Before(end) && end.Before(r.RetireAt) {
		r.RetireAt = end
	}
}

// emergencyStop interrupts every listener not already stopping, and asks
// the Hub to delete every registration. It returns the jobs it cancels,
// in slot order.
func (a *applying) emergencyStop() []CancelledJob {
	var cancelled []CancelledJob
	for i := len(a.n.Slots) - 1; i >= 0; i-- {
		s := &a.n.Slots[i]
		r := &s.Runner
		if s.Phase != Hosting || r.Retirement.signalled() {
			continue
		}
		if r.Job != "" && r.Result == "" {
			cancelled = append(cancelled, CancelledJob{Slot: s.Number, Runner: r.Name, Job: r.Job})
		}
		a.stop(s, Cancelling)
		a.emit(RetireRunner{Slot: s.Number, Runner: r.Name})
	}
	slices.Reverse(cancelled)
	return cancelled
}

// stop stops s's runner gracefully, as retirement: it interrupts the
// listener at once, or, while the runner holds a job whose worker isn't
// up, holds the Interrupt until the worker is up or WorkerWait has
// passed. The kill counts from the Interrupt.
func (a *applying) stop(s *Slot, retirement Retirement) {
	r := &s.Runner
	r.Retirement, r.RetireAt = retirement, time.Time{}
	if r.waitsForWorker() {
		r.InterruptAt, r.KillAt = a.now.Add(WorkerWait), time.Time{}
		return
	}
	a.interrupt(s)
}

// interrupt interrupts s's listener, to be killed after KillAfter.
func (a *applying) interrupt(s *Slot) {
	r := &s.Runner
	r.InterruptAt, r.KillAt = time.Time{}, a.now.Add(KillAfter)
	a.emit(Interrupt{Slot: s.Number, Runner: r.Name})
}

// stopLost interrupts the listeners of runners, whose target is lost,
// busy or not, without asking the Hub to delete their registrations.
func (a *applying) stopLost(runners []string) {
	for i := len(a.n.Slots) - 1; i >= 0; i-- {
		s := &a.n.Slots[i]
		r := &s.Runner
		if s.Phase != Hosting || r.Retirement.signalled() || !slices.Contains(runners, r.Name) {
			continue
		}
		a.stop(s, StoppingLost)
	}
}

// started recovers the slot table after the agent starts: a live runner
// is re-adopted, a dead one frees its slot, and what was under way is
// asked for again.
func (a *applying) started(alive []string) {
	for i := len(a.n.Slots) - 1; i >= 0; i-- {
		s := &a.n.Slots[i]
		r := s.Runner
		switch {
		case s.Phase == Preparing, s.Phase == Requesting:
			// The Hub deletes a registration granted to the agent that
			// went down.
			s.Phase = Free
		case s.Phase == Resetting:
			a.emit(ResetSlot{Slot: s.Number})
		case s.Phase == DeletingSlot:
			a.emit(DeleteSlot{Slot: s.Number})
		case s.Phase != Hosting:
		case !slices.Contains(alive, r.Name):
			if r.Job != "" {
				a.jobEnded(s)
			}
			a.reset(s)
		case r.Retirement == Retiring && r.RetireAt.IsZero():
			a.emit(RetireRunner{Slot: s.Number, Runner: r.Name})
		case r.Retirement == ClosingAfterJob && r.Job == "":
			// Its JobWait starts over, since the agent tells the node of a
			// job the listener took while it was down only after Started,
			// and the node asks again.
			s.Runner.RefusedAt, s.Runner.RetireAt = a.now, time.Time{}
			a.emit(RetireRunner{Slot: s.Number, Runner: r.Name})
		case !r.InterruptAt.IsZero():
			// The stop still holds: the agent reports the worker again if
			// it's up, and the deadline stands.
		case r.Retirement.signalled() && r.KillAt.IsZero():
			a.emit(Kill{Slot: s.Number, Runner: r.Name})
		case r.Retirement.signalled():
			a.emit(Interrupt{Slot: s.Number, Runner: r.Name})
		}
	}
}

// connected makes whatever waits on the Hub due now.
func (a *applying) connected() {
	for i := range a.n.Slots {
		s := &a.n.Slots[i]
		if s.Phase == Free && s.Failure.Reason.offHub() {
			s.Failure.RetryAt = a.now
		}
		r := &s.Runner
		if s.Phase == Hosting && (r.Retirement == Retiring || r.Retirement == ClosingAfterJob && r.Job == "") && !r.RetireAt.IsZero() {
			r.RetireAt = a.now
		}
	}
}

// settle grows the slot table to the slot limit, settles each slot, and
// drops free slots above the limit.
func (a *applying) settle() {
	n := a.n
	limit := n.Availability.SlotLimit
	for len(n.Slots) < limit {
		n.Slots = append(n.Slots, Slot{Number: len(n.Slots) + 1})
	}
	// A wait lasts only while its slot is being prepared.
	for i := range n.Slots {
		if n.Slots[i].Phase != Preparing {
			n.Slots[i].Wait = Wait{}
		}
	}
	for i := len(n.Slots) - 1; i >= 0; i-- {
		a.settleSlot(&n.Slots[i])
	}
	for len(n.Slots) > limit && n.Slots[len(n.Slots)-1].Phase == Free {
		n.Slots = n.Slots[:len(n.Slots)-1]
	}
}

// settleSlot starts whatever s needs next, and works out its grace.
func (a *applying) settleSlot(s *Slot) {
	wanted := a.n.wants(*s)
	switch s.Phase {
	case Free:
		switch {
		case a.n.Removal.Started:
			s.Phase, s.Failure = DeletingSlot, Failure{}
			a.emit(DeleteSlot{Slot: s.Number})
		case !wanted && s.Failure.Reason != SlotExposed:
			s.Failure = Failure{}
		case !wanted:
		case a.n.Unlisted:
			// No list, no runner: it would refuse every job.
			if s.Failure.Detail != NoListDetail {
				a.unlisted(s)
			}
		case a.n.waits() && a.n.desktopOf(s.Number) != "":
			// The desktop slot's preparation, as another account, doesn't
			// join a wait for every slot to be idle: it's prepared once the
			// wait has ended.
		case !a.now.Before(s.Failure.RetryAt):
			s.Phase, s.Desktop = Preparing, a.n.desktopOf(s.Number)
			a.emit(PrepareSlot{Slot: s.Number, Desktop: s.Desktop})
		}
	case RetryingReset:
		if !a.now.Before(s.Failure.RetryAt) {
			s.Phase = Resetting
			a.emit(ResetSlot{Slot: s.Number})
		}
	case RetryingDelete:
		if !a.now.Before(s.Failure.RetryAt) {
			s.Phase = DeletingSlot
			a.emit(DeleteSlot{Slot: s.Number})
		}
	case Hosting:
		a.settleRunner(s, wanted)
	}

	switch {
	case !wanted, s.Wait.For != 0:
		// A wait is expected, and ends by itself: it isn't time without a
		// runner, and never makes the slot Degraded.
		s.RunnerlessSince = time.Time{}
	case s.serving():
		s.RunnerlessSince, s.Failure = time.Time{}, Failure{}
	case s.RunnerlessSince.IsZero():
		s.RunnerlessSince = a.now
	}
	s.Degraded = wanted && s.Failure.Attempts > 0 && !s.RunnerlessSince.IsZero() &&
		!a.now.Before(s.RunnerlessSince.Add(Grace))
}

// settleRunner retires s's runner if it isn't wanted, if it's late and
// due for another attempt, or if it's idle while a slot waits for every
// slot to be idle (#492), or on an install new runners no
// longer start from, or with or without a container engine while new
// runners start otherwise (#380), or with no job-started hook, as an
// older agent started it, or by another version of the agent than the
// one running (#434), or while the node has no list of authorized
// users (ADR 0021), or as another account than new runners of its slot
// run as (ADR 0022); takes it back if it's wanted again;
// and acts on its deadlines.
func (a *applying) settleRunner(s *Slot, wanted bool) {
	r := &s.Runner
	outdated := a.n.outdated(*r) || r.Containers != a.n.Availability.Cache.Containers || a.n.Unlisted || !r.Hooked || r.Agent != a.n.Machine.Agent || r.Desktop != a.n.desktopOf(s.Number) || a.n.waits()
	if r.Retirement == Retiring && !r.RetireAt.IsZero() && wanted && !outdated && (r.Listening || !r.Late) {
		// The Hub didn't answer, and the runner is wanted again: the
		// drain is cancelled.
		r.Retirement, r.RetireAttempts, r.RetireAt = NotRetiring, 0, time.Time{}
	}
	switch r.Retirement {
	case NotRetiring:
		switch {
		case !wanted, r.Late && !r.Listening && !a.now.Before(s.Failure.RetryAt), outdated && r.Job == "":
			r.Retirement, r.RetireAt = Retiring, time.Time{}
			a.emit(RetireRunner{Slot: s.Number, Runner: r.Name})
		case !r.Listening && !r.Late && !a.now.Before(r.Started.Add(OnlineTimeout)):
			r.Late = true
			a.fail(s, RunnerOffline, "")
		}
	case Retiring:
		// While a request is out, only its result decides.
		if !r.RetireAt.IsZero() && !a.now.Before(r.RetireAt) {
			r.RetireAt = time.Time{}
			a.emit(RetireRunner{Slot: s.Number, Runner: r.Name})
		}
	case ClosingAfterJob:
		// Until it reports a job, it's asked for again at RetireAt.
		if r.Job == "" && !r.RetireAt.IsZero() && !a.now.Before(r.RetireAt) {
			r.RetireAt = time.Time{}
			a.emit(RetireRunner{Slot: s.Number, Runner: r.Name})
		}
	case Stopping, Cancelling, StoppingLost:
		if !r.InterruptAt.IsZero() && (!r.waitsForWorker() || !a.now.Before(r.InterruptAt)) {
			a.interrupt(s)
		} else if !r.KillAt.IsZero() && !a.now.Before(r.KillAt) {
			r.KillAt = time.Time{}
			a.emit(Kill{Slot: s.Number, Runner: r.Name})
		}
	}
}
