# Install a node on Linux

A node is a machine enrolled in your Hub, whose slots run your GitHub Actions jobs. Each slot runs one job at a time, and every slot runs as one dedicated account, Silkpool's service account. On Linux, a node has no desktop app: you use the `silkpool` CLI, and the Hub's dashboard.

## Before you install

- **Network:** the node connects out to your Hub's URL, and downloads GitHub's runner application from `github.com` and `release-assets.githubusercontent.com`. It accepts no connections in, so it works behind NAT.
- **Toolchains go in the OS folders,** such as `/usr` and `/opt`, installed system-wide by an administrator. A slot sees only its own folders and the OS folders, read-only, and nothing a job writes outside its own folders survives the job. `/nix` and `/snap` count as OS folders, but snap-packaged tools don't run in slots, since they need a setuid helper that slots can't use.
- **Clone a machine before you enroll it, never after.** An enrolled machine's copy carries the same node key, and the Hub shows "This node's key is in use on two machines" until you remove the node and enroll each copy.
- **Keep `/var/lib/silkpool` on one filesystem.** It holds the runner application's installs and the slots' folders, and each runner's files are hardlinks to an install.

## Install and enroll it

The Hub's **Add node** page shows the command for this machine, with a new enrollment code in it:

```sh
curl -fsSL https://github.com/meschoening/silkpool/releases/download/v<hub version>/install.sh | sudo sh -s -- <code>
```

`<hub version>` is the Hub's version, which the Add node page fills in for you, as does `sudo silkpool-hub code new`. On the Hub's machine, `sudo silkpool-hub version` prints it, on its `Hub` line.

`install.sh` picks the `silkpool` package for the machine, downloads it from the Hub's own release, checks it against the release's `SHA256SUMS`, installs it with apt-get, dnf or yum, and enrolls the machine with the code.

To install without enrolling, leave the code out. Then enroll the machine later with a code from the Add node page, or from `sudo silkpool-hub code new` on the Hub's machine:

```sh
sudo silkpool enroll <code>
```

The machine enrolls under its host name. To give its node another name, end either command with `--name <name>`:

```sh
curl -fsSL https://github.com/meschoening/silkpool/releases/download/v<hub version>/install.sh | sudo sh -s -- <code> --name <name>
```

A name is 1 to 56 ASCII letters, digits and hyphens, starting and ending with a letter or digit, and no other node's, ignoring case. `silkpool enroll` checks it, once Silkpool is installed: if it refuses the name, `install.sh` stops there, failing, with Silkpool installed and the machine not enrolled, and the code still unused. Enroll it with a name it takes:

```sh
sudo silkpool enroll <code> --name <name>
```

A code works once, for 24 hours. The Add node page and `code new` say when it expires, and the Add node page when each code was made, in the Hub machine's time zone, which they name, such as "expires tomorrow 5:15 PM UTC". A new node is **Paused indefinitely**, with auto-resume off and one slot.

A node runs jobs for **targets**: the repositories, and the organizations' runner groups, where its runners register. The machine serves every target the Hub has, and any you add later, with nothing to set. Each free slot takes the oldest waiting job it can run, whichever target it's in, and an idle slot moves to where a job waits. If the Hub has no target yet, finish its setup, or add one on the dashboard's **Targets** page. `sudo silkpool-hub target list` lists them.

To keep a target's jobs off a node, **exclude** it there: on the node's dashboard page, under **Runs jobs for**, or on the Hub's machine:

```sh
sudo silkpool-hub node exclude <node> <target>
sudo silkpool-hub node include <node> <target>     # serve it again
```

Excluding a target retires the node's idle runners there. A running job finishes, and the target's folder of [the cache](#the-cache) is then deleted. `sudo silkpool-hub node list` shows which targets each node serves. A node can exclude every target, and then runs no jobs.

**If your Hub serves several GitHub accounts,** every node runs jobs of all of them, unless you exclude some. The slots on a machine aren't kept apart from each other: they run as one account. So a job of one GitHub account can read or change what another's jobs keep on that node: their cache, the files of a running job, and its runner's credentials. To keep two accounts apart, exclude the one's targets on the nodes that serve the other. A target you add later reaches every node, so exclude it where it doesn't belong.

Check its auto-resume and its slot limit, as [Everyday use](everyday-use.md) says, then put it on duty:

```sh
silkpool resume
```

`silkpool status` shows what the node is doing. Only the machine's administrators can use `silkpool`.

## What it puts on the machine

| | |
|---|---|
| `/usr/bin/silkpool` | the node's CLI, and its agent service |
| `/usr/lib/systemd/system/silkpool.service` | the agent's service, which the package enables and starts. It idles until the machine is enrolled. |
| `/usr/lib/systemd/system/silkpool.slice` | the slice every slot runs in |
| `/var/lib/silkpool` | the agent's state, in `state`, only root's; the runner application's installs; each slot's folder, with its container engine's while containers are on; and the cache, while it's on. Only root and the service account's own group may pass through it or each slot's folder (mode 0750), so no other account reaches what a job leaves there |
| `/var/log/silkpool` | the agent's log, and each runner's logs, only root's |
| Silkpool's service account | the account every slot runs as, with its home in `/var/lib/silkpool` |
| `/run/silkpool` | the CLI's socket |

The package also installs what GitHub's runner application needs: `ca-certificates`, ICU and the Kerberos libraries.

If the agent's service isn't running, start it with `sudo systemctl start silkpool`.

## What a slot can and can't do

Every slot runs its jobs as Silkpool's service account: a standard account that can't log in, isn't in `sudo` or any admin group, and is made when the package is installed and deleted when it's removed. Each slot's jobs also run in a systemd sandbox of their own.

- **Only authorized GitHub users' jobs run.** A job runs only if the user it's for, the user who started or re-ran it and, for a pull request, the pull request's author are all on the list of authorized users of its target's GitHub connection. Otherwise the slot ends the job before any of its steps, `if: always()` ones included, GitHub marks it failed, and the Hub's Activity names who wasn't listed. The list starts as you: see [Authorized users](install-hub-linux.md#authorized-users). It doesn't defend against a compromised dependency or action in a listed user's own code, or a listed user's stolen token. A node whose Hub sends no list, as an older Hub doesn't, takes no jobs, and shows Degraded until the Hub is upgraded.
- **Defended:** a job can't read or change your files, the agent or the Hub. It can't see `/home`, `/root`, `/mnt`, `/media`, or any other top-level folder outside the OS folders. When its runner ends, nothing of the job is left running in its slot, and nothing in the slot's folders or its `/tmp` carries over to the next job.
- **Not defended:** kernel or OS privilege-escalation exploits, what a job can reach on your network, and one slot's job against another slot's on the same machine. Slots get the machine's network as it is. Since every slot runs as one account, a job can signal another slot's processes, and may reach its files. That's accepted because every slot on a node serves the same operator.
- **Cleaned when every slot is idle:** the service account's home, its crontab, `at` jobs and linger, and any process it still has outside a slot. Until then, what a job leaves in those can reach a later job on any slot.
- **The exposure check** runs once for the machine, as the service account, before its slots get runners. If the account could change something in the OS folders, such as a folder in `/usr` or `/opt` that it can write, every slot closes and the node shows Degraded, "Slot can see files outside its own", naming the path. Fix its permissions or move it. While the node is paused, or doesn't want the slot for another reason, Silkpool runs the check again by itself, at least every few minutes, and the slot's notice clears once it passes.
- **Jobs a slot can't run:**
  - anything that needs Docker or another container engine, unless you turn on [containers](#containers): a job's `container:`, service containers, `docker build`, and builds such as cibuildwheel's manylinux images;
  - anything that needs a signed-in desktop session.
- **Nothing else outlives a job, unless you turn the cache on.** A slot's folders are emptied after every job, and the service account's home whenever every slot is idle. A cache in the home can reach later jobs until then, but don't count on it. Use GitHub's `actions/cache`, or turn on [the node's cache](#the-cache).
- Silkpool's runners never serve public repositories.

**Emergency stop** stops the node's running jobs. GitHub marks each one failed, and the node stays Paused indefinitely until you resume it. [Everyday use](everyday-use.md#emergency-stop) gives it in the CLI and the dashboard.

## The cache

The cache is a folder that outlives jobs, for builds that need a warm disk to be fast. It's off until you turn it on:

```sh
silkpool cache on                               # with a 50 GB cap
silkpool cache on --cap 100GB
silkpool cache on --folder /var/cache/silkpool
silkpool cache                                  # its cap, its size, and where it is
silkpool cache empty
silkpool cache off
```

The node's page on the dashboard has the same controls, except the folder.

- **Jobs find it as `$SILKPOOL_CACHE`.** Point build caches there, such as `CARGO_TARGET_DIR`, `UV_CACHE_DIR` or npm's cache. `$RUNNER_TOOL_CACHE` is in it too, so the `setup-*` actions keep what they download.
- **One folder for each repository or runner group the node serves.** Its jobs share the folder, whichever slot each runs on, and two may write to it at the same moment. Use tools that lock what they share, as cargo, uv and npm do, or give each job's entries names of their own.
- **A job is given its own target's folder,** never another's. While the node serves both targets, don't count on that to keep them apart: every slot runs as one account, so a job that looks for another target's folder may reach it. When the node stops serving a target, its folder is deleted before any other target's next job, which waits until no slot is running a job.
- **What it trusts:** any job of the target, from any branch or pull request, can change what later jobs of that target read. That's more than `actions/cache` allows, which keeps a pull request's cache from its base branch. Silkpool's runners only serve private repositories, so anyone who can start a job can already push code.
- **What it costs:** up to its cap in disk. Past the cap, whole top-level entries of the folder go, least recently used first, once no slot is running a job. Between those moments it can grow past the cap. Its size is measured then too, and shown in `silkpool status` and on the node's page.
- **Where it lives:** `/var/lib/silkpool/cache`, unless you name a folder with `--folder`, such as a disk mounted at `/var/cache/silkpool`. Silkpool makes that folder, so it mustn't be there yet, and it can't be in `/var/lib/silkpool` or `/var/log/silkpool`. It must be in `/var` or `/opt`, where a slot's sandbox can reach it, below folders only root can change. Each repository's folder in it is closed to every account but root and the service account's own group.
- **If its disk goes missing,** no slot gets a runner until it's back, since what's on it may be another target's. The node's page and `silkpool cache` say so.
- **Emptying it** with `silkpool cache empty` or the dashboard deletes everything in it once no slot is running a job. **Turning it off** deletes the folder then, and so does removing the node. Emergency stop leaves it alone.

## Containers

A job's `container:`, its service containers and `docker build` need a container engine, which a slot doesn't have until you turn containers on. They need [the cache](#the-cache) on, since it keeps their images. First install Podman, crun and a `docker` command from your distribution:

```sh
sudo apt-get install podman crun podman-docker     # Ubuntu and Debian
sudo dnf install podman crun podman-docker         # Fedora
```

Docker's own CLI works in place of `podman-docker`, if it's installed already. Name crun even if Podman is installed: a machine that has runc already, as one with Docker's daemon does, gets no crun with Podman, and the engines need crun (see What doesn't work). Silkpool looks for it as it starts, so if you install crun afterwards, restart it with `sudo systemctl restart silkpool`. Then:

```sh
silkpool containers on
silkpool containers                           # whether they're on
silkpool containers off
```

The node's page on the dashboard has the same switch, under Cache.

- **How it works:** each runner gets an engine of its own: rootless Podman, running as Silkpool's service account in a systemd unit beside the runner's. Jobs reach it through `DOCKER_HOST`, so `docker` and the runner's container steps work as on GitHub's runners. `docker build` uses Docker's classic builder, so BuildKit, `docker buildx` and actions that need them don't work. Short image names, such as `ubuntu:22.04`, are Docker Hub's, as with Docker.
- **What's kept:** the images an engine pulls or builds, in the target's folder of the cache. All the target's jobs share them, and they count toward the cache's cap: past it, they're evicted whole. Containers, volumes and networks go with the slot's reset. Any job of the target can change an image that a later job of the target runs, as with the rest of the cache.
- **Defended:** an engine sees the files its runner sees: not your files, the agent, the Hub or another target's cache folder. Every process of a job's containers runs in the engine's unit, in `silkpool.slice`, so the budget bounds them, and the slot's reset kills them with the engine, leaving no container, process, mount or network. Emergency stop's reset does the same.
- **What it loosens:** rootless containers can't run under four of the runner's sandbox settings, so the engine's unit runs without them: `NoNewPrivileges`, since `newuidmap` and `newgidmap` are set-user-ID; and `ProtectKernelTunables`, `ProtectKernelLogs` and `ProtectHostname`, whose masks over `/proc` keep a container from mounting a `/proc` of its own. It also gets `/dev/net/tun`. The runner's unit, where a job's own steps run, keeps them all. A container runs in a user namespace where your machine's root isn't mapped, so its set-user-ID programs give a container nothing. As with a slot, nothing defends against a kernel exploit, and user namespaces give a job more of the kernel to try one on.
- **Subordinate IDs:** while containers are on, Silkpool gives the service account 65,536 subordinate UIDs and GIDs in `/etc/subuid` and `/etc/subgid`, after every other account's, unless it has some already. A container's users run as them. Turning containers off takes them away, and deletes the images, once no slot is running a job.
- **Networks:** a container reaches your network as its job does. A port a job publishes, such as a service container's `ports:`, is open on the machine's addresses while the job runs, as with Docker.
- **What doesn't work:** a container's own memory and CPU limits, such as `--memory` or `--cpus`, since the engine runs without cgroups of its own: the node's budget bounds them together. And runc in place of crun: Podman runs a container without cgroups of its own only with crun, so `silkpool containers on` refuses a machine without it. And a cache on a disk that's itself an overlay, as inside a container: images are kept with overlayfs, which needs a disk such as ext4, XFS or Btrfs.
- **If something's missing,** such as Podman, crun, `newuidmap` or a `docker` command, no slot gets a runner, and the node shows Degraded, naming what to install. Install it, or turn containers off.

## The machine's resources

Slots always give way on CPU to the machine's other work. You can also give a node a **budget**: the most memory and CPU its slots may use together.

```sh
silkpool budget --memory 4GB --cpus 2
silkpool budget --none
```

- A budget bounds memory and CPU only, never disk or IO, so a runaway job can fill the disk.
- Without a budget, slots may use the whole machine, at a lower CPU priority than its other work.
- The budget is shared by every slot, so running out can end a process in another slot's job.
- On a machine whose `/tmp` is a tmpfs, a slot's `/tmp` counts toward its memory budget.
- The budget is set through Silkpool, never by editing `silkpool.slice`. Its other settings, such as `AllowedCPUs=`, go in a drop-in: `sudo systemctl edit silkpool.slice`.

## When a slot waits, or gets stuck

Two parts of a slot's preparation wait until every slot on the machine is idle, since every slot runs as the one service account:

- **The service account's clean.** Once the clean has been due for a day while other slots stayed busy, the next slot being prepared waits for every slot to be idle, then runs it.
- **A cache folder of a target the node no longer serves.** While one is there, a slot being prepared waits for every slot to be idle, then deletes it.

While a slot waits, the node drains itself so the wait can end: it retires every runner that has no job at once, lets each runner with a job finish it, and gives no slot a new runner until the wait is over. So a wait lasts at most as long as the longest job running when it began. Then every slot gets its runner again.

The waiting slot's row says what it waits for and for how long, such as "Waiting for slot 3's job to finish · 25 min", with "Then Silkpool cleans the service account" below it, and the node says why, such as "Slots 1 and 2 wait for slot 3's job to finish, so the service account can be cleaned." `silkpool status` and its `--json`, `silkpool diagnostics`, the tray and the node's page on the dashboard all show it. Once every slot is idle, the row says "Waiting while Silkpool cleans the service account" until the clean has run, and no slot gets a runner before then. A wait is expected and ends by itself, so it never makes the node Degraded. The agent's log notes it as it starts, every 10 minutes while it lasts, and as it ends.

The rest of a slot's preparation, such as the exposure check or the clean once every slot is idle, may take 15 minutes. Past that, the agent stops it, logs the step it was stuck at, and the slot fails with "Slot's preparation got stuck", naming the step. It tries again by itself, and the node shows Degraded if it keeps failing. If the stuck step won't stop, the slot stays failed rather than start a second preparation beside it.

**If a slot looks stuck,** pause the node and resume it:

```sh
silkpool pause
silkpool resume
```

Pausing retires every idle runner and lets running jobs finish, so any wait ends once they have.

## Logs and diagnostics

The agent's log is `/var/log/silkpool/agent.log`. Each runner's own logs are copied to `/var/log/silkpool/runners/<runner>/` when its job ends, and kept for 14 days, up to 1 GB in all, for an administrator to read there. The diagnostics report never includes them.

`silkpool diagnostics` prints the node's diagnostics report on the machine, which works even when the Hub can't reach the node. While the node is connected, its page on the Hub's dashboard shows the same report: choose **Get its report** under Diagnostics. The Hub waits up to 30 seconds for it, and doesn't keep it.

## Upgrade it

Upgrade the Hub first, then its nodes. First copy the agent's state folder, with the service stopped. The copy is a backup for troubleshooting and support:

```sh
sudo systemctl stop silkpool
sudo cp -a /var/lib/silkpool/state /var/lib/silkpool-state.before-upgrade
sudo systemctl start silkpool
```

Running jobs carry on while the agent is stopped. Then run the install command of the Hub's new release, without a code:

```sh
curl -fsSL https://github.com/meschoening/silkpool/releases/download/v<hub version>/install.sh | sudo sh
```

`<hub version>` is the Hub's new version, since the Hub is upgraded first. On the Hub's machine, `sudo silkpool-hub version` prints it, on its `Hub` line.

The package restarts the agent, and running jobs carry on through the restart. Once the new agent starts, it asks to retire each idle runner the old version started, and replaces it with one the new version sets up once it's retired. A runner that already holds a job, or takes one before its retirement goes through, finishes that job first, and its slot's next runner is the new version's.

Going back a version isn't supported: the package refuses to install an older version over a newer one. The copy isn't a way back either, so don't put it in place of the agent's state folder. The agent numbers each event it reports, and the Hub drops any whose number it has already stored, so it would drop the events the node records next.

## Uninstall it

Remove the node from its Hub first:

```sh
sudo silkpool remove
```

It waits for running jobs to finish, resets the slots, and leaves the Hub for good. The service account stays until you remove the package. If the Hub is gone, use `sudo silkpool remove --force`, which removes the node on this machine only, then remove it in the Hub too if you can. `remove` asks before it acts, and so does `remove --force`. Where there's no terminal to ask on, as in a script, give `--yes`: `sudo silkpool remove --yes`.

To move the machine to another Hub instead, enroll it there now, without uninstalling: [Move it to another Hub](everyday-use.md#move-it-to-another-hub) gives the steps, and what the Hub and the node don't keep.

Then remove the package:

```sh
sudo apt-get remove silkpool
```

or `sudo dnf remove silkpool`. Linux has no `silkpool uninstall`: the package manager uninstalls Silkpool, and asks before it acts, though Silkpool's own removal script asks nothing. In a script, give `-y`: `sudo apt-get remove -y silkpool`. Removing the package deletes everything Silkpool put on the machine: the program, its units, the service account, `/var/lib/silkpool`, `/var/log/silkpool`, and the budget on `silkpool.slice`, which it stops and unloads. Drop-ins you made with `systemctl edit silkpool.slice` stay. It refuses, and deletes nothing, while a process still runs as the service account or Silkpool can't prove the account is its own. While the machine is still enrolled, the package refuses to be removed:

```text
This machine is still enrolled in https://hub.example.com. Run `silkpool remove` first, or `silkpool remove --force` if the Hub is gone.
```

The agent's service answers that check, so it must be running when you remove the package.
