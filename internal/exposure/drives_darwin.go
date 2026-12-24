package exposure

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// Mounts reads the mount table, as macOS last had it: it asks no volume,
// so one that doesn't answer, as a share whose server is gone, doesn't
// hold it up.
func Mounts() ([]Mount, error) {
	table, err := mountTable()
	if err != nil {
		return nil, err
	}
	var mounts []Mount
	for _, st := range table {
		mounts = append(mounts, mountOf(st))
	}
	return mounts, nil
}

func mountOf(st unix.Statfs_t) Mount {
	return Mount{
		Point:            unix.ByteSliceToString(st.Mntonname[:]),
		From:             unix.ByteSliceToString(st.Mntfromname[:]),
		Type:             unix.ByteSliceToString(st.Fstypename[:]),
		Local:            st.Flags&unix.MNT_LOCAL != 0,
		ReadOnly:         st.Flags&unix.MNT_RDONLY != 0,
		IgnoresOwnership: st.Flags&unix.MNT_IGNORE_OWNERSHIP != 0,
	}
}

func mountTable() ([]unix.Statfs_t, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, fmt.Errorf("can't read the mount table: %w", err)
	}
	// Room for volumes mounted meanwhile: it returns no more than fit.
	table := make([]unix.Statfs_t, n+16)
	if n, err = unix.Getfsstat(table, unix.MNT_NOWAIT); err != nil {
		return nil, fmt.Errorf("can't read the mount table: %w", err)
	}
	return table[:n], nil
}

// ReadDrive reads the attached drive m is the mount of, as root, but its
// Way. It's ENOENT if the drive isn't mounted there any more.
func ReadDrive(m Mount) (Drive, error) {
	d := Drive{Source: m, Mount: m.Point, FileSystem: FileSystemName(m.Type), ReadOnly: m.ReadOnly, IgnoresOwnership: m.IgnoresOwnership}
	var st unix.Stat_t
	if err := unix.Lstat(m.Point, &st); err != nil {
		return d, &os.PathError{Op: "stat", Path: m.Point, Err: err}
	}
	d.Owner = int(st.Uid)
	b, err := attributes(m.Point, unix.Attrlist{Volattr: unix.ATTR_VOL_INFO | unix.ATTR_VOL_NAME | unix.ATTR_VOL_CAPABILITIES})
	if err != nil {
		return d, &os.PathError{Op: "read the volume", Path: m.Point, Err: err}
	}
	// An attrreference to the name, then the volume's capabilities, whose
	// second word is its interfaces'.
	if len(b) < 16 {
		return d, fmt.Errorf("%s: its volume's attributes don't read", m.Point)
	}
	d.Label = unix.ByteSliceToString(referred(b))
	d.NoPermissions = binary.NativeEndian.Uint32(b[12:])&extendedSecurity == 0
	if d.ID, err = volumeUUID(m.Point); err != nil && !errors.Is(err, errNoUUID) {
		return d, err
	}
	// Ejected meanwhile, what was read is the folder it was mounted at.
	var fs unix.Statfs_t
	if err := unix.Statfs(m.Point, &fs); err != nil {
		return d, &os.PathError{Op: "statfs", Path: m.Point, Err: err}
	}
	if unix.ByteSliceToString(fs.Mntonname[:]) != m.Point || unix.ByteSliceToString(fs.Mntfromname[:]) != m.From {
		return d, &os.PathError{Op: "find the volume mounted at", Path: m.Point, Err: unix.ENOENT}
	}
	return d, nil
}

// extendedSecurity is VOL_CAP_INT_EXTENDED_SECURITY, a volume that takes
// ACLs.
const extendedSecurity = 0x400

// ReadWay reads d's Way: each folder on d above one of needs, absolute
// paths of what Silkpool needs the account to reach, with what's in it
// beside the way, as root. It finds them by what they are, not how the
// path spells them, since a volume may take either case. What isn't
// there yet has none.
func (d *Drive) ReadWay(needs []string) error {
	var top unix.Stat_t
	if err := unix.Lstat(d.Mount, &top); err != nil {
		return &os.PathError{Op: "stat", Path: d.Mount, Err: err}
	}
	// The way's folders, and what's needed, each by its path below d's top.
	on, needed := map[string]bool{}, map[string]bool{}
	for _, need := range needs {
		names, err := below(need, top)
		if err != nil {
			return err
		}
		if len(names) == 0 {
			continue
		}
		needed[filepath.Join(names...)] = true
		for i := range names {
			on[filepath.Join(names[:i]...)] = true
		}
	}
	d.Way = nil
	for rel := range on {
		if needed[rel] {
			continue // one needed folder holds another
		}
		f := Folder{Path: filepath.Join(d.Mount, rel)}
		entries, err := os.ReadDir(f.Path)
		if err != nil {
			return err
		}
		for _, de := range entries {
			if p := filepath.Join(rel, de.Name()); on[p] || needed[p] {
				continue
			}
			var st unix.Stat_t
			p := filepath.Join(f.Path, de.Name())
			if err := unix.Lstat(p, &st); errors.Is(err, unix.ENOENT) {
				continue
			} else if err != nil {
				return &os.PathError{Op: "stat", Path: p, Err: err}
			}
			f.Entries = append(f.Entries, Entry{Name: de.Name(), Link: st.Mode&unix.S_IFMT == unix.S_IFLNK, Mounted: st.Dev != top.Dev, Owner: int(st.Uid)})
		}
		d.Way = append(d.Way, f)
	}
	slices.SortFunc(d.Way, func(a, b Folder) int { return strings.Compare(a.Path, b.Path) })
	return nil
}

// below returns the names that lead from the folder top is of to need, as
// the volume spells them, or to the folder above need that another volume
// is mounted at; or none if need isn't below top, or isn't there.
func below(need string, top unix.Stat_t) ([]string, error) {
	p, err := spelled(need)
	var names []string
	for err == nil {
		var st unix.Stat_t
		if err = unix.Lstat(p, &st); err != nil {
			break
		}
		if st.Dev == top.Dev && st.Ino == top.Ino {
			return names, nil
		}
		if p == "/" {
			return nil, nil
		}
		if st.Dev != top.Dev {
			names = nil // on a volume mounted below top, or top's not above it
		}
		names = append([]string{filepath.Base(p)}, names...)
		p = filepath.Dir(p)
	}
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	return nil, &os.PathError{Op: "stat", Path: need, Err: err}
}

// spelled is path as its volume spells it, with every link on the way
// followed.
func spelled(path string) (string, error) {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	b, err := attributes(path, unix.Attrlist{Commonattr: unix.ATTR_CMN_FULLPATH})
	if err != nil {
		return "", err
	}
	return unix.ByteSliceToString(referred(b)), nil
}

// A Blocker puts Silkpool's entries on drives, for the account whose
// GeneratedUID is Account.
type Blocker struct {
	Account string
	// Ledger are the entries recorded so far, and Note records one, on the
	// disk, before it's put.
	Ledger []Blocked
	Note   func(Blocked) error
}

// Put puts b on what's at its path on the drive mounted at mount: never
// on what a link there leads to, or on another volume, as the folder it
// was mounted at once it's gone. An entry of Silkpool's that's there as it
// should be is left, and anyone else's.
func (k *Blocker) Put(mount string, b Block) error {
	who, err := ParseGUID(k.Account)
	if err != nil {
		return err
	}
	f, err := openFor(b.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	var fs unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &fs); err != nil {
		return &os.PathError{Op: "statfs", Path: b.Path, Err: err}
	}
	if at := unix.ByteSliceToString(fs.Mntonname[:]); at != mount {
		return fmt.Errorf("%s isn't on the drive at %s any more", b.Path, mount)
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return &os.PathError{Op: "stat", Path: b.Path, Err: err}
	}
	deny := uint32(denyFile)
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		deny = denyFolder
		if b.Pass {
			deny = denyListing
		}
	}
	old, err := fileACL(f)
	if err != nil {
		return &os.PathError{Op: "read the ACL of", Path: b.Path, Err: err}
	}
	place := Blocked{Account: k.Account, Ino: st.Ino, Path: b.Path, Deny: deny}
	if place.Volume, err = volumeUUID(mount); err != nil {
		return err
	}
	ours := Recorded(k.Ledger, place)
	put, changed := old.with(who, deny, ours)
	if !changed {
		return nil
	}
	if ours.Deny != deny {
		place.Alike = old.alike(who, deny)
		if i := old.mine(who, ours); i >= 0 {
			place.Was = old.entries[i].rights
			place.WasAlike = old.alike(who, place.Was) - 1
		}
		if err := k.Note(place); err != nil {
			return err
		}
	}
	if err := setFileACL(f, put); err != nil {
		return &os.PathError{Op: "set the ACL of", Path: b.Path, Err: err}
	}
	return nil
}

// Unwritable reports whether err is a volume's that can't be written to,
// which its mount may not say, as of a write-protected card, and
// NoACLs a file system's that takes no ACL.
func Unwritable(err error) bool { return errors.Is(err, unix.EROFS) }
func NoACLs(err error) bool     { return errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) }

// Unblock takes Silkpool's entries off what ledger records on each
// attached volume, found by the volume's UUID and its inode, so wherever
// it's mounted or was renamed to since, and leaves every other entry as
// it was. Then it turns ownership back off, with disown, on each volume
// where the ledger says Silkpool turned it on, unless an entry is left
// there. It returns what's still to do: what's on a drive that isn't
// attached, and what it couldn't take off, which its error names.
func Unblock(ledger []Blocked, disown func(m Mount, id string) error) (left []Blocked, err error) {
	if len(ledger) == 0 {
		return nil, nil
	}
	table, err := mountTable()
	if err != nil {
		return ledger, err
	}
	volumes := map[string]unix.Statfs_t{}
	for _, fs := range table {
		if fs.Flags&unix.MNT_LOCAL == 0 {
			continue
		}
		// A volume with no UUID has nothing recorded.
		if volume, err := volumeUUID(unix.ByteSliceToString(fs.Mntonname[:])); err == nil {
			volumes[volume] = fs
		}
	}
	var errs []error
	for _, b := range ledger {
		if b.Ownership {
			continue
		}
		fs, ok := volumes[b.Volume]
		if ok {
			err := unblock(fs.Fsid.Val[0], b)
			if err == nil {
				continue
			}
			errs = append(errs, err)
		}
		left = append(left, b)
	}
	entries := left
	for _, b := range ledger {
		if !b.Ownership {
			continue
		}
		fs, ok := volumes[b.Volume]
		if ok && !slices.ContainsFunc(entries, func(e Blocked) bool { return e.Volume == b.Volume }) {
			err := disown(mountOf(fs), b.Volume)
			if err == nil {
				continue
			}
			errs = append(errs, fmt.Errorf("couldn't turn ownership on %s back off: %w", mountOf(fs).Point, err))
		}
		left = append(left, b)
	}
	return left, errors.Join(errs...)
}

// SetOwnership turns ownership on the volume of the UUID id, which is
// mounted as m, on or off with set, which is given its device, and fails
// unless the mount table then says so.
func SetOwnership(m Mount, id string, on bool, set func(device string, on bool) error) error {
	if now, err := volumeUUID(m.Point); err != nil {
		return err
	} else if now != id {
		return fmt.Errorf("another drive is mounted at %s now", m.Point)
	}
	if err := set(m.From, on); err != nil {
		return err
	}
	mounts, err := Mounts()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(mounts, func(x Mount) bool { return x.From == m.From })
	switch {
	case i < 0:
		return &os.PathError{Op: "find the volume mounted at", Path: m.Point, Err: unix.ENOENT}
	case on && mounts[i].IgnoresOwnership:
		return errors.New("macOS still ignores ownership on it")
	case !on && !mounts[i].IgnoresOwnership:
		return errors.New("macOS still heeds ownership on it")
	}
	return nil
}

// unblock takes Silkpool's entry off b, by its inode on the volume whose
// file system's ID is fsid.
func unblock(fsid int32, b Blocked) error {
	who, err := ParseGUID(b.Account)
	if err != nil {
		return err
	}
	f, err := openFor(fmt.Sprintf("/.vol/%d/%d", fsid, b.Ino))
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", b.Path, err)
	}
	defer f.Close()
	old, err := fileACL(f)
	if err != nil {
		return &os.PathError{Op: "read the ACL of", Path: b.Path, Err: err}
	}
	kept, changed := old.without(who, b)
	if !changed {
		return nil
	}
	if err := setFileACL(f, kept); err != nil {
		return &os.PathError{Op: "set the ACL of", Path: b.Path, Err: err}
	}
	return nil
}

// openFor opens path to read and set its ACL, never through a link at its
// end, without waiting on a FIFO's other end, and without holding its
// volume from being ejected (O_EVTONLY).
func openFor(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_EVTONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

// fileACL reads f's ACL.
func fileACL(f *os.File) (acl, error) {
	b, err := fileAttributes(f, unix.Attrlist{Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY})
	if err != nil {
		return acl{}, err
	}
	return readACL(referred(b))
}

// setFileACL gives f the ACL a.
func setFileACL(f *os.File, a acl) error {
	sec := a.filesec()
	b := binary.NativeEndian.AppendUint32(nil, 8) // the attrreference: its data follows it
	b = binary.NativeEndian.AppendUint32(b, uint32(len(sec)))
	return setFileAttributes(f, unix.Attrlist{Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}, append(b, sec...))
}

// errNoUUID is a volume whose file system gives it no UUID.
var errNoUUID = errors.New("it has none")

// volumeUUID is the UUID of the volume mounted at mount, which a reformat
// changes: APFS and HFS+ keep one, and macOS makes one for exFAT and FAT
// from what a format writes anew.
func volumeUUID(mount string) (string, error) {
	b, err := attributes(mount, unix.Attrlist{Volattr: unix.ATTR_VOL_INFO | unix.ATTR_VOL_UUID})
	if err == nil && (len(b) < 16 || GUID(b[:16]) == GUID{}) || NoACLs(err) || errors.Is(err, unix.EINVAL) {
		err = errNoUUID
	}
	if err != nil {
		return "", &os.PathError{Op: "read the volume's UUID", Path: mount, Err: err}
	}
	return fmt.Sprintf("%X-%X-%X-%X-%X", b[:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
