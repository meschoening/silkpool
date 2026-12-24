// Package registration is the pure core of the Hub's registration
// records: every runner the Hub mints, from before GitHub registers it
// until its registration is gone. The decisions behind it are in "Define
// node states and the drain/retirement contract"
// and the runner-names section of "Define the registration scope model
// and labels".
//
// It's the Hub's half of the pure core, beside the agent's half in
// package node. Everything here is a function of (records, event, now).
// The Hub applies an event for everything it learns from its nodes and
// from GitHub, saves the Records that come back, and only then carries
// out the effects, so no JIT config leaves the Hub before its record is
// saved. Nothing reads the clock, sleeps or does I/O, and randomness
// comes in with the events that need it.
package registration

import (
	"fmt"
	"time"

	"github.com/meschoening/silkpool/internal/node"
)

// Records are the Hub's records of the runners it minted, plus what
// minting needs to know of each node's connection. The zero Records hold
// nothing and no node is connected.
type Records struct {
	// Runners are in the order they were requested. Each name is unique,
	// ignoring case.
	Runners []Record
	// Connected holds each node that's connected, by node ID.
	Connected map[string]Connection
	// Slots is what the Hub remembers of each slot of its nodes beyond the
	// runners it holds records of, which it chooses the slot's next target
	// by (ADR 0028).
	Slots map[SlotKey]Slot
	// Mints holds each target whose latest mint GitHub refused or failed,
	// by the Hub's key for it: it backs off by itself, so its failures
	// keep no slot from another target.
	Mints map[string]Backoff
}

// A SlotKey names one slot: its node's ID, and its number.
type SlotKey struct {
	Node string
	Slot int
}

// A Slot is what the Hub remembers of one slot.
type Slot struct {
	// Listened is the target of the last runner a report of the node
	// showed listening or holding a job there, where the slot stays while
	// no job waits elsewhere.
	Listened string
	// Failed reports that GitHub refused or failed the slot's latest mint:
	// it goes to a target whose mints don't fail next, if there's one.
	Failed bool
	// Wanted reports that the node's latest report, on its connection
	// now, has it On duty with the slot within its slot limit, and Since
	// is when, while Wanted, the slot was last left with no runner in
	// service, or zero while it has one.
	Wanted bool
	Since  time.Time
}

// A Backoff is a target's run of failed mints: how many, and the
// earliest time to try again.
type Backoff struct {
	Failed  int
	RetryAt time.Time
}

// A Connection is a node's connection to the Hub, as minting sees it.
type Connection struct {
	// Reconciled reports that the start-up reconcile has begun, which is
	// when the Hub starts minting for the node.
	Reconciled bool
	// Removing reports that the node is being removed, so the Hub mints
	// nothing more for it. It lasts while the node is connected: once
	// it isn't, it's tombstoned and never connects again.
	Removing bool
}

// A Record is the Hub's record of one runner it minted.
type Record struct {
	// Name is `<node>-<slot>-<4 random characters>`, where node is the
	// node's name when the runner was requested.
	Name string
	// Node is the ID of the node it was minted for, and Slot its slot.
	Node string
	Slot int
	// Target is the target it registers in, as the Hub keys it.
	Target string
	// Desktop reports that it's for a node's desktop slot, so it carries
	// the desktop label in place of the pool label (ADR 0022).
	Desktop bool
	// ID is GitHub's id for the registration, or 0 until the Hub has it.
	ID    int64
	Phase Phase
	// Lost reports that its target is lost, so the Hub can no longer
	// delete it. It's dropped once its node no longer hosts it, and until
	// then it's named in the Hub's "removed" answer to the node, which
	// stops it itself.
	Lost bool
	// TargetRefused reports that its target was refused: it may serve a
	// public repository. The Hub treats it as a lost target's: it sends
	// no DELETE of its own for it, never looks for a stranded job on it,
	// and has its node stop it, busy or not. Lost and TargetRefused are
	// marked apart, so the history and the logs keep why.
	TargetRefused bool
	// Revive is the phase a stale record goes back to if its target is
	// lost or refused: for one that went stale because its node is being removed,
	// which a tombstone still is, the phase it would have now, Delivering
	// or Live, since its node may still host it. A lost target then keeps
	// it until its node's report shows it gone. For every other stale
	// record it's Waiting, and a lost target drops it.
	Revive Phase
	// Retiring reports that the Hub is retiring it: after an edit to its
	// node's labels, once its node no longer serves its target, or since
	// its slot moves to another (Move).
	Retiring bool
	// ListeningSince is when a report of its node first showed it
	// listening, and JobSince when one first showed it holding a job, by
	// the Hub's clock, or zero.
	ListeningSince, JobSince time.Time
	// Deleting reports that a DELETE is out, and Relay that the node
	// asked for it and waits for the result.
	Deleting, Relay bool
	// Attempts counts the Hub's own failed DELETEs, and RetryAt is when
	// to try again, or zero if no retry is due.
	Attempts int
	RetryAt  time.Time

	// The backstop for a stranded job (ADR 0024). GoneAt is when its
	// node's own report first showed it gone, on the node's connection
	// now, or zero. Only a report sets it: one that no longer lists the
	// runner as hosted, though an earlier one did (Hosted) or its grant
	// can no longer arrive (EarlierLink), with its slot no longer
	// resetting, while the record is stale. A report that lists it again,
	// and the node's disconnecting, clear it, so the Hub never cancels on
	// a time it restored from its store alone.
	GoneAt time.Time
	// Hosted reports that a report of its node has listed it as hosted.
	// A report that doesn't list a runner the node never hosted, as one
	// sent before its grant arrived, shows nothing gone.
	Hosted bool
	// EarlierLink reports that the record dates from before its node's
	// connection now: the node has disconnected, or the Hub restarted,
	// since it was made. A grant is sent only on the connection it was
	// asked for on, and each side drops what comes on one that has
	// ended, so its grant either reached the node before that connection
	// ended or never will. A report on a later connection that doesn't
	// list it shows it gone, though none ever listed it. The Hub doesn't
	// save it: every Connected sets it on its node's records, before any
	// report on that connection counts.
	EarlierLink bool
	// Refused reports that GitHub refused its latest DELETE (422): it
	// counts the runner busy. RefusedAt is when it last did.
	Refused   bool
	RefusedAt time.Time
	// Stranding is how far the Hub is with its stranded job: Run is the
	// job's run and Job its ID, once found. No DELETE is sent while the
	// cancel is out, so a 204 can't drop the record before the Hub knows
	// whether it cancelled the run.
	Stranding Stranding
	Run       node.Run
	Job       int64
	// Repository is Run's repository as GitHub names it, owner/name,
	// which the cancel's requests use: Run's is scrubbed (package
	// secret), for showing. It isn't stored, and needn't be: a Hub start
	// has every job that isn't Settled looked for afresh, as a node's
	// disconnecting has a Found one, so no cancel names a repository
	// restored from the store.
	Repository string
	// Checks counts the failed lookups and cancels of the job, and
	// CheckAt is when to try again, or zero if no retry is due.
	Checks  int
	CheckAt time.Time
}

// InService reports whether rec's runner is one its slot has, or is about
// to have: requested or live, and neither being retired nor stopped with
// its target.
func (rec Record) InService() bool {
	switch rec.Phase {
	case Waiting, Minting, Delivering, Live:
		return !rec.Retiring && !rec.stopped()
	}
	return false
}

// StrandedAfter is how long a stale record's runner must have been gone,
// by its node's own report, before the Hub cancels the run of a job
// GitHub still shows in progress on it (ADR 0024).
const StrandedAfter = 2 * time.Minute

// A Stranding is how far the Hub is with a stranded job: a job GitHub
// still shows in progress on a runner its node no longer hosts (ADR
// 0024).
type Stranding int

const (
	// NotStranded is nothing under way: the Hub looks for the job once
	// every condition of the evidence rule holds.
	NotStranded Stranding = iota
	// Finding has asked GitHub for the job in progress on the runner.
	Finding
	// Found has the job, and cancels its run once no DELETE is out, if
	// the evidence rule still holds.
	Found
	// Cancelling has asked GitHub to cancel the job's run, after a fresh
	// read of the job.
	Cancelling
	// Settled is done: the Hub cancelled the run, GitHub had already
	// completed it, or it refused the Hub the cancel. The Hub never
	// cancels for the record again.
	Settled
)

func (s Stranding) String() string {
	switch s {
	case NotStranded:
		return "not stranded"
	case Finding:
		return "finding"
	case Found:
		return "found"
	case Cancelling:
		return "cancelling"
	case Settled:
		return "settled"
	}
	return fmt.Sprintf("Stranding(%d)", int(s))
}

// A Phase is how far the Hub is with a runner.
type Phase int

const (
	// Waiting is requested, and waits for its node's start-up reconcile
	// before it's minted.
	Waiting Phase = iota
	// Minting has asked GitHub for its JIT config.
	Minting
	// Abandoned was minting when the connection that asked for it ended,
	// so it's deleted, not granted, once GitHub answers.
	Abandoned
	// Delivering has been granted to its node, and is on its way: the
	// node hasn't reported it yet, on the connection it was granted on.
	Delivering
	// Live is in its node's latest report, or was granted on a connection
	// that has since ended. Either way the node's next report decides.
	Live
	// Stale is a registration whose node no longer hosts it, or whose
	// node is being removed. The Hub deletes it, retrying until GitHub
	// answers 204, or 404 while the Hub can see the target. One with no
	// ID waits for the periodic comparison to find it by name.
	Stale

	// dropped is a record on its way out of Records at the end of Apply.
	dropped Phase = -1
)

func (p Phase) String() string {
	switch p {
	case Waiting:
		return "waiting"
	case Minting:
		return "minting"
	case Abandoned:
		return "abandoned"
	case Delivering:
		return "delivering"
	case Live:
		return "live"
	case Stale:
		return "stale"
	}
	return fmt.Sprintf("Phase(%d)", int(p))
}
