package exposure

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The entries that block a Mac's drives are ACL entries, which Silkpool
// reads and writes as macOS keeps them, a struct kauth_filesec of
// sys/kauth.h, so that everyone else's stay byte for byte as they were.

// A GUID is an account's GeneratedUID, which an ACL entry names it by.
type GUID [16]byte

// ParseGUID reads a GeneratedUID as the directory prints it.
func ParseGUID(s string) (GUID, error) {
	var g GUID
	parts := strings.Split(s, "-")
	b, err := hex.DecodeString(strings.Join(parts, ""))
	if err != nil || len(b) != len(g) || len(parts) != 5 || len(s) != 36 {
		return g, fmt.Errorf("%q isn't a GeneratedUID", s)
	}
	return GUID(b), nil
}

// The rights of an entry, KAUTH_VNODE_ in sys/kauth.h: a folder's, whose
// first three are a file's read, write and execute.
const (
	rightList          = 1 << 1
	rightAddFile       = 1 << 2
	rightSearch        = 1 << 3
	rightAddFolder     = 1 << 5
	rightDeleteChild   = 1 << 6
	rightReadAttrs     = 1 << 7
	rightReadExtAttrs  = 1 << 9
	rightWriteSecurity = 1 << 12
	rightTakeOwnership = 1 << 13
)

// What Silkpool's entries deny its service account (ADR 0027).
const (
	// denyFolder blocks a folder, and so what's in it: listing and
	// entering it, making and deleting what's in it, and reading its
	// attributes, which on the Mac (#510) refused every way in that was
	// tried, by path and by /.vol. It denies changing the ACL and the
	// owner too, which another entry could allow.
	denyFolder = rightList | rightAddFile | rightSearch | rightAddFolder | rightDeleteChild |
		rightReadAttrs | rightReadExtAttrs | rightWriteSecurity | rightTakeOwnership
	// denyListing lets the account through a folder to the cache's, whose
	// path it looks up: it leaves searching the folder and reading its
	// attributes.
	denyListing = denyFolder &^ (rightSearch | rightReadAttrs)
	// denyFile blocks a file.
	denyFile = denyFolder &^ rightDeleteChild
)

// aceDeny is KAUTH_ACE_DENY: an entry that denies, inherited by nothing.
const aceDeny = 2

// An ace is an ACL entry, struct kauth_ace: whose it is, its kind and
// inheritance, and its rights.
type ace struct {
	who           GUID
	flags, rights uint32
}

// An acl is a file's or folder's ACL.
type acl struct {
	flags   uint32
	entries []ace
}

const (
	filesecMagic = 0x012cc16d
	// noACL is KAUTH_FILESEC_NOACL, the count of entries that stands for
	// having no ACL.
	noACL = 0xffffffff
	// aclAt is where a kauth_filesec's ACL starts, after its magic number
	// and two GUIDs, and aceSize an entry's size.
	aclAt, aceSize = 36, 24
	maxACEs        = 128
)

// readACL reads a kauth_filesec, or none, as macOS gives for a file with
// no ACL.
func readACL(b []byte) (acl, error) {
	var a acl
	if len(b) == 0 {
		return a, nil
	}
	if len(b) < aclAt+8 || binary.NativeEndian.Uint32(b) != filesecMagic {
		return a, errors.New("its ACL doesn't read")
	}
	n := binary.NativeEndian.Uint32(b[aclAt:])
	a.flags = binary.NativeEndian.Uint32(b[aclAt+4:])
	if n == noACL {
		return a, nil
	}
	b = b[aclAt+8:]
	if n > maxACEs || len(b) < int(n)*aceSize {
		return a, errors.New("its ACL doesn't read")
	}
	for ; n > 0; n-- {
		a.entries = append(a.entries, ace{GUID(b[:16]), binary.NativeEndian.Uint32(b[16:]), binary.NativeEndian.Uint32(b[20:])})
		b = b[aceSize:]
	}
	return a, nil
}

// filesec is a as a kauth_filesec, or the one that takes the ACL away if
// it has nothing.
func (a acl) filesec() []byte {
	n := uint32(len(a.entries))
	if n == 0 && a.flags == 0 {
		n = noACL
	}
	b := binary.NativeEndian.AppendUint32(nil, filesecMagic)
	b = append(b, make([]byte, aclAt-4)...)
	b = binary.NativeEndian.AppendUint32(b, n)
	b = binary.NativeEndian.AppendUint32(b, a.flags)
	for _, e := range a.entries {
		b = append(b, e.who[:]...)
		b = binary.NativeEndian.AppendUint32(b, e.flags)
		b = binary.NativeEndian.AppendUint32(b, e.rights)
	}
	return b
}

// with returns a with the entry that denies who the rights deny first,
// before any that allows it something, and whether that changed a. ours is
// what the ledger says of the entry Silkpool put there before, which this
// one replaces, or nothing.
func (a acl) with(who GUID, deny uint32, ours Blocked) (acl, bool) {
	e := ace{who, aceDeny, deny}
	if len(a.entries) > 0 && a.entries[0] == e {
		return a, false
	}
	a, _ = a.without(who, ours)
	return acl{a.flags, append([]ace{e}, a.entries...)}, true
}

// without returns a without the entry for who that's Silkpool's (mine),
// and whether it had it.
func (a acl) without(who GUID, ours Blocked) (acl, bool) {
	i := a.mine(who, ours)
	if i < 0 {
		return a, false
	}
	return acl{a.flags, slices.Delete(slices.Clone(a.entries), i, i+1)}, true
}

// mine returns which of a's entries is the one for who that the ledger's
// record ours says Silkpool put, or -1: the first that denies what ours
// says, since Silkpool's goes first, unless there are no more of those
// than others had put before; then it was recorded but never put, and
// it's the one before, by the same count, or it's off already.
func (a acl) mine(who GUID, ours Blocked) int {
	if ours.Deny != 0 && a.alike(who, ours.Deny) > ours.Alike {
		return slices.Index(a.entries, ace{who, aceDeny, ours.Deny})
	}
	if ours.Was != 0 && a.alike(who, ours.Was) > ours.WasAlike {
		return slices.Index(a.entries, ace{who, aceDeny, ours.Was})
	}
	return -1
}

// alike counts a's entries that deny who exactly the rights deny.
func (a acl) alike(who GUID, deny uint32) int {
	n := 0
	for _, e := range a.entries {
		if e == (ace{who, aceDeny, deny}) {
			n++
		}
	}
	return n
}

// BlockFile is the file in the agent's state that records each file or
// folder on a drive that Silkpool put an entry on, a line each
// (Blocked.Line), before it's put, so an uninstall can take it off.
const BlockFile = "blocked"

// A Blocked is a file or folder Silkpool put its entry on: Account is the
// GeneratedUID the entry denies, Volume the volume's UUID, which a
// reformat changes, and Ino the inode there, which a rename keeps. Path
// is where it was. Deny are the rights the entry denies, and Was those of
// the entry it replaces, or 0, which is still there if the agent was cut
// short before it put this one. Alike and WasAlike count the entries just
// like each that others had put there before.
//
// One with Ownership is no entry, but a volume whose ownership Silkpool
// turned on, as the operator blocked it (#520); it has no Ino.
type Blocked struct {
	Account string `json:"account"`
	Volume  string `json:"volume"`
	Ino     uint64 `json:"ino"`
	Path    string `json:"path"`
	Deny    uint32 `json:"deny"`
	Was     uint32 `json:"was,omitempty"`

	Alike    int `json:"alike,omitempty"`
	WasAlike int `json:"wasAlike,omitempty"`

	Ownership bool `json:"ownership,omitempty"`
}

// Line is b's line in the ledger.
func (b Blocked) Line() []byte {
	line, _ := json.Marshal(b) // a Blocked always marshals
	return append(line, '\n')
}

// key is which file or folder b is, for which account, wherever it was.
func (b Blocked) key() Blocked { return Blocked{Account: b.Account, Volume: b.Volume, Ino: b.Ino} }

// Recorded returns the ledger's record of the file or folder b, wherever
// it was then, or nothing.
func Recorded(ledger []Blocked, b Blocked) Blocked {
	if i := slices.IndexFunc(ledger, func(c Blocked) bool { return c.key() == b.key() }); i >= 0 {
		return ledger[i]
	}
	return Blocked{}
}

// ParseBlocked reads the ledger: each file or folder once, as its latest
// line has it. A line an agent cut short never had its entry put, so it's
// left out.
func ParseBlocked(b []byte) []Blocked {
	var all []Blocked
	at := map[Blocked]int{}
	for line := range bytes.Lines(b) {
		var p Blocked
		if json.Unmarshal(line, &p) != nil || !bytes.HasSuffix(line, []byte("\n")) || p.Volume == "" {
			continue
		}
		if i, ok := at[p.key()]; ok {
			all[i] = p
			continue
		}
		at[p.key()] = len(all)
		all = append(all, p)
	}
	return all
}
