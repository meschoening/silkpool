package node

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/meschoening/silkpool/internal/availability"
)

// A node's desktop jobs are in "Let a Mac node offer slots in a
// signed-in desktop session, for jobs that open windows" (#382), recorded
// as ADR 0022. While they're on, the node's first slot is its desktop
// slot: its runners carry the desktop label, run as the account the
// operator named, in that account's own session, and each job they take
// waits for the operator's approval before its first step, unless the
// operator has turned on running them without asking.

// DesktopSlot is the number of a node's desktop slot while desktop jobs
// are on. It's inside the slot limit, so a limit of 3 is two ordinary
// slots and the desktop slot, and it never moves as the limit changes.
const DesktopSlot = 1

// ApprovalWait is how long a desktop job waits for the operator's answer
// before the node denies it.
const ApprovalWait = time.Hour

// The reasons the node refuses desktop commands.
var (
	// ErrNoDesktop refuses turning desktop jobs on anywhere but on a Mac.
	ErrNoDesktop = errors.New("only a Mac's slots run desktop jobs so far")
	// ErrDesktopNotLocal refuses naming, changing or forgetting the
	// desktop account, and turning running desktop jobs without asking
	// on, from anywhere but the node itself: the dashboard and the Hub's
	// CLI may only turn desktop jobs on as the desktop account the node
	// has, and off (ADR 0026).
	ErrDesktopNotLocal = errors.New("desktop jobs run as a person on the node, so only the node itself names or forgets their account, or runs them without asking: from its tray or its CLI")
	// ErrNoDesktopAccount refuses turning desktop jobs on from anywhere
	// but the node itself while it has no desktop account (ADR 0026).
	ErrNoDesktopAccount = errors.New("desktop jobs aren't set up on this Mac: set them up at the Mac first, with silkpool desktop on")
	// ErrNotAQuestion refuses an answer to a notice that asks nothing.
	ErrNotAQuestion = errors.New("the notice doesn't ask for approval")
	// ErrTooLate refuses an answer that came once the job's approval was
	// due: the job is denied for want of one.
	ErrTooLate = errors.New("the desktop job waited an hour with no answer, so it's denied")
	// ErrNotWaiting refuses an answer to a question that's gone: the job
	// was answered from another surface, timed out, or ended, so this
	// answer changed nothing.
	ErrNotWaiting = errors.New("no desktop job waits for that answer any more: it was answered already, timed out, or ended")
)

// An Approval is where a desktop job's approval stands.
type Approval int

const (
	// NotAsked is a runner's while it holds no desktop job.
	NotAsked Approval = iota
	// Waiting is a desktop job's while it waits for the operator, which
	// it does before its first step, until ApprovalDue.
	Waiting
	// Approved and Denied are a desktop job's once answered. A denied job
	// fails before its first step.
	Approved
	Denied
)

func (a Approval) String() string {
	switch a {
	case NotAsked:
		return "not asked"
	case Waiting:
		return "waiting"
	case Approved:
		return "approved"
	case Denied:
		return "denied"
	}
	return fmt.Sprintf("Approval(%d)", int(a))
}

// Console reports who is signed in at the machine's console: the
// account's name, or empty for nobody. The agent applies it whenever it
// changes. A desktop slot is wanted only while the account desktop jobs
// run as is signed in there.
type Console struct{ Account string }

// Answer approves or denies the desktop job a notice asks about, from
// any surface, the dashboard included. It's answered with a Reply, like
// a Command, and refused for a notice that asks nothing. A question
// that's already gone, answered from another surface or ended with its
// job, has nothing left to answer.
type Answer struct {
	ID     string
	Origin Origin
	// Notice is the notice's ID.
	Notice  int64
	Approve bool
}

// DesktopLeftovers reports what a desktop job left where the reset
// can't tell the job's from the account's own, such as a new LaunchAgent
// or crontab entry, so the operator can remove them. The node raises a
// notice naming them.
type DesktopLeftovers struct {
	Slot  int
	Items []string
}

func (Console) event()          {}
func (Answer) event()           {}
func (DesktopLeftovers) event() {}

// AnswerDesktopJob asks the agent to tell the desktop job a runner holds
// in a slot whether it may run, which it waits for before its first step.
type AnswerDesktopJob struct {
	Slot    int
	Runner  string
	Approve bool
}

func (AnswerDesktopJob) effect() {}

// DesktopJobAnswered records that a desktop job was approved or denied:
// by an operator from Origin, automatically, as the operator set it, or
// for want of an answer within ApprovalWait.
type DesktopJobAnswered struct {
	Slot        int
	Runner, Job string
	Approved    bool
	Origin      Origin
	// Auto reports an answer the node gave itself: an approval, since
	// running desktop jobs without asking is on, or a denial, since
	// desktop jobs were turned off or moved to another account after the
	// job's runner started. TimedOut reports a denial for want of an
	// answer.
	Auto, TimedOut bool
}

func (DesktopJobAnswered) happening() {}

// desktopOf returns the account slot number's runners run as, or empty
// for the service account: the desktop slot's while desktop jobs are on.
func (n Node) desktopOf(number int) string {
	if d := n.Availability.Desktop; d.On && number == DesktopSlot {
		return d.Account
	}
	return ""
}

// signedIn reports whether account is signed in at the console.
func (n Node) signedIn(account string) bool { return account != "" && n.Console == account }

// desktopEvent returns the event e, a command from origin, applies, or
// what the node's own rules refuse of it: turning desktop jobs on off a
// Mac, naming, changing or forgetting the desktop account, or turning
// running desktop jobs without asking on, from anywhere but the node
// itself, and turning them on from anywhere else while there's no
// desktop account. A turn-on from anywhere else turns them on as the
// desktop account the node has, whatever account it names (ADR 0026).
func (n Node) desktopEvent(e Command) (availability.Event, error) {
	switch d := e.Event.(type) {
	case availability.SetDesktop:
		switch {
		case !d.On:
		case !n.Machine.MacOS:
			return nil, ErrNoDesktop
		case e.Local:
		case n.Availability.Desktop.Account == "":
			return nil, ErrNoDesktopAccount
		default:
			d.Account = n.Availability.Desktop.Account
			return d, nil
		}
	case availability.SetDesktopAuto:
		if d.On && !e.Local {
			return nil, ErrDesktopNotLocal
		}
	case availability.ForgetDesktop:
		if !e.Local {
			return nil, ErrDesktopNotLocal
		}
	}
	return e.Event, nil
}

// desktopTurnedOn keeps the outbox entry of the command that just turned
// desktop jobs on from anywhere but the node itself, from off, as
// RemoteDesktopOn, for the tray to post a notification of. It's kept
// through a later off from anywhere else, so a turn-on the tray hadn't
// read yet is still posted; a desktop command at the node itself, Auto's
// too, clears it, since the owner is at the Mac.
func (a *applying) desktopTurnedOn(local bool) {
	before, now := a.prior.Desktop, a.n.Availability.Desktop
	_, set := a.replying.event.(availability.SetDesktop)
	_, forget := a.replying.event.(availability.ForgetDesktop)
	_, auto := a.replying.event.(availability.SetDesktopAuto)
	switch {
	case !set && !forget && !auto:
	case local:
		a.n.RemoteDesktopOn = Entry{}
	case now.On && !before.On:
		a.n.RemoteDesktopOn = a.n.Outbox[len(a.n.Outbox)-1]
	}
}

// desktopJob starts the approval of the job s's runner just took, if
// it's a desktop job: approved at once if running desktop jobs without
// asking is on, and otherwise waiting until ApprovalDue, while a notice
// asks the operator.
func (a *applying) desktopJob(s *Slot) {
	r := &s.Runner
	if r.Desktop == "" || r.Approval != NotAsked {
		return
	}
	if r.Desktop != a.n.desktopOf(s.Number) {
		// Desktop jobs were turned off, or moved to another account, since
		// its runner started: it's retiring, and no job it takes still runs
		// as the account it started as.
		a.answerJob(s, false, DesktopJobAnswered{Auto: true})
		return
	}
	if a.n.Availability.Desktop.Auto {
		a.answerJob(s, true, DesktopJobAnswered{Auto: true})
		return
	}
	r.Approval, r.ApprovalDue = Waiting, a.now.Add(ApprovalWait)
}

// answerJob settles the approval of s's runner's job as approve, tells
// the agent, and records it as answered.
func (a *applying) answerJob(s *Slot, approve bool, answered DesktopJobAnswered) {
	r := &s.Runner
	r.Approval, r.ApprovalDue = Denied, time.Time{}
	if approve {
		r.Approval = Approved
	}
	a.emit(AnswerDesktopJob{Slot: s.Number, Runner: r.Name, Approve: approve})
	answered.Slot, answered.Runner, answered.Job, answered.Approved = s.Number, r.Name, r.Job, approve
	a.happened(answered)
}

// answersAgain tells the agent again the answer of every desktop job its
// runner still holds, as it starts: one the agent carried out before it
// stopped is told again, which changes nothing, and one it hadn't is told
// at last, so no approved or denied job waits for good.
func (a *applying) answersAgain() {
	for _, s := range a.n.Slots {
		if s.Phase == Hosting && (s.Runner.Approval == Approved || s.Runner.Approval == Denied) {
			a.emit(AnswerDesktopJob{Slot: s.Number, Runner: s.Runner.Name, Approve: s.Runner.Approval == Approved})
		}
	}
}

// approvalsDue denies every desktop job whose approval is due, and every
// waiting one whose runner's account desktop jobs no longer run as.
func (a *applying) approvalsDue() {
	for i := range a.n.Slots {
		s := &a.n.Slots[i]
		switch {
		case s.Phase != Hosting || s.Runner.Approval != Waiting:
		case s.Runner.Desktop != a.n.desktopOf(s.Number):
			// Desktop jobs were turned off, or moved to another account, as
			// the job waited: it no longer runs as the account it would.
			a.answerJob(s, false, DesktopJobAnswered{Auto: true})
		case !a.now.Before(s.Runner.ApprovalDue):
			a.answerJob(s, false, DesktopJobAnswered{TimedOut: true})
		}
	}
}

// answer answers the question the notice e names: refused while the node
// is being removed, like every command but Emergency stop, for a notice
// that asks nothing, and for a question that's gone or too late.
func (a *applying) answer(e Answer) {
	n := a.n
	i := slices.IndexFunc(n.Notices, func(x Notice) bool { return x.ID == e.Notice })
	switch {
	case n.Removal.Started:
		a.replying.Refused = ErrRemoving
	case i < 0:
		// Unlike a dismissal, an answer that changed nothing says so: the
		// operator mustn't read a denied job as approved.
		a.replying.Refused = ErrNotWaiting
	case n.Notices[i].Kind != NoticeDesktopJob:
		a.replying.Refused = ErrNotAQuestion
	default:
		for j := range n.Slots {
			s := &n.Slots[j]
			if s.Number != n.Notices[i].Slot || s.Phase != Hosting || s.Runner.Approval != Waiting {
				continue
			}
			// An answer at or past the deadline is too late: the job is
			// denied for want of one, as approvalsDue has it.
			if !a.now.Before(s.Runner.ApprovalDue) {
				a.replying.Refused = ErrTooLate
				continue
			}
			a.answerJob(s, e.Approve, DesktopJobAnswered{Origin: e.Origin})
		}
	}
}

// desktopLeftovers raises a notice naming what a desktop job left.
func (a *applying) desktopLeftovers(e DesktopLeftovers) {
	if len(e.Items) == 0 {
		return
	}
	detail := ""
	for i, item := range e.Items {
		if i > 0 {
			detail += "\n"
		}
		detail += item
	}
	a.raise(Notice{Kind: NoticeDesktopLeftovers, Slot: e.Slot, Detail: detail})
}
