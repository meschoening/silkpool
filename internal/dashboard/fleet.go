package dashboard

import (
	"crypto/rand"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/hubops"
	"github.com/meschoening/silkpool/internal/hubstore"
	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/pool"
	"github.com/meschoening/silkpool/internal/ui"
	"github.com/meschoening/silkpool/internal/wording"
	"github.com/meschoening/silkpool/internal/zone"
)

// The fleet's pages, as variant A of "Prototype the Hub dashboard"
// has them: Nodes, a table with one row per node, and each node's own
// page, with its state, slots and commands on the left, and auto-resume,
// what it runs jobs for, the ask for its diagnostics report
// (diagnostics.go) and its removal on the right. Nodes ends with the
// pool's recent activity, and a node's left column with its history
// (history.go), listed as Activity lists them. Both are live:
// node reports and command replies push their parts again, and the
// words that move with the clock, such as the gap between jobs, follow
// it.
//
// Commands go through package hubops, from the dashboard and the
// signed-in login, and the page never runs ahead of the node: a command
// shows as sending until the node replies, as hubops.Command follows
// it. While a node isn't connected, every command control is disabled,
// and the Hub's own settings for it stay editable.

// appliedFor is how long a command's "Applied" line shows.
const appliedFor = 5 * time.Second

// fleetAccess returns who r comes from if they may see the fleet: the
// operator, signed in, once setup is done. Anyone else is sent to setup
// or to sign in.
func (d *Dashboard) fleetAccess(w http.ResponseWriter, r *http.Request) (access, bool) {
	a, err := d.access(r.Context(), r)
	switch {
	case err != nil:
		d.failed(w, r, err)
	case !a.signedIn() && a.progress.Operator == 0:
		see(w, r, hubops.SetupPath)
	case !a.signedIn():
		see(w, r, "/sign-in")
	case !a.progress.Finished():
		see(w, r, hubops.SetupPath)
	default:
		return a, true
	}
	return access{}, false
}

// nodePath is the path of the page of the node named name.
func nodePath(name string) string { return "/nodes/" + url.PathEscape(name) }

// clock returns the clock a node's words print times in: its own
// auto-resume zone, or zone.Default if it has none, named when its
// clock reads other than the Hub's. The Hub's own zone is never the
// node's, so auto-resume's editor doesn't start a draft on it.
func (d *Dashboard) clock(z *time.Location) wording.Clock {
	now := d.now()
	if z == nil {
		z = zone.Default()
	}
	c := wording.Clock{Now: now, Zone: z}
	_, ours := now.Zone()
	if _, theirs := now.In(z).Zone(); ours == theirs {
		c.Own = z.String()
	}
	return c
}

// hubClock is the clock the Hub's own times print in, history's among
// them: its own zone, which every time names, "5:17 AM UTC", since the
// browser reading it is seldom at the Hub, and its nodes and their trays
// may be in another zone.
func (d *Dashboard) hubClock() wording.Clock {
	now := d.now()
	return wording.HubClock(now, now.Location())
}

// joined is a node as it joins, which the dashboard shows of a node
// that hasn't reported yet: Paused indefinitely, with one free slot, and
// auto-resume in Central, Silkpool's default, since its zone isn't known.
var joined = func() node.Node {
	n, err := node.New(zone.Default())
	if err != nil {
		panic(err)
	}
	return n
}()

// shown returns the node d describes as the shared parts show it, with
// the 10 s smoothing between jobs. A node that isn't connected shows
// its last report.
func (d *Dashboard) shown(det hubops.Detail, locked bool) ui.Node {
	m := det.Mirror
	if !m.Enrolled {
		m = joined
	}
	m.Connected = det.Connected
	since := det.ConnectedAt
	if !det.Connected {
		since = det.Seen
	}
	n := ui.Node{
		View:      wording.View{Node: m, Name: det.Name, Clock: d.clock(m.Availability.AutoResume.Zone), HubSince: since, Smooth: true},
		LastKnown: !det.Connected, Post: nodePath(det.Name), Locked: locked,
	}
	if !det.Connected && !det.Seen.IsZero() {
		n.Lost = d.hubClock().NotConnected(det.Seen)
	}
	return n
}

// age is how long the node has shown its state, or, while it isn't
// connected, how long ago it was last seen.
func age(n ui.Node, det hubops.Detail) string {
	switch {
	case det.Connected:
		return n.For()
	case det.Seen.IsZero():
		return "Not connected yet"
	}
	return n.Clock.LastKnown(det.Seen)
}

// hubNotices are the Hub's own notices about the node, in words.
func (d *Dashboard) hubNotices(det hubops.Detail) []wording.NoticeText {
	var out []wording.NoticeText
	for _, x := range det.Notices {
		switch x.Kind {
		case pool.NoticeKeyInUse:
			out = append(out, wording.KeyInUse(det.Name))
		case pool.NoticeNoTarget:
			out = append(out, wording.NoTarget(det.Name))
		case pool.NoticeVersionRefused:
			out = append(out, wording.VersionRefused(d.hubClock(), x.Since, x.Detail))
		}
	}
	return out
}

// A nodesPage is Nodes, the fleet view: the pool in a sentence, and a
// row per node.
type nodesPage struct {
	page
	Pool string
	Rows []nodeRow
	// Recent is the pool's most recent history.
	Recent events
}

// A nodeRow is a node's row in the Nodes table.
type nodeRow struct {
	Node ui.Node
	ID   string
	Path string
	// Platform is its OS and architecture, or unknown, once it has
	// connected.
	Platform string
	Notices  int
	Removing bool
	// Age follows the state word: how long it has shown it, or how long
	// ago a node that isn't connected was last seen.
	Age string
	// Pips are a class per slot: busy, listening, amber while failing,
	// moving while in between, or none while free. Busy of Limit slots
	// run jobs.
	Pips        []string
	Busy, Limit int
	Doing       wording.Doing
	// Resume and Days are auto-resume's time and days while it's on.
	Resume, Days string
	Target       string
}

// home serves Nodes, the fleet view.
func (d *Dashboard) home(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	f, err := d.ops.Fleet(r.Context())
	if err != nil {
		d.failed(w, r, err)
		return
	}
	recent, err := d.ops.Activity(r.Context(), hubstore.HistoryQuery{Limit: recentLimit})
	if err != nil {
		d.failed(w, r, err)
		return
	}
	p := d.nodesPage(f, recent)
	p.Login = a.who.Login
	d.render(w, r, http.StatusOK, "nodes", p)
}

// nodesPage builds Nodes from f, with recent, the newest page of the
// pool's history.
func (d *Dashboard) nodesPage(f hubops.Fleet, recent hubops.Activity) nodesPage {
	p := nodesPage{page: page{Title: "Nodes", Tab: "nodes", Live: []string{"nodes", "recent"}}, Recent: d.recent(recent)}
	var views []wording.View
	for _, det := range f.Nodes {
		row := d.row(det)
		p.Rows = append(p.Rows, row)
		views = append(views, row.Node.View)
	}
	p.Pool = wording.Pool(views)
	return p
}

// row returns det's row in the Nodes table.
func (d *Dashboard) row(det hubops.Detail) nodeRow {
	n := d.shown(det, false)
	m := n.Node
	row := nodeRow{
		Node: n, ID: det.ID, Path: nodePath(det.Name), Platform: det.Platform(),
		Notices: len(n.Notices()) + len(det.Notices), Removing: det.Removing, Age: age(n, det),
		Limit: m.Availability.SlotLimit, Doing: n.Doing(),
	}
	if det.Target != "" {
		row.Target = det.Targets()
	}
	for _, s := range m.Slots {
		run := s.Runner
		pip := "is-moving"
		switch {
		case s.Degraded:
			pip = "is-amber"
		case s.Phase == node.Hosting && run.Job != "":
			pip = "is-busy"
			row.Busy++
		case s.Phase == node.Hosting && run.Listening && run.Retirement == node.NotRetiring:
			pip = "is-listening"
		case s.Phase == node.Free:
			pip = ""
		}
		row.Pips = append(row.Pips, pip)
	}
	if a := m.Availability.AutoResume; a.On {
		row.Resume, row.Days = wording.Hour(a.Time), wording.Days(a.Days)
	}
	return row
}

// A slotTargetRow is a target some of a node's slots have instead of
// the node's own, as its page lists it.
type slotTargetRow struct {
	// Slots are the slots in words, "Slots 2-3", and Written as a form
	// sends them back.
	Slots, Written string
	Target         string
	// Above says which of them are above the slot limit, which run no
	// jobs, or is empty.
	Above string
}

// slotTargetRows returns the rows of ts for a node whose slot limit is
// limit, or zero while it's never reported one.
func slotTargetRows(ts []hubops.SlotTarget, limit int) []slotTargetRow {
	var rows []slotTargetRow
	for _, t := range ts {
		set := node.SlotsOf(t.Slots...)
		row := slotTargetRow{Slots: upper(wording.Slots(set)), Written: set.String(), Target: t.Target}
		if above := set &^ node.SlotsOf(slotsUpTo(limit)...); limit > 0 && above != 0 {
			verb := "are above the slot limit, so they take no jobs"
			if len(above.Numbers()) == 1 {
				verb = "is above the slot limit, so it takes no jobs"
			}
			row.Above = wording.Sentence(wording.Slots(above) + " " + verb)
		}
		rows = append(rows, row)
	}
	return rows
}

// upper returns s with its first letter upper case.
func upper(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// slotsUpTo returns the slot numbers from 1 to limit.
func slotsUpTo(limit int) []int {
	out := make([]int, 0, limit)
	for n := 1; n <= limit; n++ {
		out = append(out, n)
	}
	return out
}

// A nodePage is a node's own page.
type nodePage struct {
	page
	Node ui.Node
	// Platform is its OS, with the version its agent reports, and
	// architecture, or unknown, once it has connected.
	Platform string
	Age      string
	Removing bool
	// HubNotices are the Hub's own notices about the node.
	HubNotices []wording.NoticeText
	// Limit is the slot limit, and Fewer and More the limits the
	// stepper's buttons set, or zero where it can't go.
	Limit, Fewer, More int
	Revision           int64
	// Budget is the Budget row, under the slots, and Cache the Cache row
	// under it.
	Budget budgetRow
	Cache  cacheRow
	// Desktop is a Mac's Desktop jobs row, under the cache.
	Desktop desktopRow
	Verbs   []wording.Verb
	// Status is where its last command is, and Pending reports one sent
	// and not yet settled, which locks the controls. Sending reports one
	// waiting for its reply, whose line turns.
	Status           string
	Pending, Sending bool
	// Jobs reports jobs running, which Stop now cancels.
	Jobs bool
	// Confirm is the confirmation open: "stop", "remove", "empty-cache",
	// "cache-off" or "containers-on".
	Confirm                    string
	StopConfirm, RemoveConfirm string
	// Editor is auto-resume's editor, while it's open.
	Editor *ui.Editor
	// Renaming reports Rename open, with Draft in it.
	Renaming bool
	Draft    string
	// Target is its target, and Targets those it can have. SlotTargets
	// are the targets some of its slots have instead.
	Target      string
	Targets     []string
	SlotTargets []slotTargetRow
	PoolLabel   string
	OS, Arch    string
	Labels      []string
	// SelfHosted warns of the self-hosted label, if it has it.
	SelfHosted string
	// RunsOn is its runs-on line, and DesktopRunsOn its desktop slot's,
	// while its desktop jobs are on.
	RunsOn, DesktopRunsOn string
	// NoRunsOn says why it has no runs-on line, if it's connected
	// without one.
	NoRunsOn string
	// Diagnostics is the path of its diagnostics report, and
	// AboutDiagnostics what the report holds, or, while NoDiagnostics
	// disables the ask, why it can't be asked: it isn't connected.
	Diagnostics, AboutDiagnostics string
	NoDiagnostics                 bool
	// History is its history.
	History nodeHistory
	// Refusal is why the last form was refused, shown in the part named
	// RefusedIn: "commands", "auto-resume", "settings" or "remove".
	Refusal   string
	RefusedIn string
}

// A budgetRow is the node page's Budget row: a stepper for each half,
// bounded by the machine's size the node reports and able to go down to
// none, and the budget in words, or, on a Mac, which has no budget, no
// control at all.
type budgetRow struct {
	Mac          bool
	Memory, CPUs stepper
	Line         string
}

// A stepper is one half of the budget's stepper: what it shows, and the
// values its buttons post, or "" where it can't go.
type stepper struct {
	Shown, Fewer, More string
}

// steps returns the stepper of a half at set, which can go from none, 0,
// up to most, showing it with unit.
func steps(set, most int64, unit string) stepper {
	s := stepper{Shown: "none"}
	if set > 0 {
		s.Shown = strconv.FormatInt(set, 10) + unit
	}
	switch {
	case set == 1:
		s.Fewer = "none"
	case set > 1:
		s.Fewer = strconv.FormatInt(set-1, 10)
	}
	if set < most {
		s.More = strconv.FormatInt(set+1, 10)
	}
	return s
}

// budgetOf returns det's Budget row from m, its report.
func budgetOf(det hubops.Detail, n ui.Node) budgetRow {
	m := n.Node
	if m.Machine.MacOS || det.OS == "macos" {
		return budgetRow{Mac: true}
	}
	b := m.Availability.Budget
	return budgetRow{
		Memory: steps(b.Memory/availability.GB, m.Machine.RAM/availability.GB, " GB"),
		CPUs:   steps(int64(b.CPUs), int64(m.Machine.CPUs), ""),
		Line:   n.Budget(),
	}
}

// A cacheRow is the node page's Cache row: off, with a button that
// turns it on with the default cap, or on, with a stepper for its cap in
// GB and the values its buttons post, "" where it can't go; then the
// cache in words, where it's kept, and the confirmations of emptying it
// and turning it off. The page never changes the folder: only the
// node's CLI does. On a Linux node, Containers is its Containers line
// (#380), which turns them on behind ContainersConfirm, or off, while the
// cache is on.
type cacheRow struct {
	On                       bool
	Default                  string
	Cap, Fewer, More         string
	Line, Kept               string
	EmptyConfirm, OffConfirm string
	Linux, ContainersOn      bool
	Containers               string
	ContainersConfirm        string
}

// A desktopRow is a Mac node's Desktop jobs row (ADR 0026): the
// setting in words, a button that turns desktop jobs off, and one that
// turns running them without asking off, and, while they're off and the
// Mac has a desktop account, one that turns them on as it, which About
// says. The dashboard never names the account, forgets it, or turns
// running desktop jobs without asking on, which only the Mac itself
// does: while it has no desktop account, SetUp says so.
type desktopRow struct {
	Mac, On, Auto, CanTurnOn bool
	Line, About, SetUp       string
	// NodeID is the node's ID, which the row's forms post, so their
	// commands go to the node the page showed, whatever it's named by
	// then.
	NodeID string
}

// desktopOf returns the node's Desktop jobs row, from det, its detail,
// and n, its report.
func desktopOf(det hubops.Detail, n ui.Node) desktopRow {
	d := n.Node.Availability.Desktop
	if !n.Node.Machine.MacOS && det.OS != "macos" {
		return desktopRow{}
	}
	// Auto shows while desktop jobs are off too, since turning them on
	// from here runs them without asking then.
	row := desktopRow{Mac: true, On: d.On, Auto: d.Auto, Line: n.Desktop(), NodeID: det.ID}
	switch {
	case d.On:
	case d.Account != "":
		row.CanTurnOn, row.About = true, wording.DesktopOnFromHub(d.Account)
	default:
		row.SetUp = wording.DesktopSetUpAtMac
	}
	return row
}

// capStep is how far the cap's stepper moves, in GB, down to 1 GB.
const capStep = 10

// cacheOf returns the node's Cache row, from det, its detail, and n, its
// report.
func cacheOf(det hubops.Detail, n ui.Node) cacheRow {
	c := n.Node.Availability.Cache
	row := cacheRow{On: c.On, Default: strconv.FormatInt(availability.DefaultCacheCap/availability.GB, 10), Line: n.Cache(), Kept: n.CacheKept(),
		EmptyConfirm: n.EmptyCacheConfirm(), OffConfirm: n.CacheOffConfirm()}
	if n.Node.Machine.Linux || det.OS == "linux" {
		row.Linux, row.ContainersOn, row.Containers, row.ContainersConfirm = true, c.Containers, n.Containers(), n.ContainersOnConfirm()
	}
	if !c.On {
		return row
	}
	gb := c.Cap / availability.GB
	row.Cap, row.More = strconv.FormatInt(gb, 10)+" GB", strconv.FormatInt(gb+capStep, 10)
	if gb > 1 {
		row.Fewer = strconv.FormatInt(max(gb-capStep, 1), 10)
	}
	return row
}

// The node page's live parts.
var nodeParts = []string{"node-head", "node-state", "node-history", "node-auto-resume", "node-settings", "node-diagnostics", "node-remove"}

// An answer is what a form's answer adds to the node's page: why it was
// refused, and the form it was posted from, open as it was.
type answer struct {
	refusal, in string
	status      int
	// draft is auto-resume's editor's draft, based on revision, and name
	// Rename's.
	draft    *availability.AutoResume
	revision int64
	name     *string
}

// node serves a node's page.
func (d *Dashboard) node(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	d.showNode(w, r, a, r.PathValue("name"), answer{status: http.StatusOK})
}

// showNode serves the page of the node named name, with ans. A node the
// Hub doesn't have, or no longer has, isn't found.
func (d *Dashboard) showNode(w http.ResponseWriter, r *http.Request, a access, name string, ans answer) {
	f, err := d.ops.Fleet(r.Context())
	if err != nil {
		d.failed(w, r, err)
		return
	}
	det, ok := f.Find(name)
	if !ok {
		d.notFound(w, r)
		return
	}
	hist, err := d.ops.Activity(r.Context(), hubstore.HistoryQuery{Node: det.ID, Limit: historyLimit})
	if err != nil {
		d.failed(w, r, err)
		return
	}
	p := d.nodePage(f, det, hist, r.URL.Query())
	p.Login = a.who.Login
	p.Refusal, p.RefusedIn = ans.refusal, ans.in
	if ans.draft != nil {
		// The draft didn't read, so the refusal under it says why, and
		// there's no schedule to preview.
		p.Editor = ui.EditorFor(p.Node, *ans.draft, ans.revision)
		p.Editor.Preview = ""
	}
	if ans.name != nil {
		p.Renaming, p.Draft = true, *ans.name
	}
	d.render(w, r, ans.status, "node", p)
}

// nodePage builds det's page, with hist, the newest page of its
// history, and the forms q opens.
func (d *Dashboard) nodePage(f hubops.Fleet, det hubops.Detail, hist hubops.Activity, q url.Values) nodePage {
	n := d.shown(det, false)
	status, pending := d.status(n, det.Command)
	n.Locked = !det.Connected || det.Removing || pending
	m := n.Node
	limit := m.Availability.SlotLimit
	p := nodePage{
		page: page{Title: det.Name, Tab: "nodes", Live: nodeParts},
		Node: n, Platform: det.Machine(), Age: age(n, det), Removing: det.Removing,
		HubNotices: d.hubNotices(det), Limit: limit, Revision: m.Availability.Revision, Budget: budgetOf(det, n), Cache: cacheOf(det, n), Desktop: desktopOf(det, n), Verbs: n.Verbs(),
		Status: status, Pending: pending, Sending: det.Command != nil && det.Command.State == hubops.CommandSending,
		Jobs:        len(n.RunningJobs()) > 0,
		StopConfirm: n.StopConfirm(), RemoveConfirm: wording.HubRemoveConfirm(det.Name, det.Connected, n.RunningJobs()),
		Target: det.Target, Targets: f.Targets, SlotTargets: slotTargetRows(det.SlotTargets, limit), PoolLabel: f.PoolLabel, OS: det.OS, Arch: det.Arch,
		Labels: det.Labels, RunsOn: det.RunsOn, DesktopRunsOn: det.DesktopRunsOn, Diagnostics: diagnosticsPath(det.Name), AboutDiagnostics: wording.DiagnosticsAbout,
		History: d.nodeHistory(det, hist),
	}
	if !det.Connected {
		p.NoDiagnostics, p.AboutDiagnostics = true, wording.Sentence(wording.DiagnosticsNotConnected(det.Name))
	}
	if det.UnknownPlatform {
		p.NoRunsOn = wording.UnknownRunsOn
	}
	if limit > 1 {
		p.Fewer = limit - 1
	}
	if limit < availability.MaxSlotLimit {
		p.More = limit + 1
	}
	if slices.Contains(det.Labels, "self-hosted") {
		p.SelfHosted = wording.SelfHosted(det.Name)
	}
	switch c := q.Get("confirm"); {
	case c == "stop" && p.Jobs && det.Connected:
		p.Confirm = c
	case c == "remove" && !det.Removing:
		p.Confirm = c
	case (c == "empty-cache" || c == "cache-off") && p.Cache.On && !n.Locked:
		p.Confirm = c
	case c == "containers-on" && p.Cache.On && p.Cache.Linux && !p.Cache.ContainersOn && !n.Locked:
		p.Confirm = c
	}
	if q.Get("edit") == "auto-resume" && !n.Locked {
		// The draft keeps the revision the editor opened at, while the
		// stream renders the page again, so saving it after a change
		// made elsewhere is refused as stale.
		rev, err := strconv.ParseInt(q.Get("revision"), 10, 64)
		if err != nil {
			rev = m.Availability.Revision
		}
		p.Editor = ui.EditorFor(n, m.Availability.AutoResume, rev)
	}
	if q.Has("rename") && !det.Removing {
		p.Renaming, p.Draft = true, det.Name
	}
	return p
}

// status is the line that says where c, n's last command, is, and
// whether it's still to settle. An applied command's line shows for
// appliedFor; a refusal's stays.
func (d *Dashboard) status(n ui.Node, c *hubops.Command) (string, bool) {
	if c == nil {
		return "", false
	}
	recent := d.now().Sub(c.Settled) < appliedFor
	switch c.State {
	case hubops.CommandSending:
		return n.Sending(string(c.Kind)), true
	case hubops.CommandNotConfirmed:
		return n.NotConfirmed(), true
	case hubops.CommandRefused:
		return n.RefusedBy(c.Reply.Refused), false
	case hubops.CommandNotApplied:
		return n.NotApplied(), false
	case hubops.CommandApplied:
		if recent {
			return n.Applied(), false
		}
	case hubops.CommandConfirmed:
		if recent {
			return n.Confirmed(), false
		}
	}
	return "", false
}

// answered answers a node's form: on to the node's page at path after a
// change, or the page again with the refusal in its part.
func (d *Dashboard) answered(w http.ResponseWriter, r *http.Request, a access, path, name string, err error, ans answer) {
	if err == nil {
		see(w, r, path)
		return
	}
	if ref, ok := errors.AsType[*hubops.Refusal](err); ok && ref.Code == "unknown-node" {
		d.notFound(w, r)
		return
	}
	ans.refusal, ans.status = refusalText(err)
	d.showNode(w, r, a, name, ans)
}

// command sends one of the node's verbs, or Emergency stop.
func (d *Dashboard) command(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	var e availability.Event
	switch r.PostFormValue("verb") {
	case "pause":
		e = availability.Pause{}
	case "pause-indefinitely":
		e = availability.PauseIndefinitely{}
	case "resume":
		e = availability.Resume{Base: revision(r)}
	case "stop":
		e = availability.EmergencyStop{}
	default:
		http.Error(w, "That isn't one of a node's commands.", http.StatusBadRequest)
		return
	}
	_, err := d.ops.Command(r.Context(), a.origin(), name, e)
	d.answered(w, r, a, nodePath(name), name, err, answer{in: "commands"})
}

// revision is the node's revision the form was read at.
func revision(r *http.Request) int64 {
	v, _ := strconv.ParseInt(r.PostFormValue("revision"), 10, 64)
	return v
}

// slotLimit sets the slot limit the stepper's button gives.
func (d *Dashboard) slotLimit(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	limit, err := strconv.Atoi(r.PostFormValue("limit"))
	if err == nil {
		_, err = d.ops.Command(r.Context(), a.origin(), name, availability.SetSlotLimit{Base: revision(r), To: limit})
	} else {
		err = refusal("invalid-limit", "the slot limit is a number")
	}
	d.answered(w, r, a, nodePath(name), name, err, answer{in: "commands"})
}

// budget sets the half of the budget a stepper's button gives: memory,
// in GB, or CPUs, a whole number or none. Raising or clearing a half
// needs the revision the page showed, as for the slot limit.
func (d *Dashboard) budget(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	e := availability.SetBudget{Base: revision(r)}
	memory, cpus := r.PostFormValue("memory"), r.PostFormValue("cpus")
	var err error
	switch {
	case memory != "" && cpus == "":
		var gb int64
		gb, err = half(memory)
		e.SetMemory, e.Memory = true, gb*availability.GB
	case cpus != "" && memory == "":
		var n int64
		n, err = half(cpus)
		e.SetCPUs, e.CPUs = true, int(n)
	default:
		err = refusal("invalid-budget", "set the memory or the CPUs")
	}
	if err == nil {
		_, err = d.ops.Command(r.Context(), a.origin(), name, e)
	}
	d.answered(w, r, a, nodePath(name), name, err, answer{in: "commands"})
}

// cache turns the cache on with the cap a button gives, in GB, which
// needs the revision the page showed, or turns it off or empties it, or
// turns containers on, which needs the revision too, or off, as "do"
// says. A cap keeps the folder the Hub last heard the cache is in,
// since the page never changes it: a folder changed since is refused as
// stale.
func (d *Dashboard) cache(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	var e availability.Event
	var err error
	switch r.PostFormValue("do") {
	case "off":
		e = availability.TurnOffCache{}
	case "empty":
		e = availability.EmptyCache{}
	case "containers-on":
		e = availability.SetContainers{Base: revision(r), On: true}
	case "containers-off":
		e = availability.SetContainers{}
	case "":
		gb, perr := strconv.ParseInt(r.PostFormValue("cap"), 10, 64)
		if perr != nil || gb < 1 || gb > 1<<20 {
			err = refusal("invalid-cache", "a cache's cap is a whole number of GB, at least 1")
		}
		set := availability.SetCache{Base: revision(r), Cap: gb * availability.GB}
		if f, ferr := d.ops.Fleet(r.Context()); ferr == nil {
			if det, ok := f.Find(name); ok && det.Mirror.Availability.Cache.On {
				set.Folder = det.Mirror.Availability.Cache.Folder
			}
		}
		e = set
	default:
		err = refusal("invalid-cache", "turn the cache or its containers on or off, or empty it")
	}
	if err == nil {
		_, err = d.ops.Command(r.Context(), a.origin(), name, e)
	}
	d.answered(w, r, a, nodePath(name), name, err, answer{in: "commands"})
}

// desktop turns the desktop jobs of the node whose ID the page showed
// on, as the Mac's desktop account, which needs the revision the page
// showed, or off, or running them without asking off, as "do" says.
// Naming or forgetting the desktop account, and running desktop jobs
// without asking, are the Mac's own to do (ADR 0026), so the page has no
// form for them, and the Hub refuses them.
func (d *Dashboard) desktop(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	var e availability.Event
	switch r.PostFormValue("do") {
	case "on":
		e = availability.SetDesktop{Base: revision(r), On: true}
	case "off":
		e = availability.SetDesktop{}
	case "auto-off":
		e = availability.SetDesktopAuto{}
	}
	// Each goes to the node the page showed, by its ID, and the page that
	// follows is that node's, under its name now, whether it's sent or
	// refused.
	var err error
	switch id := r.PostFormValue("node"); {
	case e == nil:
		err = refusal("invalid-desktop", "desktop jobs are turned on or off here, and set up only at the Mac itself")
	case id == "":
		err = refusal("invalid-desktop", "a desktop command needs the node its page showed")
	default:
		var now string
		if now, err = d.ops.Desktop(r.Context(), a.origin(), id, e); now != "" && now != name {
			// A refusal shows on this node's page, which the browser
			// is told is where it is, so its live parts follow it.
			name = now
			w.Header().Set("Content-Location", nodePath(name))
		}
	}
	d.answered(w, r, a, nodePath(name), name, err, answer{in: "commands"})
}

// half reads one half of the budget from a stepper: a whole number from
// 1, or none, which is 0.
func half(v string) (int64, error) {
	if v == "none" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 1 || n > 1<<20 {
		return 0, refusal("invalid-budget", "a budget is a whole number, or none")
	}
	return n, nil
}

// autoResume saves auto-resume, from its switch or its editor. Turning
// it off and changing nothing else is the off-only edit, which always
// applies; anything else needs the revision the form was read at.
func (d *Dashboard) autoResume(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	draft, err := parseAutoResume(r)
	if err != nil {
		d.answered(w, r, a, nodePath(name), name, err, answer{in: "auto-resume", draft: &draft, revision: revision(r)})
		return
	}
	var e availability.Event = availability.EditAutoResume{Base: revision(r), To: draft}
	if f, err := d.ops.Fleet(r.Context()); err == nil {
		if det, ok := f.Find(name); ok && !draft.On && sameSchedule(draft, det.Mirror.Availability.AutoResume) {
			e = availability.TurnOffAutoResume{}
		}
	}
	_, err = d.ops.Command(r.Context(), a.origin(), name, e)
	d.answered(w, r, a, nodePath(name), name, err, answer{in: "auto-resume"})
}

// sameSchedule reports whether a and b resume at the same times.
func sameSchedule(a, b availability.AutoResume) bool {
	return a.Time == b.Time && a.Days == b.Days && a.Zone.String() == b.Zone.String()
}

// parseAutoResume reads auto-resume's settings from the form: on, the
// time as HH:MM, each day as its number, and the zone by its IANA name.
// What it can read comes back with the refusal, the time's first, so the
// editor shows again as it was posted.
func parseAutoResume(r *http.Request) (availability.AutoResume, error) {
	var out availability.AutoResume
	var refused error
	_ = r.ParseForm()
	out.On = r.PostForm.Get("on") != ""
	for _, v := range r.PostForm["days"] {
		if day, err := strconv.Atoi(v); err == nil && day >= 0 && day <= 6 {
			out.Days |= availability.DaysOf(time.Weekday(day))
		}
	}
	if t, err := time.Parse("15:04", r.PostForm.Get("time")); err == nil {
		out.Time = availability.TimeOfDay{Hour: t.Hour(), Minute: t.Minute()}
	} else {
		refused = refusal("invalid-time", "write the time as HH:MM, such as 07:30")
	}
	zone := r.PostForm.Get("zone")
	if z, err := time.LoadLocation(zone); err == nil && zone != "" && zone != "Local" {
		out.Zone = z
	} else if refused == nil {
		refused = refusal("invalid-zone", "choose a time zone")
	}
	return out, refused
}

// dismiss dismisses one of the node's notices.
func (d *Dashboard) dismiss(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	id, err := strconv.ParseInt(r.PostFormValue("notice"), 10, 64)
	if err == nil {
		_, err = d.ops.Dismiss(r.Context(), a.origin(), name, id)
	} else {
		err = refusal("invalid-notice", "that isn't one of the node's notices")
	}
	d.answered(w, r, a, nodePath(name), name, err, answer{in: "commands"})
}

// answer approves or denies the desktop job one of the node's notices
// asks about (ADR 0022).
func (d *Dashboard) answer(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	id, err := strconv.ParseInt(r.PostFormValue("notice"), 10, 64)
	approve := r.PostFormValue("approve")
	switch {
	case err != nil:
		err = refusal("invalid-notice", "that isn't one of the node's notices")
	case approve != "1" && approve != "0":
		err = refusal("invalid-answer", "approve or deny the desktop job")
	default:
		_, err = d.ops.Answer(r.Context(), a.origin(), name, id, approve == "1")
	}
	d.answered(w, r, a, nodePath(name), name, err, answer{in: "commands"})
}

// rename renames the node, on to its page under the new name.
func (d *Dashboard) rename(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name, to := r.PathValue("name"), strings.TrimSpace(r.PostFormValue("name"))
	c, err := d.ops.Rename(r.Context(), a.origin(), name, to)
	d.answered(w, r, a, nodePath(c.Node.Name), name, err, answer{in: "settings", name: &to})
}

// retarget gives the node the target picked: for every slot, or for the
// slots written.
func (d *Dashboard) retarget(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	target, slots := r.PostFormValue("target"), (*string)(nil)
	if _, named := r.PostForm["slots"]; named {
		v := r.PostForm.Get("slots")
		slots = &v
	}
	_, err := d.ops.SetTarget(r.Context(), a.origin(), name, target, slots)
	d.answered(w, r, a, nodePath(name), name, err, answer{in: "settings"})
}

// addLabel gives the node a custom label.
func (d *Dashboard) addLabel(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	_, err := d.ops.AddLabels(r.Context(), a.origin(), name, []string{r.PostFormValue("label")})
	d.answered(w, r, a, nodePath(name), name, err, answer{in: "settings"})
}

// removeLabel takes a custom label from the node.
func (d *Dashboard) removeLabel(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	_, err := d.ops.RemoveLabels(r.Context(), a.origin(), name, []string{r.PostFormValue("label")})
	d.answered(w, r, a, nodePath(name), name, err, answer{in: "settings"})
}

// remove starts removing the node: on to its page while a connected
// node finishes, or to Nodes once it's gone.
func (d *Dashboard) remove(w http.ResponseWriter, r *http.Request) {
	a, ok := d.fleetAccess(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	c, err := d.ops.RemoveNode(r.Context(), a.origin(), name, rand.Text())
	path := nodePath(name)
	if !c.Node.Removed.IsZero() {
		path = "/"
	}
	d.answered(w, r, a, path, name, err, answer{in: "remove"})
}
