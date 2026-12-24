package slot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/meschoening/silkpool/internal/launchd"
	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/roleaccount"
	"github.com/meschoening/silkpool/internal/secret"
)

// A Mac's desktop slot is in "Let a Mac node offer slots in a signed-in
// desktop session, for jobs that open windows" (#382), recorded as ADR
// 0022. Its runners run as the account the operator named, not the
// service account, in that account's own signed-in session: a launchd
// job of the account's GUI domain, gui/<uid>, loaded by the agent as
// root, under an allow-by-default Seatbelt profile that keeps the job's
// own processes from the account's secrets and from its places that
// start things. The slot's record of the account, in its folder, says
// which domain its job is in, from its preparation until the next one.

// profileFile is the Seatbelt profile in a desktop slot's folder that its
// runners start under, and beforeFile the record of what the account had
// in the places the reset looks at for leftovers as the runner started.
const (
	profileFile = "desktop.sb"
	beforeFile  = "desktop-before"
)

// firstPersonUID is the lowest UID macOS gives a person's account: below
// it are root and the role accounts, the service account among them.
const firstPersonUID = 501

// A desktopAccount is the account a desktop slot's runners run as, as its
// preparation found it.
type desktopAccount struct {
	Name     string
	UID, GID int
	Home     string
}

// domain is the launchd domain of the account's own session.
func (a desktopAccount) domain() string { return "gui/" + strconv.Itoa(a.UID) }

func (a desktopAccount) record() string {
	return fmt.Sprintf("%s\n%d\n%d\n%s", a.Name, a.UID, a.GID, a.Home)
}

// desktopOf returns the account slot n's record names, and false if the
// slot isn't the desktop slot.
func (s *Slots) desktopOf(n int) (desktopAccount, bool, error) {
	b, err := os.ReadFile(filepath.Join(s.Folder(n), desktopFile))
	if errors.Is(err, fs.ErrNotExist) {
		return desktopAccount{}, false, nil
	}
	if err != nil {
		return desktopAccount{}, false, fmt.Errorf("can't read slot %d's record of its desktop account: %w", n, err)
	}
	f := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(f) != 4 {
		return desktopAccount{}, false, fmt.Errorf("slot %d's record of its desktop account doesn't read", n)
	}
	uid, uerr := strconv.Atoi(f[1])
	gid, gerr := strconv.Atoi(f[2])
	if uerr != nil || gerr != nil || uid < firstPersonUID || !filepath.IsAbs(f[3]) {
		return desktopAccount{}, false, fmt.Errorf("slot %d's record of its desktop account doesn't read", n)
	}
	return desktopAccount{Name: f[0], UID: uid, GID: gid, Home: f[3]}, true, nil
}

// domainOf returns the launchd domain slot n's job loads in: the desktop
// account's session's, while the slot is the desktop slot, and the
// slots' own otherwise.
func (s *Slots) domainOf(n int) (string, error) {
	a, ok, err := s.desktopOf(n)
	switch {
	case err != nil:
		return "", err
	case ok:
		return a.domain(), nil
	}
	return s.Domain, nil
}

// preparedAs refuses a start in slot n as desktop, the account its runner
// runs as, or the service account for "", unless the slot was last
// prepared so.
func (s *Slots) preparedAs(n int, desktop string) error {
	a, ok, err := s.desktopOf(n)
	switch {
	case err != nil:
		return err
	case ok && a.Name != desktop:
		return fmt.Errorf("slot %d was prepared for desktop jobs as %s, so it's prepared again", n, a.Name)
	case !ok && desktop != "":
		return fmt.Errorf("slot %d wasn't prepared for desktop jobs, so it's prepared again", n)
	}
	return nil
}

// Owner returns the UID and primary group slot n's runner root's links
// to its install are given: the desktop account's, while it's the
// desktop slot, and otherwise the service account's, once its record
// proves it's the one Silkpool made (Account).
func (s *Slots) Owner(ctx context.Context, n int) (uid, gid int, err error) {
	a, ok, err := s.desktopOf(n)
	switch {
	case err != nil:
		return 0, 0, err
	case ok:
		return a.UID, a.GID, nil
	}
	return s.ids(ctx)
}

// lookupDesktop returns the account named name, as the directory has it,
// for desktop jobs to run as: a person's account, with a UID of 501 or
// more, never the service account, and a home that's a full path.
func (s *Slots) lookupDesktop(ctx context.Context, name string) (desktopAccount, error) {
	if name == s.Name {
		return desktopAccount{}, fmt.Errorf("desktop jobs can't run as the service account %s, which can't sign in", name)
	}
	r, ok, err := s.machine.Directory.Read(ctx, roleaccount.Users, name)
	if err != nil {
		return desktopAccount{}, fmt.Errorf("can't read the account %s: %w", name, err)
	}
	if !ok {
		return desktopAccount{}, fmt.Errorf("there's no account %s on this Mac", name)
	}
	uid, uok := oneID(r, "UniqueID")
	gid, gok := oneID(r, "PrimaryGroupID")
	home, hok := r.One("NFSHomeDirectory")
	if !uok || !gok || !hok || !filepath.IsAbs(home) {
		return desktopAccount{}, fmt.Errorf("the account %s's record has no UID, group or home", name)
	}
	if uid < firstPersonUID {
		return desktopAccount{}, fmt.Errorf("the account %s isn't a person's, whose UID is %d or more, so it has no desktop session", name, firstPersonUID)
	}
	return desktopAccount{Name: name, UID: uid, GID: gid, Home: filepath.Clean(home)}, nil
}

// ReadyDesktop readies slot n as the desktop slot, for runners that run
// as the account named account in its own session, as PrepareSlot asks
// for the desktop slot: it makes the slot's folders, finds the account,
// which must be a person's signed in at the console, records it, and
// makes the slot's temporary folder the account's, mode 0700. The service
// account's clean, the exposure check and the cache's preparation are
// the service account's, and the slot runs nothing as it, so it runs none
// of them. Any failure is SlotCantStart.
func (s *Slots) ReadyDesktop(ctx context.Context, n int, account string) node.Event {
	fail := func(err error) node.Event {
		return node.PrepareFailed{Slot: n, Reason: node.SlotCantStart, Detail: detail(err)}
	}
	startStep(ctx, StepDesktop)
	if err := s.slotFolders(n); err != nil {
		return fail(err)
	}
	a, err := s.lookupDesktop(ctx, account)
	if err != nil {
		return fail(err)
	}
	if on, err := s.Console(ctx); err != nil {
		return fail(fmt.Errorf("can't tell who's signed in at the console: %w", err))
	} else if on != a.Name {
		return fail(fmt.Errorf("%s isn't signed in at the console, so desktop jobs can't run in their session", a.Name))
	}
	// The job's started hook reads the record as the account (#422).
	if err := s.writeShared(filepath.Join(s.Folder(n), desktopFile), []byte(a.record()+"\n")); err != nil {
		return fail(fmt.Errorf("can't record slot %d's desktop account: %w", n, err))
	}
	// A folder an earlier preparation left may hold what a job of the
	// service account's wrote there meanwhile: the desktop account's
	// starts empty.
	if err := s.removeTree(s.TempDir(n)); err != nil {
		return fail(fmt.Errorf("can't empty slot %d's temporary folder: %w", n, err))
	}
	if err := ownedDir(s.TempDir(n), a.UID, a.GID, 0o700); err != nil {
		return fail(fmt.Errorf("can't make slot %d's temporary folder: %w", n, err))
	}
	return node.Prepared{Slot: n}
}

// notDesktop forgets that slot n was the desktop slot, as its preparation
// for the service account does.
func (s *Slots) notDesktop(n int) error {
	for _, f := range []string{desktopFile, AnswerFile, profileFile, beforeFile} {
		if err := os.Remove(filepath.Join(s.Folder(n), f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("can't forget that slot %d was the desktop slot: %w", n, err)
		}
	}
	return nil
}

// startDesktop is Start for the desktop slot n, prepared for its account
// (preparedAs): with the account signed in at the console still, it
// makes the slot's runner root and temporary folder the account's, and
// target's desktop folder of the cache, if the node wants one, writes
// the slot's Seatbelt profile, records what the account has in the places
// the reset looks for leftovers in, and loads the runner's job in the
// account's GUI domain. A desktop slot's runner gets no container engine,
// which runs on Linux alone.
func (s *Slots) startDesktop(ctx context.Context, n int, runner, target string, config secret.Value, containers bool) error {
	if containers {
		return fmt.Errorf("slot %d is the desktop slot, whose runners get no container engine", n)
	}
	a, _, err := s.desktopOf(n)
	if err != nil {
		return err
	}
	if on, err := s.Console(ctx); err != nil || on != a.Name {
		return fmt.Errorf("%s isn't signed in at the console, so slot %d's desktop job can't run in their session", a.Name, n)
	}
	root := s.RunnerRoot(n)
	if err := ownDir(root, a.UID, 0o700); err != nil {
		return fmt.Errorf("slot %d's runner root isn't ready: %w", n, err)
	}
	if err := ownDir(s.TempDir(n), a.UID, 0o700); err != nil {
		return fmt.Errorf("slot %d's temporary folder isn't ready: %w", n, err)
	}
	cache, err := s.desktopCache(n, target, a)
	if err != nil {
		return err
	}
	for _, f := range []string{AnswerFile} {
		if err := os.Remove(filepath.Join(s.Folder(n), f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	// The job's sandbox-exec reads the profile as the account, and ends
	// with 65, running nothing, if it can't: it's mode 0644 whatever the
	// agent's umask (#422).
	if err := s.writeShared(filepath.Join(s.Folder(n), profileFile), []byte(seatbelt(a.Home)+"\n")); err != nil {
		return fmt.Errorf("can't write slot %d's Seatbelt profile: %w", n, err)
	}
	before, err := s.leftovers(ctx, a)
	if err != nil {
		return fmt.Errorf("can't read what %s has where the reset looks for leftovers: %w", a.Name, err)
	}
	if err := writeJSON(filepath.Join(s.Folder(n), beforeFile), before); err != nil {
		return fmt.Errorf("can't record what %s has where the reset looks for leftovers: %w", a.Name, err)
	}
	st, err := s.ctl.Print(ctx, a.domain(), s.JobLabel(n))
	if err != nil {
		return fmt.Errorf("can't ask launchd about slot %d's job: %w", n, err)
	}
	return s.startAs(ctx, n, runner, config, st, a.UID, a.GID, a.domain(), func(out string) launchd.Job {
		return s.desktopJob(n, out, cache)
	})
}

// desktopJob is the desktop slot n's launchd job, with its output to the
// file out, and the cache's folder cache, if there's one: the ordinary
// job's environment and working folder, run in the account's own
// session, so not in a security session of its own, which would cut it
// off from the session's window server, and under the slot's Seatbelt
// profile. launchd sets HOME, USER and SHELL from the account's record in
// its own domain.
func (s *Slots) desktopJob(n int, out, cache string) launchd.Job {
	j := s.job(n, out, cache)
	j.Program, j.Args = sandboxExec, append([]string{"-f", filepath.Join(s.Folder(n), profileFile), s.Launcher}, j.Args...)
	j.UserName, j.SessionCreate, j.SessionType = "", false, "Aqua"
	return j
}

// sandboxExec runs a program under a Seatbelt profile, which its
// children inherit and can't lift.
const sandboxExec = "/usr/bin/sandbox-exec"

// seatbelt is the Seatbelt profile a desktop slot's runners start under,
// for an account whose home is home: it allows everything but reading or
// writing the account's secrets (SSH keys, cloud and GitHub CLI
// credentials, GnuPG and the keychains) and writing the places in it
// that start things (its LaunchAgents and its shells' startup files),
// ADR 0022. It holds for what the job runs itself. What launchd starts
// for it, such as an app it opens, runs outside it.
func seatbelt(home string) string {
	q := func(p string) string { return strconv.Quote(filepath.Join(home, p)) }
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n(deny file-read* file-write*")
	for _, p := range []string{".ssh", ".aws", ".config/gh", ".gnupg", "Library/Keychains"} {
		b.WriteString("\n  (subpath " + q(p) + ")")
	}
	b.WriteString(")\n(deny file-write*")
	b.WriteString("\n  (subpath " + q("Library/LaunchAgents") + ")")
	for _, f := range []string{".zshenv", ".zprofile", ".zshrc", ".zlogin", ".zlogout", ".bash_profile", ".bash_login", ".bashrc", ".profile"} {
		b.WriteString("\n  (literal " + q(f) + ")")
	}
	b.WriteString(")")
	return b.String()
}

// desktopCache returns the folder of the cache of the desktop slot n's
// runner, registered in target, made the account a's, mode 0700, in
// target's folder beside the service
// account's own, while the node wants a cache and the target's folder is
// there; or "" for none. It's never the service account's folder, so an
// ordinary job can't leave something there a desktop job then runs as
// the account (ADR 0022).
func (s *Slots) desktopCache(n int, target string, a desktopAccount) (string, error) {
	c, err := s.servedTo(s.wantedCache(), n, target)
	if err != nil || c.folder == "" {
		return "", err
	}
	folder := desktopIn(c.root, target)
	if err := ownedDir(folder, a.UID, a.GID, 0o700); err != nil {
		return "", fmt.Errorf("can't make slot %d's desktop folder of the cache: %w", n, err)
	}
	return folder, nil
}

// Answer tells the desktop job runner holds in slot n whether it may run,
// which its started hook waits for before the job's first step: it writes
// the slot's answer file, root's, mode 0644, through a new file renamed
// into place.
func (s *Slots) Answer(_ context.Context, n int, runner string, approve bool) error {
	if err := checkRunner(runner); err != nil {
		return err
	}
	_, ok, err := s.desktopOf(n)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: slot %d isn't the desktop slot", ErrNoSuchJob, n)
	}
	r, err := s.recordedRunner(n)
	if err != nil {
		return err
	}
	if r != runner {
		return fmt.Errorf("%w: slot %d's runner isn't %s", ErrNoSuchJob, n, runner)
	}
	verdict := "deny"
	if approve {
		verdict = "approve"
	}
	return s.writeShared(filepath.Join(s.Folder(n), AnswerFile), []byte(runner+"\n"+verdict+"\n"))
}

// Console returns the name of the account signed in at the console, the
// owner of /dev/console, or "" for nobody, as at the login window, whose
// console is root's. It reads the directory only when the console's
// owner changes, since the agent asks every few seconds.
func (s *Slots) Console(ctx context.Context) (string, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(s.consolePath(), &st); err != nil {
		return "", err
	}
	if st.Uid < firstPersonUID {
		return "", nil
	}
	s.consoleSeen.Lock()
	defer s.consoleSeen.Unlock()
	if s.consoleSeen.uid == int(st.Uid) && s.consoleSeen.name != "" {
		return s.consoleSeen.name, nil
	}
	rs, err := s.machine.Directory.All(ctx, ".", roleaccount.Users, "UniqueID")
	if err != nil {
		return "", err
	}
	for _, r := range rs {
		// An account's first RecordName is its short name. One signed in
		// with an Apple Account has its alias after it.
		if id, ok := oneID(r, "UniqueID"); ok && id == int(st.Uid) && len(r["RecordName"]) > 0 {
			s.consoleSeen.uid, s.consoleSeen.name = id, r["RecordName"][0]
			return s.consoleSeen.name, nil
		}
	}
	return "", fmt.Errorf("no account has UID %d, the console's owner", st.Uid)
}

// consolePath is the console's device, or the file tests stand in for
// it.
func (s *Slots) consolePath() string {
	if s.console != "" {
		return s.console
	}
	return "/dev/console"
}

// resetDesktop is Reset's slot's own part for the desktop slot n, whose
// runners ran as a. It deletes only what it can show is the job's, since
// everything else the account has is a person's own:
//
//  1. Stop the slot's job in the account's session and kill what's in
//     it (unloadJob).
//  2. Kill every process of the account whose program is in the slot's
//     folder, such as the app the job built and opened, which launchd
//     started outside the job.
//  3. Copy the listener's output and the runner's logs, as for any slot.
//  4. Delete the runner root and the temporary folder.
//  5. Compare what the account has in its LaunchAgents, its crontab and
//     its login items with what it had as the runner started, and return
//     what's new, for a notice: those are the account's own places, where
//     the job's can't be told from the person's.
func (s *Slots) resetDesktop(ctx context.Context, n int, a desktopAccount, now time.Time) (diagRead, []string, error) {
	var run diagRead
	var left []string
	owner := remover{uid: a.UID}
	steps := []struct {
		what string
		do   func() error
	}{
		{"stop its job", func() error { return s.unloadJob(ctx, n) }},
		{"kill what its job left running", func() error { return s.killFrom(ctx, a.UID, s.Folder(n)) }},
		{"copy its listener's output", func() error { _, err := s.collectOutput(n); return err }},
		{"copy its runner's logs", func() (err error) { run, err = s.copyLogs(n, a.UID, now); return err }},
		{"delete its runner root", func() error { return owner.removePath(s.RunnerRoot(n), false) }},
		{"delete its temporary folder", func() error { return owner.removePath(s.TempDir(n), false) }},
		{"read what its job left in " + a.Name + "'s places", func() (err error) { left, err = s.leftBehind(ctx, n, a); return err }},
	}
	for _, step := range steps {
		if err := step.do(); err != nil {
			return run, nil, fmt.Errorf("slot %d's reset couldn't %s: %w", n, step.what, err)
		}
	}
	for _, f := range []string{runnerFile, AnswerFile, beforeFile} {
		if err := os.Remove(filepath.Join(s.Folder(n), f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return run, nil, fmt.Errorf("slot %d's reset couldn't forget its runner: %w", n, err)
		}
	}
	s.resetDone()
	return run, left, nil
}

// killFrom kills, with SIGKILL, every process of the account uid whose
// program is in folder, and looks again until none is left, up to
// killRounds times.
func (s *Slots) killFrom(ctx context.Context, uid int, folder string) error {
	folders := []string{folder + "/"}
	if r, err := filepath.EvalSymlinks(folder); err == nil && r != folder {
		folders = append(folders, r+"/")
	}
	for range killRounds {
		procs, err := s.procs(ctx)
		if err != nil {
			return err
		}
		var found []int
		for _, p := range procs {
			if p.uid != uid && p.ruid != uid {
				continue
			}
			program, err := s.program(p.pid)
			switch {
			case errors.Is(err, errNoProcess):
			case err != nil:
				return fmt.Errorf("can't read which program process %d runs: %w", p.pid, err)
			case slices.ContainsFunc(folders, func(f string) bool { return strings.HasPrefix(program, f) }):
				found = append(found, p.pid)
			}
		}
		if len(found) == 0 {
			return nil
		}
		for _, pid := range found {
			if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
				return fmt.Errorf("can't kill process %d: %w", pid, err)
			}
		}
		select {
		case <-time.After(s.poll):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return fmt.Errorf("processes of the slot's folder are still running after %d rounds", killRounds)
}

// placesBefore is what an account has where a desktop slot's reset looks
// for leftovers, by place: the names in its LaunchAgents folder, its
// crontab's lines, and its login items as Background Task Management
// lists them.
type placesBefore struct {
	LaunchAgents []string `json:"launch_agents,omitempty"`
	Crontab      []string `json:"crontab,omitempty"`
	LoginItems   []string `json:"login_items,omitempty"`
}

// leftovers reads what a has where a desktop slot's reset looks for
// leftovers. Login items it can't read count as none, and are logged:
// Background Task Management's listing is for diagnosis, and changes
// with macOS.
func (s *Slots) leftovers(ctx context.Context, a desktopAccount) (placesBefore, error) {
	var p placesBefore
	agents, err := names(filepath.Join(a.Home, "Library", "LaunchAgents"))
	if err != nil {
		return p, err
	}
	p.LaunchAgents = agents
	out, err := s.command(ctx, "/usr/bin/crontab", "-u", a.Name, "-l")
	switch {
	case err != nil && noCrontab(out):
	case err != nil && spoolRefused(out):
		s.logger().Warn("macOS refused Silkpool the cron spool, so a desktop job's new crontab lines go unnoticed", "account", a.Name)
	case err != nil:
		return p, fmt.Errorf("crontab -u %s -l: %w: %s", a.Name, err, strings.TrimSpace(string(out)))
	default:
		for line := range strings.Lines(string(out)) {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
				p.Crontab = append(p.Crontab, line)
			}
		}
	}
	if out, err := s.command(ctx, "/usr/bin/sfltool", "dumpbtm"); err != nil {
		s.logger().Warn("Couldn't list the login items, so a desktop job's new ones go unnoticed", "account", a.Name, "error", secret.Scrub(err.Error()))
	} else {
		p.LoginItems = loginItems(string(out), a.UID)
	}
	return p, nil
}

// loginItems returns the identifiers of the items Background Task
// Management lists for the account uid, as sfltool dumpbtm prints them:
// each under a "Records for UID n" heading, with an "Identifier:" line.
func loginItems(out string, uid int) []string {
	var items []string
	mine := false
	for line := range strings.Lines(out) {
		t := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(t, "Records for UID "); ok {
			id, _, _ := strings.Cut(rest, " ")
			mine = id == strconv.Itoa(uid)
			continue
		}
		if v, ok := strings.CutPrefix(t, "Identifier:"); ok && mine {
			if v = strings.TrimSpace(v); v != "" && !slices.Contains(items, v) {
				items = append(items, v)
			}
		}
	}
	return items
}

// leftBehind returns what's new in a's places since slot n's runner
// started, in words for a notice, one a line: what the reset leaves for
// the operator to remove. With no record of before, it says nothing.
func (s *Slots) leftBehind(ctx context.Context, n int, a desktopAccount) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(s.Folder(n), beforeFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var before placesBefore
	if err := json.Unmarshal(b, &before); err != nil {
		return nil, err
	}
	now, err := s.leftovers(ctx, a)
	if err != nil {
		return nil, err
	}
	var left []string
	for _, name := range now.LaunchAgents {
		if !slices.Contains(before.LaunchAgents, name) {
			left = append(left, "~/Library/LaunchAgents/"+name)
		}
	}
	for _, line := range now.Crontab {
		if !slices.Contains(before.Crontab, line) {
			left = append(left, "the crontab line "+strconv.Quote(line))
		}
	}
	for _, item := range now.LoginItems {
		if !slices.Contains(before.LoginItems, item) {
			left = append(left, "the login item "+item)
		}
	}
	return left, nil
}

// writeJSON writes v as JSON to a record file at path, root's alone,
// through a new file renamed into place.
func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".new"
	err = os.WriteFile(tmp, b, 0o600)
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
