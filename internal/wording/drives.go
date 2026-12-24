package wording

import (
	"fmt"
	"slices"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/node"
)

// A node's drives are in "An attached drive never closes a node's
// slots", ADR 0027 (#512). Their words are the same on every OS: each
// drive is blocked, allowed or open, `silkpool drives` lists them, the
// Hub's node page lists them read-only, and `silkpool drives allow` and
// `silkpool drives block` change them at the node.

// The states a drive is in, as `silkpool drives` and the Hub's node
// page list them.
const (
	DriveBlocked = "blocked"
	DriveAllowed = "allowed"
	DriveOpen    = "open"
)

// A DriveLine is one drive as `silkpool drives` and the Hub's node page
// list it.
type DriveLine struct {
	// Name is its letter or mount point, or "" for none; Label and
	// FileSystem are what the OS reports of it, and ID its volume's ID,
	// which allow and block take too.
	Name, Label, FileSystem, ID string
	// State is DriveBlocked, DriveAllowed or DriveOpen.
	State string
	// Note says more, as a sentence: that it's the system drive, that
	// it's allowed and away, or why Silkpool can't keep jobs off an open
	// drive.
	Note string
}

// Drives returns the node's drives as `silkpool drives` lists them: the
// system drive, then each attached drive as the latest check found it,
// then each allowed drive that's away, in the order it was allowed. A
// node whose agent hasn't listed its drives has none.
func (v View) Drives() []DriveLine {
	n := v.Node
	d := n.Drives
	if d.System == "" {
		return nil
	}
	anywhere := "under any letter"
	if n.Machine.MacOS {
		anywhere = "wherever it's mounted"
	}
	lines := []DriveLine{{Name: d.System, State: DriveBlocked, Note: d.System + " is the system drive, which Silkpool always keeps jobs off."}}
	for _, vol := range d.Volumes {
		l := DriveLine{Name: vol.Name, Label: vol.Label, FileSystem: vol.FileSystem, ID: vol.ID, State: DriveBlocked}
		switch {
		case n.Availability.Allowed(vol.ID):
			l.State = DriveAllowed
		case vol.Open != "":
			l.State = DriveOpen
			l.Note = fmt.Sprintf("Silkpool can't keep jobs off %s: %s.", node.DriveName(vol.Name, vol.Label), vol.CantBlock())
		}
		lines = append(lines, l)
	}
	for _, a := range n.Availability.Drives {
		if !slices.ContainsFunc(d.Volumes, func(vol node.Volume) bool { return a.Is(vol.ID) }) {
			lines = append(lines, DriveLine{Name: a.Name, Label: a.Label, FileSystem: a.FileSystem, ID: a.ID, State: DriveAllowed,
				Note: fmt.Sprintf("%s isn't attached. It's allowed whenever it is, %s, unless it's reformatted.", node.DriveName(a.Name, a.Label), anywhere)})
		}
	}
	return lines
}

// DriveAllowedNow is what `silkpool drives allow` says once d is
// allowed: "Allowed I: (LEXARSSD) for jobs. Jobs reach all of it, by its
// own permissions, and Silkpool doesn't guard it until you block it
// again."
func DriveAllowedNow(d availability.AllowedDrive) string {
	return fmt.Sprintf("Allowed %s for jobs. Jobs reach all of it, by its own permissions, and Silkpool doesn't guard it until you block it again.",
		node.DriveName(d.Name, d.Label))
}

// DriveBlockedNow is what `silkpool drives block` says once d's allow is
// taken back, with vol, the drive as the check after found it, if it's
// attached: that Silkpool guards it again, or, for an open drive, that
// it can't, and why, and what can be done. On a Mac, mac, it says so too
// if Silkpool turned the drive's ownership on, which changes who may do
// what there for every account. A running job keeps what it has open.
func DriveBlockedNow(d availability.AllowedDrive, vol *node.Volume, mac bool) string {
	name := node.DriveName(d.Name, d.Label)
	switch {
	case vol == nil && mac:
		return fmt.Sprintf("Blocked %s. It isn't attached: when it is, Silkpool guards it if it can, and shows a notice if it can't.", name)
	case vol == nil:
		return fmt.Sprintf("Blocked %s. It isn't attached, so Silkpool guards it when it is.", name)
	case vol.Open != "":
		what := "Eject it."
		switch {
		case vol.ReadOnly:
		case mac && vol.NoPermissions:
			what = "Eject it, or reformat it as APFS."
		case mac && vol.AccountOwns:
			what = "Eject it, or give that folder an owner, as its notice says."
		case !mac:
			what = "Eject it, or reformat it as NTFS."
		}
		return fmt.Sprintf("Silkpool can't block %s: %s, so jobs can still read it while it's attached. %s", name, vol.CantBlock(), what)
	}
	if mac && vol.OwnershipOn {
		return fmt.Sprintf("Blocked %s: Silkpool turned its ownership on and guards it, so jobs can't read what's on it. Its files' own permissions now apply to every account on this Mac. A job running now keeps the files it has open.", name)
	}
	if mac {
		return fmt.Sprintf("Blocked %s: Silkpool guards it, so jobs can't read what's on it. A job running now keeps the files it has open.", name)
	}
	return fmt.Sprintf("Blocked %s: Silkpool guards it, so jobs can't read what's at its top. A job running now keeps the files it has open.", name)
}

// driveCommand is an allow or a block in words, as history lists it:
// "Allowed I: (LEXARSSD) for jobs".
func driveCommand(e availability.Event) string {
	switch x := e.(type) {
	case availability.AllowDrive:
		return fmt.Sprintf("Allowed %s for jobs", shortDriveName(x.Drive))
	case availability.BlockDrive:
		return fmt.Sprintf("Blocked %s from jobs", shortDriveName(x.Drive))
	}
	return ""
}

// shortDriveName names d within a line: I: (LEXARSSD), I:, or, for one
// with no letter, its label alone.
func shortDriveName(d availability.AllowedDrive) string {
	if d.Name == "" && d.Label != "" {
		return d.Label
	}
	return node.DriveName(d.Name, d.Label)
}
