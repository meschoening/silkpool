package slot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/meschoening/silkpool/internal/exposure"
	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/secret"
)

// blockFile is the ledger of the entries Silkpool put on drives
// (exposure.BlockFile).
func (l Layout) blockFile() string { return filepath.Join(l.state(), exposure.BlockFile) }

// driveLabel is the label of the drive check's own launchd job: a look at
// a drive that never answers can't be killed, and mustn't keep the job
// that says whether slots may open.
func (l Layout) driveLabel() string { return l.checkLabel() + ".drives" }

// drivesBound is how long a slot's preparation waits for the attached
// drives' check, which runs its job, bounded by checkBound, up to twice.
const drivesBound = 4 * time.Minute

// drivesState is what the Mac's checks of its attached drives keep.
type drivesState struct {
	driveReport
	// last is what the latest check found, by drive.
	last exposure.DrivesFound
	// stuck is set while a check has outrun its bound, as on a drive
	// that doesn't answer: the checks after it don't wait for it.
	stuck atomic.Bool
}

// checkDrives is the exposure check's part on the Mac's attached drives
// (ADR 0027, #510): it blocks those it can, and keeps what jobs can still
// read there for Drives to report. It closes no slot, whatever happens: a
// check that fails, or doesn't end within its bound, is logged, and what
// the check before found stands.
func (s *Slots) checkDrives(ctx context.Context, a ServiceAccount) {
	left, err := s.boundDrives(ctx, func(ctx context.Context) (error, error) {
		found, left, err := s.findDrives(ctx, a, "")
		s.keepDrives(found, err)
		return left, err
	})
	if left != nil {
		s.logger().Warn("Couldn't take all of Silkpool's guards off the allowed drives, so the next check tries again", "error", secret.Scrub(left.Error()))
	}
	if err != nil && ctx.Err() == nil {
		s.logger().Warn("Couldn't check the attached drives, so their notices stay as they were", "error", secret.Scrub(err.Error()))
	}
}

// keepDrives keeps what a check found, unless it failed with err.
func (s *Slots) keepDrives(found exposure.DrivesFound, err error) {
	if err == nil {
		s.drives.last = found
		s.drives.keep(found.Drives())
	}
}

// AllowDrives keeps allowed, the volume IDs of the drives the operator
// allowed for jobs, for the checks after it (node.ApplyDrives): they
// neither look at those drives nor block them, and take what Silkpool put
// there off.
func (s *Slots) AllowDrives(allowed []string) {
	s.drives.mu.Lock()
	defer s.drives.mu.Unlock()
	s.drives.allowed = slices.Clone(allowed)
}

// CheckDrives checks the attached drives at once, as an allow or a block
// needs before its command returns (ADR 0027, #520), as the exposure check
// does at a slot's preparation (checkDrives), and needs no survey. It
// returns what it found, as Drives would report it, so Drives doesn't
// report it again. What it couldn't take off an allowed drive it names in
// its error, beside what it found. It never turns ownership on.
func (s *Slots) CheckDrives(ctx context.Context) (node.Drives, error) {
	return s.drivesNow(ctx, func(ctx context.Context, a ServiceAccount) (exposure.DrivesFound, error, error) {
		found, left, err := s.findDrives(ctx, a, "")
		if left != nil {
			left = fmt.Errorf("couldn't take all of Silkpool's guards off the allowed drives, which it tries again at the next check: %w", left)
		}
		return found, left, err
	})
}

// BlockDrive is CheckDrives once the operator blocked the drive whose
// volume's ID is id, and alone turns a drive's ownership on: where macOS
// ignores it, and the drive could be blocked if it didn't (blockAsked).
// It returns a node.NotBlocked, beside what it found, if it can't show
// that the drive is blocked for a reason the drive's notice doesn't give.
func (s *Slots) BlockDrive(ctx context.Context, id string) (node.Drives, error) {
	return s.drivesNow(ctx, func(ctx context.Context, a ServiceAccount) (exposure.DrivesFound, error, error) {
		return s.blockAsked(ctx, a, id)
	})
}

// drivesNow runs check as the service account, within its bound, which
// ends it, and returns what it found, with what it left undone.
func (s *Slots) drivesNow(ctx context.Context, check func(context.Context, ServiceAccount) (found exposure.DrivesFound, left, err error)) (node.Drives, error) {
	a, err := s.servedBy(ctx)
	if err != nil {
		return node.Drives{}, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var now node.Drives
	left, err := s.boundDrives(ctx, func(ctx context.Context) (error, error) {
		found, left, err := check(ctx, a)
		s.keepDrives(found, err)
		if err == nil {
			now = s.drives.take()
		}
		return left, err
	})
	if err != nil {
		return node.Drives{}, errors.Join(left, err)
	}
	return now, left
}

// boundDrives runs check, a check of the attached drives, once no other
// runs, and waits for it only so long. One that outruns that, as on a
// drive that doesn't answer, is stuck until it ends, and meanwhile no
// other waits for it. What check leaves undone, and its error, it returns.
func (s *Slots) boundDrives(ctx context.Context, check func(context.Context) (left, err error)) (left, err error) {
	bound := s.drivesBound
	if bound == 0 {
		bound = drivesBound
	}
	late := time.After(bound)
	for !s.drives.checking.TryLock() {
		if s.drives.stuck.Load() {
			return nil, errors.New("the attached drives' last check hasn't ended, so a drive may not be answering")
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-late:
			return nil, fmt.Errorf("another check of the attached drives didn't end within %v", bound)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	type ended struct{ left, err error }
	done := make(chan ended, 1)
	go func() {
		defer s.drives.checking.Unlock()
		defer s.drives.stuck.Store(false)
		left, err := check(ctx)
		done <- ended{left, err}
	}()
	select {
	case e := <-done:
		return e.left, e.err
	case <-late:
		s.drives.stuck.Store(true)
		return nil, fmt.Errorf("the check didn't end within %v: a drive may not be answering", bound)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// blockAsked blocks the drive whose volume's ID is id, which the operator
// asked for, and checks every drive, as findDrives does. Where only
// ignored ownership keeps an entry from holding, it turns ownership on
// first, recorded before it is. If the account can still read the drive
// then, or that can't be told, it puts the drive back as it was: its
// entry off, and its ownership ignored. A drive that's gone meanwhile
// stays as it is, blocked when it's back.
func (s *Slots) blockAsked(ctx context.Context, a ServiceAccount, id string) (found exposure.DrivesFound, left, err error) {
	drives, unread, _, err := s.readDrives(ctx)
	if err != nil {
		return found, nil, err
	}
	i := slices.IndexFunc(drives, func(d exposure.Drive) bool { return id != "" && strings.EqualFold(d.ID, id) && !d.Allowed })
	if i < 0 {
		found, _, err = s.logLeft(s.findDrives(ctx, a, ""))
		// One that can't be read, whose ID doesn't read either, may be it.
		if i := slices.IndexFunc(unread, func(d exposure.Drive) bool { return d.ID == "" || strings.EqualFold(d.ID, id) }); i >= 0 {
			return found, node.NotBlocked{Why: fmt.Sprintf("Silkpool couldn't show that the drive is blocked: the one at %s couldn't be read", secret.Scrub(unread[i].Mount))}, err
		}
		return found, nil, err
	}
	d := drives[i]
	turned, why := false, ""
	switch {
	case d.OwnedAnyway(a.UID):
		why = d.OwnFirst()
	case d.OwnershipHelps(a.UID):
		turned = true
		if err := s.ownDrive(ctx, a, d); err != nil {
			why = "couldn't turn its ownership on: " + err.Error()
		}
	}
	if why == "" {
		found, _, err = s.logLeft(s.findDrives(ctx, a, d.ID))
		why = unblocked(found, d, turned)
		switch {
		case !turned && err != nil:
			return found, nil, err
		case !turned && why != "":
			return found, node.NotBlocked{Why: fmt.Sprintf("Silkpool couldn't show that %s is blocked: %s", d.Name(), why)}, nil
		case err != nil:
			why = "couldn't tell whether its service account can still read it: " + err.Error()
		case why == "":
			return found, nil, nil
		}
	}
	was := ""
	if turned {
		// However this ended, and even if the command is over.
		was = ". Its ownership is as it was"
		if err := s.unguard(context.WithoutCancel(ctx), func(b exposure.Blocked) bool { return b.Volume == d.ID }); err != nil {
			was = ". Silkpool couldn't put it back as it was, and does once the drive is allowed, or Silkpool uninstalled: " + err.Error()
		}
	}
	found, _, err = s.logLeft(s.findDrives(ctx, a, ""))
	return found, node.NotBlocked{Why: fmt.Sprintf("Silkpool couldn't block %s, so jobs can still read it: %s%s", d.Name(), why, was)}, err
}

// unblocked is why the check that found found can't show that d is
// blocked, or "" if it does, or if d is gone, or is open for a reason its
// notice gives; once Silkpool turned d's ownership on, any reason counts.
func unblocked(found exposure.DrivesFound, d exposure.Drive, turned bool) string {
	if slices.ContainsFunc(found.Unread, func(u exposure.Drive) bool { return u.Mount == d.Mount }) {
		return "it couldn't be read"
	}
	if i := slices.IndexFunc(found.Volumes, func(v node.Volume) bool { return v.ID == d.ID }); i >= 0 {
		if v := found.Volumes[i]; v.Open != "" && !v.GuardFailed && turned {
			return v.CantBlock()
		} else if v.Open != "" && !v.GuardFailed {
			return ""
		}
	}
	if why := exposure.At(found.Failed, d.Mount); why != "" {
		return "couldn't put its guard: " + why
	}
	if r := exposure.At(found.Readable, d.Mount); r != "" && !turned {
		return r
	} else if r != "" {
		return "its service account can still read it with its ownership on"
	}
	return ""
}

// logLeft logs what a check left undone on the allowed drives, for a
// command about another drive.
func (s *Slots) logLeft(found exposure.DrivesFound, left, err error) (exposure.DrivesFound, error, error) {
	if left != nil {
		s.logger().Warn("Couldn't take all of Silkpool's guards off the allowed drives, so the next check tries again", "error", secret.Scrub(left.Error()))
	}
	return found, nil, err
}

// ownDrive turns d's ownership on, and records that first.
func (s *Slots) ownDrive(ctx context.Context, a ServiceAccount, d exposure.Drive) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.note(exposure.Blocked{Account: a.GUID, Volume: d.ID, Path: d.Mount, Ownership: true}); err != nil {
		return err
	}
	return exposure.SetOwnership(d.Source, d.ID, true, func(device string, on bool) error { return s.ownership(ctx, device, on) })
}

// setOwnership turns ownership of the volume on device on or off, as
// macOS remembers it on this Mac, for as long as the volume keeps its
// UUID.
func setOwnership(ctx context.Context, device string, on bool) error {
	verb := "disableOwnership"
	if on {
		verb = "enableOwnership"
	}
	ctx, cancel := context.WithTimeout(ctx, commandBound)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "/usr/sbin/diskutil", verb, device).CombinedOutput(); err != nil {
		return fmt.Errorf("diskutil %s %s: %w: %s", verb, device, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// readDrives reads the attached drives, each with whether it's allowed
// and whether Silkpool turned its ownership on, and takes what Silkpool
// put on the allowed ones off them; what it couldn't is in left. A record
// that Silkpool turned ownership on is dropped once macOS ignores it
// again, since whoever turns it on after that isn't Silkpool.
func (s *Slots) readDrives(ctx context.Context) (drives, unread []exposure.Drive, left, err error) {
	drives, unread, err = s.attached([]string{s.Root, s.Logs, s.madeRoot()})
	if err != nil {
		return nil, nil, nil, err
	}
	ledger, left := s.blocked()
	owned := func(id string) bool {
		return slices.ContainsFunc(ledger, func(b exposure.Blocked) bool { return b.Ownership && b.Volume == id })
	}
	var stale []string
	for i := range drives {
		d := &drives[i]
		d.Allowed = s.drives.allows(d.ID)
		d.OwnershipOn = !d.IgnoresOwnership && owned(d.ID)
		if !d.Allowed && d.IgnoresOwnership && owned(d.ID) {
			stale = append(stale, d.ID)
		}
	}
	if len(stale) > 0 {
		left = errors.Join(left, s.writeLedger(slices.DeleteFunc(ledger, func(b exposure.Blocked) bool { return b.Ownership && slices.Contains(stale, b.Volume) })))
	}
	// Found by the ledger, so also off one that can't be read.
	err = s.unguard(ctx, func(b exposure.Blocked) bool { return s.drives.allows(b.Volume) })
	left = errors.Join(left, err)
	for i := range drives {
		if d := &drives[i]; err == nil && d.Allowed && d.OwnershipOn {
			d.OwnershipOn, d.IgnoresOwnership = false, true
		}
	}
	return drives, unread, left, nil
}

// findDrives looks at each attached drive as a, the service account, in
// the drive check's job; puts an entry that denies a on each a could read
// whose permissions hold (exposure.Drive.Blocks); and looks again, so only
// what a can still read is found. A drive that turns out to take no entry
// as it's put, as a write-protected one, is an open drive. An entry that
// fails otherwise is logged, and the second look finds what it left. Of a
// drive that couldn't be read, what the last check found stands. An
// allowed drive it leaves alone, once what Silkpool put there is off; what
// it couldn't take off is in left (readDrives). The drive whose volume's
// ID is asked, if any, is the one the operator is blocking.
func (s *Slots) findDrives(ctx context.Context, a ServiceAccount, asked string) (found exposure.DrivesFound, left, err error) {
	drives, unread, left, err := s.readDrives(ctx)
	if err != nil {
		return found, nil, err
	}
	for i := range drives {
		drives[i].Asked = asked != "" && drives[i].ID == asked && !drives[i].Allowed
	}
	var looked []exposure.Look
	look := func() error {
		var paths []string
		for _, d := range drives {
			paths = append(paths, d.Looks(a.UID)...)
		}
		if len(paths) == 0 {
			return nil
		}
		rep, err := s.runHelper(ctx, a, exposure.Request{Look: paths}, s.checkBound)
		looked = rep.Looked
		return err
	}
	if err := look(); err != nil {
		return found, left, err
	}
	// One mounted on another goes first, so the way to a cache on it opens
	// only once what's beside that is blocked.
	slices.SortFunc(drives, func(a, b exposure.Drive) int { return strings.Compare(a.Mount, b.Mount) })
	put := false
	var failed []exposure.Finding
	for i := range slices.Backward(drives) {
		any, err := s.blockDrive(a, &drives[i], looked)
		put = put || any
		if err != nil {
			failed = append(failed, exposure.Finding{Mount: drives[i].Mount, Detail: err.Error()})
		}
	}
	if put {
		if err := look(); err != nil {
			return found, left, err
		}
	}
	found = exposure.FindDrives(drives, a.UID, looked).Carry(s.drives.last, unread, s.drives.allows)
	found.Failed = failed
	return found, left, nil
}

// blockDrive puts the entries that keep a off d, given what a's looks
// found, and reports whether there were any to put, and why one that
// couldn't be. What's beside the way to the cache goes before
// the way (Drive.Blocks).
func (s *Slots) blockDrive(a ServiceAccount, d *exposure.Drive, looked []exposure.Look) (any bool, failed error) {
	blocks := d.Blocks(a.UID, looked)
	for _, b := range blocks {
		err := s.block(a, d.Mount, b)
		switch {
		case err == nil:
		case exposure.Unwritable(err):
			d.ReadOnly = true
			return true, err
		case exposure.NoACLs(err):
			d.NoPermissions = true
			return true, err
		default:
			failed = errors.Join(failed, err)
			s.logger().Warn("Couldn't keep jobs off something on an attached drive", "path", secret.Scrub(b.Path), "error", secret.Scrub(err.Error()))
		}
	}
	return len(blocks) > 0, failed
}

// putBlock puts b on the drive mounted at mount, denying a, and records it
// in the ledger first.
func (s *Slots) putBlock(a ServiceAccount, mount string, b exposure.Block) error {
	ledger, err := s.blocked()
	if err != nil {
		return err
	}
	k := exposure.Blocker{Account: a.GUID, Ledger: ledger, Note: s.note}
	return k.Put(mount, b)
}

// note records b in the ledger, on the disk.
func (s *Slots) note(b exposure.Blocked) error {
	f, err := openLedger(s.blockFile())
	if err != nil {
		return fmt.Errorf("can't open the record of what Silkpool guards: %w", err)
	}
	return errors.Join(noteLine(f, b.Line()), f.Close())
}

// blocked reads the ledger of the entries Silkpool put on drives.
func (s *Slots) blocked() ([]exposure.Blocked, error) {
	b, err := os.ReadFile(s.blockFile())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("can't read the record of what Silkpool guards: %w", err)
	}
	return exposure.ParseBlocked(b), nil
}

// unblockDrives takes Silkpool's entries off every attached drive, as the
// ledger records them, and turns ownership back off where Silkpool turned
// it on, for an uninstall.
func (s *Slots) unblockDrives(ctx context.Context) error {
	err := s.unguard(ctx, func(exposure.Blocked) bool { return true })
	if err != nil {
		err = fmt.Errorf("%w. Eject the drive, or make it writable", err)
	}
	return err
}

// unguard takes what the ledger records and which names off every attached
// drive (exposure.Unblock), and keeps in the ledger only the rest and
// what's left: what's on a drive that isn't attached, and what it couldn't
// take off, which its error names, as on a drive that can't be written to
// now.
func (s *Slots) unguard(ctx context.Context, which func(exposure.Blocked) bool) error {
	ledger, err := s.blocked()
	if err != nil {
		return err
	}
	var off, rest []exposure.Blocked
	for _, b := range ledger {
		if which(b) {
			off = append(off, b)
		} else {
			rest = append(rest, b)
		}
	}
	if len(off) == 0 {
		return nil
	}
	left, err := s.unblock(off, func(m exposure.Mount, id string) error {
		return exposure.SetOwnership(m, id, false, func(device string, on bool) error { return s.ownership(ctx, device, on) })
	})
	return errors.Join(err, s.writeLedger(append(rest, left...)))
}

// writeLedger makes ledger the ledger.
func (s *Slots) writeLedger(ledger []exposure.Blocked) error {
	var b []byte
	for _, p := range ledger {
		b = append(b, p.Line()...)
	}
	return writeRecord(s.blockFile(), strings.TrimSuffix(string(b), "\n"))
}

// containers reads the Mac's APFS containers from list, what diskutil apfs
// list prints. While another disk comes or goes, that may lack them, so a
// list that doesn't read is asked for again, twice.
func containers(list func() ([]byte, error)) (cs []exposure.APFSContainer, err error) {
	for range 3 {
		b, listErr := list()
		if listErr != nil {
			return nil, listErr
		}
		if cs, err = exposure.ParseAPFSList(b); err == nil {
			return cs, nil
		}
	}
	return nil, err
}

// readAttached reads the Mac's attached drives (exposure.Attached), each
// with the folders on it on the way to needs, what the service account
// must reach. One that can't be read it logs, and has in unread, with its
// ID if that read, so it
// keeps no other from being checked.
func readAttached(needs []string) (drives, unread []exposure.Drive, err error) {
	mounts, err := exposure.Mounts()
	if err != nil {
		return nil, nil, err
	}
	mounts, err = exposure.Attached(mounts, func() ([]exposure.APFSContainer, error) { return containers(apfsList) })
	if err != nil {
		return nil, nil, err
	}
	needs = slices.DeleteFunc(needs, func(p string) bool { return p == "" })
	for _, m := range mounts {
		d, err := exposure.ReadDrive(m)
		if err == nil {
			err = d.ReadWay(needs)
		}
		switch {
		case err == nil:
			drives = append(drives, d)
		case !errors.Is(err, fs.ErrNotExist): // one that's gone was ejected meanwhile
			unread = append(unread, d)
			slog.Default().Warn("Couldn't read an attached drive", "drive", secret.Scrub(m.Point), "error", secret.Scrub(err.Error()))
		}
	}
	return drives, unread, nil
}

// readView reads the folders whose entries the read check probes: the
// top of the file system, /Users and /Volumes, where it marks each that a
// volume is mounted at, by the mount table. What another drive is
// mounted over it leaves out.
func readView() (exposure.View, error) {
	var v exposure.View
	mounts, err := exposure.Mounts()
	if err != nil {
		return v, err
	}
	for _, read := range []struct {
		dir  string
		into *[]exposure.Entry
	}{{"/", &v.Top}, {"/Users", &v.Users}, {"/Volumes", &v.Volumes}} {
		if exposure.Elsewhere(mounts, read.dir) {
			continue // a drive is mounted over it
		}
		if *read.into, err = entries(read.dir, mounts); err != nil {
			return v, err
		}
	}
	return v, nil
}

// entries returns the entries in dir, each with whether it's a link, and
// whether a volume of mounts is mounted there.
func entries(dir string, mounts []exposure.Mount) ([]exposure.Entry, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var list []exposure.Entry
	for _, e := range des {
		p := filepath.Join(dir, e.Name())
		list = append(list, exposure.Entry{Name: e.Name(), Link: e.Type()&os.ModeSymlink != 0,
			Mounted: slices.ContainsFunc(mounts, func(m exposure.Mount) bool { return m.At() == p })})
	}
	return list, nil
}
