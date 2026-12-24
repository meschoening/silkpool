package availability

import (
	"fmt"
	"slices"
	"strings"
)

// A node's allowed drives are in "An attached drive never closes a
// node's slots", ADR 0027 (#512). They sit beside the cache and the
// desktop jobs, under the same revision: what the operator set, which
// package node hands to the slots' exposure check.

// An AllowedDrive is a drive the operator let jobs use, at the node: the
// exposure check neither guards it nor looks at it, and a job reaches it
// by the drive's own permissions. It's known by its volume's ID, which a
// reformat changes, so a reformatted drive is a new drive, and isn't
// allowed. Name, Label and FileSystem are what it was known by when it
// was allowed, which is shown while it's away.
type AllowedDrive struct {
	// ID is its volume's ID, as the node's OS words it: on Windows, the
	// volume's GUID and its serial number, and on a Mac the volume's
	// UUID. Allowing and blocking match it ignoring case.
	ID string
	// Name is its drive letter, such as I:, or the folder it's mounted
	// at, or "" for neither.
	Name       string
	Label      string
	FileSystem string
}

// Is reports whether d is the drive whose volume's ID is id.
func (d AllowedDrive) Is(id string) bool { return id != "" && strings.EqualFold(d.ID, id) }

// AllowDrive allows Drive for jobs, or tells what it's known by again if
// it's allowed already. Package node resolves the drive the operator
// named, and refuses it from anywhere but the node itself (ADR 0027), so
// here it needs only an ID.
type AllowDrive struct{ Drive AllowedDrive }

// BlockDrive takes back the allow of Drive, by its ID, which forgets it:
// the exposure check guards the drive again, if it can. A drive that
// isn't allowed changes nothing. Where it may come from, and which drive
// it names, is package node's to check, as for AllowDrive.
type BlockDrive struct{ Drive AllowedDrive }

func (AllowDrive) event() {}
func (BlockDrive) event() {}

// Allowed reports whether the drive whose volume's ID is id is allowed
// for jobs.
func (n Node) Allowed(id string) bool {
	return slices.ContainsFunc(n.Drives, func(d AllowedDrive) bool { return d.Is(id) })
}

// AllowedIDs returns the volume IDs of the allowed drives, in the order
// they were allowed.
func (n Node) AllowedIDs() []string {
	var ids []string
	for _, d := range n.Drives {
		ids = append(ids, d.ID)
	}
	return ids
}

// applyDrives returns drives as e leaves them, or the reason e is
// refused.
func applyDrives(drives []AllowedDrive, e Event) ([]AllowedDrive, error) {
	switch e := e.(type) {
	case AllowDrive:
		if e.Drive.ID == "" {
			return drives, fmt.Errorf("%w: allowing a drive needs its volume's ID", ErrInvalid)
		}
		i := slices.IndexFunc(drives, func(d AllowedDrive) bool { return d.Is(e.Drive.ID) })
		if i < 0 {
			return append(slices.Clone(drives), e.Drive), nil
		}
		drives = slices.Clone(drives)
		drives[i] = e.Drive
	case BlockDrive:
		return slices.DeleteFunc(slices.Clone(drives), func(d AllowedDrive) bool { return d.Is(e.Drive.ID) }), nil
	}
	return drives, nil
}
