package slot

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/meschoening/silkpool/internal/node"
)

// The node's cache is in "Offer an opt-in cache folder that outlives
// jobs, per node and target" (#381), which amends ADR 0005. Each target
// the node serves has a folder, which every slot shares while it runs one
// of the target's jobs, and its jobs find as SILKPOOL_CACHE, with the runner's tool cache inside
// it. The reset never touches it. What the node asks of it (ApplyCache)
// is done while every slot is idle, beside the account-wide clean
// (cleanIfIdle): a folder of a target the node no longer serves is
// deleted, the cache is deleted once it's off or moved, emptied when the
// operator asks, and its least recently used entries evicted down to its
// cap.
//
// It lives in a root folder that Silkpool makes and records, CacheRoot
// or the folder the operator named, which only root or SYSTEM may
// change. In it is one folder for each target, named for it (cacheKey),
// which holds the folder its jobs use, data, which the service account
// owns. Each OS makes them (makeCache).

// CacheVar is the variable that names the cache's folder to a job, and
// ToolCacheVar the runner's, which the runner hands its jobs as
// RUNNER_TOOL_CACHE, so that the setup-* actions keep what they download.
const (
	CacheVar     = "SILKPOOL_CACHE"
	ToolCacheVar = "RUNNER_TOOL_CACHE"
	// toolCache is the folder in the cache's that holds the runner's tool
	// cache.
	toolCache = "toolcache"
	// CacheRootRecord is the record of the root folder Silkpool made for
	// the cache, which uninstalling deletes: its path, on a line of its
	// own, and the folder's identity (folderID). emptiedFile records the
	// empties carried out (ApplyCache.Empties), and dropFile that the node
	// turned the cache off, until the tidy deletes it. They're beside the
	// record of the account's clean, where no slot may change them.
	CacheRootRecord = "cache-root"
	emptiedFile     = "cache-emptied"
	dropFile        = "cache-drop"
	// deletingFile records the root being deleted, until its records are
	// forgotten, so that a root found gone after a crash meanwhile is
	// known to be deleted, not missing.
	deletingFile = "cache-deleting"
)

// cacheState is what the slots know of the node's cache: the latest
// ApplyCache, whether a tidy is due for it, and the latest tidy's report
// until it's taken.
type cacheState struct {
	mu   sync.Mutex
	want node.ApplyCache
	// known is set once the node has said what it wants: until then the
	// slots leave the cache alone, as after a restart, when a slot's reset
	// may run before the node's ApplyCache is carried.
	known  bool
	due    bool
	report *node.CacheTidied
	// drops counts the times the node has turned the cache off, and
	// dropped those the tidy has carried out, by deleting it, even if it
	// was turned on again meanwhile. The record of the drop outlives the
	// agent.
	drops, dropped int
	// prepared holds, by slot, the cache the slot was last prepared for,
	// which its runner's start checks (cacheStart).
	prepared map[int]preparedCache
}

// A preparedCache is what a slot was prepared for of the cache: its mode
// (servedMode), and the targets whose folders were made.
type preparedCache struct {
	mode    string
	targets []string
}

// CacheRoot is the cache's root folder unless the operator names one:
// in Silkpool's own folder.
func (l Layout) CacheRoot() string { return filepath.Join(l.Root, "cache") }

// cacheKey is the name of target's folder in the cache's root: the start
// of its name's SHA-256, so that no target's name can make a path of its
// own.
func cacheKey(target string) string {
	sum := sha256.Sum256([]byte(target))
	return hex.EncodeToString(sum[:8])
}

// cacheIn is the folder target's jobs use in the cache's root folder
// root, SILKPOOL_CACHE, which the service account owns.
func cacheIn(root, target string) string { return filepath.Join(root, cacheKey(target), "data") }

// desktopIn is target's folder for a desktop slot's runners in the
// cache's root folder root, beside the service account's: the desktop
// account's own (ADR 0022).
func desktopIn(root, target string) string {
	return filepath.Join(root, cacheKey(target), "desktop")
}

// The modes a slot is prepared for (servedMode).
const (
	withCache      = "cache"
	withContainers = "cache and containers"
)

// storeFolder is the folder of a target's container images, in its folder
// of the cache, beside data, which a Linux node keeps while containers
// are on (#380).
const storeFolder = "containers"

// subIDsRecord is the record of the subordinate IDs Silkpool gave a Linux
// node's service account for containers, beside the record of its clean,
// which it takes away once they're off.
func (l Layout) subIDsRecord() string {
	return filepath.Join(filepath.Dir(l.cleanDue()), "containers-subids")
}

// storeIn is the folder of target's images in the cache's root folder
// root.
func storeIn(root, target string) string {
	return filepath.Join(root, cacheKey(target), storeFolder)
}

// records are the cache's records: of its root, and of its empties.
func (l Layout) rootRecord() string {
	return filepath.Join(filepath.Dir(l.cleanDue()), CacheRootRecord)
}
func (l Layout) emptied() string    { return filepath.Join(filepath.Dir(l.cleanDue()), emptiedFile) }
func (l Layout) dropRecord() string { return filepath.Join(filepath.Dir(l.cleanDue()), dropFile) }
func (l Layout) deleting() string   { return filepath.Join(filepath.Dir(l.cleanDue()), deletingFile) }

// rootOf is the root folder w's cache lives in.
func (l Layout) rootOf(w node.ApplyCache) string {
	if w.Cache.Folder != "" {
		return w.Cache.Folder
	}
	return l.CacheRoot()
}

// madeRoot is the root folder Silkpool made for the cache, as recorded,
// or empty if there's none. A folder it didn't record, even CacheRoot,
// isn't its own: it's never adopted or deleted.
func (l Layout) madeRoot() string {
	root, _ := l.recordedRoot()
	return root
}

// recordedRoot returns the root folder recorded as Silkpool's, exactly as
// it was named, and the identity it had once made (folderID), or nothing.
func (l Layout) recordedRoot() (root, id string) {
	root, id, _ = l.rootRecorded()
	return root, id
}

// rootRecorded reads the root's record: the root, its identity, and, while
// Silkpool is making it (makeNewRoot), the folder it made under a name of
// its own, to be renamed into place.
func (l Layout) rootRecorded() (root, id, making string) {
	b, err := os.ReadFile(l.rootRecord())
	if err != nil {
		return "", "", ""
	}
	lines := strings.SplitN(strings.TrimSuffix(string(b), "\n"), "\n", 3)
	lines = append(lines, "", "", "")
	return lines[0], lines[1], lines[2]
}

// WantCache records the cache the node now wants, which every slot
// prepared after it gets, and has the next moment every slot is idle
// tidy the folders to match it (TidyCache).
func (s *Slots) WantCache(w node.ApplyCache) {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	s.cache.want, s.cache.known, s.cache.due = w, true, true
	if !w.Wanted() {
		s.cache.drops++
		// If it can't be recorded, the drop is still due while the agent
		// runs.
		_ = writeRecord(s.dropRecord(), "off")
	}
}

// dropDue reports whether the node turned the cache off since the tidy
// last deleted it, and how many times it had, for dropDone.
func (s *Slots) dropDue() (bool, int) {
	s.cache.mu.Lock()
	drops, due := s.cache.drops, s.cache.drops > s.cache.dropped
	s.cache.mu.Unlock()
	if _, err := os.Lstat(s.dropRecord()); err == nil {
		due = true
	}
	return due, drops
}

// dropDone records that the tidy deleted the cache once the node had
// turned it off drops times: unless it was turned off again meanwhile,
// no drop is due.
func (s *Slots) dropDone(drops int) error {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	s.cache.dropped = max(s.cache.dropped, drops)
	if s.cache.drops > drops {
		return nil
	}
	if err := os.Remove(s.dropRecord()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// servedMode names what a slot prepared for w gets of the cache: the
// folder of its runner's target, and whether with a container engine
// (#380), whose needs its preparation checked; or nothing.
func servedMode(w node.ApplyCache) string {
	switch {
	case !w.Wanted():
		return ""
	case w.Cache.Containers:
		return withContainers
	}
	return withCache
}

// wantedCache returns the cache the node wants.
func (s *Slots) wantedCache() node.ApplyCache {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	return s.cache.want
}

// tidyDue reports whether the folders need a tidy, once every slot is
// idle: once the node has said what it wants, after a job, which may have
// filled the cache (dirty), or a new ApplyCache.
func (s *Slots) tidyDue(dirty bool) bool {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	return s.cache.known && (dirty || s.cache.due)
}

// CacheFound reports whether the machine holds a cache, as the agent
// starts. Subordinate IDs given for containers and not yet taken away
// count (#380): the tidy that takes them away runs only once the node
// says what it wants.
func (s *Slots) CacheFound() bool { return s.madeRoot() != "" || present(s.subIDsRecord()) }

// Tidied returns the latest tidy's report, once, if there's been one
// since it was last taken.
func (s *Slots) Tidied() (node.CacheTidied, bool) {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	r := s.cache.report
	s.cache.report = nil
	if r == nil {
		return node.CacheTidied{}, false
	}
	return *r, true
}

// TidyCache tidies the cache now, if every slot is idle, once no runner
// or exposure check is starting, and otherwise leaves it to the next
// moment they are (cleanIfIdle). It runs the account-wide clean too, if
// it's due.
func (s *Slots) TidyCache(ctx context.Context) error {
	_, err := s.Clean(ctx)
	return err
}

// cacheStart is a runner's start's part of the cache, for slot n and a
// runner registered in target, holding use for reading, so no tidy runs
// meanwhile. It returns what the runner gets of the cache: its target's
// folder, or nothing unless the node wants a cache. Any slot may run any
// target's job, so the folder is chosen here, by the runner's own target,
// and never another's. It refuses the start if the slot was prepared for
// another mode of the cache than the node's now; if a folder the node no
// longer serves is still there, which the runner could read; or if the
// node has stopped serving target. The slot is then reset, and prepared
// again (cacheReady). It refuses it too unless the runner's mode,
// containers, as the node recorded it, is the one the slot was prepared
// for, which its preparation checked (#380): the runner then gets a
// container engine as its mode says.
func (s *Slots) cacheStart(n int, target string, containers bool) (servedCache, error) {
	w := s.wantedCache()
	s.cache.mu.Lock()
	prepared, ok := s.cache.prepared[n]
	s.cache.mu.Unlock()
	if prepared.mode != servedMode(w) || !ok && w.Wanted() || containers != (w.Wanted() && w.Cache.Containers) {
		return servedCache{}, fmt.Errorf("the node's cache changed since slot %d was prepared, so it's prepared again", n)
	}
	strays, err := s.strays(w)
	if err != nil {
		return servedCache{}, fmt.Errorf("couldn't read the cache's folder: %w", err)
	}
	if len(strays) > 0 {
		return servedCache{}, fmt.Errorf("the cache of a target the node no longer serves is still there, so slot %d is prepared again", n)
	}
	c, err := s.servedTo(w, n, target)
	if err != nil {
		return servedCache{}, err
	}
	if w.Wanted() && c.folder == "" {
		return servedCache{}, fmt.Errorf("slot %d's cache folder isn't there, so it's prepared again", n)
	}
	c.containers = containers && c.folder != ""
	return c, nil
}

// servedTo returns target's folder of the cache w, for its runner about
// to start in slot n, or nothing if there's no cache or the folder isn't
// there. The node may have begun to serve target since the slot was
// prepared, which made no folder for it: it's made now.
func (s *Slots) servedTo(w node.ApplyCache, n int, target string) (servedCache, error) {
	if !w.Wanted() {
		return servedCache{}, nil
	}
	if !slices.Contains(w.Targets, target) {
		return servedCache{}, fmt.Errorf("the node no longer serves the target of slot %d's runner, so it's prepared again", n)
	}
	s.cache.mu.Lock()
	made := slices.Contains(s.cache.prepared[n].targets, target)
	s.cache.mu.Unlock()
	c := s.servedIn(w, target)
	if c.folder != "" || made {
		return c, nil
	}
	s.account.Lock()
	defer s.account.Unlock()
	if err := s.ensureCache(w); err != nil {
		return servedCache{}, fmt.Errorf("couldn't make the cache's folder: %w", err)
	}
	return s.servedIn(w, target), nil
}

// canMakeRoot refuses root, a root the cache is to move to, unless
// Silkpool could make it: it isn't there yet, the folder above it is,
// and the OS allows it (rootAllowed).
func (s *Slots) canMakeRoot(root string) error {
	if _, err := os.Lstat(root); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is there already, and Silkpool didn't make it: name a folder that isn't there yet, for Silkpool to make", root)
	}
	if fi, err := os.Stat(filepath.Dir(root)); err != nil || !fi.IsDir() {
		return fmt.Errorf("the folder %s, for the cache's folder to be made in, isn't there", filepath.Dir(root))
	}
	return s.rootAllowed(root)
}

// cacheEnv is the environment a runner gets for the cache's folder
// (servedCache): none while there's none, and otherwise the folder and
// the runner's tool cache inside it.
func cacheEnv(folder string) []string {
	if folder == "" {
		return nil
	}
	return []string{CacheVar + "=" + folder, ToolCacheVar + "=" + filepath.Join(folder, toolCache)}
}

// A servedCache is what a runner gets of the cache: its target's
// folder, the folder's name in the root (cacheKey), and the root, or
// nothing; and whether it gets a container engine (#380).
type servedCache struct {
	folder, key, root string
	containers        bool
}

// servedIn returns target's folder of the cache w, if it's there.
func (s *Slots) servedIn(w node.ApplyCache, target string) servedCache {
	root := s.rootOf(w)
	if s.madeRoot() != root {
		return servedCache{}
	}
	folder := cacheIn(root, target)
	if fi, err := os.Lstat(folder); err != nil || !fi.IsDir() {
		return servedCache{}
	}
	return servedCache{folder: folder, key: cacheKey(target), root: root}
}

// served returns the folders the slots get of the cache now, one for
// each target the node serves whose folder is there: the slots' own,
// which the exposure check leaves them.
func (s *Slots) served() []servedCache {
	w := s.wantedCache()
	if !w.Wanted() {
		return nil
	}
	var all []servedCache
	for _, target := range w.Targets {
		if c := s.servedIn(w, target); c.folder != "" {
			all = append(all, c)
		}
	}
	return all
}

// tidyCache brings the folders in line with the cache the node wants, as
// the latest ApplyCache asked, and keeps its report for Tidied. It runs
// while every slot is idle, holding use and account.
func (s *Slots) tidyCache() {
	s.cache.mu.Lock()
	w := s.cache.want
	s.cache.due = false
	s.cache.mu.Unlock()
	r := s.tidy(w)
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	if r.Error != "" {
		// The next moment every slot is idle tries again.
		s.cache.due = true
	}
	s.cache.report = &r
}

// tidy brings the folders in line with w: none while w isn't wanted, and
// otherwise, in the root w names, a folder for each of its targets and
// no other, emptied as often as asked and evicted to its cap.
func (s *Slots) tidy(w node.ApplyCache) node.CacheTidied {
	r := node.CacheTidied{Emptied: s.readEmptied()}
	fail := func(what string, err error) node.CacheTidied {
		r.Error = fmt.Sprintf("Couldn't %s: %s", what, detail(err))
		return r
	}
	made, err := s.checkedRoot()
	if err != nil {
		return fail("check the cache's folder", err)
	}
	root := ""
	if w.Wanted() {
		root = s.rootOf(w)
	}
	drop, drops := s.dropDue()
	if made != "" && root != "" && made != root && !drop {
		// Moving the cache: the new root must be one Silkpool can make,
		// or the old is kept. One that's the same folder by another
		// name, as by case on a volume that ignores it, is kept as it is.
		if _, id := s.recordedRoot(); id != "" {
			if now, err := folderID(root); err == nil && now == id {
				if err := s.rootAllowed(root); err != nil {
					return fail("move the cache to "+root, err)
				}
				if err := writeRecord(s.rootRecord(), root+"\n"+id); err != nil {
					return fail("record the cache's folder", err)
				}
				made = root
			}
		}
		if made != root {
			// It makes the new root, and takes it away again, before it
			// deletes the old: a move that can't be made keeps the cache.
			// It probes under a name of its own, so a crash can't leave a
			// folder where the root goes.
			err := s.canMakeRoot(root)
			probe := aside(root, "probe")
			if err == nil {
				err = s.makeRootFolder(probe)
			}
			if err == nil {
				var id string
				if id, err = folderID(probe); err == nil {
					err = removeMade(probe, id)
				}
			}
			if err != nil {
				return fail("move the cache to "+root, err)
			}
		}
	}
	if made != "" && (made != root || drop) {
		if err := s.dropRoot(made); err != nil {
			return fail("delete the cache's folder "+made, err)
		}
		made = ""
	}
	if drop {
		if err := s.dropDone(drops); err != nil {
			return fail("record the cache's deletion", err)
		}
	}
	if root == "" {
		if err := s.tidyContainers(w, ""); err != nil {
			return fail("take away the containers' subordinate IDs", err)
		}
		r.Emptied = w.Empties
		return r
	}
	if err := s.dropStrays(root, w.Targets); err != nil {
		return fail("delete the folder of a target the node no longer serves", err)
	}
	if made == root && r.Emptied < w.Empties {
		for _, target := range w.Targets {
			if err := s.removeTree(filepath.Dir(cacheIn(root, target))); err != nil {
				return fail("empty the cache", err)
			}
		}
		if err := writeRecord(s.emptied(), strconv.FormatInt(w.Empties, 10)); err != nil {
			return fail("record the cache's empties", err)
		}
	}
	if err := s.ensureCache(w); err != nil {
		return fail("make the cache's folder", err)
	}
	r.Emptied = w.Empties
	if err := s.tidyContainers(w, root); err != nil {
		return fail("tidy the containers' images", err)
	}
	var entries []cacheEntry
	err = nil
	for _, target := range w.Targets {
		e, merr := measure(cacheIn(root, target))
		entries, err = append(entries, e...), firstOf(err, merr)
		// A desktop slot's folder (ADR 0022) is measured and evicted as
		// the service account's is.
		if desktop := desktopIn(root, target); present(desktop) {
			e, merr := measure(desktop)
			entries, err = append(entries, e...), firstOf(err, merr)
		}
		// A target's images (#380) are one entry, evicted whole.
		if store := storeIn(root, target); present(store) {
			e, merr := measureEntry(store)
			entries, err = append(entries, e), firstOf(err, merr)
		}
	}
	r.Size = total(entries)
	if err != nil {
		return fail("measure the cache", err)
	}
	if r.Size, err = evict(entries, w.Cache.Cap, s.removeTree); err != nil {
		return fail("evict from the cache", err)
	}
	return r
}

// dropRoot deletes the cache's root folder root, which Silkpool made, and
// its records.
// It's checked first (checkedRoot). Its deletion is recorded first, so a
// crash before its records are forgotten doesn't leave it missing.
func (s *Slots) dropRoot(root string) error {
	if err := os.WriteFile(s.deleting(), []byte(root), 0o644); err != nil {
		return err
	}
	if err := s.removeTree(root); err != nil {
		return err
	}
	return s.forgetRecords()
}

// forgetRoot deletes root, a root folder Silkpool just made but failed
// to finish, and forgets it all the same: what it couldn't delete then
// stays, and the next try refuses it as a folder Silkpool didn't make.
func (s *Slots) forgetRoot(root string) error {
	return errors.Join(s.removeTree(root), s.forgetRecords())
}

// forgetRecords deletes the cache's records.
func (s *Slots) forgetRecords() error {
	for _, record := range []string{s.rootRecord(), s.emptied(), s.deleting()} {
		if err := os.Remove(record); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// ensureCache makes the folders of w's targets, with the root above
// them, as each OS has them (makeCacheFolders), and records the root. A
// root Silkpool didn't make is refused, since deleting it later could
// delete what isn't Silkpool's: the operator names a folder that isn't
// there yet, which it makes itself, failing if it appears meanwhile,
// before it records it. A root it makes afresh is empty, so it counts
// every empty asked for as carried out. It never deletes anything but a
// root it just made, so it may run while slots hold runners, once
// nothing else is in the root.
func (s *Slots) ensureCache(w node.ApplyCache) error {
	root := s.rootOf(w)
	fresh := false
	if made := s.madeRoot(); made != root {
		if made != "" {
			return fmt.Errorf("the cache is still in %s", made)
		}
		if err := s.rootAllowed(root); err != nil {
			return err
		}
		if _, err := os.Lstat(root); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s is there already, and Silkpool didn't make it: name a folder that isn't there yet, for Silkpool to make", root)
		}
		if err := s.makeNewRoot(root); err != nil {
			return err
		}
		fresh = true
	}
	for _, target := range w.Targets {
		if err := s.makeCacheFolders(root, target); err != nil {
			if fresh {
				// A root it couldn't make isn't the cache's: it deletes what
				// it made of it, never following a link, and forgets it, so
				// that it isn't held to delete it later.
				err = errors.Join(err, s.forgetRoot(root))
			}
			return err
		}
	}
	if fresh {
		return writeRecord(s.emptied(), strconv.FormatInt(w.Empties, 10))
	}
	return nil
}

// makeNewRoot makes root, which mustn't be there, as Silkpool's own, so
// that a crash at any point leaves it known: it makes a folder beside it
// under a name of its own (aside), records that folder's identity with
// both names, and renames it into place, never over anything there
// (renameNew); then it records root alone. checkedRoot finishes or
// undoes one a crash cut short.
func (s *Slots) makeNewRoot(root string) error {
	making := aside(root, "new")
	if err := s.makeRootFolder(making); err != nil {
		return err
	}
	id, err := folderID(making)
	if err != nil {
		return err
	}
	if err := writeRecord(s.rootRecord(), root+"\n"+id+"\n"+making); err != nil {
		// Nothing was recorded: nothing was claimed.
		return errors.Join(err, removeMade(making, id))
	}
	if err := renameNew(making, root); err != nil {
		return errors.Join(err, s.undoMaking(root, id, making))
	}
	return writeRecord(s.rootRecord(), root+"\n"+id)
}

// undoing marks, in the root's record, a folder made beside the root
// that's being taken away (undoMaking).
const undoing = "undo "

// undoMaking takes away making, the folder made beside root with the
// identity id, which never became the root: it records that it's undoing
// it first, so a crash at any point after is finished, not taken for a
// missing disk, and keeps the record until the folder's gone, so a
// removal that fails is tried again.
func (s *Slots) undoMaking(root, id, making string) error {
	if err := writeRecord(s.rootRecord(), root+"\n"+id+"\n"+undoing+making); err != nil {
		return err
	}
	if err := removeMade(making, id); err != nil {
		return err
	}
	return s.forgetRecords()
}

// removeMade deletes path, an empty folder Silkpool made with the
// identity id, only if it's still that folder, and only while it's
// empty: never what's put in its place (removeFolderIf). Nothing there
// is nothing to delete.
func removeMade(path, id string) error {
	err := removeFolderIf(path, id)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// aside is a name of Silkpool's own beside path, for a folder it makes
// there for a while.
func aside(path, what string) string {
	return filepath.Join(filepath.Dir(path), ".silkpool-cache-"+what+"-"+strings.ToLower(rand.Text()[:8]))
}

// rootAllowed refuses a root the operator named in one of Silkpool's own
// folders (ownFolders), which a slot's unit hides, or a reset or the
// account-wide clean deletes, then checks it as the OS has it
// (checkRoot).
func (s *Slots) rootAllowed(root string) error {
	if root != s.CacheRoot() {
		owns, err := s.ownFolders()
		if err != nil {
			return err
		}
		real := resolved(root)
		for _, own := range owns {
			if own != "" && (inFolder(root, own) || inFolder(real, resolved(own))) {
				return fmt.Errorf("%s is in %s, which is Silkpool's own: name a folder outside it", root, own)
			}
		}
	}
	if s.makingCache != nil {
		return nil
	}
	return s.checkRoot(root)
}

// resolved is path with the links on its way that are there now
// followed, as on macOS, where /var leads to /private/var: its nearest
// folder that's there, resolved, with the rest of it after.
func resolved(path string) string {
	rest := ""
	for dir := path; ; dir = filepath.Dir(dir) {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(r, rest)
		}
		if filepath.Dir(dir) == dir {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

// inFolder reports whether path is dir or in it, as the OS compares names:
// on Windows and macOS, regardless of case.
func inFolder(path, dir string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		path, dir = strings.ToLower(path), strings.ToLower(dir)
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// makeRootFolder makes root, the cache's root folder, which mustn't be
// there, as the OS has it (makeCacheRoot), or as a test does.
func (s *Slots) makeRootFolder(root string) error {
	if s.makingCache != nil {
		return os.Mkdir(root, 0o755)
	}
	return s.makeCacheRoot(root)
}

// makeCacheFolders makes target's folder in the cache's root folder root,
// and the folders above it, as the OS has them (makeCache), or as a test
// does.
func (s *Slots) makeCacheFolders(root, target string) error {
	if s.makingCache != nil {
		return s.makingCache(cacheIn(root, target))
	}
	return s.makeCache(root, target)
}

// readEmptied returns the empties carried out, as recorded: 0 if there's
// no record, or one it can't read.
func (l Layout) readEmptied() int64 {
	b, err := os.ReadFile(l.emptied())
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}

// strays lists what must go before a runner of w's targets starts: a
// root Silkpool made that isn't w's, and in w's root, the folder of any
// target w doesn't name. Every slot runs as the one service account, so
// a runner could read them.
// While the cache is off, the whole of it is, until the tidy deletes it:
// the node doesn't say which targets it serves then.
func (s *Slots) strays(w node.ApplyCache) ([]string, error) {
	made, err := s.checkedRoot()
	if err != nil || made == "" {
		return nil, err
	}
	if drop, _ := s.dropDue(); !w.Wanted() || made != s.rootOf(w) || drop {
		return []string{made}, nil
	}
	return s.straysIn(made, w.Targets)
}

// checkedRoot is madeRoot, once it has checked that a root it recorded
// is still the folder it made (folderID). One that's missing, or isn't
// the folder it made, as on a disk that isn't mounted, where another
// folder may be found at its path, fails, leaving what's there, and
// stays recorded: so no slot starts a runner until the root is back and
// deleted, since what's on it may be another target's. The operator can
// forget it by deleting its record. A root found gone after its deletion
// started (dropRoot) is deleted, and forgotten. The caller holds
// account, so no tidy changes the root meanwhile.
func (s *Slots) checkedRoot() (string, error) {
	made := s.madeRoot()
	recorded, id, making := s.rootRecorded()
	if undo, ok := strings.CutPrefix(making, undoing); ok {
		// An undo a crash cut short is finished: the folder it made goes,
		// if it's still there, and the record with it.
		return "", s.undoMaking(recorded, id, undo)
	}
	if making != "" {
		// A crash cut makeNewRoot short: if the rename happened, the root
		// is made; if it didn't, the folder it made goes, as nothing was
		// claimed. If neither shows, as while their disk isn't mounted,
		// the record stays, failing closed.
		if now, err := folderID(recorded); err == nil && now == id {
			if err := writeRecord(s.rootRecord(), recorded+"\n"+id); err != nil {
				return "", err
			}
		} else if now, err := folderID(making); err == nil && now == id {
			return "", s.undoMaking(recorded, id, making)
		} else {
			return "", fmt.Errorf("the cache's folder %s isn't there, or isn't the one Silkpool made: mount its disk again, or, to forget it and what's on it, delete %s", recorded, s.rootRecord())
		}
	}
	if made == "" || recorded != made || id == "" {
		return made, nil
	}
	now, err := folderID(made)
	if err == nil && now == id {
		return made, nil
	}
	if b, rerr := os.ReadFile(s.deleting()); errors.Is(err, fs.ErrNotExist) && rerr == nil && string(b) == made {
		return "", s.forgetRecords()
	}
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("the cache's folder %s isn't there, or isn't the one Silkpool made: mount its disk again, or, to forget it and what's on it, delete %s", made, s.rootRecord())
	}
	return "", err
}

// straysIn lists the folders in root that aren't one of targets'.
func (s *Slots) straysIn(root string, targets []string) ([]string, error) {
	if s.madeRoot() != root {
		return nil, nil
	}
	des, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	keys := make([]string, len(targets))
	for i, t := range targets {
		keys[i] = cacheKey(t)
	}
	var strays []string
	for _, de := range des {
		if !slices.Contains(keys, de.Name()) {
			strays = append(strays, filepath.Join(root, de.Name()))
		}
	}
	return strays, nil
}

// dropStrays deletes every folder in root that isn't one of targets'.
func (s *Slots) dropStrays(root string, targets []string) error {
	strays, err := s.straysIn(root, targets)
	if err != nil {
		return err
	}
	for _, p := range strays {
		if err := s.removeTree(p); err != nil {
			return err
		}
	}
	return nil
}

// cacheFirst is a slot's preparation's part of the cache, for a slot
// about to get a runner. With no cache wanted, there's nothing to do.
// Otherwise, while a folder of a target the node no longer serves is
// there, or the cache's last root, it holds the slot until every slot is
// idle and the tidy has deleted them, since every slot runs as the one
// service account: a runner could read them. Then it makes the folders
// of the targets served. A tidy that fails while every slot is idle
// fails the slot.
func (s *Slots) cacheFirst(ctx context.Context) error {
	_, err := s.cacheFor(ctx)
	return err
}

// cacheReady is cacheFirst for slot n, which it records as prepared for
// the cache it readied, for its runner's start (cacheStart). With
// containers on, what its engine needs is checked for that same cache
// first (containersReady), holding account until it's recorded, so that
// no tidy takes containers away between the two (forgetContainers).
func (s *Slots) cacheReady(ctx context.Context, n int) error {
	w, err := s.cacheFor(ctx)
	if err != nil {
		return err
	}
	startStep(ctx, StepContainers)
	s.account.Lock()
	defer s.account.Unlock()
	// A tidy that took containers away meanwhile isn't undone: the slot is
	// left unrecorded, so its runner's start is refused and it's prepared
	// again (cacheStart).
	unchecked := w.Cache.Containers && !s.wantedCache().Cache.Containers
	if !unchecked {
		if err := s.containersReady(w); err != nil {
			return err
		}
	}
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	if s.cache.prepared == nil {
		s.cache.prepared = map[int]preparedCache{}
	}
	if unchecked {
		delete(s.cache.prepared, n)
		return nil
	}
	s.cache.prepared[n] = preparedCache{servedMode(w), w.Targets}
	return nil
}

// cacheFor is cacheFirst, returning the cache it readied. Its wait is
// reported to the preparation's Progress, so the node drains (#492).
func (s *Slots) cacheFor(ctx context.Context) (node.ApplyCache, error) {
	startStep(ctx, StepCache)
	waiter := s.waiter(ctx, node.WaitsForCache, StepCache)
	defer waiter.done()
	for {
		w := s.wantedCache()
		s.account.Lock()
		strays, err := s.strays(w)
		s.account.Unlock()
		if err != nil {
			return w, fmt.Errorf("couldn't read the cache's folder: %w", err)
		}
		if len(strays) == 0 && !w.Wanted() {
			return w, nil
		}
		if len(strays) == 0 {
			s.account.Lock()
			defer s.account.Unlock()
			if err := s.ensureCache(w); err != nil {
				return w, fmt.Errorf("couldn't make the cache's folder: %w", err)
			}
			return w, nil
		}
		done := s.resetSignal()
		s.cache.mu.Lock()
		s.cache.due = true
		s.cache.mu.Unlock()
		idle, err := s.Clean(ctx)
		if err != nil {
			return w, err
		}
		if idle {
			if r, failed := s.tidyFailed(); failed {
				return w, errors.New(r)
			}
			continue
		}
		if err := waiter.wait(done); err != nil {
			return w, err
		}
	}
}

// tidyFailed returns why the latest tidy failed, if it did, leaving its
// report for Tidied.
func (s *Slots) tidyFailed() (string, bool) {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	if s.cache.report == nil || s.cache.report.Error == "" {
		return "", false
	}
	return s.cache.report.Error, true
}

// A cacheEntry is a name in the cache's folder, a file or a folder,
// which is evicted as a whole: its size, the sum of its files', and when
// it was last used, the latest a file or folder in it was changed or a
// file in it, where the OS keeps it, read (usedAt).
type cacheEntry struct {
	path string
	size int64
	used time.Time
}

// measure returns every entry in dir. It never follows a link. It
// measures what it can read, returning the first error it meets.
func measure(dir string) ([]cacheEntry, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var entries []cacheEntry
	var first error
	for _, de := range des {
		e, err := measureEntry(filepath.Join(dir, de.Name()))
		first = firstOf(first, err)
		entries = append(entries, e)
	}
	return entries, first
}

// measureEntry measures the entry at path, a file or a folder, as a
// whole. It never follows a link. It measures what it can read,
// returning the first error it meets.
func measureEntry(path string) (cacheEntry, error) {
	e := cacheEntry{path: path}
	var first error
	err := filepath.WalkDir(e.path, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			first = firstOf(first, err)
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			first = firstOf(first, err)
			return nil
		}
		// A folder counts from when it last changed: listing it, as
		// this walk does, would count as reading it.
		u := fi.ModTime()
		if fi.Mode().IsRegular() {
			e.size += fi.Size()
			u = usedAt(fi)
		}
		if u.After(e.used) {
			e.used = u
		}
		return nil
	})
	return e, firstOf(first, err)
}

// present reports whether there's anything at path, not following a
// link.
func present(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// firstOf returns a if it's set, and otherwise b.
func firstOf(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// total is what entries hold together.
func total(entries []cacheEntry) int64 {
	var n int64
	for _, e := range entries {
		n += e.size
	}
	return n
}

// evict deletes entries with remove, least recently used first, until
// what's left is at most limit, and returns what's left.
func evict(entries []cacheEntry, limit int64, remove func(string) error) (int64, error) {
	left := total(entries)
	entries = slices.Clone(entries)
	slices.SortStableFunc(entries, func(a, b cacheEntry) int {
		if c := a.used.Compare(b.used); c != 0 {
			return c
		}
		return strings.Compare(a.path, b.path)
	})
	for _, e := range entries {
		if left <= limit {
			break
		}
		if err := remove(e.path); err != nil {
			return left, err
		}
		left -= e.size
	}
	return left, nil
}
