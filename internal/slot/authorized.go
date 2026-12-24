package slot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/meschoening/silkpool/internal/authorized"
)

// The job-started hook (ADR 0021), from "Run only authorized GitHub
// users' jobs on Silkpool nodes" (#412). Each slot's folder holds the
// hook script and the node's lists of authorized users, one for each
// account whose targets it serves, which the agent writes and the service
// account can read but not change. Every runner
// is started with authorized.HookVar naming the script (HookEnv), so
// the runner runs it before any step of each job, and it reads the list
// as the job starts: a change reaches a runner that's already listening.

// authorizedLists is what the slots know of the node's lists of
// authorized users: the latest the node gave, or none. mu is held while
// they're written to a slot's folder too, so a runner starting as the
// lists change gets the new ones, whichever comes first.
type authorizedLists struct {
	mu    sync.Mutex
	lists authorized.Lists
}

// SetAuthorized keeps lists as the node's lists of authorized users, which
// every runner started after it gets, and writes them in every slot's
// folder there is, where the next job's hook in each reads them. With
// none, every job is refused.
func (s *Slots) SetAuthorized(lists authorized.Lists) error {
	s.authorized.mu.Lock()
	defer s.authorized.mu.Unlock()
	s.authorized.lists = slices.Clone(lists)
	slots, err := names(filepath.Join(s.Root, "slots"))
	if err != nil {
		return fmt.Errorf("can't read the slots' folder: %w", err)
	}
	var errs []error
	for _, name := range slots {
		n, err := strconv.Atoi(name)
		if err != nil || n <= 0 || strconv.Itoa(n) != name {
			continue
		}
		if fi, err := os.Lstat(s.Folder(n)); err != nil || !fi.IsDir() {
			continue
		}
		if err := s.writeLists(n, lists); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// writeHook writes slot n's hook script and lists, as each runner starts
// there, before its listener can take a job. It refuses a runner root
// whose path holds a space: the runner runs the hook with the Node.js in
// it, through a command line it splits at the first space, so the hook
// would fail to start, and a hook that fails leaves later steps to run.
func (s *Slots) writeHook(n int) error {
	if root := s.RunnerRoot(n); strings.ContainsAny(root, " \t") {
		return fmt.Errorf("slot %d's runner root, %s, has a space in its path, so the runner couldn't run the hook that checks each job's users: install Silkpool where its path has none", n, root)
	}
	s.authorized.mu.Lock()
	defer s.authorized.mu.Unlock()
	if err := s.writeLists(n, s.authorized.lists); err != nil {
		return err
	}
	script := authorized.Script(s.hookProgram(), s.listFile(n), s.RunnerRoot(n))
	if err := s.writeShared(filepath.Join(s.Folder(n), authorized.HookFile), script); err != nil {
		return fmt.Errorf("can't write slot %d's job-started hook: %w", n, err)
	}
	return nil
}

func (s *Slots) writeLists(n int, lists authorized.Lists) error {
	if err := s.writeShared(s.listFile(n), lists.Format()); err != nil {
		return fmt.Errorf("can't write slot %d's lists of authorized users: %w", n, err)
	}
	return nil
}

// listFile is slot n's lists of authorized users.
func (l Layout) listFile(n int) string { return filepath.Join(l.Folder(n), authorized.ListFile) }

// HookEnv is the variable every runner of slot n is started with, which
// names its job-started hook.
func (l Layout) HookEnv(n int) string {
	return authorized.HookVar + "=" + filepath.Join(l.Folder(n), authorized.HookFile)
}
