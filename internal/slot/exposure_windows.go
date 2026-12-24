package slot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/secret"
	"github.com/meschoening/silkpool/internal/winaccount"
	"github.com/meschoening/silkpool/internal/winexposure"
	"github.com/meschoening/silkpool/internal/winslot"
)

// The exposure check and the shared-places sweep are in "Define how the
// agent runs and launches slots on each OS", ADRs 0005 and 0018, and "Use
// one Silkpool service account per machine instead of per-slot accounts"
// (#214). What they decide, and how they look, is in
// internal/winexposure.

// SurveyEvery is how often the shared places are worked out again: the
// agent surveys as it starts and daily (#19).
const SurveyEvery = 24 * time.Hour

// A failed survey is tried again once firstRetry has passed, and each
// time it fails again in a row, twice as long, up to lastRetry. A survey
// walks the whole system drive, so a machine where it keeps failing
// isn't walked again at every slot's preparation (#284). The agent's
// own survey, as it starts and every SurveyEvery, runs regardless.
const (
	firstRetry = 5 * time.Minute
	lastRetry  = 6 * time.Hour
)

// retryAfter is how long after the latest of failures surveys that
// failed in a row the next is due.
func retryAfter(failures int) time.Duration {
	wait := firstRetry
	for i := 1; i < failures && wait < lastRetry; i++ {
		wait *= 2
	}
	return min(wait, lastRetry)
}

// A survey is the latest survey, as Silkpool saves it: when it ran, the
// system drive it walked, what it found, or why it failed, and how many
// surveys in a row have failed with it.
type survey struct {
	Time     time.Time `json:"time"`
	System   string    `json:"system,omitempty"`
	Error    string    `json:"error,omitempty"`
	Failures int       `json:"failures,omitempty"`
	winexposure.Report
}

// surveyFile is the file in the agent's state that keeps the latest
// survey, which no slot may open.
func (l Layout) surveyFile() string { return filepath.Join(l.state(), winexposure.SurveyFile) }

// guardFile is the file in the agent's state that records each folder a
// survey guarded (winexposure.GuardFile), which the uninstall reads to
// take the guards away.
func (l Layout) guardFile() string { return filepath.Join(l.state(), winexposure.GuardFile) }

// Survey works out the machine's shared places: the folders outside
// Silkpool's own where the service account can create entries. It logs
// on as the account, as a slot host does for its listener (S4U, Batch,
// winslot.LogonToken), and walks, in the agent's own process, as
// LocalSystem acting as the account through that token, the whole
// system drive, but the homes in Users, the account's own profile and
// Silkpool's own folders, and each other volume's root by itself, but
// Windows' own (winexposure.Survey, ADR 0027). It guards the shared places in the folders of
// the OS's software, recording each in the agent's state first (ADR
// 0019). It saves what it found, for Check, which counts those it
// couldn't guard, and for the sweep. A survey that fails is saved as
// failed, so the check and the sweep fail closed until one succeeds.
//
// It holds the slots' lock for reading, as a runner does, since the
// account-wide clean disables the account, which refuses its logon.
// Surveys take turns. The agent surveys as it starts and every
// SurveyEvery after; on the VM, #19's walk of the system drive took 80 s.
func (s *Slots) Survey(ctx context.Context) error {
	s.surveying.Lock()
	defer s.surveying.Unlock()
	return s.survey(ctx)
}

// SurveyAndCheck is the agent's own survey, as it starts and every
// SurveyEvery: Survey, then, once it's succeeded, the exposure check
// (Check), so the drives other than the system drive are looked at on
// an idle node too, for Drives to report (ADR 0027). A hit fails no
// survey: the next slot's preparation names it.
func (s *Slots) SurveyAndCheck(ctx context.Context) error {
	if err := s.Survey(ctx); err != nil {
		return err
	}
	var hit *winexposure.Exposed
	if err := s.Check(ctx); err != nil && !errors.As(err, &hit) {
		return fmt.Errorf("surveyed, but %w", err)
	}
	return nil
}

// survey is Survey, with the surveys' turn taken.
func (s *Slots) survey(ctx context.Context) error {
	s.use.RLock()
	defer s.use.RUnlock()
	sid, err := s.serviceSID()
	saved := survey{Time: s.now().UTC()}
	if err == nil {
		saved.System, saved.Report, err = s.surveyAs(ctx, sid)
	}
	if err != nil {
		// A failure's wait runs from when it failed: a survey may take
		// minutes.
		saved = survey{Time: s.now().UTC(), Error: err.Error(), Failures: s.failedSurveys() + 1, Report: winexposure.Report{SID: sid}}
	}
	return errors.Join(err, s.saveSurvey(saved))
}

func (s *Slots) surveyAs(ctx context.Context, sid string) (string, winexposure.Report, error) {
	v, own, a, done, err := s.lookAs(sid)
	if err != nil {
		return "", winexposure.Report{}, err
	}
	defer done()
	// The cache's root is the slots' own, wherever the operator put it
	// (#381): a survey that walked it would count its folders shared
	// places, which the clean's sweep would empty.
	skip := []string{s.Root, s.Logs}
	if root := s.madeRoot(); root != "" {
		skip = append(skip, root)
	}
	req := v.Request(own, skip...)
	if s.scope != nil {
		req = winexposure.Request{Walk: s.scope, Skip: req.Skip}
	}
	note, closeLedger, err := s.ledger()
	if err != nil {
		return "", winexposure.Report{}, err
	}
	defer closeLedger()
	req.Note = note
	rep, err := winexposure.Survey(ctx, a, req)
	if err != nil {
		return "", winexposure.Report{}, fmt.Errorf("can't work out where the service account can write: %w", err)
	}
	return v.System, rep, nil
}

// ledger opens the guard ledger to append to it, and returns a Note
// that records a place in it, which the caller calls close after. Each
// line is on the disk before the place is guarded, so no guard
// outlives its record.
func (s *Slots) ledger() (note func(winexposure.Place) error, close func() error, err error) {
	f, err := openLedger(s.guardFile())
	if err != nil {
		return nil, nil, fmt.Errorf("can't open the record of what Silkpool guards: %w", err)
	}
	return func(p winexposure.Place) error { return noteLine(f, winexposure.GuardLine(p)) }, f.Close, nil
}

// lookAs reads what the check and the survey look at, and logs on as
// the account sid, for them to act as. done closes its token.
func (s *Slots) lookAs(sid string) (v winexposure.View, own string, a winexposure.Account, done func(), err error) {
	if v, err = s.readView(); err != nil {
		return v, "", a, nil, fmt.Errorf("can't read what the service account may see: %w", err)
	}
	if own, err = s.profileOf(sid); err != nil {
		return v, "", a, nil, fmt.Errorf("can't read where the service account's profile is: %w", err)
	}
	if a.SID, err = windows.StringToSid(sid); err != nil {
		return v, "", a, nil, fmt.Errorf("the service account's SID %q: %w", sid, err)
	}
	// It acts as the token a job runs as: the account's, as its logon
	// gives it (ADR 0023).
	if a.Token, err = s.logOn(s.Account.Name, sid); err != nil {
		return v, "", a, nil, fmt.Errorf("can't log on as the service account: %w", err)
	}
	return v, own, a, func() { a.Token.Close() }, nil
}

// serviceSID reads the service account's SID, as the agent recorded it
// (winaccount.Keep).
func (s *Slots) serviceSID() (string, error) {
	sid, err := winaccount.ReadRecord(s.accountRecord())
	if err == nil && sid == "" {
		err = errors.New("no SID is recorded for it")
	}
	if err != nil {
		return "", fmt.Errorf("can't read the service account: %w", err)
	}
	return sid, nil
}

// failedSurveys is how many surveys in a row the latest survey saved
// ends, or 0 if it succeeded or can't be read.
func (s *Slots) failedSurveys() int {
	var sv survey
	b, err := os.ReadFile(s.surveyFile())
	if err != nil || json.Unmarshal(b, &sv) != nil || sv.Error == "" {
		return 0
	}
	return max(sv.Failures, 1)
}

// saveSurvey saves sv as the latest survey.
func (s *Slots) saveSurvey(sv survey) error {
	b, err := json.Marshal(sv)
	if err == nil {
		err = writeRecord(s.surveyFile(), string(b))
	}
	if err != nil {
		return fmt.Errorf("can't save the shared places: %w", err)
	}
	return nil
}

// errNoSurvey is a machine whose shared places haven't been worked out.
var errNoSurvey = errors.New("the shared places haven't been worked out yet, so nothing shows where the service account can write outside its own folders")

// readSurvey reads the latest survey, which must have succeeded, of the
// account sid.
func (s *Slots) readSurvey(sid string) (survey, error) {
	var sv survey
	b, err := os.ReadFile(s.surveyFile())
	if errors.Is(err, fs.ErrNotExist) {
		return sv, errNoSurvey
	}
	if err == nil {
		err = json.Unmarshal(b, &sv)
	}
	switch {
	case err != nil:
		return sv, fmt.Errorf("can't read the shared places: %w", err)
	case sv.Error != "":
		return sv, fmt.Errorf("the last survey couldn't work out where the service account can write outside its own folders: %s", sv.Error)
	case sv.SID != sid:
		return sv, fmt.Errorf("the shared places were worked out for %s, not the service account, %s", sv.SID, sid)
	}
	return sv, nil
}

// Check runs the machine's exposure check as the service account, in
// the runner's context: it logs on as the account as a slot host does,
// and looks, in the agent's own process, as LocalSystem acting as the
// account through that token, at each entry at the top of the system
// drive outside the OS folders, each home in Users but the account's
// own profile, each entry at the top of every other volume but its OS
// folders, or the root alone of one where no guard can be put,
// Silkpool's state and logs, and what's in the cache's folder but the
// folder that's served, which is the slots' own (cacheProbes, #381)
// (winexposure.View, ADR 0027). What the account can read, but
// Silkpool's own, it guards first, and the
// survey's places in the folders of the OS's software it guards again
// (guard, ADR 0020); then it counts what the account can still read, and
// the folders of the OS's software it can still create entries in, or
// that the survey couldn't look inside.
//
// It returns nil if the account can see and change none of them; a
// *winexposure.Exposed naming the first it found; or another error, when
// the survey hasn't succeeded, was of another account, or the check
// can't run, as when the account can't log on. Each fails every slot
// closed. Only what it finds on the system drive, or in what's
// Silkpool's own, is a hit: an open drive, or an entry on another drive
// that the account can still read after the guard, closes nothing, and
// is kept for Drives to report, whether the check passes or not (ADR
// 0027). It holds the slots' lock for reading, as Survey does, and
// takes its turn with CheckDrives, so neither guards a drive by what was
// allowed before the other's (driveState.checking).
func (s *Slots) Check(ctx context.Context) error {
	s.drives.checking.Lock()
	defer s.drives.checking.Unlock()
	s.use.RLock()
	defer s.use.RUnlock()
	sid, err := s.serviceSID()
	if err != nil {
		return err
	}
	sv, err := s.readSurvey(sid)
	if err != nil {
		return err
	}
	v, own, a, done, err := s.lookAs(sid)
	if err != nil {
		return fmt.Errorf("the exposure check couldn't run: %w", err)
	}
	defer done()
	// Guards left on an allowed drive keep jobs off it, which closes no
	// slot: the next check tries again, and so does CheckDrives, which
	// says why.
	_ = s.unguardAllowed(ctx, a, v)
	cache, err := s.cacheProbes()
	if err != nil {
		return fmt.Errorf("the exposure check couldn't read the cache's folder: %w", err)
	}
	private := append([]string{s.state(), s.Logs}, cache...)
	visible, unseen, err := winexposure.Look(ctx, a, v.Probes(own, private...))
	if err != nil {
		return fmt.Errorf("the exposure check couldn't run: %w", err)
	}
	rep, readOnly, err := s.guard(ctx, a, v, own, visible, sv.Report, true)
	if err != nil {
		return fmt.Errorf("the exposure check couldn't run: %w", err)
	}
	if len(visible) > 0 {
		// It looks again at what's there now, so an entry made while it
		// guarded is looked at too.
		if v, err = s.readView(); err == nil {
			visible, unseen, err = winexposure.Look(ctx, a, v.Probes(own, private...))
		}
		if err != nil {
			return fmt.Errorf("the exposure check couldn't run: %w", err)
		}
	}
	found, err := s.findings(ctx, a, v, visible, unseen, readOnly, rep, private)
	if err != nil {
		return fmt.Errorf("the exposure check couldn't run: %w", err)
	}
	s.drives.keep(nodeDrives(found, v))
	if len(found.Hits) > 0 {
		return &winexposure.Exposed{Detail: winexposure.Detail(found.Hits), Hits: found.Hits}
	}
	// The cache's folder, wherever the operator put it, must be one the
	// account's jobs can reach (#381).
	for _, c := range s.served() {
		if err := winexposure.Reaches(a.Token, c.folder); err != nil {
			return fmt.Errorf("%w. Let it list the folder and make files and folders in it, or name another folder for the cache", err)
		}
	}
	return nil
}

// findings splits what a check found on the machine v shows, as
// View.Findings does: visible, what the account could still read after
// the guard, and unseen, what the check couldn't look at, beside rep,
// the latest survey, and readOnly, what the guard found on a volume that
// can't be written to. private are Silkpool's own folders. A drive the
// guard found can't be written to is open only if the account can read
// its root too, so it looks at that root, as the account a.
func (s *Slots) findings(ctx context.Context, a winexposure.Account, v winexposure.View, visible, unseen, readOnly []string, rep winexposure.Report, private []string) (winexposure.Findings, error) {
	var roots []string
	for _, d := range v.Drives {
		if slices.ContainsFunc(readOnly, func(p string) bool { return winexposure.Under(p, d.Root) }) {
			roots = append(roots, d.Root)
		}
	}
	if len(roots) > 0 {
		read, _, err := winexposure.Look(ctx, a, roots)
		if err != nil {
			return winexposure.Findings{}, err
		}
		visible = append(slices.Clone(visible), read...)
	}
	// What holds Silkpool's root or the cache's is its own too, wherever
	// it is: guard leaves it, so it's a hit while the account can read it.
	// Each as it's configured, which its own probe names, and as the
	// drive's listing names it, long, without a \\?\ prefix.
	var ours []string
	for _, p := range slices.Concat(private, []string{s.Root, s.madeRoot()}) {
		if p != "" {
			ours = append(ours, p, canonical(p))
		}
	}
	return v.Findings(visible, unseen, readOnly, rep, ours...), nil
}

// CheckDrives checks the drives other than the system drive at once, as
// an allow or a block needs before its command returns (ADR 0027,
// #512): it takes the guards Silkpool put off each drive allowed for
// jobs (AllowDrives), then does what the exposure check does on every
// other drive, as the service account: it guards what the account can
// read at the top of each, and finds the open drives and the entries it
// still can read (Check). What it finds it returns, as Drives would
// report it, and keeps, so Drives doesn't report it again. Guards it
// couldn't take off an allowed drive it names in its error, beside what
// it found. It needs no survey, and closes no slot. It holds the slots'
// lock for reading, and takes its turn with Check, as Check does.
func (s *Slots) CheckDrives(ctx context.Context) (node.Drives, error) {
	s.drives.checking.Lock()
	defer s.drives.checking.Unlock()
	s.use.RLock()
	defer s.use.RUnlock()
	sid, err := s.serviceSID()
	if err != nil {
		return node.Drives{}, err
	}
	v, own, a, done, err := s.lookAs(sid)
	if err != nil {
		return node.Drives{}, fmt.Errorf("couldn't check the drives: %w", err)
	}
	defer done()
	unguardErr := s.unguardAllowed(ctx, a, v)
	cache, err := s.cacheProbes()
	if err != nil {
		return node.Drives{}, fmt.Errorf("couldn't read the cache's folder, to check the drives: %w", err)
	}
	private := append([]string{s.state(), s.Logs}, cache...)
	probes := func(v winexposure.View) []string {
		return slices.DeleteFunc(v.Probes(own, private...), func(p string) bool {
			return !slices.ContainsFunc(v.Drives, func(d winexposure.Drive) bool { return winexposure.Under(p, d.Root) })
		})
	}
	visible, unseen, err := winexposure.Look(ctx, a, probes(v))
	if err != nil {
		return node.Drives{}, fmt.Errorf("couldn't check the drives: %w", err)
	}
	_, readOnly, err := s.guard(ctx, a, v, own, visible, winexposure.Report{}, false)
	if err != nil {
		return node.Drives{}, fmt.Errorf("couldn't guard the drives: %w", err)
	}
	if len(visible) > 0 {
		if v, err = s.readView(); err == nil {
			visible, unseen, err = winexposure.Look(ctx, a, probes(v))
		}
		if err != nil {
			return node.Drives{}, fmt.Errorf("couldn't check the drives: %w", err)
		}
	}
	found, err := s.findings(ctx, a, v, visible, unseen, readOnly, winexposure.Report{}, private)
	if err != nil {
		return node.Drives{}, fmt.Errorf("couldn't check the drives: %w", err)
	}
	s.drives.keep(nodeDrives(found, v))
	if unguardErr != nil {
		unguardErr = fmt.Errorf("couldn't take all of Silkpool's guards off the allowed drives, which it tries again at the next check: %w", unguardErr)
	}
	return s.drives.take(), unguardErr
}

// AllowDrives keeps allowed, the volume IDs of the drives the operator
// allowed for jobs, for the checks after it (node.ApplyDrives): they
// neither look at those drives nor guard them, and take the guards
// Silkpool put there off. The node's ApplyDrives alone sets it, in the
// order the node changes them.
func (s *Slots) AllowDrives(allowed []string) {
	s.drives.mu.Lock()
	defer s.drives.mu.Unlock()
	s.drives.allowed = slices.Clone(allowed)
	// A drive blocked since is guarded again, so if it's allowed again
	// its guards are taken off again.
	for id := range s.drives.unguarded {
		if !slices.ContainsFunc(allowed, func(a string) bool { return strings.EqualFold(a, id) }) {
			delete(s.drives.unguarded, id)
		}
	}
}

// unguardAllowed takes the guards Silkpool put on each allowed drive v
// shows off, as the guard ledger records them (winexposure.Unguard),
// once for each drive since it was allowed, or since the agent started:
// a drive allowed while the agent was stopped, or whose guards a check
// couldn't take off before, has them taken off now: a drive whose guards
// it couldn't all take off is tried again at the next check, and named
// in the error, while the rest go on. It acts as LocalSystem, on what
// the ledger records for the account a.
func (s *Slots) unguardAllowed(ctx context.Context, a winexposure.Account, v winexposure.View) error {
	var due []winexposure.Drive
	s.drives.mu.Lock()
	for _, d := range v.Drives {
		if d.Allowed && !s.drives.unguarded[strings.ToLower(d.ID)] {
			due = append(due, d)
		}
	}
	// A drive that's away, or was pulled out as its guards came off, is
	// done again when it's back.
	for id := range s.drives.unguarded {
		if !slices.ContainsFunc(v.Drives, func(d winexposure.Drive) bool { return strings.EqualFold(d.ID, id) }) {
			delete(s.drives.unguarded, id)
		}
	}
	s.drives.mu.Unlock()
	if len(due) == 0 {
		return nil
	}
	b, err := os.ReadFile(s.guardFile())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("can't read the record of what Silkpool guards: %w", err)
	}
	ledger := winexposure.ParseGuarded(b)
	var errs []error
	for _, d := range due {
		if places := (winexposure.View{Drives: []winexposure.Drive{d}}).AllowedPlaces(ledger); len(places) > 0 {
			if err := s.machine.Unguard(ctx, a.SID.String(), places); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", node.DriveName(driveName(d), d.Label), err))
				continue
			}
		}
		// Pulled out as its guards came off: done again when it's back.
		// By its volume path, which no other drive given its letter has.
		at := d.Volume
		if at == "" {
			at = d.Root
		}
		if _, err := os.Stat(at); err != nil {
			continue
		}
		// Only while it's still allowed: a block meanwhile guards it again,
		// so an allow after must take the guards off again.
		s.drives.mu.Lock()
		if s.drives.allowsLocked(d.ID) {
			if s.drives.unguarded == nil {
				s.drives.unguarded = map[string]bool{}
			}
			s.drives.unguarded[strings.ToLower(d.ID)] = true
		}
		s.drives.mu.Unlock()
	}
	return errors.Join(errs...)
}

// driveName is the name the drive d is listed by: its letter, or the
// folder it's mounted at, or "" for neither.
func driveName(d winexposure.Drive) string {
	if d.Letter != "" {
		return d.Letter
	}
	return strings.TrimSuffix(d.Mount, `\`)
}

// guard denies the account a, recording each first in the guard ledger,
// what the check found it could read (winexposure.GuardReads), but
// what holds Silkpool's own folders or the account's profile, own, which
// it needs, and what's in the cache's folder, Silkpool's own too (#381),
// each of which stays a hit; and, with places, again, each shared place
// in the folders of the OS's software that the latest survey, rep,
// found, or that a survey guarded, topmost, as the ledger records them,
// since a program may have set its DACL again
// (winexposure.GuardPlaces). It
// returns rep with the places that are guarded now left out (ADR 0020),
// and what it found on a volume that can't be written to. On a volume
// where no guard can be put, and on Windows' own, it puts none
// (View.Guardable, ADR 0027).
func (s *Slots) guard(ctx context.Context, a winexposure.Account, v winexposure.View, own string, visible []string, rep winexposure.Report, places bool) (winexposure.Report, []string, error) {
	system := v.System
	needed := []string{s.Root, s.state(), s.Logs, own}
	root := s.madeRoot()
	reads := slices.DeleteFunc(v.Guardable(visible), func(p string) bool {
		return root != "" && winexposure.Under(canonical(p), canonical(root)) ||
			slices.ContainsFunc(needed, func(n string) bool { return n != "" && winexposure.Under(canonical(n), canonical(p)) })
	})
	inChange := func(p winexposure.Place) bool {
		return slices.ContainsFunc(winexposure.ChangeRoots(system), func(r string) bool { return winexposure.Under(p.Path, r) })
	}
	var changes, others []winexposure.Place
	for _, p := range rep.Places {
		if inChange(p) {
			changes = append(changes, p)
		} else {
			others = append(others, p)
		}
	}
	var tops []winexposure.Place
	if places {
		var err error
		if tops, err = s.guardedTops(); err != nil {
			return rep, nil, err
		}
	}
	var once []winexposure.Place
	for _, p := range tops {
		if inChange(p) && !slices.ContainsFunc(changes, func(c winexposure.Place) bool { return c.Volume == p.Volume && c.ID == p.ID }) {
			once = append(once, p)
		}
	}
	if len(reads) == 0 && len(changes) == 0 && len(once) == 0 {
		return rep, nil, nil
	}
	note, closeLedger, err := s.ledger()
	if err != nil {
		return rep, nil, err
	}
	defer closeLedger()
	// A guard off the system drive is recorded by its volume path, so
	// the uninstall finds a removable drive's under any letter (ADR 0027).
	// The machine's own system drive, not the view's, which a test gives.
	win, err := windows.GetWindowsDirectory()
	if err != nil {
		return rep, nil, err
	}
	readOnly, err := winexposure.GuardReads(ctx, a, reads, filepath.VolumeName(win)+`\`, note)
	if err != nil {
		return rep, nil, err
	}
	still, err := winexposure.GuardPlaces(ctx, a, changes, false, note)
	if err != nil {
		return rep, nil, err
	}
	again, err := winexposure.GuardPlaces(ctx, a, once, true, note)
	if err != nil {
		return rep, nil, err
	}
	rep.Places = slices.Concat(others, still, again)
	return rep, readOnly, nil
}

// driveState is what the latest exposure check found on the drives other
// than the system drive, and what's allowed there. Its checks take turns,
// so neither guards a drive by an allow the other has since seen taken
// back, or takes guards off by one it has seen made.
type driveState struct {
	driveReport
	// unguarded are the allowed drives' volume IDs, in lower case, whose
	// guards a check has taken off since (unguardAllowed).
	unguarded map[string]bool
}

// nodeDrives is what a check found, f, on the machine v shows, in the
// node's words: the open drives' notices, the readable entries', and
// each drive but Windows' own, as `silkpool drives` lists it (#512).
func nodeDrives(f winexposure.Findings, v winexposure.View) node.Drives {
	found := node.Drives{System: strings.TrimSuffix(v.System, `\`)}
	for _, o := range f.Open {
		found.Open = append(found.Open, winexposure.OpenDetail(o))
	}
	if len(f.Readable) > 0 {
		found.Readable = winexposure.ReadableDetail(f.Readable)
	}
	for _, dr := range v.Drives {
		if dr.OS {
			continue
		}
		vol := node.Volume{ID: dr.ID, Name: driveName(dr), Label: secret.Scrub(dr.Label), FileSystem: dr.FileSystem,
			NoPermissions: dr.NoPermissions, ReadOnly: dr.ReadOnly}
		if i := slices.IndexFunc(f.Open, func(o winexposure.Drive) bool { return strings.EqualFold(o.Root, dr.Root) }); i >= 0 {
			vol.Open, vol.ReadOnly = winexposure.OpenDetail(f.Open[i]), f.Open[i].ReadOnly
		}
		found.Volumes = append(found.Volumes, vol)
	}
	return found
}

// canonical is path as the read check names it: without the \\?\
// prefix that takes a path as it is, cleaned, and with each short name
// in it long, as Windows names a folder it lists, if it's there.
func canonical(path string) string {
	path = filepath.Clean(strings.TrimPrefix(path, `\\?\`))
	p, err := windows.UTF16FromString(`\\?\` + path)
	if err != nil {
		return path
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	if n, err := windows.GetLongPathName(&p[0], &buf[0], uint32(len(buf))); err == nil && n > 0 && int(n) < len(buf) {
		return filepath.Clean(strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`))
	}
	return path
}

// guardedTops returns the folders the guard ledger records that no other
// it records is above: those a program may set the DACL of again, which
// the folders below keep their own guards through.
func (s *Slots) guardedTops() ([]winexposure.Place, error) {
	b, err := os.ReadFile(s.guardFile())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("can't read the record of what Silkpool guards: %w", err)
	}
	all := winexposure.ParseGuarded(b)
	return slices.DeleteFunc(slices.Clone(all), func(p winexposure.Place) bool {
		return slices.ContainsFunc(all, func(q winexposure.Place) bool {
			return !strings.EqualFold(q.Path, p.Path) && winexposure.Under(p.Path, q.Path)
		})
	}), nil
}

// Exposure is the exposure check a slot's preparation runs (Check). A
// survey takes a minute or more, so it never runs one itself: without a
// survey that succeeded, as just after the account is made, it starts
// one in the background, and fails closed until it's done. With one
// older than SurveyEvery, as if the agent's daily survey stopped, it
// starts one too, and checks against the latest meanwhile. After a
// survey that failed, it starts one once its wait is over (retryAfter),
// and fails closed, saying when.
func (s *Slots) Exposure(ctx context.Context) error {
	sid, err := s.serviceSID()
	if err != nil {
		return err
	}
	sv, err := s.readSurvey(sid)
	if sv.Error != "" && !s.due(sv, err) {
		return fmt.Errorf("%w; Silkpool works them out again at %s", err, sv.Time.Add(retryAfter(sv.Failures)).Local().Format("15:04"))
	}
	if s.due(sv, err) {
		s.surveyLater()
	}
	switch {
	case errors.Is(err, errNoSurvey):
		return errors.New("the shared places, where the service account can write outside its own folders, are being worked out, which takes a few minutes, and a slot can start once they are")
	case err != nil:
		return fmt.Errorf("%w; Silkpool is working them out again", err)
	}
	return s.Check(ctx)
}

// exposedBy returns the detail of the hit err is, if it's one.
func exposedBy(err error) (string, bool) {
	var hit *winexposure.Exposed
	if !errors.As(err, &hit) {
		return "", false
	}
	return hit.Detail, true
}

// checkAlone is Check, for CheckExposure: unlike Exposure, it never
// starts a survey.
func (s *Slots) checkAlone(ctx context.Context) error { return s.Check(ctx) }

// due reports whether a check should start a survey, given the latest,
// sv, as readSurvey read it with err: when none has succeeded, but a
// survey that failed only once its wait is over (retryAfter), or when
// the latest is SurveyEvery old.
func (s *Slots) due(sv survey, err error) bool {
	switch {
	case sv.Error != "":
		return !s.now().Before(sv.Time.Add(retryAfter(sv.Failures)))
	case err != nil:
		return true
	}
	return s.now().Sub(sv.Time) >= SurveyEvery
}

// surveyLater starts a survey in the background, unless one started so
// is still running. Once it's its turn, it surveys only if a survey is
// still due: the agent's own may have run meanwhile, and failed.
func (s *Slots) surveyLater() {
	if !s.resurveying.CompareAndSwap(false, true) {
		return
	}
	s.surveys.Go(func() {
		defer s.resurveying.Store(false)
		s.surveying.Lock()
		defer s.surveying.Unlock()
		if sid, err := s.serviceSID(); err == nil {
			if sv, err := s.readSurvey(sid); !s.due(sv, err) {
				return
			}
		}
		// A failure is saved, and the next check names it.
		s.survey(context.Background())
	})
}

// sweep empties the shared places, as the latest survey of the account
// sid found them, of what the account owns (winexposure.Sweep). It runs
// in the account-wide clean, once every slot is idle and nothing of the
// account runs, so what it deletes is no running job's. Without a survey
// that succeeded, of this account, it fails, so the clean fails closed.
// It leaves a place on a drive the operator allowed for jobs, which jobs
// may leave what they like on, though a survey from before the allow
// found it (ADR 0027).
func (s *Slots) sweep(ctx context.Context, sid string) error {
	sv, err := s.readSurvey(sid)
	if err != nil {
		return err
	}
	places := sv.Places
	s.drives.mu.Lock()
	anyAllowed := len(s.drives.allowed) > 0
	s.drives.mu.Unlock()
	if anyAllowed {
		v, err := s.readView()
		if err != nil {
			return fmt.Errorf("can't read the machine's drives, to leave the allowed ones: %w", err)
		}
		places = slices.DeleteFunc(slices.Clone(places), func(p winexposure.Place) bool {
			return len(v.AllowedPlaces([]winexposure.Place{p})) > 0
		})
	}
	return s.machine.Sweep(ctx, sid, places)
}

// machineView reads the folders whose entries the read check looks at:
// the system drive's top and its Users folder, and the top of every
// other local volume, fixed, removable or optical, with a letter or
// without (winexposure.Volumes, ADR 0027). A volume that isn't ready,
// as one BitLocker keeps locked, or that's gone since it was listed, as
// a stick pulled out, has nothing anyone can read. Windows' own volumes
// it lists, but doesn't read: nothing looks at them.
//
// It doesn't list the top of a drive allowed reports allowed for jobs,
// which nothing looks at (ADR 0027).
func machineView(allowed func(id string) bool) (winexposure.View, error) {
	win, err := windows.GetWindowsDirectory()
	if err != nil {
		return winexposure.View{}, err
	}
	v := winexposure.View{System: filepath.VolumeName(win) + `\`}
	if v.Top, err = entries(v.System); err != nil {
		return v, err
	}
	if v.Users, err = entries(v.UsersFolder()); err != nil {
		return v, err
	}
	drives, err := winexposure.Volumes(v.System)
	if err != nil {
		return v, fmt.Errorf("can't list the machine's volumes: %w", err)
	}
	for _, d := range drives {
		// The check looks at the root alone of a drive where no guard can
		// be put, so its top isn't listed. One whose top can't be listed
		// it looks at by its root alone too.
		if !d.OS && !d.Unlisted && !d.NoPermissions && !d.ReadOnly && !allowed(d.ID) {
			d.Top, err = entries(d.Root)
			switch {
			case errors.Is(err, windows.ERROR_NOT_READY) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, windows.ERROR_DEVICE_NOT_CONNECTED):
				continue
			case err != nil:
				d.Unlisted = true
			}
		}
		v.Drives = append(v.Drives, d)
	}
	return v, nil
}

// entries returns the entries in dir, each with whether it's a reparse
// point.
func entries(dir string) ([]winexposure.Entry, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var list []winexposure.Entry
	for _, e := range des {
		list = append(list, winexposure.Entry{Name: e.Name(), Link: e.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0})
	}
	return list, nil
}

// profileList is the registry key whose subkeys record each profile, by
// its account's SID.
const profileList = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList`

// profileFolder returns where sid's profile is, as Windows records it,
// or "" if it has none.
func profileFolder(sid string) (string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, profileList+`\`+sid, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer k.Close()
	p, _, err := k.GetStringValue("ProfileImagePath")
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return registry.ExpandString(p)
}

// Unguard takes the guards that deny sid off places, on an allowed
// drive, with the copies of them what was made below since inherited
// (winexposure.UnguardTree).
func (local) Unguard(ctx context.Context, sid string, places []winexposure.Place) error {
	s, err := windows.StringToSid(sid)
	if err != nil {
		return err
	}
	return winexposure.UnguardTree(ctx, s, places)
}

// Sweep empties the shared places of what sid owns (winexposure.Sweep).
func (local) Sweep(ctx context.Context, sid string, places []winexposure.Place) error {
	s, err := windows.StringToSid(sid)
	if err != nil {
		return err
	}
	return winexposure.Sweep(ctx, s, places)
}

// readView reads what the read check looks at: the machine's
// (machineView), unless a test gave its own.
func (s *Slots) readView() (winexposure.View, error) {
	read := func() (winexposure.View, error) { return machineView(s.drives.allows) }
	if s.view != nil {
		read = s.view
	}
	v, err := read()
	for i := range v.Drives {
		v.Drives[i].Allowed = s.drives.allows(v.Drives[i].ID)
	}
	return v, err
}

// logOn logs on as the service account, as a slot host does
// (winslot.LogonToken), unless a test gave its own logon.
func (s *Slots) logOn(account, sid string) (windows.Token, error) {
	if s.logon != nil {
		return s.logon(account, sid)
	}
	return winslot.LogonToken(account, sid)
}

// profileOf returns where sid's profile is (profileFolder), unless a
// test said where.
func (s *Slots) profileOf(sid string) (string, error) {
	if s.profile != nil {
		return s.profile(sid)
	}
	return profileFolder(sid)
}
