package store

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/node"
)

// Node is a node.Node's stored form, which the agent keeps as its node
// and the Hub as each node's mirror.
type Node struct {
	Enrolled     bool         `json:"enrolled,omitempty"`
	Availability Availability `json:"availability"`
	Machine      Machine      `json:"machine,omitzero"`
	InForce      Budget       `json:"in_force,omitzero"`
	Cache        Cache        `json:"cache,omitzero"`
	Console      string       `json:"console,omitempty"`
	Slots        []Slot       `json:"slots,omitempty"`
	// Targets, Excluded and Lists are the targets the node serves, those it
	// excludes, and their accounts' lists of authorized users, and OlderHub
	// whether its Hub is from before them (ADR 0028). An older version had
	// target, scope, slot_targets, authorized and unlisted in their place,
	// which ShareTargets turns into them.
	Targets       []Target  `json:"targets,omitempty"`
	Excluded      []string  `json:"excluded,omitempty"`
	Lists         []List    `json:"lists,omitempty"`
	OlderHub      bool      `json:"older_hub,omitempty"`
	RunnerApp     RunnerApp `json:"runner_app,omitzero"`
	Installed     string    `json:"installed,omitempty"`
	Discarded     bool      `json:"discarded,omitempty"`
	Update        Update    `json:"update,omitzero"`
	DegradedSince string    `json:"degraded_since,omitempty"`
	Connected     bool      `json:"connected,omitempty"`
	Removal       Removal   `json:"removal,omitzero"`
	Notices       []Notice  `json:"notices,omitempty"`
	Replies       []Reply   `json:"replies,omitempty"`
	Outbox        []Entry   `json:"outbox,omitempty"`
	Seq           int64     `json:"seq,omitempty"`
	IntentSet     *Entry    `json:"intent_set,omitempty"`
	// RemoteDesktopOn is node.Node's, while it's set (ADR 0026).
	RemoteDesktopOn *Entry `json:"remote_desktop_on,omitempty"`
	// Drives is node.Node's: what the latest exposure check found on the
	// drives other than the system drive (ADR 0027).
	Drives Drives `json:"drives,omitzero"`
}

// Drives is a node.Drives's stored form.
type Drives struct {
	Open     []string `json:"open,omitempty"`
	Readable string   `json:"readable,omitempty"`
	// System and Volumes are the drives the latest check listed (#512).
	System  string   `json:"system,omitempty"`
	Volumes []Volume `json:"volumes,omitempty"`
}

// Volume is a node.Volume's stored form.
type Volume struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	Label         string `json:"label,omitempty"`
	FileSystem    string `json:"file_system,omitempty"`
	Open          string `json:"open,omitempty"`
	NoPermissions bool   `json:"no_permissions,omitempty"`
	ReadOnly      bool   `json:"read_only,omitempty"`
	// IgnoresOwnership, AccountOwns and OwnershipOn are a Mac's (#520).
	IgnoresOwnership bool `json:"ignores_ownership,omitempty"`
	AccountOwns      bool `json:"account_owns,omitempty"`
	OwnershipOn      bool `json:"ownership_on,omitempty"`
	GuardFailed      bool `json:"guard_failed,omitempty"`
}

// AllowedDrive is an availability.AllowedDrive's stored form (ADR 0027).
type AllowedDrive struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Label      string `json:"label,omitempty"`
	FileSystem string `json:"file_system,omitempty"`
}

// fromDrives returns d's stored form.
func fromDrives(d node.Drives) Drives {
	s := Drives{Open: d.Open, Readable: d.Readable, System: d.System}
	for _, v := range d.Volumes {
		s.Volumes = append(s.Volumes, Volume(v))
	}
	return s
}

// toDrives returns the node.Drives s stores.
func (s Drives) toDrives() node.Drives {
	d := node.Drives{Open: s.Open, Readable: s.Readable, System: s.System}
	for _, v := range s.Volumes {
		d.Volumes = append(d.Volumes, node.Volume(v))
	}
	return d
}

// fromAllowed returns the stored form of the allowed drives ds.
func fromAllowed(ds []availability.AllowedDrive) []AllowedDrive {
	var s []AllowedDrive
	for _, d := range ds {
		s = append(s, AllowedDrive(d))
	}
	return s
}

// toAllowed returns the allowed drives ss store.
func toAllowed(ss []AllowedDrive) []availability.AllowedDrive {
	var ds []availability.AllowedDrive
	for _, d := range ss {
		ds = append(ds, availability.AllowedDrive(d))
	}
	return ds
}

// Availability is an availability.Node's stored form. Its zone is an
// IANA name.
type Availability struct {
	Intent     string     `json:"intent"`
	AutoResume AutoResume `json:"auto_resume"`
	SlotLimit  int        `json:"slot_limit"`
	Budget     Budget     `json:"budget,omitzero"`
	Cache      CacheSet   `json:"cache,omitzero"`
	Desktop    Desktop    `json:"desktop,omitzero"`
	// Drives are the drives allowed for jobs (ADR 0027).
	Drives   []AllowedDrive `json:"drives,omitempty"`
	Revision int64          `json:"revision"`
	ResumeAt string         `json:"resume_at,omitempty"`
}

// Budget is an availability.Budget's stored form: memory in bytes, and
// CPUs, each left out while it's none.
type Budget struct {
	Memory int64 `json:"memory,omitempty"`
	CPUs   int   `json:"cpus,omitempty"`
}

// CacheSet is an availability.Cache's stored form: whether it's on, its
// cap in bytes, the folder the operator named for it, if any, and
// whether its containers are on (#380).
type CacheSet struct {
	On         bool   `json:"on,omitempty"`
	Cap        int64  `json:"cap,omitempty"`
	Folder     string `json:"folder,omitempty"`
	Containers bool   `json:"containers,omitempty"`
}

// Desktop is an availability.Desktop's stored form: whether desktop
// jobs are on, the account they run as, and whether they run without
// asking (ADR 0022).
type Desktop struct {
	On      bool   `json:"on,omitempty"`
	Account string `json:"account,omitempty"`
	Auto    bool   `json:"auto,omitempty"`
}

// Cache is a node.Cache's stored form: the empties asked for and carried
// out, and the size in bytes when it was last measured.
type Cache struct {
	Empties  int64  `json:"empties,omitempty"`
	Emptied  int64  `json:"emptied,omitempty"`
	Size     int64  `json:"size,omitempty"`
	Measured string `json:"measured,omitempty"`
	Error    string `json:"error,omitempty"`
}

// Machine is a node.Machine's stored form: RAM in bytes, the logical
// CPU count, whether it's a Mac or Linux, the OS's version, and the
// agent's. Whether it has crun isn't kept: the agent looks for it at
// every start, whose Started comes before any command that needs it
// (#432).
type Machine struct {
	RAM       int64  `json:"ram,omitempty"`
	CPUs      int    `json:"cpus,omitempty"`
	MacOS     bool   `json:"macos,omitempty"`
	Linux     bool   `json:"linux,omitempty"`
	OSVersion string `json:"os_version,omitempty"`
	Agent     string `json:"agent,omitempty"`
}

// AutoResume is an availability.AutoResume's stored form: its time of
// day as HH:MM, and its days by name, Sunday first.
type AutoResume struct {
	On   bool     `json:"on"`
	Time string   `json:"time"`
	Days []string `json:"days"`
	Zone string   `json:"zone,omitempty"`
}

// Slot is a node.Slot's stored form.
type Slot struct {
	Number          int     `json:"number"`
	Phase           string  `json:"phase"`
	Runner          Runner  `json:"runner,omitzero"`
	Failure         Failure `json:"failure,omitzero"`
	Recheck         Recheck `json:"recheck,omitzero"`
	RunnerlessSince string  `json:"runnerless_since,omitempty"`
	Degraded        bool    `json:"degraded,omitempty"`
	Desktop         string  `json:"desktop,omitempty"`
	Ended           Job     `json:"ended,omitzero"`
	EndedScope      Scope   `json:"ended_scope,omitzero"`
	Wait            Wait    `json:"wait,omitzero"`
}

// Wait is a node.Wait's stored form: why the slot waits, the numbers of
// the slots it waits on, and since when.
type Wait struct {
	For   string `json:"for,omitempty"`
	On    []int  `json:"on,omitempty"`
	Since string `json:"since,omitempty"`
}

// Runner is a node.Runner's stored form.
type Runner struct {
	Name           string `json:"name"`
	Target         string `json:"target,omitempty"`
	Scope          Scope  `json:"scope,omitzero"`
	Started        string `json:"started,omitempty"`
	Listening      bool   `json:"listening,omitempty"`
	Late           bool   `json:"late,omitempty"`
	Job            string `json:"job,omitempty"`
	JobSince       string `json:"job_since,omitempty"`
	Result         string `json:"result,omitempty"`
	WorkerUp       bool   `json:"worker_up,omitempty"`
	Version        string `json:"version,omitempty"`
	Containers     bool   `json:"containers,omitempty"`
	Desktop        string `json:"desktop,omitempty"`
	Approval       string `json:"approval,omitempty"`
	ApprovalDue    string `json:"approval_due,omitempty"`
	Hooked         bool   `json:"hooked,omitempty"`
	Agent          string `json:"agent,omitempty"`
	Retirement     string `json:"retirement,omitempty"`
	RetireAttempts int    `json:"retire_attempts,omitempty"`
	RetireAt       string `json:"retire_at,omitempty"`
	RefusedAt      string `json:"refused_at,omitempty"`
	KillAt         string `json:"kill_at,omitempty"`
	InterruptAt    string `json:"interrupt_at,omitempty"`
}

// Failure is a node.Failure's stored form.
type Failure struct {
	Reason   string `json:"reason,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Attempts int    `json:"attempts,omitempty"`
	Since    string `json:"since,omitempty"`
	RetryAt  string `json:"retry_at,omitempty"`
}

// Recheck is a node.Recheck's stored form.
type Recheck struct {
	Checks int    `json:"checks,omitempty"`
	At     string `json:"at,omitempty"`
	Asked  string `json:"asked,omitempty"`
}

// RunnerApp is a node.RunnerApp's stored form.
type RunnerApp struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

// Update is a node.Update's stored form.
type Update struct {
	Version  string `json:"version"`
	Out      bool   `json:"out,omitempty"`
	Attempts int    `json:"attempts,omitempty"`
	RetryAt  string `json:"retry_at,omitempty"`
	Failed   string `json:"failed,omitempty"`
}

// Removal is a node.Removal's stored form.
type Removal struct {
	Started bool `json:"started,omitempty"`
	Force   bool `json:"force,omitempty"`
	Heard   bool `json:"heard,omitempty"`
}

// Reply is a node.Reply's stored form.
type Reply struct {
	ID       string       `json:"id,omitempty"`
	At       string       `json:"at"`
	Refused  *Error       `json:"refused,omitempty"`
	Settings Availability `json:"settings"`
}

// Origin is a node.Origin's stored form.
type Origin struct {
	Surface string `json:"surface,omitempty"`
	Account string `json:"account,omitempty"`
	Login   string `json:"login,omitempty"`
}

// Scope is a node.Scope's stored form.
type Scope struct {
	Owner string `json:"owner,omitempty"`
	Repo  string `json:"repo,omitempty"`
}

// Target is a node.Target's stored form.
type Target struct {
	Key   string `json:"key"`
	Scope Scope  `json:"scope,omitzero"`
}

// List is a node.AuthorizedList's stored form.
type List struct {
	Owner  string   `json:"owner"`
	Logins []string `json:"logins"`
}

// FromTargets returns ts' stored form, or nil for none.
func FromTargets(ts []node.Target) []Target {
	var out []Target
	for _, t := range ts {
		out = append(out, Target{Key: t.Key, Scope: Scope(t.Scope)})
	}
	return out
}

// ToTargets returns the node.Targets ts store, or nil for none.
func ToTargets(ts []Target) []node.Target {
	var out []node.Target
	for _, t := range ts {
		out = append(out, node.Target{Key: t.Key, Scope: node.Scope(t.Scope)})
	}
	return out
}

// FromLists returns ls' stored form, or nil for none.
func FromLists(ls []node.AuthorizedList) []List {
	var out []List
	for _, l := range ls {
		out = append(out, List(l))
	}
	return out
}

// ToLists returns the node.AuthorizedLists ls store, or nil for none.
func ToLists(ls []List) []node.AuthorizedList {
	var out []node.AuthorizedList
	for _, l := range ls {
		out = append(out, node.AuthorizedList(l))
	}
	return out
}

// Job is a node.Job's stored form. Its result is GitHub's own word.
type Job struct {
	Name    string `json:"name"`
	Slot    int    `json:"slot,omitempty"`
	Runner  string `json:"runner,omitempty"`
	Started string `json:"started,omitempty"`
	Ended   string `json:"ended,omitempty"`
	Outcome string `json:"outcome,omitempty"`
	Result  string `json:"result,omitempty"`
	Run     Run    `json:"run,omitzero"`
	// OutOfMemory reports a process the OS ended for memory, with the
	// memory budget in force then, if there was one.
	OutOfMemory  bool  `json:"out_of_memory,omitempty"`
	MemoryBudget int64 `json:"memory_budget,omitempty"`
	// Refused is the job-started hook's refusal of the job (ADR 0021):
	// the people it named who aren't authorized users, which may be none.
	Refused *Refusal `json:"refused,omitempty"`
}

// Refusal is a node.Refusal's stored form.
type Refusal struct {
	Unlisted []string `json:"unlisted"`
}

// Run is a node.Run's stored form.
type Run struct {
	Repository string `json:"repository,omitempty"`
	ID         int64  `json:"id,omitempty"`
	Number     int64  `json:"number,omitempty"`
}

// Notice is a node.Notice's stored form.
type Notice struct {
	ID     int64  `json:"id"`
	Kind   string `json:"kind"`
	Raised string `json:"raised,omitempty"`
	Slot   int    `json:"slot,omitempty"`
	Detail string `json:"detail,omitempty"`
	Job    Job    `json:"job,omitzero"`
}

// CancelledJob is a node.CancelledJob's stored form.
type CancelledJob struct {
	Slot   int    `json:"slot,omitempty"`
	Runner string `json:"runner,omitempty"`
	Job    string `json:"job"`
}

// Remove is a node.Remove's stored form.
type Remove struct {
	ID     string `json:"id"`
	Origin Origin `json:"origin,omitzero"`
	Local  bool   `json:"local,omitempty"`
	Force  bool   `json:"force,omitempty"`
}

// Entry is a node.Entry's stored form.
type Entry struct {
	Seq  int64     `json:"seq"`
	At   string    `json:"at"`
	What Happening `json:"what"`
}

// Happening is a node.Happening's stored form: its kind, and the fields
// of that kind.
type Happening struct {
	Kind string `json:"kind"`
	// An applied command's.
	ID        string         `json:"id,omitempty"`
	Origin    *Origin        `json:"origin,omitempty"`
	Event     *Event         `json:"event,omitempty"`
	Cancelled []CancelledJob `json:"cancelled,omitempty"`
	Budget    *Budget        `json:"budget,omitempty"`
	// A job's.
	Job *Job `json:"job,omitempty"`
	// A Degraded episode's start, and a version refusal's slot.
	Slot   int    `json:"slot,omitempty"`
	Reason string `json:"reason,omitempty"`
	Detail string `json:"detail,omitempty"`
	// A Degraded episode's end.
	Began string `json:"began,omitempty"`
	Why   string `json:"why,omitempty"`
	// A raised notice's.
	Notice *Notice `json:"notice,omitempty"`
	// A version refusal's, and a desktop job's answer's runner.
	Runner  string `json:"runner,omitempty"`
	Version string `json:"version,omitempty"`
	// A desktop job's answer's: the job's name, whether it was approved,
	// and whether automatically or for want of an answer. Its origin is
	// an operator's answer's.
	JobName  string `json:"job_name,omitempty"`
	Approved bool   `json:"approved,omitempty"`
	Auto     bool   `json:"auto,omitempty"`
	TimedOut bool   `json:"timed_out,omitempty"`
}

// Event is an availability.Event's stored form: its kind, and the fields
// of that kind.
type Event struct {
	Kind       string      `json:"kind"`
	Base       int64       `json:"base,omitempty"`
	AutoResume *AutoResume `json:"auto_resume,omitempty"`
	SlotLimit  int         `json:"slot_limit,omitempty"`
	// A budget's halves: each one it sets, 0 to clear it, or nil to leave
	// it alone.
	Memory *int64 `json:"memory,omitempty"`
	CPUs   *int   `json:"cpus,omitempty"`
	// A cache's cap, in bytes, and its folder.
	Cap    int64  `json:"cap,omitempty"`
	Folder string `json:"folder,omitempty"`
	// Whether containers, desktop jobs or running them without asking
	// are turned on or off (#380, ADR 0022).
	On bool `json:"on,omitempty"`
	// The account desktop jobs run as (ADR 0022).
	Account string `json:"account,omitempty"`
	// The drive allowed or blocked (ADR 0027).
	Drive *AllowedDrive `json:"drive,omitempty"`
}

// The kinds of happening and of availability event.
const (
	appliedCommand       = "applied-command"
	jobKind              = "job"
	degradedBegan        = "degraded-began"
	degradedEnded        = "degraded-ended"
	noticeRaised         = "notice-raised"
	runnerVersionRefused = "runner-version-refused"
	desktopJobAnswered   = "desktop-job-answered"

	pause             = "pause"
	pauseIndefinitely = "pause-indefinitely"
	resume            = "resume"
	emergencyStop     = "emergency-stop"
	editAutoResume    = "edit-auto-resume"
	turnOffAutoResume = "turn-off-auto-resume"
	setSlotLimit      = "set-slot-limit"
	setBudget         = "set-budget"
	setCache          = "set-cache"
	turnOffCache      = "turn-off-cache"
	emptyCache        = "empty-cache"
	setContainers     = "set-containers"
	setDesktop        = "set-desktop"
	setDesktopAuto    = "set-desktop-auto"
	forgetDesktop     = "forget-desktop"
	allowDrive        = "allow-drive"
	blockDrive        = "block-drive"
)

// FromNode returns n's stored form.
func FromNode(n node.Node) (Node, error) {
	var e encoder
	s := Node{
		Enrolled:     n.Enrolled,
		Availability: e.availability(n.Availability),
		Machine:      Machine{RAM: n.Machine.RAM, CPUs: n.Machine.CPUs, MacOS: n.Machine.MacOS, Linux: n.Machine.Linux, OSVersion: n.Machine.OSVersion, Agent: n.Machine.Agent},
		InForce:      Budget(n.InForce),
		Cache:        Cache{Empties: n.Cache.Empties, Emptied: n.Cache.Emptied, Size: n.Cache.Size, Measured: Stamp(n.Cache.Measured), Error: n.Cache.Error},
		Console:      n.Console,
		Targets:      FromTargets(n.Targets),
		Excluded:     n.Excluded,
		Lists:        FromLists(n.Authorized),
		OlderHub:     n.OlderHub,
		RunnerApp:    RunnerApp(n.RunnerApp),
		Installed:    n.Installed,
		Discarded:    n.Discarded,
		Update: Update{
			Version:  n.Update.Version,
			Out:      n.Update.Out,
			Attempts: n.Update.Attempts,
			RetryAt:  Stamp(n.Update.RetryAt),
			Failed:   n.Update.Failed,
		},
		DegradedSince: Stamp(n.DegradedSince),
		Connected:     n.Connected,
		Removal:       Removal(n.Removal),
		Seq:           n.Seq,
		Drives:        fromDrives(n.Drives),
	}
	for _, slot := range n.Slots {
		s.Slots = append(s.Slots, e.slot(slot))
	}
	for _, notice := range n.Notices {
		s.Notices = append(s.Notices, e.notice(notice))
	}
	for _, r := range n.Replies {
		s.Replies = append(s.Replies, Reply{ID: r.ID, At: Stamp(r.At), Refused: FromError(r.Refused), Settings: e.availability(r.Settings)})
	}
	for _, entry := range n.Outbox {
		s.Outbox = append(s.Outbox, e.entry(entry))
	}
	if n.IntentSet.What != nil {
		set := e.entry(n.IntentSet)
		s.IntentSet = &set
	}
	if n.RemoteDesktopOn.What != nil {
		on := e.entry(n.RemoteDesktopOn)
		s.RemoteDesktopOn = &on
	}
	return s, e.err
}

// ToNode returns the node.Node s stores.
func (s Node) ToNode() (node.Node, error) {
	var d decoder
	n := node.Node{
		Enrolled:     s.Enrolled,
		Availability: d.availability(s.Availability),
		Machine:      node.Machine{RAM: s.Machine.RAM, CPUs: s.Machine.CPUs, MacOS: s.Machine.MacOS, Linux: s.Machine.Linux, OSVersion: s.Machine.OSVersion, Agent: s.Machine.Agent},
		InForce:      availability.Budget(s.InForce),
		Cache:        node.Cache{Empties: s.Cache.Empties, Emptied: s.Cache.Emptied, Size: s.Cache.Size, Measured: d.time(s.Cache.Measured), Error: s.Cache.Error},
		Console:      s.Console,
		Targets:      ToTargets(s.Targets),
		Excluded:     s.Excluded,
		Authorized:   ToLists(s.Lists),
		OlderHub:     s.OlderHub,
		RunnerApp:    node.RunnerApp(s.RunnerApp),
		Installed:    s.Installed,
		Discarded:    s.Discarded,
		Update: node.Update{
			Version:  s.Update.Version,
			Out:      s.Update.Out,
			Attempts: s.Update.Attempts,
			RetryAt:  d.time(s.Update.RetryAt),
			Failed:   s.Update.Failed,
		},
		DegradedSince: d.time(s.DegradedSince),
		Connected:     s.Connected,
		Removal:       node.Removal(s.Removal),
		Seq:           s.Seq,
		Drives:        s.Drives.toDrives(),
	}
	for _, slot := range s.Slots {
		n.Slots = append(n.Slots, d.slot(slot))
	}
	for _, notice := range s.Notices {
		n.Notices = append(n.Notices, d.notice(notice))
	}
	for _, r := range s.Replies {
		n.Replies = append(n.Replies, node.Reply{ID: r.ID, At: d.time(r.At), Refused: r.Refused.ToError(), Settings: d.availability(r.Settings)})
	}
	for _, entry := range s.Outbox {
		n.Outbox = append(n.Outbox, d.entry(entry))
	}
	if s.IntentSet != nil {
		n.IntentSet = d.entry(*s.IntentSet)
	}
	if s.RemoteDesktopOn != nil {
		n.RemoteDesktopOn = d.entry(*s.RemoteDesktopOn)
	}
	return n, d.err
}

// FromOrigin returns o's stored form.
func FromOrigin(o node.Origin) (Origin, error) {
	var e encoder
	return e.origin(o), e.err
}

// ToOrigin returns the node.Origin s stores.
func (s Origin) ToOrigin() (node.Origin, error) {
	var d decoder
	return d.origin(s), d.err
}

// FromRemove returns r's stored form.
func FromRemove(r node.Remove) (Remove, error) {
	var e encoder
	return Remove{ID: r.ID, Origin: e.origin(r.Origin), Local: r.Local, Force: r.Force}, e.err
}

// ToRemove returns the node.Remove s stores.
func (s Remove) ToRemove() (node.Remove, error) {
	var d decoder
	return node.Remove{ID: s.ID, Origin: d.origin(s.Origin), Local: s.Local, Force: s.Force}, d.err
}

// FromReply returns r's stored form.
func FromReply(r node.Reply) (Reply, error) {
	var e encoder
	return Reply{ID: r.ID, At: Stamp(r.At), Refused: FromError(r.Refused), Settings: e.availability(r.Settings)}, e.err
}

// ToReply returns the node.Reply s stores.
func (s Reply) ToReply() (node.Reply, error) {
	var d decoder
	return node.Reply{ID: s.ID, At: d.time(s.At), Refused: s.Refused.ToError(), Settings: d.availability(s.Settings)}, d.err
}

// FromEvent returns ev's stored form: a command's availability event.
func FromEvent(ev availability.Event) (Event, error) {
	var e encoder
	s := e.event(ev)
	if s == nil {
		return Event{}, e.err
	}
	return *s, e.err
}

// ToEvent returns the availability.Event s stores.
func (s Event) ToEvent() (availability.Event, error) {
	var d decoder
	ev := d.event(&s)
	return ev, d.err
}

// FromReason returns r's stable code.
func FromReason(r node.Reason) (string, error) { return reasons.Code(r) }

// ToReason returns the node.Reason whose stable code is s.
func ToReason(s string) (node.Reason, error) { return reasons.Value(s) }

// ToWaitReason returns the node.WaitReason whose stable code is s.
func ToWaitReason(s string) (node.WaitReason, error) { return waitReasons.Value(s) }

// FromEntry returns entry's stored form.
func FromEntry(entry node.Entry) (Entry, error) {
	var e encoder
	return e.entry(entry), e.err
}

// ToEntry returns the node.Entry s stores.
func (s Entry) ToEntry() (node.Entry, error) {
	var d decoder
	return d.entry(s), d.err
}

// encoder builds stored forms, keeping the first error.
type encoder struct{ err error }

func (e *encoder) fail(err error) {
	if e.err == nil && err != nil {
		e.err = err
	}
}

func code[T comparable](e *encoder, c Codes[T], v T) string {
	s, err := c.Code(v)
	e.fail(err)
	return s
}

func (e *encoder) availability(a availability.Node) Availability {
	return Availability{
		Intent:     code(e, intents, a.Intent),
		AutoResume: e.autoResume(a.AutoResume),
		SlotLimit:  a.SlotLimit,
		Budget:     Budget(a.Budget),
		Cache:      CacheSet(a.Cache),
		Desktop:    Desktop(a.Desktop),
		Drives:     fromAllowed(a.Drives),
		Revision:   a.Revision,
		ResumeAt:   Stamp(a.ResumeAt),
	}
}

func (e *encoder) autoResume(a availability.AutoResume) AutoResume {
	s := AutoResume{On: a.On, Time: fmt.Sprintf("%02d:%02d", a.Time.Hour, a.Time.Minute), Days: []string{}}
	if a.Time.Hour < 0 || a.Time.Hour > 23 || a.Time.Minute < 0 || a.Time.Minute > 59 {
		e.fail(fmt.Errorf("%v isn't a time of day", a.Time))
	}
	if a.Days&^availability.EveryDay != 0 {
		e.fail(fmt.Errorf("days %b hold more than the days of the week", a.Days))
	}
	for d, name := range days {
		if a.Days.Has(time.Weekday(d)) {
			s.Days = append(s.Days, name)
		}
	}
	if a.Zone != nil {
		s.Zone = a.Zone.String()
	}
	return s
}

func (e *encoder) slot(s node.Slot) Slot {
	r := s.Runner
	return Slot{
		Number: s.Number,
		Phase:  code(e, phases, s.Phase),
		Runner: Runner{
			Name:           r.Name,
			Target:         r.Target,
			Scope:          Scope(r.Scope),
			Started:        Stamp(r.Started),
			Listening:      r.Listening,
			Late:           r.Late,
			Job:            r.Job,
			JobSince:       Stamp(r.JobSince),
			Result:         string(r.Result),
			WorkerUp:       r.WorkerUp,
			Version:        r.Version,
			Containers:     r.Containers,
			Desktop:        r.Desktop,
			Approval:       code(e, approvals, r.Approval),
			ApprovalDue:    Stamp(r.ApprovalDue),
			Hooked:         r.Hooked,
			Agent:          r.Agent,
			Retirement:     code(e, retirements, r.Retirement),
			RetireAttempts: r.RetireAttempts,
			RetireAt:       Stamp(r.RetireAt),
			RefusedAt:      Stamp(r.RefusedAt),
			KillAt:         Stamp(r.KillAt),
			InterruptAt:    Stamp(r.InterruptAt),
		},
		Failure: Failure{
			Reason:   code(e, reasons, s.Failure.Reason),
			Detail:   s.Failure.Detail,
			Attempts: s.Failure.Attempts,
			Since:    Stamp(s.Failure.Since),
			RetryAt:  Stamp(s.Failure.RetryAt),
		},
		Recheck:         Recheck{Checks: s.Recheck.Checks, At: Stamp(s.Recheck.At), Asked: Stamp(s.Recheck.Asked)},
		RunnerlessSince: Stamp(s.RunnerlessSince),
		Degraded:        s.Degraded,
		Desktop:         s.Desktop,
		Ended:           e.job(s.Ended),
		EndedScope:      Scope(s.EndedScope),
		Wait:            Wait{For: code(e, waitReasons, s.Wait.For), On: s.Wait.On.Numbers(), Since: Stamp(s.Wait.Since)},
	}
}

func (e *encoder) origin(o node.Origin) Origin {
	return Origin{Surface: code(e, surfaces, o.Surface), Account: o.Account, Login: o.Login}
}

func (e *encoder) job(j node.Job) Job {
	return Job{
		Name: j.Name, Slot: j.Slot, Runner: j.Runner,
		Started: Stamp(j.Started), Ended: Stamp(j.Ended),
		Outcome: code(e, outcomes, j.Outcome), Result: string(j.Result), Run: Run(j.Run),
		OutOfMemory: j.OutOfMemory, MemoryBudget: j.MemoryBudget, Refused: (*Refusal)(j.Refused),
	}
}

func (e *encoder) notice(n node.Notice) Notice {
	return Notice{ID: n.ID, Kind: code(e, noticeKinds, n.Kind), Raised: Stamp(n.Raised), Slot: n.Slot, Detail: n.Detail, Job: e.job(n.Job)}
}

func (e *encoder) entry(entry node.Entry) Entry {
	return Entry{Seq: entry.Seq, At: Stamp(entry.At), What: e.happening(entry.What)}
}

func (e *encoder) happening(h node.Happening) Happening {
	switch h := h.(type) {
	case node.AppliedCommand:
		o := e.origin(h.Origin)
		s := Happening{Kind: appliedCommand, ID: h.ID, Origin: &o, Event: e.event(h.Event)}
		for _, c := range h.Cancelled {
			s.Cancelled = append(s.Cancelled, CancelledJob(c))
		}
		if _, ok := h.Event.(availability.SetBudget); ok {
			b := Budget(h.Budget)
			s.Budget = &b
		}
		return s
	case node.Job:
		j := e.job(h)
		return Happening{Kind: jobKind, Job: &j}
	case node.DegradedBegan:
		return Happening{Kind: degradedBegan, Slot: h.Slot, Reason: code(e, reasons, h.Reason), Detail: h.Detail}
	case node.DegradedEnded:
		return Happening{Kind: degradedEnded, Began: Stamp(h.Began), Why: code(e, endings, h.Why)}
	case node.NoticeRaised:
		n := e.notice(h.Notice)
		return Happening{Kind: noticeRaised, Notice: &n}
	case node.RunnerVersionRefused:
		return Happening{Kind: runnerVersionRefused, Slot: h.Slot, Runner: h.Runner, Version: h.Version}
	case node.DesktopJobAnswered:
		s := Happening{Kind: desktopJobAnswered, Slot: h.Slot, Runner: h.Runner, JobName: h.Job, Approved: h.Approved, Auto: h.Auto, TimedOut: h.TimedOut}
		if h.Origin != (node.Origin{}) {
			o := e.origin(h.Origin)
			s.Origin = &o
		}
		return s
	}
	e.fail(fmt.Errorf("%T has no stored form", h))
	return Happening{}
}

func (e *encoder) event(ev availability.Event) *Event {
	switch ev := ev.(type) {
	case availability.Pause:
		return &Event{Kind: pause}
	case availability.PauseIndefinitely:
		return &Event{Kind: pauseIndefinitely}
	case availability.Resume:
		return &Event{Kind: resume, Base: ev.Base}
	case availability.EmergencyStop:
		return &Event{Kind: emergencyStop}
	case availability.EditAutoResume:
		to := e.autoResume(ev.To)
		return &Event{Kind: editAutoResume, Base: ev.Base, AutoResume: &to}
	case availability.TurnOffAutoResume:
		return &Event{Kind: turnOffAutoResume}
	case availability.SetSlotLimit:
		return &Event{Kind: setSlotLimit, Base: ev.Base, SlotLimit: ev.To}
	case availability.SetCache:
		return &Event{Kind: setCache, Base: ev.Base, Cap: ev.Cap, Folder: ev.Folder}
	case availability.TurnOffCache:
		return &Event{Kind: turnOffCache}
	case availability.EmptyCache:
		return &Event{Kind: emptyCache}
	case availability.SetContainers:
		return &Event{Kind: setContainers, Base: ev.Base, On: ev.On}
	case availability.SetDesktop:
		return &Event{Kind: setDesktop, Base: ev.Base, On: ev.On, Account: ev.Account}
	case availability.SetDesktopAuto:
		return &Event{Kind: setDesktopAuto, Base: ev.Base, On: ev.On}
	case availability.ForgetDesktop:
		return &Event{Kind: forgetDesktop, Account: ev.Account}
	case availability.AllowDrive:
		d := AllowedDrive(ev.Drive)
		return &Event{Kind: allowDrive, Drive: &d}
	case availability.BlockDrive:
		d := AllowedDrive(ev.Drive)
		return &Event{Kind: blockDrive, Drive: &d}
	case availability.SetBudget:
		s := &Event{Kind: setBudget, Base: ev.Base}
		if ev.SetMemory {
			s.Memory = &ev.Memory
		}
		if ev.SetCPUs {
			s.CPUs = &ev.CPUs
		}
		return s
	}
	e.fail(fmt.Errorf("%T has no stored form", ev))
	return nil
}

// decoder reads stored forms, keeping the first error.
type decoder struct{ err error }

func (d *decoder) fail(err error) {
	if d.err == nil && err != nil {
		d.err = err
	}
}

func value[T comparable](d *decoder, c Codes[T], s string) T {
	v, err := c.Value(s)
	d.fail(err)
	return v
}

func (d *decoder) time(s string) time.Time {
	t, err := Unstamp(s)
	d.fail(err)
	return t
}

func (d *decoder) availability(s Availability) availability.Node {
	return availability.Node{
		Intent:     value(d, intents, s.Intent),
		AutoResume: d.autoResume(s.AutoResume),
		SlotLimit:  s.SlotLimit,
		Budget:     availability.Budget(s.Budget),
		Cache:      availability.Cache(s.Cache),
		Desktop:    availability.Desktop(s.Desktop),
		Drives:     toAllowed(s.Drives),
		Revision:   s.Revision,
		ResumeAt:   d.time(s.ResumeAt),
	}
}

func (d *decoder) autoResume(s AutoResume) availability.AutoResume {
	a := availability.AutoResume{On: s.On}
	hour, minute, ok := strings.Cut(s.Time, ":")
	h, herr := strconv.Atoi(hour)
	m, merr := strconv.Atoi(minute)
	if !ok || herr != nil || merr != nil || len(s.Time) != 5 {
		d.fail(fmt.Errorf("%q isn't a stored time of day", s.Time))
	}
	a.Time = availability.TimeOfDay{Hour: h, Minute: m}
	for _, name := range s.Days {
		found := false
		for i, day := range days {
			if name == day {
				a.Days |= availability.DaysOf(time.Weekday(i))
				found = true
			}
		}
		if !found {
			d.fail(fmt.Errorf("%q isn't a stored day", name))
		}
	}
	if s.Zone != "" {
		zone, err := time.LoadLocation(s.Zone)
		if err != nil {
			d.fail(fmt.Errorf("the stored zone %q can't be loaded: %w", s.Zone, err))
		}
		a.Zone = zone
	}
	return a
}

func (d *decoder) slot(s Slot) node.Slot {
	r := s.Runner
	return node.Slot{
		Number: s.Number,
		Phase:  value(d, phases, s.Phase),
		Runner: node.Runner{
			Name:           r.Name,
			Target:         r.Target,
			Scope:          node.Scope(r.Scope),
			Started:        d.time(r.Started),
			Listening:      r.Listening,
			Late:           r.Late,
			Job:            r.Job,
			JobSince:       d.time(r.JobSince),
			Result:         node.Result(r.Result),
			WorkerUp:       r.WorkerUp,
			Version:        r.Version,
			Containers:     r.Containers,
			Desktop:        r.Desktop,
			Approval:       value(d, approvals, r.Approval),
			ApprovalDue:    d.time(r.ApprovalDue),
			Hooked:         r.Hooked,
			Agent:          r.Agent,
			Retirement:     value(d, retirements, r.Retirement),
			RetireAttempts: r.RetireAttempts,
			RetireAt:       d.time(r.RetireAt),
			RefusedAt:      d.time(r.RefusedAt),
			KillAt:         d.time(r.KillAt),
			InterruptAt:    d.time(r.InterruptAt),
		},
		Failure: node.Failure{
			Reason:   value(d, reasons, s.Failure.Reason),
			Detail:   s.Failure.Detail,
			Attempts: s.Failure.Attempts,
			Since:    d.time(s.Failure.Since),
			RetryAt:  d.time(s.Failure.RetryAt),
		},
		Recheck:         node.Recheck{Checks: s.Recheck.Checks, At: d.time(s.Recheck.At), Asked: d.time(s.Recheck.Asked)},
		RunnerlessSince: d.time(s.RunnerlessSince),
		Degraded:        s.Degraded,
		Desktop:         s.Desktop,
		Ended:           d.job(s.Ended),
		EndedScope:      node.Scope(s.EndedScope),
		Wait:            node.Wait{For: value(d, waitReasons, s.Wait.For), On: node.SlotsOf(s.Wait.On...), Since: d.time(s.Wait.Since)},
	}
}

func (d *decoder) origin(s Origin) node.Origin {
	return node.Origin{Surface: value(d, surfaces, s.Surface), Account: s.Account, Login: s.Login}
}

func (d *decoder) job(s Job) node.Job {
	return node.Job{
		Name: s.Name, Slot: s.Slot, Runner: s.Runner,
		Started: d.time(s.Started), Ended: d.time(s.Ended),
		Outcome: value(d, outcomes, s.Outcome), Result: node.Result(s.Result), Run: node.Run(s.Run),
		OutOfMemory: s.OutOfMemory, MemoryBudget: s.MemoryBudget, Refused: (*node.Refusal)(s.Refused),
	}
}

func (d *decoder) notice(s Notice) node.Notice {
	return node.Notice{ID: s.ID, Kind: value(d, noticeKinds, s.Kind), Raised: d.time(s.Raised), Slot: s.Slot, Detail: s.Detail, Job: d.job(s.Job)}
}

func (d *decoder) entry(s Entry) node.Entry {
	return node.Entry{Seq: s.Seq, At: d.time(s.At), What: d.happening(s.What)}
}

func (d *decoder) happening(s Happening) node.Happening {
	switch s.Kind {
	case appliedCommand:
		c := node.AppliedCommand{ID: s.ID, Event: d.event(s.Event)}
		if s.Origin != nil {
			c.Origin = d.origin(*s.Origin)
		}
		for _, j := range s.Cancelled {
			c.Cancelled = append(c.Cancelled, node.CancelledJob(j))
		}
		if s.Budget != nil {
			c.Budget = availability.Budget(*s.Budget)
		}
		return c
	case jobKind:
		if s.Job == nil {
			d.fail(fmt.Errorf("a stored job entry has no job"))
			return nil
		}
		return d.job(*s.Job)
	case degradedBegan:
		return node.DegradedBegan{Slot: s.Slot, Reason: value(d, reasons, s.Reason), Detail: s.Detail}
	case degradedEnded:
		return node.DegradedEnded{Began: d.time(s.Began), Why: value(d, endings, s.Why)}
	case noticeRaised:
		if s.Notice == nil {
			d.fail(fmt.Errorf("a stored notice entry has no notice"))
			return nil
		}
		return node.NoticeRaised{Notice: d.notice(*s.Notice)}
	case runnerVersionRefused:
		return node.RunnerVersionRefused{Slot: s.Slot, Runner: s.Runner, Version: s.Version}
	case desktopJobAnswered:
		a := node.DesktopJobAnswered{Slot: s.Slot, Runner: s.Runner, Job: s.JobName, Approved: s.Approved, Auto: s.Auto, TimedOut: s.TimedOut}
		if s.Origin != nil {
			a.Origin = d.origin(*s.Origin)
		}
		return a
	}
	d.fail(fmt.Errorf("%q isn't a stored kind of outbox entry", s.Kind))
	return nil
}

func (d *decoder) event(s *Event) availability.Event {
	if s == nil {
		d.fail(fmt.Errorf("a stored command has no event"))
		return nil
	}
	switch s.Kind {
	case pause:
		return availability.Pause{}
	case pauseIndefinitely:
		return availability.PauseIndefinitely{}
	case resume:
		return availability.Resume{Base: s.Base}
	case emergencyStop:
		return availability.EmergencyStop{}
	case editAutoResume:
		var to availability.AutoResume
		if s.AutoResume != nil {
			to = d.autoResume(*s.AutoResume)
		}
		return availability.EditAutoResume{Base: s.Base, To: to}
	case turnOffAutoResume:
		return availability.TurnOffAutoResume{}
	case setSlotLimit:
		return availability.SetSlotLimit{Base: s.Base, To: s.SlotLimit}
	case setCache:
		return availability.SetCache{Base: s.Base, Cap: s.Cap, Folder: s.Folder}
	case turnOffCache:
		return availability.TurnOffCache{}
	case emptyCache:
		return availability.EmptyCache{}
	case setContainers:
		return availability.SetContainers{Base: s.Base, On: s.On}
	case setDesktop:
		return availability.SetDesktop{Base: s.Base, On: s.On, Account: s.Account}
	case setDesktopAuto:
		return availability.SetDesktopAuto{Base: s.Base, On: s.On}
	case forgetDesktop:
		return availability.ForgetDesktop{Account: s.Account}
	case allowDrive, blockDrive:
		var drive availability.AllowedDrive
		if s.Drive != nil {
			drive = availability.AllowedDrive(*s.Drive)
		}
		if s.Kind == allowDrive {
			return availability.AllowDrive{Drive: drive}
		}
		return availability.BlockDrive{Drive: drive}
	case setBudget:
		e := availability.SetBudget{Base: s.Base}
		if s.Memory != nil {
			e.SetMemory, e.Memory = true, *s.Memory
		}
		if s.CPUs != nil {
			e.SetCPUs, e.CPUs = true, *s.CPUs
		}
		return e
	}
	d.fail(fmt.Errorf("%q isn't a stored kind of command", s.Kind))
	return nil
}
