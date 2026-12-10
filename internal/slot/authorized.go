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
// hook script and the node's list of authorized users, which the agent
// writes and the service account can read but not change. Every runner
// is started with authorized.HookVar naming the script (HookEnv), so
// the runner runs it before any step of each job, and it reads the list
// as the job starts: a change reaches a runner that's already listening.

// authorizedList is what the slots know of the node's list of
// authorized users: the latest the node gave, or none. mu is held while
// it's written to a slot's folder too, so a runner starting as the list
// changes gets the new one, whichever comes first.
type authorizedList struct {
	mu   sync.Mutex
	list authorized.List
}

// SetAuthorized keeps list as the node's list of authorized users, which
// every runner started after it gets, and writes it in every slot's
// folder there is, where the next job's hook in each reads it. An empty
// list refuses every job.
func (s *Slots) SetAuthorized(list authorized.List) error {
	s.authorized.mu.Lock()
	defer s.authorized.mu.Unlock()
	s.authorized.list = authorized.List{Owner: list.Owner, Logins: slices.Clone(list.Logins)}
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
		if err := s.writeList(n, list); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// writeHook writes slot n's hook script and list, as each runner starts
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
	if err := s.writeList(n, s.authorized.list); err != nil {
		return err
	}
	script := authorized.Script(s.hookProgram(), s.listFile(n), s.RunnerRoot(n))
	if err := s.writeShared(filepath.Join(s.Folder(n), authorized.HookFile), script); err != nil {
		return fmt.Errorf("can't write slot %d's job-started hook: %w", n, err)
	}
	return nil
}

func (s *Slots) writeList(n int, list authorized.List) error {
	if err := s.writeShared(s.listFile(n), list.Format()); err != nil {
		return fmt.Errorf("can't write slot %d's list of authorized users: %w", n, err)
	}
	return nil
}

// listFile is slot n's list of authorized users.
func (l Layout) listFile(n int) string { return filepath.Join(l.Folder(n), authorized.ListFile) }

// HookEnv is the variable every runner of slot n is started with, which
// names its job-started hook.
func (l Layout) HookEnv(n int) string {
	return authorized.HookVar + "=" + filepath.Join(l.Folder(n), authorized.HookFile)
}
