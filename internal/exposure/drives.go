package exposure

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/secret"
)

// A Mac's attached drives close no slot (ADR 0027, #510). Silkpool puts
// an entry on the top folder of each whose permissions hold, denying its
// service account (Drive.Blocks). One where no entry would hold is an
// open drive, which a notice names, as one names what Silkpool couldn't
// block (FindDrives).

// A Mount is a line of the mount table: where a volume is mounted, what
// from, its file system's type, such as apfs, and the flags it's mounted
// with.
type Mount struct {
	Point, From, Type string
	// Local reports a volume that isn't a network's.
	Local, ReadOnly, IgnoresOwnership bool
}

// dataVolume is where macOS mounts its Data volume, which firmlinks lead
// to: /System/Volumes/Data/Users is /Users.
const dataVolume = "/System/Volumes/Data"

// ownMounts are the folders macOS and Xcode mount volumes of their own
// in, or at: the system's, simulator runtimes', and Nix's, whose folder
// the check treats as the OS's software.
var ownMounts = []string{"/System", "/Library/Developer/CoreSimulator", "/private/var/run/com.apple.security.cryptexd", "/nix"}

// At is where m is mounted, as a path from the top names it, though the
// mount table may name it by the Data volume's own path.
func (m Mount) At() string {
	if rest, ok := strings.CutPrefix(m.Point, dataVolume+"/"); ok {
		return "/" + rest
	}
	return m.Point
}

// own reports whether m is mounted where macOS or Xcode mounts volumes
// of its own, or is an app that macOS runs from a view of its folder.
func (m Mount) own() bool {
	p := m.At()
	return p == "/" || slices.ContainsFunc(ownMounts, func(dir string) bool { return under(p, dir) }) ||
		m.Type == "devfs" || m.Type == "nullfs" && under(p, "/private/var/folders")
}

// device is the device m is mounted from, such as disk3s5, which a
// snapshot of a volume names after an @.
func (m Mount) device() string {
	from := m.From
	if i := strings.LastIndex(from, "@/dev/"); i >= 0 {
		from = from[i+1:]
	}
	return strings.TrimPrefix(from, "/dev/")
}

// Attached returns those of mounts, the Mac's mount table, that are
// attached drives: every local volume, wherever it's mounted, internal or
// external, but macOS's own (own, SystemVolume) and snapshots of them.
// A network share isn't one (ADR 0027). containers lists the Mac's APFS
// containers, and is called only for an APFS volume, since it asks
// diskutil.
func Attached(mounts []Mount, containers func() ([]APFSContainer, error)) ([]Mount, error) {
	boot := ""
	var system []string
	for _, m := range mounts {
		if m.Point == "/" {
			boot = m.device()
		}
		if m.own() {
			system = append(system, m.device())
		}
	}
	var drives []Mount
	var cs []APFSContainer
	for _, m := range mounts {
		if !m.Local || m.own() || slices.Contains(system, m.device()) {
			continue
		}
		if m.Type == "apfs" {
			if cs == nil {
				var err error
				if cs, err = containers(); err != nil {
					return nil, err
				}
			}
			if SystemVolume(m.device(), boot, cs) {
				continue
			}
		}
		drives = append(drives, m)
	}
	return drives, nil
}

// Elsewhere reports whether path is on an attached drive or a network
// share, by the mount table, and not on the system drive or another of
// macOS's own volumes, or Nix's: what's there closes no slot.
func Elsewhere(mounts []Mount, path string) bool {
	var on Mount
	for _, m := range mounts {
		if at := m.At(); (at == "/" || under(path, at)) && len(at) >= len(on.At()) {
			on = m
		}
	}
	return on.Point != "" && !on.own()
}

// Away returns where in mounts attached drives and network shares are
// mounted (Elsewhere), which the survey skips: it closes slots, and one of
// them may not answer.
func Away(mounts []Mount) []string {
	var at []string
	for _, m := range mounts {
		if !m.own() {
			at = append(at, m.At())
		}
	}
	return at
}

// Unowned is the owner macOS gives what's made while a volume's ownership
// is ignored, _unknown. It counts every account as the owner of what it
// owns, even once ownership is on.
const Unowned = 99

// A Drive is an attached drive (Attached).
type Drive struct {
	// ID is its volume's UUID, which a reformat changes, or "" for a file
	// system that gives none. Allowed reports one the operator allowed for
	// jobs: the check neither looks at it nor blocks it.
	ID      string
	Allowed bool
	// OwnershipOn reports that Silkpool turned its ownership on, as the
	// operator blocked it (#520).
	OwnershipOn bool
	// Asked reports the drive the operator is blocking now, which gets its
	// entry though the account can't read it already, by its modes.
	Asked bool
	// Source is the mount it was read from.
	Source Mount
	// Mount is where it's mounted, such as /Volumes/LexarExternal, Label
	// its volume's name, and FileSystem its file system as macOS names it
	// to people, such as ExFAT.
	Mount, Label, FileSystem string
	// NoPermissions reports a file system that takes no ACLs, such as
	// exFAT or FAT, ReadOnly a volume that can't be written to, and
	// IgnoresOwnership one macOS ignores ownership on, as it does by
	// default on an external one.
	NoPermissions, ReadOnly, IgnoresOwnership bool
	// Owner is its top folder's owner's UID, as root sees it.
	Owner int
	// Way are the folders on it above something Silkpool needs the
	// account to reach there, the cache's folder, from its top folder
	// down, or none.
	Way []Folder
}

// A Folder is a folder on the way to what Silkpool needs, with what's in
// it beside the way.
type Folder struct {
	Path    string
	Entries []Entry
}

// driveFolders are the entries at the top of a drive that the check never
// looks at: macOS's own, which no account may list.
var driveFolders = []string{".DocumentRevisions-V100", ".Spotlight-V100", ".Trashes", ".fseventsd"}

// ownedBy reports whether macOS counts the account uid as the owner of
// what owner owns, who may take any entry off it.
func ownedBy(owner, uid int) bool { return owner == uid || owner == Unowned }

// holds reports whether an entry that denies the account uid, put on d's
// top folder, would hold.
func (d Drive) holds(uid int) bool {
	return !d.ReadOnly && !d.NoPermissions && !d.IgnoresOwnership && !ownedBy(d.Owner, uid)
}

// OwnershipHelps reports whether an entry that denies the account uid
// would hold on d if only its ownership were on, and OwnedAnyway whether
// the account would count as its top folder's owner even then.
func (d Drive) OwnershipHelps(uid int) bool {
	on := d
	on.IgnoresOwnership = false
	return d.IgnoresOwnership && on.holds(uid)
}
func (d Drive) OwnedAnyway(uid int) bool {
	return d.IgnoresOwnership && !d.ReadOnly && !d.NoPermissions && ownedBy(d.Owner, uid)
}

// Name is d as a sentence names it: its mount point and its label, which
// are the machine's, so they're scrubbed.
func (d Drive) Name() string { return node.DriveName(secret.Scrub(d.Mount), secret.Scrub(d.Label)) }

// volume is d as the node lists it, with open, its open drive's notice,
// or "".
func (d Drive) volume(uid int, open string) node.Volume {
	return node.Volume{ID: d.ID, Name: secret.Scrub(d.Mount), Label: secret.Scrub(d.Label), FileSystem: d.FileSystem, Open: open,
		NoPermissions: d.NoPermissions, ReadOnly: d.ReadOnly, IgnoresOwnership: d.IgnoresOwnership, OwnershipOn: d.OwnershipOn,
		AccountOwns: !d.ReadOnly && !d.NoPermissions && !d.IgnoresOwnership && ownedBy(d.Owner, uid)}
}

// beside returns what's beside the way on d that the check looks at, but
// links, which lead to something looked at on its own, what another
// drive is mounted at, and what the account uid made itself.
func (d Drive) beside(uid int, f Folder) []Entry {
	return slices.DeleteFunc(slices.Clone(f.Entries), func(e Entry) bool {
		return e.Link || e.Mounted || e.Owner == uid || f.Path == d.Mount && slices.Contains(driveFolders, e.Name)
	})
}

// Looks returns the paths on d the check looks at as the account uid: its
// top folder, or, where it holds what Silkpool needs, each folder on the
// way there and what's beside it. It looks at nothing on an allowed one.
func (d Drive) Looks(uid int) []string {
	if d.Allowed {
		return nil
	}
	if len(d.Way) == 0 || !d.holds(uid) {
		return []string{d.Mount}
	}
	var paths []string
	for _, f := range d.Way {
		paths = append(paths, f.Path)
		for _, e := range d.beside(uid, f) {
			paths = append(paths, path.Join(f.Path, e.Name))
		}
	}
	return paths
}

// A Block is an entry to put on Path, denying the account all of it, or,
// with Pass, all but passing through it.
type Block struct {
	Path string
	Pass bool
}

// Blocks returns the entries to put on d to keep the account uid off it,
// given what the check's looks at it found: one on its top folder, if
// the account can list or enter it, and none where none would hold. On a
// drive that holds what Silkpool needs, the folders on the way let the
// account through, and what's beside them is blocked instead.
func (d Drive) Blocks(uid int, looked []Look) []Block {
	if d.Allowed || !d.holds(uid) {
		return nil
	}
	if len(d.Way) == 0 {
		if d.Asked || look(looked, d.Mount).sees() {
			return []Block{{Path: d.Mount}}
		}
		return nil
	}
	// What's beside the way goes first, so letting the account through
	// opens nothing. Below a folder it can't enter, as on a drive blocked
	// whole before it held the cache, its looks say nothing, so all of
	// that is blocked.
	var blocks, ways []Block
	blind := false
	for _, f := range d.Way {
		l := look(looked, f.Path)
		blind = blind || !l.Enter
		if l.List || !l.Enter {
			ways = append(ways, Block{Path: f.Path, Pass: true})
		}
		for _, e := range d.beside(uid, f) {
			if p := path.Join(f.Path, e.Name); !ownedBy(e.Owner, uid) && (blind || look(looked, p).sees()) {
				blocks = append(blocks, Block{Path: p})
			}
		}
	}
	// The way opens from its end, so no folder on it is listed meanwhile.
	slices.Reverse(ways)
	return append(blocks, ways...)
}

// look returns the look at path among looked, or one that found nothing.
func look(looked []Look, path string) Look {
	if i := slices.IndexFunc(looked, func(l Look) bool { return l.Path == path }); i >= 0 {
		return looked[i]
	}
	return Look{Path: path}
}

// DrivesFound are what a check found on the attached drives. None of it
// closes a slot.
type DrivesFound struct {
	// Open are the open drives, one each, and Readable what the account
	// can still read on a drive whose permissions hold, as where the
	// entry couldn't be put.
	Open, Readable []Finding
	// Volumes are the attached drives, as the node lists them, Unread those
	// this check couldn't read, and Failed why an entry couldn't be put.
	Volumes []node.Volume
	Unread  []Drive
	Failed  []Finding
	// Skipped are the IDs of the drives allowed then, which it didn't look
	// at.
	Skipped []string
}

// A Finding is what a check found on the drive mounted at Mount, as its
// notice words it.
type Finding struct{ Mount, Detail string }

// Carry returns f with what was found before on the drives unread, which
// this check couldn't read. One is listed only if its volume's ID still
// reads, since another drive may be mounted in its place: then it can't
// be allowed as the one before it. One allowed since is listed, and
// nothing on it is shown.
func (f DrivesFound) Carry(before DrivesFound, unread []Drive, allowed func(id string) bool) DrivesFound {
	f.Unread = unread
	for _, u := range unread {
		if u.ID != "" {
			i := slices.IndexFunc(before.Volumes, func(v node.Volume) bool { return v.ID == u.ID && v.Name == secret.Scrub(u.Mount) })
			if i < 0 {
				continue
			}
			v := before.Volumes[i]
			switch {
			case allowed(v.ID):
				v.Open = ""
				f.Skipped = append(f.Skipped, v.ID)
			case slices.Contains(before.Skipped, v.ID):
				// Blocked since, and nothing shows that it holds.
				v.GuardFailed = true
				v.Open = fmt.Sprintf("Silkpool couldn't read %s, so it can't keep jobs off it. Eject it, or attach it again", node.DriveName(v.Name, v.Label))
				f.Readable = append(f.Readable, Finding{u.Mount, v.Open})
			}
			f.Volumes = append(f.Volumes, v)
			if allowed(v.ID) {
				continue
			}
		}
		on := func(x Finding) bool { return x.Mount == u.Mount }
		f.Open = append(f.Open, slices.DeleteFunc(slices.Clone(before.Open), func(x Finding) bool { return !on(x) })...)
		f.Readable = append(f.Readable, slices.DeleteFunc(slices.Clone(before.Readable), func(x Finding) bool { return !on(x) })...)
	}
	return f
}

// At is the detail of the first of found on the drive mounted at mount,
// or "" for none.
func At(found []Finding, mount string) string {
	if i := slices.IndexFunc(found, func(x Finding) bool { return x.Mount == mount }); i >= 0 {
		return found[i].Detail
	}
	return ""
}

// Drives is f as the agent reports it: a notice for each open drive, and
// one that names the first of what else is readable and counts the rest;
// and each drive, by where it's mounted.
func (f DrivesFound) Drives() node.Drives {
	d := node.Drives{System: "/", Volumes: slices.Clone(f.Volumes)}
	slices.SortStableFunc(d.Volumes, func(a, b node.Volume) int { return strings.Compare(a.Name, b.Name) })
	for _, x := range f.Open {
		d.Open = append(d.Open, x.Detail)
	}
	if len(f.Readable) > 0 {
		d.Readable = f.Readable[0].Detail
		if more := len(f.Readable) - 1; more > 0 {
			d.Readable += fmt.Sprintf(" (and %d more)", more)
		}
	}
	return d
}

// FindDrives says what the account uid can reach on drives, given what
// the check's looks found once it had put the entries it could.
//
// A drive is open where no entry would hold and the account can read its
// top folder. An entry put there earlier can make the account's look fail
// though a job could take it off again, so where the account counts as
// the folder's owner, by its owner or since ownership is ignored, the
// drive is open if the account can reach the folder at all. Nothing on a
// volume that can't be written to can be taken off.
func FindDrives(drives []Drive, uid int, looked []Look) DrivesFound {
	var found DrivesFound
	for _, d := range drives {
		if d.Allowed {
			found.Volumes = append(found.Volumes, d.volume(uid, ""))
			found.Skipped = append(found.Skipped, d.ID)
			continue
		}
		top := look(looked, d.Mount)
		if !d.holds(uid) {
			owns, open := !d.ReadOnly && (d.IgnoresOwnership || ownedBy(d.Owner, uid)), ""
			if top.sees() || owns && top.Reach {
				open = d.openDetail()
				found.Open = append(found.Open, Finding{d.Mount, open})
			}
			found.Volumes = append(found.Volumes, d.volume(uid, open))
			continue
		}
		v := d.volume(uid, "")
		if v.GuardFailed = top.List || len(d.Way) == 0 && top.Enter; v.GuardFailed {
			v.Open = readable(d.Mount, false)
		}
		found.Volumes = append(found.Volumes, v)
		if len(d.Way) == 0 {
			if top.sees() {
				found.Readable = append(found.Readable, Finding{d.Mount, v.Open})
			}
			continue
		}
		for _, f := range d.Way {
			if look(looked, f.Path).List {
				found.Readable = append(found.Readable, Finding{d.Mount, readable(f.Path, false)})
			}
			for _, e := range d.beside(uid, f) {
				if p := path.Join(f.Path, e.Name); look(looked, p).sees() {
					found.Readable = append(found.Readable, Finding{d.Mount, readable(p, ownedBy(e.Owner, uid))})
				}
			}
		}
	}
	return found
}

// openDetail is the notice of the open drive d, with what can be done.
// One with no ID can be neither allowed nor blocked by the operator.
func (d Drive) openDetail() string {
	name, at := d.Name(), quote(secret.Scrub(d.Mount))
	eject, or := "Allow it for jobs, eject it", ", or "
	if d.ID == "" {
		eject = "Eject it"
	}
	switch {
	case d.ReadOnly && d.ID == "":
		return node.OpenDriveDetail(name, "It can't be written to", "Eject it.")
	case d.ReadOnly:
		return node.OpenDriveDetail(name, "It can't be written to", "Allow it for jobs, or eject it.")
	case d.NoPermissions:
		return node.OpenDriveDetail(name, node.KeepsNoPermissions(d.FileSystem), eject+or+"reformat it as APFS.")
	case d.IgnoresOwnership && d.ID == "":
		return node.OpenDriveDetail(name, node.OwnershipIgnored, eject+or+`turn off "Ignore ownership on this volume" in its Get Info.`)
	case d.IgnoresOwnership:
		return node.OpenDriveDetail(name, node.OwnershipIgnored, eject+or+"block it with silkpool drives block "+at+".")
	}
	return node.OpenDriveDetail(name, node.AccountOwnsTop, fmt.Sprintf(`%s%sgive that folder an owner with sudo chown "$USER" %s.`, eject, or, at))
}

// OwnFirst is why d can't be blocked while its top folder is every
// account's own (OwnedAnyway), and the fix: macOS drops a change of owner
// while it ignores ownership, so that goes on first.
func (d Drive) OwnFirst() string {
	at := quote(secret.Scrub(d.Mount))
	return fmt.Sprintf(`%s, so a job could take any guard off again. Give that folder an owner with sudo diskutil enableOwnership %s && sudo chown "$USER" %s, then block the drive again`,
		node.AccountOwnsTop, at, at)
}

// readable is the notice of path, which the account can still read, with
// a fix: its modes, or, for one that's every account's own, whose modes
// any account may change back, an owner.
func readable(path string, unowned bool) string {
	p := quote(secret.Scrub(path))
	if unowned {
		return fmt.Sprintf(`Jobs can read %s, which Silkpool couldn't block, since every account counts as its owner: give it an owner with sudo chown "$USER" %s`, p, p)
	}
	return fmt.Sprintf("Jobs can read %s, which Silkpool couldn't block: take away other accounts' access to it with sudo chmod o-rwx %s", p, p)
}

// fileSystems are what macOS calls the file systems it names otherwise to
// people than in the mount table.
var fileSystems = map[string]string{
	"apfs": "APFS", "exfat": "ExFAT", "hfs": "Mac OS Extended", "msdos": "FAT", "ntfs": "NTFS", "udf": "UDF", "cd9660": "ISO 9660",
}

// FileSystemName is the file system of the mount table's type, as macOS
// names it to people, such as ExFAT for exfat.
func FileSystemName(kind string) string {
	if name, ok := fileSystems[kind]; ok {
		return name
	}
	return kind
}
