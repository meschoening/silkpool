package registration

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/node"
)

// Apply applies e to r at now. It returns the Records that result, which
// the Hub saves first, and the effects it must then carry out, in order,
// ending with a WakeAt if a retry is due later.
func (r Records) Apply(e Event, now time.Time) (Records, []Effect) {
	r.Runners = slices.Clone(r.Runners)
	r.Connected = maps.Clone(r.Connected)
	if r.Connected == nil {
		r.Connected = map[string]Connection{}
	}
	r.Slots, r.Mints = maps.Clone(r.Slots), maps.Clone(r.Mints)
	a := &applying{r: &r, now: now}
	a.record(e)
	a.settle()
	a.slots()
	if at := r.deadline(); !at.IsZero() {
		a.emit(WakeAt{At: at})
	}
	r.Runners = slices.DeleteFunc(r.Runners, func(rec Record) bool { return rec.Phase == dropped })
	return r, a.effects
}

// applying is one Apply under way.
type applying struct {
	r       *Records
	now     time.Time
	effects []Effect
}

func (a *applying) emit(e Effect) { a.effects = append(a.effects, e) }

// find returns the record of runner, or nil.
func (a *applying) find(runner string) *Record {
	for i := range a.r.Runners {
		if rec := &a.r.Runners[i]; rec.Name == runner && rec.Phase != dropped {
			return rec
		}
	}
	return nil
}

// record records what e reports.
func (a *applying) record(e Event) {
	switch e := e.(type) {
	case Started:
		a.started()
	case Connected:
		removing := a.r.Connected[e.Node].Removing
		a.disconnected(e.Node)
		a.r.Connected[e.Node] = Connection{Removing: removing}
	case Disconnected:
		a.disconnected(e.Node)
	case Reported:
		a.reported(e)
	case RunnerRequested:
		a.requested(e)
	case Generated:
		if rec := a.find(e.Runner); rec != nil && (rec.Phase == Minting || rec.Phase == Abandoned) {
			a.generated(rec, e.ID)
		}
	case GenerateFailed:
		if rec := a.find(e.Runner); rec != nil && (rec.Phase == Minting || rec.Phase == Abandoned) {
			a.generateFailed(rec, e)
		}
	case RetireRequested:
		a.retireRequested(e)
	case RunnersOutdated:
		a.outdated(func(rec Record) bool { return rec.Node == e.Node && (e.Target == "" || rec.Target == e.Target) })
	case Move:
		if rec := a.find(e.Runner); rec != nil && rec.Phase == Live && rec.InService() && rec.ID != 0 && rec.JobSince.IsZero() {
			a.retire(rec)
		}
	case TargetRemoved:
		a.targetRemoved(e.Target)
	case Deleted:
		if rec := a.find(e.Runner); rec != nil && rec.Deleting {
			a.deleted(rec, e)
		}
	case NameTaken:
		if rec := a.find(e.Runner); rec != nil && rec.Phase == Minting {
			rec.Name = a.name(rec.Name[:strings.LastIndexByte(rec.Name, '-')], e.Random)
			a.generate(rec)
		} else if rec != nil && rec.Phase == Abandoned {
			rec.Phase = dropped
		}
	case TargetLost:
		a.stopTarget(e.Target, func(rec *Record) { rec.Lost = true })
	case TargetRefused:
		a.stopTarget(e.Target, func(rec *Record) { rec.TargetRefused = true })
	case Removing:
		a.removing(e.Node)
	case Listed:
		a.listed(e)
	case JobFound:
		if rec := a.find(e.Runner); rec != nil && rec.Stranding == Finding {
			rec.Stranding, rec.Run, rec.Repository, rec.Job = Found, e.Run, e.Repository, e.Job
		}
	case JobNotFound:
		if rec := a.find(e.Runner); rec != nil && rec.Stranding == Finding {
			// Nothing is stranded on it, so the next refused DELETE
			// looks again.
			rec.Stranding, rec.Refused, rec.Checks = NotStranded, false, 0
		}
	case FindFailed:
		if rec := a.find(e.Runner); rec != nil && rec.Stranding == Finding {
			a.checkAgain(rec)
		}
	case CancelAnswered:
		switch rec := a.find(e.Runner); {
		case rec != nil && rec.Stranding == Cancelling:
			a.cancelAnswered(rec, e)
		case rec == nil && e.Status == 202:
			// GitHub cancelled the run, though the record was dropped
			// while the cancel was out.
			a.emit(RunCancelled{Node: e.Node, Runner: e.Runner, Run: e.Run})
		}
	}
}

// started recovers the records after the Hub starts: no node is
// connected, a mint whose answer was lost goes stale, and a DELETE whose
// answer was lost is retried.
func (a *applying) started() {
	for id := range a.r.Connected {
		a.disconnected(id)
	}
	for i := range a.r.Runners {
		rec := &a.r.Runners[i]
		if rec.Phase == Abandoned {
			a.stale(rec)
		}
		if rec.Deleting {
			rec.Deleting = false
			if rec.Phase == Stale || rec.Retiring {
				rec.RetryAt = a.now
			}
		}
		// A lookup or cancel whose answer was lost starts over, once the
		// evidence rule holds again: a cancel GitHub carried out then
		// completes the run, so another reads 409.
		if rec.Stranding != Settled {
			rec.Stranding = NotStranded
		}
	}
}

// disconnected ends node's connection, if it has one: what it asked for
// can no longer be handed over, and what was on its way waits for its
// next report.
func (a *applying) disconnected(node string) {
	delete(a.r.Connected, node)
	for k, s := range a.r.Slots {
		if k.Node == node {
			s.Wanted, s.Since = false, time.Time{}
			a.r.Slots[k] = s
		}
	}
	for i := range a.r.Runners {
		rec := &a.r.Runners[i]
		if rec.Node != node {
			continue
		}
		// Only a report on its next connection shows the runner gone
		// again, so a lookup out or waiting to go is over: its answer
		// changes nothing, and the Hub drops one still waiting. A grant
		// sent on this connection can no longer arrive, so that report
		// shows it gone though none listed it.
		rec.Relay, rec.GoneAt, rec.EarlierLink = false, time.Time{}, true
		if rec.Stranding == Finding || rec.Stranding == Found {
			rec.Stranding = NotStranded
		}
		switch rec.Phase {
		case Waiting:
			rec.Phase = dropped
		case Minting:
			rec.Phase = Abandoned
		case Delivering:
			rec.Phase = Live
		}
		if rec.Revive == Delivering {
			rec.Revive = Live
		}
	}
}

// reported reconciles the node's records against its report: every
// registration it doesn't host, unless still on its way, goes stale.
// The first report on a connection starts its reconcile, and then the
// requests that waited for it are minted.
func (a *applying) reported(e Reported) {
	c, ok := a.r.Connected[e.Node]
	if !ok {
		return
	}
	var hosted []string
	resetting := map[int]bool{}
	for _, s := range e.Report.Slots {
		switch s.Phase {
		case node.Hosting:
			hosted = append(hosted, s.Runner.Name)
		case node.Resetting, node.RetryingReset:
			resetting[s.Number] = true
		}
	}
	a.wanted(e)
	for i := range a.r.Runners {
		rec := &a.r.Runners[i]
		if rec.Node != e.Node {
			continue
		}
		if slices.Contains(hosted, rec.Name) {
			rec.Hosted = true
		}
		a.listened(rec, e.Report)
		switch {
		case rec.Phase == Stale && rec.Revive == Delivering && slices.Contains(hosted, rec.Name):
			rec.Revive = Live
		case rec.Phase != Delivering && rec.Phase != Live:
		case slices.Contains(hosted, rec.Name):
			rec.Phase = Live
		case rec.Phase == Live:
			a.stale(rec)
		}
		// The node's own report is the evidence that a stale record's
		// runner is gone (ADR 0024), from its first report that no longer
		// lists it until one that does. One that never listed it counts
		// only once its grant can no longer arrive: until then, its
		// listener may be starting just now. A slot drops its runner from
		// the report as its reset begins, and only the reset ends what's
		// left of it, so while its slot is still resetting, the report
		// shows nothing gone yet.
		if rec.Phase == Stale {
			switch {
			case slices.Contains(hosted, rec.Name):
				rec.GoneAt = time.Time{}
			case rec.GoneAt.IsZero() && (rec.Hosted || rec.EarlierLink) && !resetting[rec.Slot]:
				rec.GoneAt = a.now
			}
		}
	}
	if c.Reconciled {
		return
	}
	c.Reconciled = true
	a.r.Connected[e.Node] = c
	a.stopLost(func(rec Record) bool { return rec.Node == e.Node && slices.Contains(hosted, rec.Name) })
	for i := range a.r.Runners {
		if rec := &a.r.Runners[i]; rec.Node == e.Node && rec.Phase == Waiting {
			a.generate(rec)
		}
	}
}

// wanted notes which of the node's slots its report wants runners in: the
// ones within its slot limit, while it's On duty and isn't being removed.
// What it reports is held to the limits a slot limit can have.
func (a *applying) wanted(e Reported) {
	limit := 0
	if v := e.Report.Availability; v.Intent == availability.OnDuty && !a.r.Connected[e.Node].Removing {
		limit = min(v.SlotLimit, availability.MaxSlotLimit)
	}
	for k, s := range a.r.Slots {
		if k.Node == e.Node && s.Wanted != (k.Slot <= limit) {
			s.Wanted, s.Since = k.Slot <= limit, time.Time{}
			a.r.Slots[k] = s
		}
	}
	for n := 1; n <= limit; n++ {
		if _, ok := a.r.Slots[SlotKey{e.Node, n}]; !ok {
			a.keep(SlotKey{e.Node, n}, Slot{Wanted: true})
		}
	}
}

// listened notes what report shows of rec's runner: that it listens, or
// holds a job, since when, and so where its slot last listened.
func (a *applying) listened(rec *Record, report node.Node) {
	for _, s := range report.Slots {
		r := s.Runner
		if s.Phase != node.Hosting || r.Name != rec.Name || s.Number != rec.Slot || !r.Listening && r.Job == "" {
			continue
		}
		if rec.ListeningSince.IsZero() {
			rec.ListeningSince = a.now
		}
		if r.Job != "" && rec.JobSince.IsZero() {
			rec.JobSince = a.now
		}
		k := SlotKey{rec.Node, rec.Slot}
		if slot := a.r.Slots[k]; slot.Listened != rec.Target {
			slot.Listened = rec.Target
			a.keep(k, slot)
		}
	}
}

// mintFailed notes whether the latest mint for rec's slot failed.
func (a *applying) mintFailed(rec *Record, failed bool) {
	k := SlotKey{rec.Node, rec.Slot}
	if s := a.r.Slots[k]; s.Failed != failed {
		s.Failed = failed
		a.keep(k, s)
	}
}

// keep keeps s as slot k's.
func (a *applying) keep(k SlotKey, s Slot) {
	if a.r.Slots == nil {
		a.r.Slots = map[SlotKey]Slot{}
	}
	a.r.Slots[k] = s
}

// slots notes since when each wanted slot has had no runner in service.
func (a *applying) slots() {
	if len(a.r.Slots) == 0 {
		return
	}
	served := map[SlotKey]bool{}
	for _, rec := range a.r.Runners {
		if rec.InService() {
			served[SlotKey{rec.Node, rec.Slot}] = true
		}
	}
	for k, s := range a.r.Slots {
		switch {
		case !s.Wanted, served[k]:
			s.Since = time.Time{}
		case s.Since.IsZero():
			s.Since = a.now
		}
		a.r.Slots[k] = s
	}
}

func (a *applying) requested(e RunnerRequested) {
	c, ok := a.r.Connected[e.Node]
	if !ok || c.Removing {
		return
	}
	prefix := e.NodeName + "-" + strconv.Itoa(e.Slot)
	a.r.Runners = append(a.r.Runners, Record{Name: a.name(prefix, e.Random), Node: e.Node, Slot: e.Slot, Target: e.Target, Desktop: e.Desktop})
	if c.Reconciled {
		a.generate(&a.r.Runners[len(a.r.Runners)-1])
	}
}

// retireRequested DELETEs the registration a node asked to retire, and
// relays the result. One the Hub holds no record of for the node is
// gone, since a record is dropped only once its registration is.
func (a *applying) retireRequested(e RetireRequested) {
	if _, ok := a.r.Connected[e.Node]; !ok {
		return
	}
	rec := a.find(e.Runner)
	if rec == nil || rec.Node != e.Node || rec.ID == 0 {
		a.emit(Retired{Node: e.Node, Runner: e.Runner, Status: 404, TargetVisible: true})
		return
	}
	rec.Relay = true
	a.delete(rec)
	if rec.Phase == Delivering && !rec.stopped() {
		// It arrived, and the node turned it down without hosting it, so
		// the Hub finishes the DELETE itself.
		a.stale(rec)
	}
}

// generated records rec's id, and grants it if the connection that
// asked for it is still there and its target isn't lost or refused.
func (a *applying) generated(rec *Record, id int64) {
	rec.ID = id
	delete(a.r.Mints, rec.Target)
	a.mintFailed(rec, false)
	switch {
	case rec.Phase == Abandoned:
		a.stale(rec)
	case rec.stopped():
		a.emit(GrantFailed{Node: rec.Node, Slot: rec.Slot, Reason: node.GitHubRefused})
		a.stale(rec)
	default:
		rec.Phase = Delivering
		a.emit(Granted{Node: rec.Node, Slot: rec.Slot, Runner: rec.Name, Target: rec.Target, Desktop: rec.Desktop})
		if rec.Retiring {
			a.delete(rec)
		}
	}
}

// generateFailed tells the node why its runner couldn't be minted. With
// no answer, or a 5xx, the registration may exist all the same, so the
// record goes stale for the comparison to find; otherwise it's dropped.
// The target backs off by itself, unless the node was at fault.
func (a *applying) generateFailed(rec *Record, e GenerateFailed) {
	unavailable := e.Status == 0 || e.Status == 429 || e.Status >= 500
	if !e.NodesFault {
		b := a.r.Mints[rec.Target]
		b.Failed++
		b.RetryAt = a.now.Add(node.Backoff(b.Failed))
		if a.r.Mints == nil {
			a.r.Mints = map[string]Backoff{}
		}
		a.r.Mints[rec.Target] = b
		a.mintFailed(rec, true)
	}
	if rec.Phase == Minting {
		reason := node.GitHubRefused
		if unavailable {
			reason = node.GitHubUnavailable
		}
		a.emit(GrantFailed{Node: rec.Node, Slot: rec.Slot, Reason: reason, Detail: e.Detail})
	}
	if e.Status == 0 || e.Status >= 500 {
		a.stale(rec)
	} else {
		rec.Phase = dropped
	}
}

// outdated retires every runner in service that match holds, DELETE-first.
// One still being minted is retired as soon as it's granted.
func (a *applying) outdated(match func(Record) bool) {
	for i := range a.r.Runners {
		rec := &a.r.Runners[i]
		if !match(*rec) || rec.stopped() || rec.Phase == Abandoned || rec.Phase == Stale || rec.Phase == dropped {
			continue
		}
		a.retire(rec)
	}
}

// retire starts retiring rec's runner, DELETE-first.
func (a *applying) retire(rec *Record) {
	rec.Retiring, rec.Attempts = true, 0
	if rec.ID != 0 {
		a.delete(rec)
	}
}

// targetRemoved retires every node's runners in target, and forgets the
// rest of what's remembered of it.
func (a *applying) targetRemoved(target string) {
	a.outdated(func(rec Record) bool { return rec.Target == target })
	delete(a.r.Mints, target)
	for k, s := range a.r.Slots {
		if s.Listened == target {
			s.Listened = ""
			a.r.Slots[k] = s
		}
	}
}

// stale marks rec's registration stale, and deletes it. One in a lost
// target can't be deleted, nor is one in a refused target, and its
// listener is gone, so it's dropped.
func (a *applying) stale(rec *Record) {
	if rec.stopped() {
		rec.Phase = dropped
		return
	}
	rec.Phase, rec.Retiring, rec.Attempts, rec.Refused = Stale, false, 0, false
	if rec.ID != 0 {
		a.delete(rec)
	}
}

// stopTarget marks the records of a lost or refused target, with mark:
// the Hub sends no DELETE of its own for them again, has their nodes
// stop them, busy or not, and drops each once its node no longer hosts
// it. It looks for no stranded job on them again, and drops a lookup
// waiting to go (ADR 0024); a cancel already out is answered as before.
func (a *applying) stopTarget(target string, mark func(*Record)) {
	for i := range a.r.Runners {
		rec := &a.r.Runners[i]
		if rec.Target != target || rec.Phase == dropped {
			continue
		}
		mark(rec)
		rec.Retiring, rec.RetryAt = false, time.Time{}
		if rec.Stranding == Finding || rec.Stranding == Found {
			rec.Stranding = NotStranded
		}
		switch {
		case rec.Phase == Stale && rec.Revive != Waiting:
			// Its node, being removed, may still host it, connected or
			// not, so its reports decide, as they would have.
			rec.Phase, rec.Revive = rec.Revive, Waiting
		case rec.Phase == Stale:
			rec.Phase = dropped
		}
	}
	a.stopLost(func(rec Record) bool { return rec.Target == target })
}

// stopped reports whether rec's target was lost or refused while the
// Hub held rec: its node stops it, and the Hub sends no DELETE of its
// own for it. Neither mark is ever cleared: a regained target, or one
// the Hub serves again, gets new runners.
func (rec Record) stopped() bool { return rec.Lost || rec.TargetRefused }

// LostRunners returns node's runners in lost or refused targets that it
// may still host, in the order they were requested. The Hub can't delete them, so
// its "removed" answer names them, and the node stops them itself, as
// it does StopLostRunners. Their records stay until the node's report
// shows them gone, which a tombstone's never does.
func (r Records) LostRunners(node string) []string {
	var runners []string
	for _, rec := range r.Runners {
		if rec.Node == node && rec.stopped() && (rec.Phase == Delivering || rec.Phase == Live) {
			runners = append(runners, rec.Name)
		}
	}
	return runners
}

// stopLost sends each connected node StopLostRunners for its runners in
// lost or refused targets that match and that it may host.
func (a *applying) stopLost(match func(Record) bool) {
	var nodes []string
	runners := map[string][]string{}
	for _, rec := range a.r.Runners {
		if _, ok := a.r.Connected[rec.Node]; !ok || !rec.stopped() || !match(rec) ||
			rec.Phase != Delivering && rec.Phase != Live {
			continue
		}
		if runners[rec.Node] == nil {
			nodes = append(nodes, rec.Node)
		}
		runners[rec.Node] = append(runners[rec.Node], rec.Name)
	}
	for _, node := range nodes {
		a.emit(StopLostRunners{Node: node, Runners: runners[node]})
	}
}

// removing stops minting for node, and deletes every registration it
// has. One being minted is deleted once GitHub answers, never granted.
// A lost target's runner can't be deleted, and the node may still host
// it, connected or not, so its reports decide, as they did before: one
// on its way stays on its way. So do those of a runner whose target is
// lost later. A refused target's runner is left the same way.
func (a *applying) removing(node string) {
	if c, ok := a.r.Connected[node]; ok {
		c.Removing = true
		a.r.Connected[node] = c
	}
	maps.DeleteFunc(a.r.Slots, func(k SlotKey, _ Slot) bool { return k.Node == node })
	for i := range a.r.Runners {
		rec := &a.r.Runners[i]
		if rec.Node != node {
			continue
		}
		switch rec.Phase {
		case Waiting:
			rec.Phase = dropped
		case Minting:
			rec.Phase = Abandoned
		case Delivering, Live:
			if !rec.stopped() {
				phase := rec.Phase
				a.stale(rec)
				rec.Revive = phase
			}
		}
	}
}

// listed compares the target's stale records with GitHub's list of its
// runners. A record with an id matches by id, and one without by name,
// ignoring case. Each match is deleted at once, and a stale record with
// no match is gone. Runners the Hub has no record of are never touched.
func (a *applying) listed(e Listed) {
	for i := range a.r.Runners {
		rec := &a.r.Runners[i]
		if rec.Target != e.Target || rec.Phase != Stale {
			continue
		}
		at := slices.IndexFunc(e.Runners, func(l Listing) bool {
			if rec.ID != 0 {
				return l.ID == rec.ID
			}
			return strings.EqualFold(l.Name, rec.Name)
		})
		switch {
		case at >= 0:
			rec.ID = e.Runners[at].ID
			a.delete(rec)
		case !rec.Deleting:
			rec.Phase = dropped
		}
	}
}

// delete DELETEs rec's registration, unless a DELETE is already out.
// While a cancel of its stranded job's run is out, the DELETE waits for
// the cancel's answer.
func (a *applying) delete(rec *Record) {
	if rec.Deleting {
		return
	}
	if rec.Stranding == Cancelling {
		rec.RetryAt = a.now
		return
	}
	rec.Deleting, rec.RetryAt = true, time.Time{}
	a.emit(DeleteRunner{Runner: rec.Name, ID: rec.ID, Target: rec.Target})
}

// generate asks GitHub for rec's JIT config.
func (a *applying) generate(rec *Record) {
	rec.Phase = Minting
	a.emit(GenerateJITConfig{Node: rec.Node, Runner: rec.Name, Target: rec.Target, Desktop: rec.Desktop})
}

// suffixChars are the characters of a name's random suffix, in order.
const suffixChars = "abcdefghijklmnopqrstuvwxyz0123456789"

// name returns prefix and a suffix of 4 characters drawn from random,
// moved on to the next suffix while the name is held, ignoring case.
func (a *applying) name(prefix string, random uint32) string {
	const n = uint32(len(suffixChars))
	for v := random % (n * n * n * n); ; v = (v + 1) % (n * n * n * n) {
		suffix := []byte{suffixChars[v/(n*n*n)], suffixChars[v/(n*n)%n], suffixChars[v/n%n], suffixChars[v%n]}
		name := prefix + "-" + string(suffix)
		if !slices.ContainsFunc(a.r.Runners, func(rec Record) bool {
			return rec.Phase != dropped && strings.EqualFold(rec.Name, name)
		}) {
			return name
		}
	}
}

// deleted records the result of rec's DELETE. A registration is gone
// after a 204, or a 404 while the Hub can see the target. The node hears
// the result if it asked for it, and otherwise only a 204 of the Hub's
// own, as "stop runner X". The Hub retries its own DELETEs, except that
// a runner it's retiring that GitHub refuses (422) keeps its job. A lost
// or refused target's runner the node turned down without hosting it is
// gone once the node has its answer: the Hub sends no DELETE of its own
// for it.
func (a *applying) deleted(rec *Record, e Deleted) {
	rec.Deleting, rec.Refused = false, e.Status == 422
	if rec.Refused {
		rec.RefusedAt = a.now
	}
	own := rec.Phase == Stale || rec.Retiring
	relayed := rec.Relay
	if _, ok := a.r.Connected[rec.Node]; ok && (relayed || own && e.Status == 204) {
		a.emit(Retired{Node: rec.Node, Runner: rec.Name, Status: e.Status, TargetVisible: e.TargetVisible})
	}
	rec.Relay = false
	switch {
	case e.Status == 204 || e.Status == 404 && e.TargetVisible:
		rec.Phase = dropped
	case relayed && rec.stopped() && rec.Phase == Delivering:
		rec.Phase = dropped
	case rec.Retiring && e.Status == 422:
		rec.Retiring = false
	case own:
		rec.Attempts++
		rec.RetryAt = a.now.Add(node.Backoff(rec.Attempts))
	}
}

// settle takes each stranded job a step on, and sends each DELETE whose
// retry is due. A cancel goes first, so the DELETE waits for its answer.
func (a *applying) settle() {
	for i := range a.r.Runners {
		rec := &a.r.Runners[i]
		if rec.Phase == dropped {
			continue
		}
		a.strand(rec)
		if rec.retrying() && !a.now.Before(rec.RetryAt) {
			a.delete(rec)
		}
	}
}

// retrying reports whether rec has a retry of the Hub's own DELETE
// waiting, which a cancel that's out holds back.
func (rec Record) retrying() bool {
	return !rec.RetryAt.IsZero() && !rec.Deleting && rec.Phase != dropped && rec.Stranding != Cancelling
}

// deadline returns when the next retry, or the next lookup of a
// stranded job, is due, or zero if none is.
func (r Records) deadline() time.Time {
	var at time.Time
	next := func(t time.Time) {
		if !t.IsZero() && (at.IsZero() || t.Before(at)) {
			at = t
		}
	}
	for _, rec := range r.Runners {
		if rec.retrying() {
			next(rec.RetryAt)
		}
		next(r.lookupAt(rec))
	}
	return at
}

// The backstop for a stranded job (ADR 0024): a job GitHub still shows
// in progress on a runner its node no longer hosts, which no one will
// ever report. The Hub cancels its run only on the evidence rule: the
// node's own report, on its connection now, no longer lists the runner;
// GitHub refused the registration's latest DELETE (422); StrandedAfter
// has passed since that report; GitHub shows a job in progress on the
// runner's ID; and a fresh read of that job, just before the cancel,
// still does.

// lookupAt returns when the Hub looks for rec's stranded job, which is
// once every other condition of the evidence rule holds, or zero if one
// of them doesn't, or a lookup is under way or done.
func (r Records) lookupAt(rec Record) time.Time {
	if rec.Stranding != NotStranded || !r.evident(rec) {
		return time.Time{}
	}
	at := rec.GoneAt.Add(StrandedAfter)
	if rec.CheckAt.After(at) {
		at = rec.CheckAt
	}
	return at
}

// evident reports whether the evidence rule's conditions on GitHub's
// DELETE and the node's report hold for rec, leaving out the time. A
// lost or refused target's record never meets them, so the Hub never
// looks up or cancels a job there.
func (r Records) evident(rec Record) bool {
	_, connected := r.Connected[rec.Node]
	return connected && rec.Phase == Stale && !rec.stopped() && rec.ID != 0 && rec.Refused && !rec.GoneAt.IsZero()
}

// strand takes rec's stranded job a step on: it looks for the job once
// every other condition holds and StrandedAfter has passed, and cancels
// its run once it's found, if they still hold and no DELETE is out.
func (a *applying) strand(rec *Record) {
	switch rec.Stranding {
	case NotStranded:
		if at := a.r.lookupAt(*rec); !at.IsZero() && !a.now.Before(at) {
			rec.Stranding, rec.CheckAt = Finding, time.Time{}
			a.emit(FindJob{Runner: rec.Name, ID: rec.ID, Target: rec.Target})
		}
	case Found:
		switch {
		case !a.r.evident(*rec) || a.now.Before(rec.GoneAt.Add(StrandedAfter)):
			rec.Stranding = NotStranded
		case !rec.Deleting:
			rec.Stranding = Cancelling
			a.emit(CancelRun{Node: rec.Node, Runner: rec.Name, ID: rec.ID, Target: rec.Target, Run: rec.Run, Repository: rec.Repository, Job: rec.Job})
		}
	}
}

// checkAgain retries rec's lookup on the Hub's backoff, after a lookup
// or a cancel that failed.
func (a *applying) checkAgain(rec *Record) {
	rec.Stranding = NotStranded
	rec.Checks++
	rec.CheckAt = a.now.Add(node.Backoff(rec.Checks))
}

// cancelAnswered records the answer to the cancel of rec's stranded
// job's run. Once GitHub accepted it, the Hub writes it in history and
// sends the registration's DELETE again at once, and never cancels for
// rec again; nor once the run had completed (409), or GitHub refused
// the cancel (403) or no longer has the run (404). A job the fresh read
// found ended is looked for again at the next refused DELETE, and any
// other failure is retried on the Hub's backoff.
func (a *applying) cancelAnswered(rec *Record, e CancelAnswered) {
	switch {
	case e.Ended:
		rec.Stranding, rec.Refused, rec.Checks = NotStranded, false, 0
	case e.Status == 202:
		rec.Stranding, rec.Checks = Settled, 0
		a.emit(RunCancelled{Node: rec.Node, Runner: rec.Name, Run: rec.Run})
		if rec.Phase == Stale && !rec.stopped() && rec.ID != 0 {
			rec.Attempts = 0
			a.delete(rec)
		}
	case e.Status == 409 || e.Status == 403:
		rec.Stranding, rec.Checks = Settled, 0
	default:
		a.checkAgain(rec)
	}
}
