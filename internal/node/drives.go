package node

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/meschoening/silkpool/internal/availability"
)

// A node's drives are in "An attached drive never closes a node's
// slots", ADR 0027 (#507, #512). Each attached drive but the system
// drive is blocked, allowed or open: Silkpool keeps its service account
// off a blocked drive, the operator let jobs use an allowed one, and an
// open one is a drive Silkpool can't keep the account off. Only the node
// itself allows a drive, or blocks it again; the Hub shows the drives
// and can't change them.

// Drives reports what the machine's latest exposure check found on the
// drives other than the system drive, which closes no slot (ADR 0027,
// #507): each open drive, a drive Silkpool can't keep its service
// account off, and the entries elsewhere the account can still read
// after the guard. Each is shown in a condition notice, about the node,
// until a check no longer finds it. The agent reports it after each
// check, at a slot's preparation and with its survey, whether the check
// passed or not, and after each allow or block. It changes neither the
// node's state nor its intent. A Windows agent reports it, and a Mac's.
type Drives struct {
	// Open are the open drives' notices' details, one each, as the check
	// words them (winexposure.OpenDetail, exposure.FindDrives), in the
	// order it lists them.
	Open []string
	// Readable is the detail of the notice about the entries the guard
	// left readable, naming the first (winexposure.ReadableDetail), or ""
	// for none.
	Readable string
	// System is the system drive's letter, such as C:, or a Mac's mount
	// point, /, which can't be allowed, or "" from an agent that doesn't
	// list its drives (#512).
	System string
	// Volumes are the attached drives but the system drive, as the check
	// found them, letters first, in order, then those without, which
	// `silkpool drives` and the Hub's node page list (#512).
	Volumes []Volume
}

func (Drives) event() {}

// A Volume is an attached drive other than the system drive, as the
// latest check found it.
type Volume struct {
	// ID is its volume's ID, which a reformat changes: on Windows, the
	// volume's GUID and its serial number, and on a Mac the volume's UUID,
	// or "" for a file system that gives none, whose drive can't be
	// allowed (availability.AllowedDrive).
	ID string
	// Name is its drive letter, such as I:, or its mount point, such as
	// /Volumes/LexarExternal, or "" for none.
	Name       string
	Label      string
	FileSystem string
	// Open is the detail of its open drive's notice, while the check
	// finds that Silkpool can't keep jobs off it, or "". An allowed
	// drive's isn't looked at, so it's "".
	Open string
	// NoPermissions reports a file system that keeps no permissions,
	// such as exFAT, and ReadOnly a drive that can't be written to: where
	// Silkpool can't put a guard, so it can't block the drive.
	NoPermissions, ReadOnly bool
	// IgnoresOwnership reports a drive macOS ignores ownership on, which
	// `silkpool drives block` turns on; AccountOwns one whose top folder
	// macOS counts Silkpool's service account as the owner of, so it could
	// take any guard off; and OwnershipOn one whose ownership Silkpool
	// turned on, as the operator blocked it (#520).
	IgnoresOwnership, AccountOwns, OwnershipOn bool
	// GuardFailed reports a Mac's drive whose permissions hold, but whose
	// guard couldn't be put, so jobs can read it. Open is then the
	// readable-entry notice's detail, which names it.
	GuardFailed bool
}

// CantBlock is why Silkpool can't keep jobs off v, an open drive, within a
// sentence: "its file system, exFAT, keeps no permissions".
func (v Volume) CantBlock() string {
	switch {
	case v.ReadOnly:
		return "it can't be written to"
	case v.NoPermissions:
	case v.IgnoresOwnership:
		return OwnershipIgnored
	case v.AccountOwns:
		return AccountOwnsTop
	case v.GuardFailed:
		return "Silkpool couldn't put its guard on it"
	}
	return fmt.Sprintf("its file system, %s, keeps no permissions", v.FileSystem)
}

// Allowed returns the drive v is, as an allowed drive.
func (v Volume) Allowed() availability.AllowedDrive {
	return availability.AllowedDrive{ID: v.ID, Name: v.Name, Label: v.Label, FileSystem: v.FileSystem}
}

// DriveName names a drive by its letter or mount point, name, and its
// label, as a sentence does: I: (LEXARSSD), I:, or, for one with no
// letter, the drive LEXARSSD, which has no letter.
func DriveName(name, label string) string {
	switch {
	case name != "" && label != "":
		return fmt.Sprintf("%s (%s)", name, label)
	case name != "":
		return name
	case label != "":
		return fmt.Sprintf("the drive %s, which has no letter", label)
	}
	return "a drive with no letter or label"
}

// OpenDriveDetail is an open drive's notice, the same on every OS: the
// drive, as DriveName names it, why Silkpool can't keep jobs off it, as a
// sentence without its period, and what can be done.
func OpenDriveDetail(name, why, fix string) string {
	return fmt.Sprintf("Jobs can read %s. %s, so Silkpool can't keep jobs off it. %s", name, why, fix)
}

// KeepsNoPermissions is why Silkpool can't keep jobs off a drive of
// fileSystem, such as exFAT, for OpenDriveDetail.
func KeepsNoPermissions(fileSystem string) string {
	return fmt.Sprintf("Its file system, %s, keeps no permissions", fileSystem)
}

// Why Silkpool can't keep jobs off a Mac's drive whose file system keeps
// permissions, for OpenDriveDetail.
const (
	OwnershipIgnored = "macOS ignores ownership on it"
	AccountOwnsTop   = "Silkpool's service account counts as the owner of its top folder"
)

// NotBlocked is a drive the operator blocked that Silkpool couldn't show
// it keeps jobs off, as Why says: the drive is as it was before, open, and
// its allow is forgotten (#520).
type NotBlocked struct{ Why string }

func (e NotBlocked) Error() string { return e.Why }

// The reasons the node refuses allowing or blocking a drive.
var (
	// ErrDrivesNotLocal refuses allowing or blocking a drive from
	// anywhere but the node itself (ADR 0027).
	ErrDrivesNotLocal = errors.New("only the node itself allows a drive for jobs or blocks it again, from its tray or its CLI: " +
		"the Hub shows a node's drives and can't change them, so someone who gets into the Hub can't open a drive to jobs")
	// ErrNoDrives refuses allowing or blocking a drive on Linux, so far
	// (#511).
	ErrNoDrives = errors.New("only a Windows or a Mac node's drives can be allowed for jobs so far")
	// ErrDrivesUnlisted refuses allowing or blocking a drive on a node
	// whose agent hasn't listed its drives yet.
	ErrDrivesUnlisted = errors.New("this node's drives haven't been looked at yet: try again in a minute")
	// ErrNoSuchDrive refuses a drive the node has no attached drive or
	// allow of. Its message names the drive.
	ErrNoSuchDrive = errors.New("no such drive is attached")
	// ErrDriveGone refuses allowing a drive a surface named by the ID it
	// showed, as the tray's Allow for jobs does, that isn't attached any
	// more: it's gone, or reformatted, or another drive has its letter.
	// It's stale, so errors.Is finds availability.ErrStale too. Its
	// message names the drive.
	ErrDriveGone = fmt.Errorf("that drive isn't attached any more: %w", availability.ErrStale)
	// ErrSystemDrive refuses allowing or blocking the system drive,
	// which Silkpool always keeps jobs off. Its message names the drive.
	ErrSystemDrive = errors.New("that's the system drive, which Silkpool always keeps jobs off")
)

// A refusal is a refusal with a message of its own, naming what it's
// about, which errors.Is finds as err.
type refusal struct {
	err error
	msg string
}

func (r refusal) Error() string { return r.msg }
func (r refusal) Unwrap() error { return r.err }

// driveEvent returns the event e, a command, applies, or what the
// node's own rules refuse of it: allowing or blocking a drive from
// anywhere but the node itself, or on Linux, the system
// drive, or a drive the node doesn't know. It resolves the drive the
// command names, by its letter or mount point, or its ID, among the
// attached drives, then the allowed ones, and returns the command with
// the drive as the node knows it, for history. A drive named by ID alone
// as a surface saw it, as the tray's Allow for jobs names it, that
// isn't attached any more is stale: it's gone, or reformatted, or
// another drive has its letter.
func (n Node) driveEvent(e Command) (availability.Event, error) {
	var named availability.AllowedDrive
	allow := false
	switch d := e.Event.(type) {
	case availability.AllowDrive:
		named, allow = d.Drive, true
	case availability.BlockDrive:
		named = d.Drive
	default:
		return e.Event, nil
	}
	switch {
	case !e.Local:
		return nil, ErrDrivesNotLocal
	case n.Machine.Linux:
		return nil, ErrNoDrives
	case n.Drives.System == "":
		return nil, ErrDrivesUnlisted
	}
	name := n.typed(named.Name)
	if named.ID == "" && n.sameDrive(name, n.Drives.System) {
		what := "only another drive can be allowed for jobs"
		if !allow {
			what = "it can't be allowed, so there's nothing to block"
		}
		return nil, refusal{ErrSystemDrive, fmt.Sprintf("%s is the system drive, which Silkpool always keeps jobs off: %s", n.Drives.System, what)}
	}
	letter, letters := "another drive has its letter", "letter"
	if n.Machine.MacOS {
		letter, letters = "another drive is mounted in its place", "mount point"
	}
	drive, ok := n.FindDrive(named)
	switch {
	case ok && allow && drive.ID == "":
		return nil, refusal{ErrNoSuchDrive, fmt.Sprintf("%s can't be allowed for jobs: its file system, %s, gives it no ID to know it by",
			DriveName(drive.Name, drive.Label), drive.FileSystem)}
	case ok && allow:
		return availability.AllowDrive{Drive: drive}, nil
	case ok:
		return availability.BlockDrive{Drive: drive}, nil
	case named.ID != "" && named.Name != "" || named.ID != "" && allow:
		return nil, refusal{ErrDriveGone, fmt.Sprintf("%s isn't attached any more, or it was reformatted, or %s, so nothing changed",
			DriveName(named.Name, named.Label), letter)}
	}
	if name == "" {
		name = named.ID
	}
	return nil, refusal{ErrNoSuchDrive, fmt.Sprintf("no drive called %s is attached to this node, or allowed for jobs: silkpool drives lists them, by %s and by ID", name, letters)}
}

// FindDrive returns the drive named, as the node knows it: the
// attached drive of its ID, if it has one, or else of its letter, mount
// point or ID, as its Name, or else the allowed drive so named, which
// is away.
func (n Node) FindDrive(named availability.AllowedDrive) (availability.AllowedDrive, bool) {
	id, name := named.ID, n.typed(named.Name)
	if id != "" {
		if i := slices.IndexFunc(n.Drives.Volumes, func(v Volume) bool { return strings.EqualFold(v.ID, id) }); i >= 0 {
			return n.Drives.Volumes[i].Allowed(), true
		}
		if i := slices.IndexFunc(n.Availability.Drives, func(d availability.AllowedDrive) bool { return d.Is(id) }); i >= 0 && name == "" {
			return n.Availability.Drives[i], true
		}
		return availability.AllowedDrive{}, false
	}
	if name == "" {
		return availability.AllowedDrive{}, false
	}
	if i := slices.IndexFunc(n.Drives.Volumes, func(v Volume) bool { return n.sameDrive(name, v.Name) || strings.EqualFold(name, v.ID) }); i >= 0 {
		return n.Drives.Volumes[i].Allowed(), true
	}
	if i := slices.IndexFunc(n.Availability.Drives, func(d availability.AllowedDrive) bool { return d.Is(name) || n.sameDrive(name, d.Name) }); i >= 0 {
		return n.Availability.Drives[i], true
	}
	return availability.AllowedDrive{}, false
}

// typed is the drive's name as an operator typed it, without the spaces
// around it, which only a Mac's mount point may end with.
func (n Node) typed(name string) string {
	if n.Machine.MacOS {
		return name
	}
	return strings.TrimSpace(name)
}

// sameDrive reports whether name, as an operator typed it, names the
// drive whose letter or mount point is drive: I, I: and I:\ all name
// I:, ignoring case, and a mount point matches with or without its last
// backslash. On a Mac, a mount point is a path, which matches with or
// without its last slash.
func (n Node) sameDrive(name, drive string) bool {
	if n.Machine.MacOS {
		return name != "" && drive != "" && path.Clean(name) == path.Clean(drive)
	}
	trim := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, "/", `\`), `\`) }
	name, drive = trim(name), trim(drive)
	if name == "" || drive == "" {
		return false
	}
	if len(name) == 1 && len(drive) == 2 && drive[1] == ':' {
		name += ":"
	}
	return strings.EqualFold(name, drive)
}

// ApplyDrives tells the agent the drives the operator allowed for jobs,
// by their volumes' IDs, which the exposure check neither looks at nor
// guards, and whose guards it takes off (ADR 0027). The agent applies
// one as it starts while any is allowed, and each time they change.
type ApplyDrives struct{ Allowed []string }

func (ApplyDrives) effect() {}

// drives tells the agent the drives allowed for jobs, as one
// ApplyDrives, whenever they change, and as the agent starts while any
// is allowed, since the agent keeps nothing of them. It comes before the
// reply to the command that changed them, so the agent has them by the
// time its caller hears the reply.
func (a *applying) drives(e Event, before Node) {
	now, was := a.n.Availability.AllowedIDs(), before.Availability.AllowedIDs()
	_, started := e.(Started)
	if !slices.Equal(now, was) || started && len(now) > 0 {
		a.emit(ApplyDrives{Allowed: now})
	}
}
