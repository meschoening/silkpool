package slot

import (
	"bufio"
	"bytes"
	"context"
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

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"

	"github.com/meschoening/silkpool/internal/node"
)

// A slot's container engine is from "Let Linux slots run container jobs,
// service containers and docker build" (#380), which amends ADR 0005.
// While the node's cache has containers on, each runner gets an engine
// of its own: rootless Podman's API service, running as the service
// account in a unit beside the runner's, silkpool-engineN-<runner>.service.
// The runner's unit keeps its whole sandbox, and its jobs reach the
// engine through DOCKER_HOST, with the docker command the operator
// installed. The engine's unit keeps the sandbox's file system, but not
// the settings rootless containers can't run under (engineSandbox).
//
// What a runner's engine makes, its containers, volumes and networks,
// is kept in the slot's engine folder, which the slot's reset deletes
// once it has stopped the engine's unit with the runner's. Only images
// outlive a job: they're kept in a store in the folder of the slot's
// target in the cache, beside data, which every slot serving the target
// shares. The cache's tidy, while every slot is idle, clears the store of
// what killed engines left (pruneStore), counts it toward the cap, and
// deletes it once containers are off.

const (
	// subIDCount is how many subordinate UIDs and GIDs the account gets:
	// enough for an image's every user.
	subIDCount = 65536
	// subIDFloor is the lowest subordinate ID Silkpool hands out, as
	// login.defs' SUB_UID_MIN has it.
	subIDFloor = 100000
	// engineWait is how long a runner's start waits for its engine's
	// socket, and engineTidy how long the tidy's prune of a store may
	// take. Both are generous: they're bounds, not expectations.
	engineWait = time.Minute
	engineTidy = 10 * time.Minute
)

// toolPath is where the engine looks for Podman and its helpers, and
// where a runner's jobs look for a docker command, as systemd's units
// have it.
var toolPath = []string{"/usr/local/sbin", "/usr/local/bin", "/usr/sbin", "/usr/bin", "/sbin", "/bin"}

// Engine is slot n's engine folder, which root owns, mode 0755: the
// engine's settings, which only root may change, and its state.
func (l Layout) Engine(n int) string { return filepath.Join(l.Folder(n), "engine") }

// engineState is the folder slot n's engine keeps what it makes on disk
// in: its socket, its volumes and networks. The service account owns it,
// mode 0700. The slot's reset deletes it.
func (l Layout) engineState(n int) string { return filepath.Join(l.Engine(n), "state") }

// engineRuntime is the runtime folder of an engine that runs as uid,
// XDG_RUNTIME_DIR, in the engine's own /run (engineSandbox), which goes
// with its unit: what Podman keeps while it runs, its containers' records
// among it (runroot), and its network namespaces, with pasta's PID files.
// It's where a rootless engine's is on a desktop, /run/user/<uid>, since
// Ubuntu's AppArmor profile for pasta lets it write its PID file nowhere
// else outside /tmp and /home (#429).
func engineRuntime(uid int) string { return fmt.Sprintf("/run/user/%d", uid) }

// makeRuntime is the shell command each of an engine's units runs before
// Podman, in the same process, to make its runtime folder: systemd can't
// mount one, since ProtectHome= hides /run/user, and drops what's mounted
// under it.
const makeRuntime = `mkdir -p -m 0700 "$XDG_RUNTIME_DIR"`

// EngineSocket is the socket of slot n's engine, which its runner's jobs
// reach as DOCKER_HOST.
func (l Layout) EngineSocket(n int) string { return filepath.Join(l.engineState(n), "docker.sock") }

// engineUnit is the name of the unit of runner's engine in slot n.
func (l Layout) engineUnit(n int, runner string) string {
	return fmt.Sprintf("%s-engine%d-%s.service", l.Name, n, runner)
}

// engineEnv is what a runner whose slot n has an engine gets: the
// engine's socket, as the docker command and Podman's remote client find
// it, and Docker's own builder, since the engine has no BuildKit.
func (l Layout) engineEnv(n int) []string {
	sock := "unix://" + l.EngineSocket(n)
	return []string{"DOCKER_HOST=" + sock, "CONTAINER_HOST=" + sock, "DOCKER_BUILDKIT=0"}
}

// containersReady is a slot's preparation's part of its engine, while w,
// the cache it's prepared for, has containers on: what the engine needs
// must be on the machine, and the service account has subordinate IDs,
// which it gives it if it has none. Without containers, there's nothing
// to do. The caller holds account.
func (s *Slots) containersReady(w node.ApplyCache) error {
	if !w.Wanted() || !w.Cache.Containers {
		return nil
	}
	if s.checkingEngine != nil {
		return s.checkingEngine()
	}
	if err := engineTools(); err != nil {
		return err
	}
	if err := s.giveSubIDs(); err != nil {
		return fmt.Errorf("couldn't give the service account subordinate IDs for its containers: %w", err)
	}
	return nil
}

// engineTools checks for what a slot's engine and its jobs need: Podman,
// crun (engineConfig), newuidmap and newgidmap able to map the account's subordinate IDs, a
// docker command, and /dev/net/tun for the engine's network.
func engineTools() error {
	var missing []string
	if _, err := findTool("podman"); err != nil {
		missing = append(missing, "podman")
	}
	if !HasCrun() {
		missing = append(missing, "crun, which Podman runs the engines' containers with")
	}
	for _, name := range []string{"newuidmap", "newgidmap"} {
		path, err := findTool(name)
		if err != nil || !privileged(path) {
			missing = append(missing, name+" (Ubuntu's and Debian's uidmap package)")
		}
	}
	if _, err := findTool("docker"); err != nil {
		missing = append(missing, "a docker command (Docker's CLI, or podman-docker)")
	}
	if fi, err := os.Stat("/dev/net/tun"); err != nil || fi.Mode()&fs.ModeCharDevice == 0 {
		missing = append(missing, "/dev/net/tun")
	}
	if len(missing) > 0 {
		return &CantStart{fmt.Sprintf("Containers are on, but this machine has no %s. Install what's missing, or turn containers off with `silkpool containers off`.", list(missing))}
	}
	return nil
}

// HasCrun reports whether the machine has crun, the OCI runtime the
// slots' engines run containers with. Podman runs a container without
// cgroups of its own, as an engine does (engineConfig), only with crun:
// with runc, docker create fails (#432).
func HasCrun() bool {
	_, err := findTool("crun")
	return err == nil
}

// findTool returns the path of the program name in toolPath.
func findTool(name string) (string, error) {
	for _, dir := range toolPath {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s isn't in %s", name, strings.Join(toolPath, ":"))
}

// privileged reports whether the program at path can map IDs for an
// account that isn't root: it's root's and set-user-ID, or it has file
// capabilities.
func privileged(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Uid == 0 && fi.Mode()&fs.ModeSetuid != 0 {
		return true
	}
	n, err := unix.Getxattr(path, "security.capability", nil)
	return err == nil && n > 0
}

// A subRange is a range of subordinate IDs: its first and how many.
type subRange struct{ start, count int64 }

// subIDFiles are where the OS keeps each account's subordinate UIDs and
// GIDs. Tests point them at files of their own.
var subIDFiles = [2]string{"/etc/subuid", "/etc/subgid"}

// readSubIDs returns the ranges in the subordinate ID file path, by
// account name.
func readSubIDs(path string) (map[string][]subRange, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string][]subRange{}, nil
	}
	if err != nil {
		return nil, err
	}
	ranges := map[string][]subRange{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Split(strings.TrimSpace(sc.Text()), ":")
		if len(f) != 3 || strings.HasPrefix(f[0], "#") {
			continue
		}
		start, err1 := strconv.ParseInt(f[1], 10, 64)
		count, err2 := strconv.ParseInt(f[2], 10, 64)
		if err1 != nil || err2 != nil || start < 0 || count <= 0 {
			continue
		}
		ranges[f[0]] = append(ranges[f[0]], subRange{start, count})
	}
	return ranges, sc.Err()
}

// freeSubRange returns the range of subIDCount IDs, from subIDFloor,
// that starts where the last of every account's ranges in files ends, as
// useradd hands them out: no account's overlaps it.
func freeSubRange(files ...map[string][]subRange) subRange {
	start := int64(subIDFloor)
	for _, f := range files {
		for _, ranges := range f {
			for _, r := range ranges {
				start = max(start, r.start+r.count)
			}
		}
	}
	return subRange{start, subIDCount}
}

// giveSubIDs gives the service account subIDCount subordinate UIDs and
// GIDs, if it has none of either, through usermod, and records the
// range it gave, to take away once containers are off. Ranges the
// account has already, such as ones the operator gave it, are kept and
// never taken away. The caller holds account.
func (s *Slots) giveSubIDs() error {
	name := s.Account()
	uids, err := readSubIDs(subIDFiles[0])
	if err != nil {
		return err
	}
	gids, err := readSubIDs(subIDFiles[1])
	if err != nil {
		return err
	}
	if len(uids[name]) > 0 && len(gids[name]) > 0 {
		return nil
	}
	given := s.givenSubIDs()
	r := freeSubRange(uids, gids)
	if given != nil {
		// A record outlives a range taken away by hand: it's given again.
		r = *given
	}
	span := fmt.Sprintf("%d-%d", r.start, r.start+r.count-1)
	var args []string
	if len(uids[name]) == 0 {
		args = append(args, "--add-subuids", span)
	}
	if len(gids[name]) == 0 {
		args = append(args, "--add-subgids", span)
	}
	// It's recorded first, so a crash after usermod still takes it away.
	if err := writeRecord(s.subIDsRecord(), fmt.Sprintf("%d %d", r.start, r.count)); err != nil {
		return err
	}
	return s.usermod(append(args, name)...)
}

// givenSubIDs returns the range of subordinate IDs Silkpool recorded
// giving the service account, or nil.
func (l Layout) givenSubIDs() *subRange {
	b, err := os.ReadFile(l.subIDsRecord())
	if err != nil {
		return nil
	}
	var r subRange
	if _, err := fmt.Sscanf(strings.TrimSpace(string(b)), "%d %d", &r.start, &r.count); err != nil || r.count <= 0 {
		return nil
	}
	return &r
}

// takeSubIDs takes away the subordinate IDs Silkpool gave the service
// account, if it gave it any, and forgets them. A range that's gone
// already, as with the account, is forgotten. The caller holds account.
func (s *Slots) takeSubIDs() error {
	r := s.givenSubIDs()
	if r == nil {
		return removeRecord(s.subIDsRecord())
	}
	name := s.Account()
	var args []string
	for i, flag := range []string{"--del-subuids", "--del-subgids"} {
		ranges, err := readSubIDs(subIDFiles[i])
		if err != nil {
			return err
		}
		if slices.Contains(ranges[name], *r) {
			args = append(args, flag, fmt.Sprintf("%d-%d", r.start, r.start+r.count-1))
		}
	}
	if len(args) > 0 {
		if err := s.usermod(append(args, name)...); err != nil {
			return err
		}
	}
	return removeRecord(s.subIDsRecord())
}

// usermod runs usermod with args, or the test's stand-in.
func (s *Slots) usermod(args ...string) error {
	if s.changingSubIDs != nil {
		return s.changingSubIDs(args)
	}
	return system("usermod", args...)
}

// removeRecord deletes the record at path, if it's there.
func removeRecord(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// tidyContainers is the cache's tidy's part of the containers, while
// every slot is idle, for w and the cache's root folder root, or "" while
// there's none. With containers off, it deletes every target's store and
// takes the account's subordinate IDs away. With them on, it clears each
// store of what engines that were killed left: their containers' layers,
// which only the engine that made them knew of (pruneStore).
func (s *Slots) tidyContainers(w node.ApplyCache, root string) error {
	if root == "" || !w.Cache.Containers {
		// A slot prepared with containers had them checked for: once
		// they're taken away, it's prepared again, though they're turned on
		// again before its runner starts.
		s.forgetContainers()
		if root != "" {
			for _, target := range w.Targets {
				if err := s.removeTree(storeIn(root, target)); err != nil {
					return err
				}
			}
		}
		return s.takeSubIDs()
	}
	for _, target := range w.Targets {
		store := storeIn(root, target)
		if _, err := os.Lstat(store); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := s.pruneStore(store); err != nil {
			return fmt.Errorf("couldn't clear %s of what stopped jobs left: %w", store, err)
		}
	}
	return nil
}

// engineConfig writes the settings of slot n's engine into its engine
// folder, which root owns, for store, its target's images: Podman's
// containers.conf, storage.conf and registries.conf, which the engine's
// environment names, so that no file of the service account's changes
// them. Its volumes and networks are kept in the slot's engine state
// (engineState), which the reset deletes, and what it keeps while it runs,
// with a transient store its containers' records too, in the runtime
// folder of an engine that runs as uid (engineRuntime), which goes with
// its unit; its images are kept in store. It runs without cgroups of its
// own: its unit's cgroup, in the slots' slice, holds it to the node's
// budget, and the reset kills it whole. That needs crun, which runtime
// names for a runner's engine: Podman refuses runc a container without
// cgroups (#432). The tidy's prune, which runs no container, names none,
// so it runs on a machine that has lost crun too. Short names of images
// are looked for on Docker Hub, as Docker does.
func (s *Slots) engineConfig(n int, store string, uid int, runtime string) error {
	dir, state := s.Engine(n), s.engineState(n)
	if runtime != "" {
		runtime = fmt.Sprintf("runtime = %q\n", runtime)
	}
	files := map[string]string{
		"containers.conf": fmt.Sprintf(`[containers]
cgroups = "disabled"

[engine]
%scgroup_manager = "cgroupfs"
events_logger = "file"
events_logfile_path = %q
static_dir = %q
volume_path = %q

[network]
network_config_dir = %q
`, runtime, filepath.Join(state, "events.log"), filepath.Join(state, "libpod"), filepath.Join(state, "volumes"), filepath.Join(state, "networks")),
		"storage.conf": fmt.Sprintf(`[storage]
driver = "overlay"
graphroot = %q
runroot = %q
transient_store = true
`, store, filepath.Join(engineRuntime(uid), "storage")),
		"registries.conf": `unqualified-search-registries = ["docker.io"]
short-name-mode = "permissive"
`,
	}
	for name, body := range files {
		if err := writeRecord(filepath.Join(dir, name), strings.TrimSuffix(body, "\n")); err != nil {
			return err
		}
	}
	return nil
}

// engineFolders makes slot n's engine folder, locked to the account
// (lockedDir), and its state,
// the service account's, uid's and gid's, mode 0700, and its target's
// store, which the account owns too. The state is the slot's reset's to
// delete: one that's there is a crashed start's, and is replaced.
func (s *Slots) engineFolders(n int, store string, uid, gid int) error {
	if err := lockedDir(s.Engine(n), gid); err != nil {
		return err
	}
	if err := os.RemoveAll(s.engineState(n)); err != nil {
		return err
	}
	if err := ownedDir(s.engineState(n), uid, gid, 0o700); err != nil {
		return err
	}
	return ownedDir(store, uid, gid, 0o700)
}

// engineEnvironment is the environment of slot n's engine, which runs as
// uid: the service account's home, its runtime folder (engineRuntime),
// and the settings engineConfig wrote.
func (s *Slots) engineEnvironment(n, uid int) []string {
	dir := s.Engine(n)
	return []string{
		"HOME=" + s.Home(),
		"PATH=" + strings.Join(toolPath, ":"),
		"XDG_RUNTIME_DIR=" + engineRuntime(uid),
		"CONTAINERS_CONF=" + filepath.Join(dir, "containers.conf"),
		"CONTAINERS_STORAGE_CONF=" + filepath.Join(dir, "storage.conf"),
		"CONTAINERS_REGISTRIES_CONF=" + filepath.Join(dir, "registries.conf"),
	}
}

// startEngine starts the engine of runner in slot n, for its target's
// cache c, and waits for its socket: a unit of its own beside the
// runner's, with the sandbox engineSandbox gives it, which hides hidden
// and may write writable, its own folders and its target's store. Its
// output goes to engine.log in the runner's logs. A start that fails
// stops what it started.
func (s *Slots) startEngine(ctx context.Context, n int, runner string, c servedCache, uid, gid int, hidden, writable []string) error {
	podman, err := findTool("podman")
	if err != nil {
		return &CantStart{"Containers are on, but this machine has no podman. Install it, or turn containers off with `silkpool containers off`."}
	}
	sh, err := findTool("sh")
	if err != nil {
		return err
	}
	store := filepath.Join(filepath.Dir(c.folder), storeFolder)
	if err := s.engineFolders(n, store, uid, gid); err != nil {
		return fmt.Errorf("couldn't make slot %d's engine's folders: %w", n, err)
	}
	if err := s.engineConfig(n, store, uid, "crun"); err != nil {
		return fmt.Errorf("couldn't write slot %d's engine's settings: %w", n, err)
	}
	logPath := filepath.Join(s.RunnerLogs(runner), "engine.log")
	log, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("can't open the engine's log: %w", err)
	}
	defer log.Close()
	unit := s.engineUnit(n, runner)
	props := slices.Concat([]property{
		{"Description", dbus.MakeVariant(fmt.Sprintf("Silkpool container engine of runner %s in slot %d", runner, n))},
		{"Type", dbus.MakeVariant("exec")},
		{"WorkingDirectory", dbus.MakeVariant(s.engineState(n))},
		// The runtime folder and the link are made in the same process's
		// /run as Podman's: each of a unit's commands gets a tmpfs of its
		// own.
		{"ExecStart", dbus.MakeVariant([]execCommand{{sh, []string{sh, "-c", makeRuntime + ` && ln -s "$1" "$2" && exec "$3" --log-level=warn system service --time=0 "unix://$1"`,
			"engine", s.EngineSocket(n), dockerLink, podman}, false}})},
		{"Environment", dbus.MakeVariant(s.engineEnvironment(n, uid))},
		{"StandardOutputFileDescriptor", dbus.MakeVariant(dbus.UnixFD(log.Fd()))},
		{"StandardErrorFileDescriptor", dbus.MakeVariant(dbus.UnixFD(log.Fd()))},
		{"TimeoutStopUSec", dbus.MakeVariant(uint64(10 * time.Second / time.Microsecond))},
		{"CollectMode", dbus.MakeVariant("inactive-or-failed")},
	}, s.engineSandbox(uid, gid, hidden, append(slices.Clone(writable), s.engineState(n), store)...))
	if err := s.startUnit(ctx, unit, props, "runner "+runner+"'s engine"); err != nil {
		return err
	}
	s.unref(context.WithoutCancel(ctx), unit)
	if err := s.waitSocket(ctx, unit, s.EngineSocket(n), logPath); err != nil {
		return errors.Join(err, s.stopUnit(context.WithoutCancel(ctx), unit))
	}
	return nil
}

// waitSocket waits for unit, an engine's, to make its socket at sock,
// for at most engineWait. An engine that ends first failed: the error
// ends with the last line of its log, at log.
func (s *Slots) waitSocket(ctx context.Context, unit, sock, log string) error {
	deadline := time.Now().Add(engineWait)
	for {
		if fi, err := os.Lstat(sock); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			return nil
		}
		var path dbus.ObjectPath
		var state string
		err := s.manager(ctx, "GetUnit", unit).Store(&path)
		if err == nil {
			err = getProperty(ctx, s.bus.Object(systemd, path), systemd+".Unit", "ActiveState", &state)
		}
		switch {
		case gone(err), err == nil && (state == "inactive" || state == "failed"):
			return fmt.Errorf("the container engine ended before it made its socket: %s", lastLine(log))
		case err != nil:
			return err
		case time.Now().After(deadline):
			return fmt.Errorf("the container engine made no socket in %s: %s", engineWait, lastLine(log))
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// engineSandbox is the sandbox of a slot's engine (#380): the runners'
// file system (sandbox), hiding hidden and letting it write writable,
// without the four settings rootless containers can't run under:
//
//   - NoNewPrivileges, since newuidmap and newgidmap, which map the
//     account's subordinate IDs, are set-user-ID or have capabilities;
//   - ProtectKernelTunables and ProtectKernelLogs, whose masks over /proc
//     keep a container from mounting a /proc of its own;
//   - ProtectHostname, which does the same to /proc/sys/kernel.
//
// Neither unit has RestrictSUIDSGID (sandbox), which images' set-user-ID
// files would also need gone.
//
// It gets /dev/net/tun, for its network, and a /run of its own, owned by
// the account, uid and gid, with the resolver's folder the machine's
// /etc/resolv.conf leads to kept. Without the system's manager there, its
// network's DNS server and Podman run without asking systemd for a
// scope, which the account can't have; and GitHub's runner, which mounts
// /var/run/docker.sock into every job's container, finds the engine's
// own socket there (dockerLink).
func (s *Slots) engineSandbox(uid, gid int, hidden []string, writable ...string) []property {
	loosened := []string{"NoNewPrivileges", "ProtectKernelTunables", "ProtectKernelLogs", "ProtectHostname"}
	var props []property
	for _, p := range s.sandbox(hidden, writable...) {
		if !slices.Contains(loosened, p.Name) {
			props = append(props, p)
		}
	}
	props = append(props,
		property{"DeviceAllow", dbus.MakeVariant([]deviceAllow{{"/dev/net/tun", "rw"}})},
		property{"BindPaths", dbus.MakeVariant([]bindPath{{"/dev/net/tun", "/dev/net/tun", false, 0}})},
		property{"TemporaryFileSystem", dbus.MakeVariant([]tmpfs{{"/run", fmt.Sprintf("mode=0755,uid=%d,gid=%d", uid, gid)}})},
	)
	if keep := resolverIn("/etc/resolv.conf"); keep != "" {
		props = append(props, property{"BindReadOnlyPaths", dbus.MakeVariant([]bindPath{{keep, keep, true, unix.MS_REC}})})
	}
	return props
}

// resolverIn returns what of /run the resolver's file conf leads to,
// which the engine's own /run keeps: its folder, as systemd-resolved's,
// resolvconf's or NetworkManager's, or the file itself, if it's right in
// /run; or "" if it leads nowhere in /run.
func resolverIn(conf string) string {
	p, err := filepath.EvalSymlinks(conf)
	if err != nil {
		return ""
	}
	return keptOfRun(p)
}

// keptOfRun is what of /run resolverIn keeps for the resolver's file at
// path.
func keptOfRun(path string) string {
	switch {
	case !strings.HasPrefix(path, "/run/"):
		return ""
	case filepath.Dir(path) == "/run":
		return path
	}
	return filepath.Dir(path)
}

// dockerLink is where a container finds its engine's socket, as GitHub's
// runner mounts it into a job's container, whatever DOCKER_HOST says: it
// links to the slot's socket, in the engine's own /run.
const dockerLink = "/run/docker.sock"

// A deviceAllow is a DeviceAllow= entry, as StartTransientUnit takes it,
// a bindPath a BindPaths= or BindReadOnlyPaths= entry, and a tmpfs a
// TemporaryFileSystem= entry.
type (
	deviceAllow struct{ Path, Access string }
	bindPath    struct {
		Source, Destination string
		IgnoreMissing       bool
		Flags               uint64
	}
	tmpfs struct{ Path, Options string }
)

// pruneStore clears store, a target's images, of what engines that were
// killed left, as `podman system prune --external` does, as the service
// account, in a unit with an engine's sandbox, while every slot is idle.
// The images stay.
func (s *Slots) pruneStore(store string) error {
	if s.pruning != nil {
		return s.pruning(store)
	}
	podman, err := findTool("podman")
	if err != nil {
		return err
	}
	sh, err := findTool("sh")
	if err != nil {
		return err
	}
	a, err := s.owner()
	if err != nil {
		return err
	}
	if a.name == "" {
		return errors.New("there's no service account to prune it as")
	}
	ctx, cancel := context.WithTimeout(context.Background(), engineTidy)
	defer cancel()
	// It runs as slot 0's engine would: its folders are made, and deleted
	// after.
	if err := s.folders(0); err != nil {
		return err
	}
	defer os.RemoveAll(s.Engine(0))
	if err := s.engineFolders(0, store, a.uid, a.gid); err != nil {
		return err
	}
	if err := s.engineConfig(0, store, a.uid, ""); err != nil {
		return err
	}
	v, err := s.look()
	if err != nil {
		return err
	}
	// It sees the store's target's folder, as that target's slots do.
	v.Served = filepath.Base(filepath.Dir(store))
	unit := fmt.Sprintf("%s-engine-prune-%s.service", s.Name, filepath.Base(filepath.Dir(store)))
	props := slices.Concat([]property{
		{"Description", dbus.MakeVariant("Silkpool's prune of a cache's container images")},
		{"Type", dbus.MakeVariant("exec")},
		{"WorkingDirectory", dbus.MakeVariant(s.engineState(0))},
		{"ExecStart", dbus.MakeVariant([]execCommand{{sh, []string{sh, "-c", makeRuntime + ` && exec "$1" --log-level=error system prune --external --force`, "prune", podman}, false}})},
		{"Environment", dbus.MakeVariant(s.engineEnvironment(0, a.uid))},
		{"AddRef", dbus.MakeVariant(true)},
		{"CollectMode", dbus.MakeVariant("inactive-or-failed")},
	}, s.engineSandbox(a.uid, a.gid, s.hidden(0, v), s.Home(), s.engineState(0), store))
	if err := s.startUnit(ctx, unit, props, "the prune of "+store); err != nil {
		return err
	}
	exit, err := s.waitUnit(ctx, unit)
	if err != nil {
		return errors.Join(err, s.stopUnit(context.WithoutCancel(ctx), unit))
	}
	if exit.Code != 0 {
		return fmt.Errorf("podman system prune ended with %d", exit.Code)
	}
	return nil
}

// lastLine returns the last line of the log at path that says something,
// or where the log is, if it says nothing.
func lastLine(path string) string {
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return last
	}
	return "its log is " + path
}

// forgetContainers forgets every slot's preparation for a container
// engine, so that its runner's start is refused and the slot prepared
// again (cacheStart).
func (s *Slots) forgetContainers() {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	for n, key := range s.cache.prepared {
		if strings.HasSuffix(key, containersKey) {
			delete(s.cache.prepared, n)
		}
	}
}
