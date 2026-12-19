package wording

import (
	"fmt"
	"strings"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/node"
)

// Desktop jobs' words are from "Let a Mac node offer slots in a
// signed-in desktop session, for jobs that open windows" (#382), recorded
// as ADR 0022, and turned on and off from anywhere once the Mac has a
// desktop account (ADR 0026): the Desktop jobs line the CLI's status,
// the dashboard's node page and the tray show on a Mac, the question a
// waiting desktop job asks, and history's lines for its commands and
// answers.

// DesktopSetting is a node's desktop jobs in words: "off", "off, with
// max as their desktop account", "on as max, asking before each job", or
// "on as max, running each job without asking".
func DesktopSetting(d availability.Desktop) string {
	if !d.On && d.Account != "" && d.Auto {
		return "off, with " + d.Account + " as their desktop account, running each job without asking once on"
	}
	if !d.On && d.Account != "" {
		return "off, with " + d.Account + " as their desktop account"
	}
	if !d.On {
		return "off"
	}
	if d.Auto {
		return "on as " + d.Account + ", running each job without asking"
	}
	return "on as " + d.Account + ", asking before each job"
}

// Desktop is a Mac node's Desktop jobs line: off, naming the desktop
// account they'd be turned on again as, if the Mac has one, or on as the
// account they run as, in which slot, whether each job asks first, and,
// while that account isn't signed in at the console, that the slot waits
// for it. "Desktop jobs: on as max, in slot 1 · each job waits for your
// approval".
func (v View) Desktop() string {
	n := v.Node
	d := n.Availability.Desktop
	if !d.On && d.Account != "" {
		line := fmt.Sprintf("Desktop jobs: off · %s is their desktop account, so they can be turned on again as %s from the Mac or the Hub", d.Account, d.Account)
		if d.Auto {
			line += ". Once on, they run without asking."
		}
		return line
	}
	if !d.On {
		return "Desktop jobs: off · jobs that open windows can't run here"
	}
	line := fmt.Sprintf("Desktop jobs: on as %s, in slot %d · ", d.Account, node.DesktopSlot)
	if d.Auto {
		line += "they run without asking"
	} else {
		line += "each job waits for your approval"
	}
	if n.Console != d.Account {
		line += fmt.Sprintf(". %s isn't signed in at the console, so the slot waits until they are.", d.Account)
	}
	return line
}

// DesktopSetUpAtMac says where desktop jobs are set up, which the
// dashboard can't do while the Mac has no desktop account: at the Mac
// itself, which names the account (ADR 0026).
const DesktopSetUpAtMac = "Set them up at the Mac first, from its menu bar app or with silkpool desktop on, since their jobs run as a person there. Once it has a desktop account, they can be turned on and off here."

// DesktopOnFromHub says what turning desktop jobs on from the dashboard
// means, as account, the Mac's desktop account (ADR 0026).
func DesktopOnFromHub(account string) string {
	return fmt.Sprintf("Turning them on runs jobs that open windows as %s, in their own session, where they can read and change %s's files. Silkpool's tray says they were turned on from the Hub, in an administrator's session at the Mac.", account, account)
}

// DesktopOffLeaves says what turning desktop jobs off at the Mac leaves:
// its desktop account, as which the Hub can turn them on again, until
// it's forgotten (ADR 0026).
func DesktopOffLeaves(account string) string {
	if account == "" {
		return ""
	}
	return fmt.Sprintf("%s is still their desktop account, so the Hub can turn them on again as %s. To stop that, run silkpool desktop forget.", account, account)
}

// TrayDesktopOffLeaves is DesktopOffLeaves in the tray's words, which
// forgets the account with its own button.
func TrayDesktopOffLeaves(account string) string {
	if account == "" {
		return ""
	}
	return fmt.Sprintf("%s is still their desktop account, so the Hub can turn them on again as %s. To stop that, choose Forget %s, or run silkpool desktop forget.", account, account, account)
}

// DesktopForgotten says what forgetting the desktop account did.
const DesktopForgotten = "Desktop jobs are off, and this Mac has no desktop account, so the Hub can't turn them on. Set them up again with silkpool desktop on."

// TrayDesktopWarning says what turning desktop jobs on from the tray
// means, as account, who is signed in at the console.
func TrayDesktopWarning(account string) string {
	if account == "" {
		return TrayDesktopAccountless
	}
	return fmt.Sprintf("Turning them on runs jobs that open windows as %s, in this session, where they can read and change %s's files. Each waits for your approval unless you run them without asking.", account, account)
}

// TrayDesktopAccountless refuses turning desktop jobs on from the tray
// while nobody is signed in at the console.
const TrayDesktopAccountless = "Nobody is signed in at the console, so there's no account to run desktop jobs as."

// DesktopAnswerCLI says how the CLI answers a desktop job that waits.
const DesktopAnswerCLI = "Answer it with `silkpool desktop approve` or `silkpool desktop deny`."

// DesktopAccountless refuses turning desktop jobs on with no account
// named while nobody is signed in at the console, whose account they'd
// run as.
const DesktopAccountless = "Nobody is signed in at the console, so there's no account to run desktop jobs as. Sign in, or name one with --account."

// question is the desktop job a notice asks about, in words: its name,
// the account it runs as once approved, and when it's denied without an
// answer. "Desktop job build-app waits for your approval before its
// first step. Once approved, it runs as max, in their own session, …"
func (v View) question(x node.Notice) NoticeText {
	account := v.Node.Availability.Desktop.Account
	for _, s := range v.Node.Slots {
		if s.Number == x.Slot && s.Runner.Desktop != "" {
			account = s.Runner.Desktop
		}
	}
	job := "Desktop job " + x.Detail
	if x.Detail == "" {
		job = "A desktop job"
	}
	t := NoticeText{ID: x.ID, Ask: true,
		Text: fmt.Sprintf("%s waits for your approval before its first step. Once approved, it runs as %s, in their own session, where it can read and change their files.", job, account)}
	due := x.Raised.Add(node.ApprovalWait)
	for _, s := range v.Node.Slots {
		if s.Number == x.Slot && !s.Runner.ApprovalDue.IsZero() {
			due = s.Runner.ApprovalDue
		}
	}
	t.Clears = fmt.Sprintf("Denied if there's no answer by %s.", v.Clock.When(due))
	return t
}

// leftovers is the notice naming what a desktop job left where the
// reset can't tell it from the account's own.
func (v View) leftovers(x node.Notice) NoticeText {
	var items []string
	for _, l := range strings.Split(x.Detail, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			items = append(items, l)
		}
	}
	what, it := "something", "it"
	switch {
	case len(items) == 1:
		what = items[0]
	case len(items) > 1:
		what, it = list(items), "them"
	}
	return NoticeText{ID: x.ID,
		Text: fmt.Sprintf("A desktop job in slot %d left %s. The reset left %s for you to remove, since it can't tell the job's from the account's own.", x.Slot, what, it)}
}

// DesktopWaiting returns the notice of the desktop job that waits for the
// operator's approval, if one does.
func (v View) DesktopWaiting() (node.Notice, bool) {
	for _, x := range v.Node.Notices {
		if x.Kind == node.NoticeDesktopJob {
			return x, true
		}
	}
	return node.Notice{}, false
}

// Answered says what an answer to a desktop job did: "Approved desktop
// job build-app: it runs as max now." or "Denied desktop job build-app:
// it fails before its first step."
func Answered(job, account string, approve bool) string {
	if approve {
		return fmt.Sprintf("Approved desktop job %s: it runs as %s now.", job, account)
	}
	return fmt.Sprintf("Denied desktop job %s: it fails before its first step.", job)
}

// desktopCommand is a desktop command in words, as history lists it.
func desktopCommand(e availability.Event) string {
	switch x := e.(type) {
	case availability.SetDesktop:
		if x.On {
			return "Desktop jobs turned on, as " + x.Account
		}
		return "Desktop jobs turned off"
	case availability.SetDesktopAuto:
		if x.On {
			return "Desktop jobs set to run without asking"
		}
		return "Desktop jobs set to ask before each job"
	case availability.ForgetDesktop:
		return "Desktop account forgotten, and desktop jobs turned off"
	}
	return ""
}

// answered is a desktop job's answer in words, as history lists it, with
// where it came from: "Approved desktop job build-app in slot 1", "Desktop
// job build-app approved automatically", or "Desktop job build-app
// denied: no answer within an hour".
func answered(a node.DesktopJobAnswered, name string) (text, from string) {
	job := a.Job
	if job == "" {
		job = "with no name"
	}
	switch {
	case a.Auto && a.Approved:
		return fmt.Sprintf("Desktop job %s approved automatically", job), ""
	case a.Auto:
		return fmt.Sprintf("Desktop job %s denied: desktop jobs were turned off or moved to another account as its runner waited", job), ""
	case a.TimedOut:
		return fmt.Sprintf("Desktop job %s denied: no answer within an hour", job), ""
	case a.Approved:
		return fmt.Sprintf("Approved desktop job %s in slot %d", job, a.Slot), From(a.Origin, name)
	}
	return fmt.Sprintf("Denied desktop job %s in slot %d", job, a.Slot), From(a.Origin, name)
}

// DesktopNotification is the tray's notification of a desktop job that
// waits: its title and body.
func DesktopNotification(job, account string) (title, body string) {
	if job == "" {
		job = "A desktop job"
	}
	return job + " waits for your approval", fmt.Sprintf("Once approved, it runs as %s. Open Silkpool to approve or deny it.", account)
}

// RemoteDesktopNotification is the tray's notification that desktop
// jobs were turned on from the Hub, as account, the Mac's desktop
// account (ADR 0026): its title and body. It says only "from the Hub":
// whoever the Hub says asked is the Hub's word alone, which history
// keeps.
func RemoteDesktopNotification(account string) (title, body string) {
	return "Desktop jobs were turned on from the Hub", fmt.Sprintf("They were turned on as %s, without asking here. Jobs that open windows run as %s while they're signed in at the console. Open Silkpool to turn them off, or to forget %s.", account, account, account)
}
