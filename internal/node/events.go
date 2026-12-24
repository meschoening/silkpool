package node

import (
	"time"

	"github.com/meschoening/silkpool/internal/availability"
)

// An Event is something the agent learns: a command, the clock moving
// on, its own start, a message from the Hub, or news of a slot or a
// runner. Events about a slot or a runner that no longer match what's
// under way are ignored.
type Event interface{ event() }

// Command is a command from any origin: an availability event other
// than Tick, applied under that package's rules and the node's own. The
// node applies commands one at a time, in the order they arrive, and
// answers each with a Reply once the node that results is saved.
type Command struct {
	// ID is set where the command starts, and makes it idempotent: a
	// duplicate within KeepReplies gets the original reply and changes
	// nothing. Any base revision is the event's own.
	ID     string
	Origin Origin
	Event  availability.Event
	// Local reports that it came through the node's own control channel,
	// from its tray or its CLI, rather than from the Hub. Only the
	// control channel sets it, and the Hub can't send it, whatever origin
	// it names: turning desktop jobs on needs it (ADR 0022).
	Local bool
}

// Remove starts the node's removal, which can't be undone: the node is
// Paused indefinitely, every command but Emergency stop is refused, and
// once every slot is reset and deleted, the node wipes its
// Hub state. It's answered with a Reply, like a Command.
type Remove struct {
	ID     string
	Origin Origin
	// Local reports that it's the node's own remove, run by an
	// administrator, rather than the Hub's command. Without Force it's
	// refused while the node isn't connected, and otherwise asks the Hub
	// with RemoveAtHub, so the Hub starts the removal by sending Remove
	// back with the same ID and origin.
	Local bool
	// Force removes the node without the Hub: an Emergency stop, then
	// the wipe once every slot is cleaned up, reporting what couldn't be.
	// The Hub keeps its record of the node. Force needs Local.
	Force bool
}

// Dismiss dismisses a notice about something that happened, from any
// surface: one dismissal clears it everywhere, as the node's report
// carries its notices. It's answered with a Reply, like a Command, and
// refused for a notice about a condition. It isn't history.
type Dismiss struct {
	ID     string
	Origin Origin
	// Notice is the notice's ID.
	Notice int64
}

// Enroll is the machine's own enroll, run by an administrator with an
// enrollment code. It's refused while the machine is enrolled, and when
// Zone can't be used, before the Hub hears of it. Otherwise the node
// asks the agent to enroll it at the Hub with EnrollAtHub, and the reply
// waits for the answer: EnrollAccepted, or EnrollFailed, in which case
// nothing is saved. The code, the name and the node key are the
// agent's: the core never sees them.
type Enroll struct {
	ID     string
	Origin Origin
	// Zone is the OS's time zone, loaded by name when the enroll arrives.
	Zone *time.Location
}

// EnrollAccepted tells a machine that isn't enrolled that the Hub
// accepted its Enroll. It becomes a node as New makes it, in Zone, the
// zone EnrollAtHub carried. The targets it serves come with its first
// HubSettings.
// Enrolling also checks its slot, which checks the machine's service
// account and runs the exposure check: a hit doesn't undo the enrollment, but shows
// on the slot.
type EnrollAccepted struct {
	ID   string
	Zone *time.Location
	// Machine is what the agent knows of the machine, as Started has it,
	// Console who's signed in at its console, as Console last had it, and
	// NoFullDiskAccess whether a Mac's agent hasn't Full Disk Access, as
	// FullDiskAccess last had it.
	Machine          Machine
	Console          string
	NoFullDiskAccess bool
}

// EnrollFailed tells a machine that isn't enrolled that its Enroll
// failed, naming the rule: the Hub refused it, or the agent couldn't
// reach the Hub, or the Hub's key didn't match the code's pin. Nothing is
// saved.
type EnrollFailed struct {
	ID     string
	Reason error
}

// HubSettings relays the node's Hub-owned settings, which aren't
// commands and carry no revision. Targets are the targets the node
// serves, in the order of the Hub's list, and Excluded the Hub's other
// ones, which the node excludes. RunnerApp is the runner application its
// targets run, the newest if they differ, with its SHA-256 for the
// node's platform: while it isn't installed, the node asks for its
// install with InstallRunnerApp. Authorized are the lists of authorized
// users (ADR 0021) of the accounts whose targets the node serves, but
// for an account the Hub has no list for. HubSettings that change them
// have the agent write them where the job-started hook reads them, with
// SetAuthorized. OlderHub reports that the Hub is from before nodes
// shared its targets, so the settings say nothing of them, and the node
// takes no runners (ADR 0028).
type HubSettings struct {
	Targets    []Target
	Excluded   []string
	RunnerApp  RunnerApp
	Authorized []AuthorizedList
	OlderHub   bool
}

// InstallReady reports that the verified install of a version of the
// runner application is ready, extracted under a temporary name and
// renamed into place. Unless the Hub has since moved on to another
// version, it's the install new runners start from: every idle runner on
// another version is retired DELETE-first, and its slot's next runner
// starts from this one. A runner holding a job finishes it, and a 422
// leaves a runner to its one job. An install the node doesn't use is
// deleted.
type InstallReady struct{ Version string }

// InstallFailed reports that the install of a version of the runner
// application failed, naming why: a full disk, a network error, or a hash
// mismatch. It's retried from FirstInstallRetry to MaxInstallRetry. While
// an older install still works, new runners keep starting from it, and
// the node shows a NoticeUpdateFailed. Without one, the slots waiting on
// it fail with PrepareFailed.
type InstallFailed struct{ Version, Reason string }

// Tick tells the node that the clock reads now. The agent applies one at
// every WakeAt.
type Tick struct{}

// Started tells the node that the agent has just started, and comes
// before any command. Alive names the runners whose listeners are still
// running; a runner missing from it died, holding a job if it had one.
// Installs are the versions of the verified installs of the runner
// application the agent finds: new runners start from the newest, and
// any other that no live runner uses is deleted.
// Machine is what the agent knows of the machine, which bounds a budget.
// Cache reports that the agent found a cache folder, which it keeps or
// deletes as the ApplyCache that Started brings has it.
// Just before Started, the agent may apply what a dead runner's log
// tells it, such as a JobCompleted and a ListenerExited with code 0 for
// one that finished its job while the agent was down.
type Started struct {
	Alive, Installs []string
	Machine         Machine
	Cache           bool
	// Console is who is signed in at the machine's console, as Console
	// reports it later.
	Console string
	// NoFullDiskAccess reports that a Mac's agent hasn't Full Disk
	// Access, as FullDiskAccess reports it later.
	NoFullDiskAccess bool
}

// Connected tells the node it has just become connected to its Hub, so
// whatever waits on the Hub is tried again now, and the outbox is
// delivered again.
type Connected struct{}

// Disconnected tells the node its connection to the Hub has ended.
type Disconnected struct{}

// Removed tells the node that the Hub answered its connection with
// "removed": the Hub has removed it for good. The node removes itself as
// a Remove would, and then wipes without confirming.
type Removed struct{}

// Acknowledged tells the node the Hub has stored every outbox entry up
// to and including Through.
type Acknowledged struct{ Through int64 }

// Prepared reports that a slot passed its checks and can get a runner.
type Prepared struct{ Slot int }

// PrepareFailed reports that a slot failed its checks: Reason is
// SlotExposed, RunnerAppUnavailable, SlotCantStart, or, on Windows,
// SmartAppControlOn, or, on a Mac, NoFullDiskAccess.
type PrepareFailed struct {
	Slot   int
	Reason Reason
	Detail string
}

// ExposureChecked reports how the exposure check a CheckExposure asked
// for ended: Slot and Asked are the effect's. The node takes it only
// while that check is the one it waits for (Awaits), so one that comes
// late, as once the node wants the slot again, changes nothing.
type ExposureChecked struct {
	Slot    int
	Asked   time.Time
	Outcome CheckOutcome
	// Detail names what the check found and its fix, as a PrepareFailed
	// with SlotExposed does, or says why it couldn't run.
	Detail string
}

// A CheckOutcome is how an exposure check ended.
type CheckOutcome int

const (
	// CheckFailed couldn't run, or failed for another reason than a hit,
	// so it shows nothing about the slot.
	CheckFailed CheckOutcome = iota
	// CheckPassed found nothing.
	CheckPassed
	// CheckFound found something outside the slot that it can open.
	CheckFound
)

// Granted reports that the Hub granted a slot a runner, and its JIT
// config, which the agent keeps. Target is the target the Hub chose for
// it, which the runner is registered in (ADR 0028). Desktop reports that the Hub minted it
// with the desktop label, as RequestRunner asked (ADR 0022): a Hub that
// doesn't know desktop runners never says so.
type Granted struct {
	Slot    int
	Runner  string
	Target  string
	Desktop bool
}

// GrantFailed reports that the Hub couldn't grant a slot a runner:
// Reason is GitHubRefused or GitHubUnavailable. The agent applies one
// itself when the request can't reach the Hub: with HubUnreachable, or,
// while the Hub refuses the agent's connection, VersionMismatch,
// HubIdentityChanged or WrongNodeKey.
type GrantFailed struct {
	Slot   int
	Reason Reason
	Detail string
}

// StartFailed reports that a runner's listener couldn't be started at
// all: Reason is RunnerAppUnavailable or SlotCantStart.
type StartFailed struct {
	Runner string
	Reason Reason
	Detail string
}

// Listening reports that a runner's listener is listening for a job.
type Listening struct{ Runner string }

// JobStarted reports that a runner is running a job.
type JobStarted struct{ Runner, Job string }

// WorkerStarted reports that the worker of a runner's job is up: a
// process among the runner's own runs the runner application's
// Runner.Worker. The agent looks for it from JobStarted until it's
// found or the listener exits, and reports it once, and again after
// the agent restarts for a live runner whose worker is up. Until it
// comes, a graceful stop of the runner holds its Interrupt, for at most
// WorkerWait.
type WorkerStarted struct{ Runner string }

// JobCompleted relays the listener's own line that a runner's job
// completed, `Job <name> completed with result: <result>`, with GitHub's
// result. A job can write the line itself, but only to change its own
// entry. A result the node doesn't know is ignored, and so is one that
// comes after Emergency stop cancelled the job.
type JobCompleted struct {
	Runner string
	Result Result
}

// ListenerExited reports that a runner's listener has exited with Code.
// ExitVersionRefused with no job means GitHub refused the runner's
// version: the slot fails with RunnerAppUnavailable, and the node tells
// the Hub through its outbox. OutOfMemory reports that the OS ended a
// process of the runner's because memory ran out, or, on Windows, failed
// one's commit past the memory budget, which the job it held records.
type ListenerExited struct {
	Runner      string
	Code        int
	OutOfMemory bool
}

// Retired relays the result of the Hub's DELETE of a runner's
// registration, whoever asked for it. Status is GitHub's HTTP status, or
// 0 if the Hub or GitHub couldn't be reached. TargetVisible reports that
// the Hub can still see the runner's target, without which a 404 doesn't
// mean the runner is gone.
type Retired struct {
	Runner        string
	Status        int
	TargetVisible bool
}

// LogsCopied reports that a slot's reset has copied its last runner's
// `_diag` logs, and Run is the workflow run the Worker log names, or zero
// if it names none or the copy failed. The reset copies them before
// anything else, and the agent applies LogsCopied on every attempt,
// before the attempt's SlotReset or ResetFailed. A job the slot's runner
// held is recorded then, or when the reset ends if the copy never
// reported. Refused is the job-started hook's record that it refused the
// job (ADR 0021), which the reset reads from the runner's `_diag`
// folder, or nil.
type LogsCopied struct {
	Slot    int
	Run     Run
	Refused *Refusal
}

// SlotReset reports that a slot has been reset.
type SlotReset struct{ Slot int }

// ResetFailed reports that a slot's reset failed.
type ResetFailed struct {
	Slot   int
	Detail string
}

// SlotDeleted reports that what a slot keeps on the machine has been
// deleted.
type SlotDeleted struct{ Slot int }

// DeleteFailed reports that what a slot keeps couldn't be deleted.
type DeleteFailed struct {
	Slot   int
	Detail string
}

// StopLostRunners relays the Hub's "stop a lost target's runners": the
// Hub can no longer see their target, so it can't delete their
// registrations, or it refuses their target, which may serve a public
// repository. Each listener is interrupted, busy or not, and killed
// after KillAfter. The intent is left alone.
type StopLostRunners struct{ Runners []string }

func (Command) event()         {}
func (Remove) event()          {}
func (Dismiss) event()         {}
func (Enroll) event()          {}
func (EnrollAccepted) event()  {}
func (EnrollFailed) event()    {}
func (HubSettings) event()     {}
func (InstallReady) event()    {}
func (InstallFailed) event()   {}
func (Tick) event()            {}
func (Started) event()         {}
func (Connected) event()       {}
func (Disconnected) event()    {}
func (Removed) event()         {}
func (Acknowledged) event()    {}
func (Prepared) event()        {}
func (PrepareFailed) event()   {}
func (ExposureChecked) event() {}
func (Granted) event()         {}
func (GrantFailed) event()     {}
func (StartFailed) event()     {}
func (Listening) event()       {}
func (JobStarted) event()      {}
func (WorkerStarted) event()   {}
func (JobCompleted) event()    {}
func (ListenerExited) event()  {}
func (Retired) event()         {}
func (LogsCopied) event()      {}
func (SlotReset) event()       {}
func (ResetFailed) event()     {}
func (SlotDeleted) event()     {}
func (DeleteFailed) event()    {}
func (StopLostRunners) event() {}

// An Effect is something Apply asks of the agent, beyond keeping the node
// it returns and reporting it to the Hub.
type Effect interface{ effect() }

// A Reply answers a Command, a Remove or a Dismiss, once the node that
// results is saved. Applied doesn't mean its effects are done: a drain shows in the
// node's reports.
type Reply struct {
	ID string
	// At is when the command was applied.
	At time.Time
	// Refused names the rule that refused the command, or is nil if it
	// applied. availability.ErrStale means it was based on an
	// out-of-date revision.
	Refused error
	// Settings are the node's settings after the command: with the new
	// revision if it applied, and with the current one if it was
	// refused.
	Settings availability.Node
}

// AutoResumed reports that a resume time ended a Paused intent.
type AutoResumed struct{ At time.Time }

// PrepareSlot asks the agent to check a slot before it gets a runner,
// including the service account's drift check and the exposure check
// run as it, and to apply Prepared or PrepareFailed. A newly enrolled
// node asks for one too, while paused. A slot
// needs an install of the runner application: while the node has none,
// its preparation waits for the first one, which the agent applies as
// InstallReady before Prepared, and a failed download is PrepareFailed
// with RunnerAppUnavailable. Meanwhile the slot stays preparing, and the
// node reads Starting, because nothing has failed. The agent prepares
// the slot from whichever install ends: one the node discards, because
// the Hub has moved on, gets the slot no runner. It's prepared again
// while the node's own install is under way, and fails with
// RunnerAppUnavailable otherwise.
type PrepareSlot struct {
	Slot int
	// Desktop is the account the slot's runners are to run as, in its
	// own session, while it's the desktop slot, or empty for the service
	// account (ADR 0022).
	Desktop string
}

// CheckExposure asks the agent to run the machine's exposure check alone,
// for a free slot the node doesn't want that failed with SlotExposed
// (Recheck), and to apply ExposureChecked with the same Slot and Asked.
// It isn't a preparation: the agent neither cleans the service account,
// readies the cache nor starts a survey, waits for no other slot, and
// goes by the latest survey.
type CheckExposure struct {
	Slot int
	// Asked is when the node asked, which tells this check's result from
	// an earlier one's that comes late.
	Asked time.Time
}

// RequestRunner asks the agent to request a runner for a slot from the
// Hub, which chooses its target, and to apply Granted or GrantFailed.
type RequestRunner struct {
	Slot int
	// Desktop asks for a runner with the desktop label in place of the
	// pool label, for the desktop slot (ADR 0022).
	Desktop bool
}

// StartListener asks the agent to start a granted runner's listener in a
// slot, from a root linked to the install of Version, then to report it
// with Listening, JobStarted and ListenerExited, or with StartFailed.
type StartListener struct {
	Slot   int
	Runner string
	// Target is the target the runner is registered in, whose folder of
	// the cache its job gets.
	Target  string
	Version string
	// Containers is the runner's mode, as the node records it: with a
	// container engine of its own, or without (#380). The agent refuses a
	// start whose slot it prepared for the other.
	Containers bool
	// Desktop is the account the runner runs as, in its own session, for
	// the desktop slot, or empty for the service account (ADR 0022). The
	// agent refuses a start whose slot it prepared otherwise.
	Desktop string
}

// RetireRunner asks the agent to have the Hub delete a runner's
// registration, and to apply the result as Retired.
type RetireRunner struct {
	Slot   int
	Runner string
}

// Interrupt asks the agent to interrupt a runner's listener gracefully.
type Interrupt struct {
	Slot   int
	Runner string
}

// Kill asks the agent to kill a runner's listener.
type Kill struct {
	Slot   int
	Runner string
}

// ResetSlot asks the agent to reset a slot, first copying its last
// runner's logs and applying LogsCopied, then to apply SlotReset or
// ResetFailed.
type ResetSlot struct{ Slot int }

// Deliver asks the agent to send the Hub outbox entries, in order. The
// Hub answers with the sequence number it has stored through, which the
// agent applies as Acknowledged.
type Deliver struct{ Entries []Entry }

// RemoveAtHub asks the agent to pass the node's own remove to the Hub.
type RemoveAtHub struct {
	ID     string
	Origin Origin
}

// EnrollAtHub asks the agent to enroll the machine at the Hub its code
// names, and to apply the answer as EnrollAccepted or EnrollFailed.
// EnrollAccepted brings back Zone, the zone the node checked.
type EnrollAtHub struct {
	ID     string
	Origin Origin
	Zone   *time.Location
}

// InstallRunnerApp asks the agent to download the runner application's
// package of Version for its platform from actions/runner's releases on
// GitHub, from a URL it builds itself, check it against SHA256 before
// extracting anything, and install it. The download runs in the
// background, and the agent applies InstallReady or InstallFailed.
type InstallRunnerApp struct{ Version, SHA256 string }

// SetAuthorized asks the agent to write the node's lists of authorized
// GitHub users, one for each account, where every slot's job-started hook
// reads them, as each job starts (ADR 0021). None refuse every job. The
// hook checks a job against the list of the account that owns its
// repository, and refuses one of an account with no list, as one of a
// runner registered before the node stopped serving its target.
type SetAuthorized struct{ Lists []AuthorizedList }

// DeleteInstall asks the agent to delete the install of a version of the
// runner application, which no runner uses any more.
type DeleteInstall struct{ Version string }

// DeleteSlot asks the agent to delete what a slot keeps on the machine,
// such as its folder, once it has been reset, because the node is being
// removed, and to apply SlotDeleted or DeleteFailed. It never deletes
// the machine's service account, which only uninstalling does (ADR
// 0007).
type DeleteSlot struct{ Slot int }

// NotCleanedUp reports, during a forced removal, that a slot couldn't be
// reset or deleted. The removal goes on regardless.
type NotCleanedUp struct {
	Slot   int
	Detail string
}

// Wipe asks the agent to wipe its Hub state: the node key, the Hub's
// URL and pin, the node ID, and the node itself, with every install of
// the runner application. Apply returns a node
// that isn't enrolled.
type Wipe struct{}

// ConfirmRemoved asks the agent to tell the Hub, after the wipe, that
// the node is removed.
type ConfirmRemoved struct{}

// WakeAt asks the agent to apply a Tick at At. It comes last, whenever
// the node has something to do later, and replaces any earlier WakeAt.
type WakeAt struct{ At time.Time }

func (Reply) effect()            {}
func (AutoResumed) effect()      {}
func (PrepareSlot) effect()      {}
func (CheckExposure) effect()    {}
func (RequestRunner) effect()    {}
func (StartListener) effect()    {}
func (RetireRunner) effect()     {}
func (Interrupt) effect()        {}
func (Kill) effect()             {}
func (ResetSlot) effect()        {}
func (Deliver) effect()          {}
func (RemoveAtHub) effect()      {}
func (EnrollAtHub) effect()      {}
func (InstallRunnerApp) effect() {}
func (DeleteInstall) effect()    {}
func (SetAuthorized) effect()    {}
func (DeleteSlot) effect()       {}
func (NotCleanedUp) effect()     {}
func (Wipe) effect()             {}
func (ConfirmRemoved) effect()   {}
func (WakeAt) effect()           {}
