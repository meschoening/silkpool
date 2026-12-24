// Package node is the pure core of a node: its availability, its slots
// and the runners they host, and the state they add up to, with the
// commands it applies, its outbox to the Hub, its notices, and its
// enrollment and removal. The decisions behind it are in "Define node states and the
// drain/retirement contract";
// for resets and the exposure check, "Choose the isolation models
// Silkpool supports";
// for commands, the outbox, enrollment, the Hub's identity and removal,
// "Define node enrollment, removal, identity and Hub-agent transport";
// for node names and checking the zone before enrolling, "Define what
// the Hub and the agent persist";
// for the runner application, "Define how the agent installs, verifies
// and updates the runner application"; and for what
// the node records for the Hub's history, and its notices, "Define
// Silkpool's events, audit trail, notices and redaction",
// recorded as ADR 0012.
//
// Everything here is a function of (node, event, now), like package
// availability, which it builds on. The agent applies an event for
// everything it learns, carries out the effects that come back, and
// applies a Tick at each WakeAt. Nothing reads the clock, sleeps or does
// I/O.
package node

import (
	"fmt"
	"slices"
	"time"

	"github.com/meschoening/silkpool/internal/availability"
)

// The node's timings.
const (
	// Grace is how long a wanted slot may go without a runner, while
	// getting one fails, before the node is Degraded.
	Grace = 60 * time.Second
	// OnlineTimeout is how long a started listener has to start
	// listening before its slot counts as failing with RunnerOffline.
	OnlineTimeout = 60 * time.Second
	// KillAfter is how long an interrupted listener has to exit before
	// it's killed.
	KillAfter = 30 * time.Second
	// WorkerWait is the longest a graceful stop of a runner holding a job
	// waits for the job's worker before it interrupts the listener anyway.
	// A listener interrupted before its worker is up drops the job without
	// anyone reporting it.
	WorkerWait = 5 * time.Second
	// JobWait is how long a runner GitHub refused to delete (422), which
	// has reported no job, has for one to start before the node stops its
	// listener anyway. A job GitHub assigns reaches a live listener within
	// seconds (#16), but GitHub can refuse a runner with no job for half
	// an hour (#349). The Hub deletes the registration once GitHub lets go.
	JobWait = 2 * time.Minute
	// FirstRetry and MaxRetry bound the wait between attempts, which
	// doubles from FirstRetry up to MaxRetry.
	FirstRetry = 5 * time.Second
	MaxRetry   = 5 * time.Minute
	// PrepareWithin is how long a slot's preparation may spend working,
	// outside a wait for every slot to be idle (Wait), before the agent
	// stops it and fails it with PreparationStuck (#492).
	PrepareWithin = 15 * time.Minute
)

// A Node is one node as its agent sees it. The agent owns and persists
// it; the Hub's copy is a mirror of its reports. The zero Node isn't
// enrolled: Apply refuses its commands but Enroll, and ignores everything
// else but the Hub's answer to it.
type Node struct {
	Enrolled     bool
	Availability availability.Node
	// Machine is what the node knows of its machine, as the agent last
	// told it.
	Machine Machine
	// InForce is the budget the slots are held to, which the agent last
	// applied. It differs from Availability.Budget only while a lowered
	// memory budget is pending: its memory is then the one still in force.
	InForce availability.Budget
	// Cache is what the node knows of its cache folder, beside the
	// setting in Availability.Cache.
	Cache Cache
	// Console is who the agent last said is signed in at the machine's
	// console, or empty for nobody: the desktop slot is wanted only
	// while it's the account desktop jobs run as.
	Console string
	// NoFullDiskAccess reports that the agent last said it hasn't Full
	// Disk Access, on a Mac (FullDiskAccess). It's false elsewhere, and
	// while the agent can't tell. It isn't stored: every Started brings
	// it, and the Hub has the notice it raises.
	NoFullDiskAccess bool
	// Drives is what the latest exposure check found on the drives other
	// than the system drive (Drives), which its notices show.
	Drives Drives
	// Slots are in order, numbered from 1: one for each slot up to the
	// slot limit, plus any above it still occupied.
	Slots []Slot
	// Targets are the targets the node serves, a Hub-owned setting: every
	// target the Hub holds, in the order of its list, but those the node
	// excludes, which Excluded names. Any slot runs jobs for any of them:
	// the Hub chooses the target of each runner it grants. A node with no
	// Targets, as one that excludes them all, wants no runners.
	Targets  []Target
	Excluded []string
	// RunnerApp is the runner application the Hub wants the node to run,
	// a Hub-owned setting, or zero until the Hub has sent one. It isn't
	// stored: it arrives in HubSettings on every connection.
	RunnerApp RunnerApp
	// Authorized are the lists of authorized users (ADR 0021), a Hub-owned
	// setting from the latest HubSettings: one for each account whose
	// targets the node serves, but an account the Hub has no list for,
	// whose targets the node takes no runners in. The Hub sends them on
	// every connection, before it grants any runner, and the node has the
	// agent write them where the slots' hook reads them whenever they
	// change. The agent hands them to the slots as it starts.
	Authorized []AuthorizedList
	// OlderHub reports that the latest HubSettings came from a Hub from
	// before nodes shared its targets (ADR 0028), which can't say which
	// target a runner is in. The node then keeps the targets and lists it
	// has, takes no runners, and retires its idle ones.
	OlderHub bool
	// Installed is the version of the verified install new runners start
	// from, or empty while the node has none. Installs are directories,
	// not stored: Started brings the ones the agent finds.
	Installed string
	// Discarded reports that the agent reported an install ready that
	// the node didn't keep, because the Hub had moved on, while it had
	// none: until it has one, the agent may prepare a slot from that one,
	// and no runner could start in it.
	Discarded bool
	// Update is the install of RunnerApp under way, while it isn't the
	// one Installed.
	Update Update
	// DegradedSince is when the node's Degraded episode began, while it's
	// Degraded, or zero.
	DegradedSince time.Time
	// Connected reports that the agent holds a live, authenticated
	// connection to the Hub.
	Connected bool
	Removal   Removal
	// Notices are the node's notices, oldest first.
	Notices []Notice
	// Replies are the replies to the commands of the last KeepReplies,
	// oldest first.
	Replies []Reply
	// Outbox holds the entries the Hub hasn't stored yet, oldest first,
	// and Seq is the newest entry's sequence number.
	Outbox []Entry
	Seq    int64
	// IntentSet is the outbox entry of the applied command that last
	// changed the intent, or Emergency stop, or the auto-resume that
	// ended a pause. It's kept after the Hub stores the entry, so every
	// surface can say who set the intent and when. It's zero until a
	// command changes the intent after enrollment.
	IntentSet Entry
	// RemoteDesktopOn is the outbox entry of the applied command that
	// last turned desktop jobs on, from off, from anywhere but the node
	// itself, such as the dashboard (ADR 0026). The tray posts a
	// notification of it. It's kept, through an off from anywhere else,
	// until a desktop command at the node itself, and is zero otherwise.
	RemoteDesktopOn Entry
}

// New returns a newly enrolled node: Paused indefinitely, as
// availability.New makes it, with one free slot.
func New(zone *time.Location) (Node, error) {
	a, err := availability.New(zone)
	if err != nil {
		return Node{}, err
	}
	return Node{Enrolled: true, Availability: a, Slots: []Slot{{Number: 1}}}, nil
}

// Removal is how far the node's removal has gone. The zero Removal is
// none.
type Removal struct {
	// Started reports that the removal has started, which can't be
	// undone.
	Started bool
	// Force reports a forced removal, which wipes without the Hub.
	Force bool
	// Heard reports that the Hub answered a connection with "removed".
	Heard bool
}

// A Slot is a numbered position on a node that hosts at most one runner
// at a time.
type Slot struct {
	Number int
	Phase  Phase
	// Runner is the runner the slot hosts, while Hosting.
	Runner Runner
	// Failure is why the slot is failing to get a runner, or to reset.
	// It lasts until the slot has a runner, or is free and unwanted. An
	// exposure check hit lasts while the slot is unwanted too, so a paused
	// node shows it before it resumes, until a check passes.
	Failure Failure
	// Recheck is the exposure checks the node asks for while such a hit
	// lasts (#508).
	Recheck Recheck
	// RunnerlessSince is when the slot, wanted, last went without a
	// runner listening or holding a job. It's zero while the slot has one
	// or isn't wanted.
	RunnerlessSince time.Time
	// Degraded reports that the slot has been without a runner for
	// longer than Grace, while getting one failed.
	Degraded bool
	// Desktop is the account the slot was last prepared for, and its
	// runner requested for, as the desktop slot, or empty for the service
	// account (ADR 0022). A preparation or a grant for another mode than
	// the node's now is undone.
	Desktop string
	// Ended is the job the slot's last runner held when it ended, kept
	// until the slot's reset copies the runner's logs and the node records
	// it, or zero.
	Ended Job
	// EndedScope is what the target of the runner that held Ended covers.
	EndedScope Scope
	// Wait is the slot's wait for every slot to be idle, while it's
	// Preparing, or zero (#492). A waiting slot isn't runnerless: it has
	// no RunnerlessSince and is never Degraded.
	Wait Wait
}

// A Phase is what's under way in a slot.
type Phase int

const (
	// Free holds nothing and has been reset.
	Free Phase = iota
	// Preparing is checking the slot before it gets a runner. It doesn't
	// hold up Drained.
	Preparing
	// Requesting has asked the Hub for a runner: a registration in
	// flight.
	Requesting
	// Hosting holds a runner.
	Hosting
	// Resetting is resetting the slot after its runner ended.
	Resetting
	// RetryingReset failed to reset the slot, and tries again at
	// Failure.RetryAt.
	RetryingReset
	// DeletingSlot is deleting what the slot keeps on the machine, such
	// as its folder, after its reset, because the node is being removed.
	// The machine's service account stays: removing the node never
	// deletes it (ADR 0007).
	DeletingSlot
	// RetryingDelete failed to delete what the slot keeps, and tries
	// again at Failure.RetryAt.
	RetryingDelete
	// Deleted has had what it keeps deleted, and is gone with the node.
	Deleted
)

func (p Phase) String() string {
	switch p {
	case Free:
		return "free"
	case Preparing:
		return "preparing"
	case Requesting:
		return "requesting"
	case Hosting:
		return "hosting"
	case Resetting:
		return "resetting"
	case RetryingReset:
		return "retrying reset"
	case DeletingSlot:
		return "deleting slot"
	case RetryingDelete:
		return "retrying delete"
	case Deleted:
		return "deleted"
	}
	return fmt.Sprintf("Phase(%d)", int(p))
}

// occupied reports whether s holds up Drained.
func (s Slot) occupied() bool {
	return s.Phase != Free && s.Phase != Preparing && s.Phase != Deleted
}

// serving reports whether s has a runner listening for a job or holding
// one.
func (s Slot) serving() bool {
	r := s.Runner
	return s.Phase == Hosting && (r.Listening || r.Job != "") && !r.Retirement.signalled()
}

// A Runner is one single-job registration minted by the Hub, with the
// listener process that serves it.
type Runner struct {
	Name string
	// Target is the target it's registered in, which the Hub chose, and
	// Scope what that target covers, as the node's settings had it when
	// the runner started: its job gets the target's cache folder, and
	// keeps its run only if the target covers the run's repository.
	Target string
	Scope  Scope
	// Started is when the agent was asked to start its listener.
	Started time.Time
	// Listening reports that the listener has connected and is listening
	// for a job.
	Listening bool
	// Late reports that it didn't start listening within OnlineTimeout.
	// A late runner is retired, DELETE-first, at the slot's next retry,
	// unless it starts listening first.
	Late bool
	// Job names the job it holds, if any, and JobSince is when the node
	// heard of it.
	Job      string
	JobSince time.Time
	// Result is GitHub's result for the job, once the listener reports
	// that it completed.
	Result Result
	// WorkerUp reports that the worker of its job is up.
	WorkerUp bool
	// Version is the version of the install its listener started from.
	Version string
	// Containers reports that it started while the node's cache had
	// containers on, with a container engine of its own (#380).
	Containers bool
	// Desktop is the account it runs as, in that account's own session,
	// as the desktop slot's runner, or empty for the service account
	// (ADR 0022). Approval is where its desktop job's approval stands,
	// and ApprovalDue when a job still waiting is denied.
	Desktop     string
	Approval    Approval
	ApprovalDue time.Time
	// Hooked reports that its listener started with the job-started hook
	// that refuses unauthorized users' jobs (ADR 0021), as every runner
	// this version starts does. One an older agent started, which a
	// restarted agent finds alive, isn't: it's retired while idle.
	Hooked bool
	// Agent is the version of the agent that started its listener, empty
	// from an agent that didn't record it. One another version started,
	// which an upgraded agent finds alive, is retired while idle, so that
	// every runner is set up as the running agent sets it up (#434).
	Agent      string
	Retirement Retirement
	// RetireAttempts counts unanswered or refused requests to retire it,
	// and RetireAt is when to ask again, or zero while a request is out.
	RetireAttempts int
	RetireAt       time.Time
	// RefusedAt is when GitHub refused to delete it (422) while it had
	// reported no job, from which it has JobWait for one to start, or
	// zero.
	RefusedAt time.Time
	// KillAt is when to kill an interrupted listener, or zero once it's
	// been killed, or while its stop is held.
	KillAt time.Time
	// InterruptAt is when a stop held for the job's worker interrupts the
	// listener anyway, or zero while no stop is held.
	InterruptAt time.Time
}

// waitsForWorker reports whether a graceful stop of r holds its
// Interrupt: r holds a job that hasn't completed, whose worker isn't up
// yet.
func (r Runner) waitsForWorker() bool {
	return r.Job != "" && r.Result == "" && !r.WorkerUp
}

// Retirement is how far a runner is in being taken out of service.
type Retirement int

const (
	// NotRetiring is in service.
	NotRetiring Retirement = iota
	// Retiring has asked the Hub to delete its registration.
	Retiring
	// ClosingAfterJob was refused deletion (422) because it has, or is
	// about to get, its one job. Once it reports the job, it's left alone
	// until it exits. Until then the node asks again, backing off, and at
	// the end of its JobWait, counted from the first refusal, and stops it
	// as Stopping if GitHub refuses again then: GitHub can refuse a runner
	// that has none (#349).
	ClosingAfterJob
	// Stopping had its registration deleted, so it can never get a job,
	// or was refused deletion for JobWait without a job starting, and its
	// listener has been interrupted. The Hub deletes a registration that's
	// left once the node no longer hosts it, retrying until GitHub lets
	// go.
	Stopping
	// Cancelling had its listener interrupted by Emergency stop, job and
	// all.
	Cancelling
	// StoppingLost had its listener interrupted, job and all, because
	// its target is lost and the Hub can't delete its registration.
	StoppingLost
)

// signalled reports whether r's listener is being stopped gracefully:
// interrupted, to be killed at KillAt, or, while the stop is held for
// its job's worker, to be interrupted by InterruptAt.
func (r Retirement) signalled() bool {
	return r == Stopping || r == Cancelling || r == StoppingLost
}

// A Reason is why a slot is failing to get a runner. Each String is the
// title the node shows.
type Reason int

const (
	// HubUnreachable couldn't get a registration from the Hub.
	HubUnreachable Reason = iota + 1
	// GitHubRefused: the App isn't installed on the target, lacks a
	// permission, or the target isn't allowed.
	GitHubRefused
	// GitHubUnavailable: API errors or rate limiting, as the Hub sees
	// them.
	GitHubUnavailable
	// RunnerOffline: the listener exited, or didn't connect.
	RunnerOffline
	// RunnerAppUnavailable: the runner application is missing or failed
	// verification, or GitHub no longer accepts its version.
	RunnerAppUnavailable
	// SlotCantStart: the slot's isolation context failed, or its reset
	// did.
	SlotCantStart
	// SlotExposed: the exposure check found something outside the slot
	// that it can open.
	SlotExposed
	// VersionMismatch: the Hub refused the agent's protocol version.
	VersionMismatch
	// HubIdentityChanged: the Hub presented a key other than the one the
	// node pinned.
	HubIdentityChanged
	// WrongNodeKey: the Hub refused the agent's connection because it
	// holds a different node key for the node, as for a machine whose
	// state was restored or copied with a key of its own. Node keys don't
	// rotate, so the Detail names the fix: remove the node and enroll the
	// machine again.
	WrongNodeKey
	// SmartAppControlOn: Windows' Smart App Control is on, which blocks
	// GitHub's unsigned runner application, so the agent starts no
	// runner while it is (ADR 0013).
	SmartAppControlOn
	// NoFullDiskAccess: the Mac's agent hasn't Full Disk Access, without
	// which macOS refuses its clean what jobs leave in the service
	// account's /var/folders folders, so the agent starts no runner while
	// it hasn't (#306).
	NoFullDiskAccess
	// PreparationStuck: a step of the slot's preparation worked for
	// PrepareWithin without finishing, so the agent stopped it. The
	// Detail names the step (#492).
	PreparationStuck
)

func (r Reason) String() string {
	switch r {
	case HubUnreachable:
		return "Hub unreachable"
	case GitHubRefused:
		return "GitHub refused the registration"
	case GitHubUnavailable:
		return "GitHub unavailable"
	case RunnerOffline:
		return "Runner didn't come online"
	case RunnerAppUnavailable:
		return "Runner application unavailable"
	case SlotCantStart:
		return "Slot can't start"
	case SlotExposed:
		return "Slot can see files outside its own"
	case VersionMismatch:
		return "Agent and Hub versions don't match"
	case HubIdentityChanged:
		return "Hub identity changed"
	case WrongNodeKey:
		return "Hub holds a different key for this node"
	case SmartAppControlOn:
		return "Smart App Control is on"
	case NoFullDiskAccess:
		return "Silkpool needs Full Disk Access"
	case PreparationStuck:
		return "Slot's preparation got stuck"
	}
	return fmt.Sprintf("Reason(%d)", int(r))
}

// offHub reports whether r means the slot's request never reached the
// Hub: the Hub couldn't be reached, or it refused the agent's connection.
func (r Reason) offHub() bool {
	return r == HubUnreachable || r == VersionMismatch || r == HubIdentityChanged || r == WrongNodeKey
}

// A Failure is a slot's run of failed attempts. The zero Failure is
// none.
type Failure struct {
	Reason Reason
	// Detail is the plain detail of the latest failure. For SlotExposed
	// it names the path and the fix, and for WrongNodeKey the fix.
	Detail   string
	Attempts int
	// Since is when the first attempt failed.
	Since time.Time
	// RetryAt is the earliest time of the next attempt.
	RetryAt time.Time
}

// Backoff is the wait after the attempts-th failed attempt: it doubles
// from FirstRetry up to MaxRetry. The Hub retries stale registrations on
// the same backoff.
func Backoff(attempts int) time.Duration {
	d := FirstRetry
	for i := 1; i < attempts && d < MaxRetry; i++ {
		d *= 2
	}
	return min(d, MaxRetry)
}

// A State is what a node is observed doing.
type State int

const (
	// Drained: paused, and every slot is free.
	Drained State = iota
	// Draining: paused, and a slot is still occupied.
	Draining
	// Starting: On duty, and no runner is listening or busy yet.
	Starting
	// Available: On duty, with a runner listening and none busy.
	Available
	// Busy: On duty, with a runner holding a job.
	Busy
	// Degraded: On duty, with a slot past its grace without a runner
	// because getting one failed.
	Degraded
)

func (s State) String() string {
	switch s {
	case Drained:
		return "Drained"
	case Draining:
		return "Draining"
	case Starting:
		return "Starting"
	case Available:
		return "Available"
	case Busy:
		return "Busy"
	case Degraded:
		return "Degraded"
	}
	return fmt.Sprintf("State(%d)", int(s))
}

// State returns the node's state. While On duty the first match wins:
// Degraded, Busy, Available, then Starting. While paused it's Draining
// until every slot is free, then Drained.
func (n Node) State() State {
	if n.Availability.Intent != availability.OnDuty {
		if slices.ContainsFunc(n.Slots, Slot.occupied) {
			return Draining
		}
		return Drained
	}
	state := Starting
	for _, s := range n.Slots {
		switch {
		case s.Degraded:
			return Degraded
		case !s.serving():
		case s.Runner.Job != "":
			state = Busy
		case state == Starting:
			state = Available
		}
	}
	return state
}

// DegradedSlots returns the slots that make the node Degraded, the one
// failing longest first. The node shows that one's reason and lists the
// others in its details.
func (n Node) DegradedSlots() []Slot {
	var degraded []Slot
	for _, s := range n.Slots {
		if s.Degraded {
			degraded = append(degraded, s)
		}
	}
	slices.SortStableFunc(degraded, func(a, b Slot) int {
		return a.Failure.Since.Compare(b.Failure.Since)
	})
	return degraded
}

// wants reports whether n wants s to have a runner. A node that serves
// no target wants none, but one that hasn't heard which it serves, as its
// Hub is an older one, shows that on its slots.
func (n Node) wants(s Slot) bool {
	if len(n.Targets) == 0 && !n.OlderHub {
		return false
	}
	if d := n.desktopOf(s.Number); d != "" && !n.signedIn(d) {
		return false
	}
	return n.Availability.Intent == availability.OnDuty && s.Number <= n.Availability.SlotLimit
}

// deadline returns the earliest time at which n has something to do, or
// zero if there's none.
func (n Node) deadline() time.Time {
	var times []time.Time
	if n.Availability.Intent == availability.Paused {
		times = append(times, n.Availability.ResumeAt)
	}
	if u := n.Update; !u.Out && u.Attempts > 0 && u.Version == n.RunnerApp.Version && u.Version != n.Installed && !n.Removal.Started {
		times = append(times, u.RetryAt)
	}
	for _, s := range n.Slots {
		wanted, r := n.wants(s), s.Runner
		switch {
		case s.Phase == Free && wanted && n.unserved() != "":
			// It waits for the Hub's settings, not a time.
		case s.Phase == Free && wanted && n.waits() && n.desktopOf(s.Number) != "":
			// It waits for the wait to end, not a time.
		case n.rechecked(s):
			times = append(times, s.recheckAt())
		case s.Phase == Free && wanted, s.Phase == RetryingReset, s.Phase == RetryingDelete:
			times = append(times, s.Failure.RetryAt)
		case s.Phase != Hosting:
		case r.Retirement == NotRetiring && wanted && !r.Listening && !r.Late:
			times = append(times, r.Started.Add(OnlineTimeout))
		case r.Retirement == NotRetiring && wanted && !r.Listening:
			times = append(times, s.Failure.RetryAt)
		case r.Retirement == Retiring, r.Retirement == ClosingAfterJob && r.Job == "":
			times = append(times, r.RetireAt)
		case r.Retirement.signalled():
			times = append(times, r.InterruptAt, r.KillAt)
		}
		if wanted && s.Failure.Attempts > 0 && !s.Degraded && !s.RunnerlessSince.IsZero() {
			times = append(times, s.RunnerlessSince.Add(Grace))
		}
		if s.Phase == Hosting && r.Approval == Waiting {
			times = append(times, r.ApprovalDue)
		}
	}
	times = slices.DeleteFunc(times, time.Time.IsZero)
	if len(times) == 0 {
		return time.Time{}
	}
	return slices.MinFunc(times, time.Time.Compare)
}
