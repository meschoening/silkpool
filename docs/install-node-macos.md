# Install a node on macOS

A node is a machine enrolled in your Hub, whose slots run your GitHub Actions jobs. Each slot runs one job at a time, and every slot runs as one dedicated account, Silkpool's service account. On a Mac, a node has a tray app in the menu bar for the Mac's administrators, beside the `silkpool` CLI and the Hub's dashboard.

## Before you install

- **A Mac with Apple silicon.** Silkpool's macOS package is for Apple silicon only. Intel Macs aren't supported, and `install.sh` refuses them.
- **Full Disk Access:** once Silkpool is installed, the Mac needs Full Disk Access for it, given in System Settings by someone at the Mac or over screen sharing. Until then the node takes no jobs: while it's paused, as a new node is, it shows the notice "Silkpool needs Full Disk Access", and once on duty, it shows Degraded. Read [Full Disk Access](macos-full-disk-access.md) first: your jobs get it too.
- **Network:** the node connects out to your Hub's URL, and downloads GitHub's runner application from `github.com` and `release-assets.githubusercontent.com`. The install downloads Silkpool's release from the same two hosts. To take jobs, its runners also reach the GitHub Actions hosts that GitHub lists for [self-hosted runners](https://docs.github.com/en/actions/reference/runners/self-hosted-runners#requirements-for-communication-with-github). The node accepts no connections in, so it works behind NAT.
- **Toolchains go in the folders of the Mac's software,** such as `/Applications`, `/opt` and `/usr/local`, installed system-wide by an administrator. Jobs run as `_silkpool`, which can't read your home, so a toolchain installed there, as rustup, nvm and pyenv do by default, doesn't work in jobs. A job's `PATH` is launchd's, `/usr/bin:/bin:/usr/sbin:/sbin`, so a workflow adds any other folder its tools are in, such as Homebrew's, with `echo /opt/homebrew/bin >> "$GITHUB_PATH"` in a step before the ones that use them. Install git with the Xcode Command Line Tools: `xcode-select --install`, at the Mac or over screen sharing, since it opens a dialog. Without them or Xcode, `/usr/bin/git` is only Apple's stub, and `actions/checkout` quietly downloads the repository through GitHub's REST API instead, with no `.git`, so later steps that need a git repository, such as `git describe`, fail.
- **Clone a machine before you enroll it, never after.** An enrolled machine's copy carries the same node key, and the Hub shows "This node's key is in use on two machines" until you remove the node and enroll each copy.
- **On a Mac your organisation manages** with an MDM, ask whoever manages it: Full Disk Access may have to come from a configuration profile.

## Install and enroll it

The Hub's **Add node** page shows the command for this machine, with a new enrollment code in it. If the Mac's browser says `ERR_ADDRESS_UNREACHABLE` for a Hub on your local network, give it [Local Network access](install-hub-linux.md#set-it-up). Run the command in Terminal, as an administrator:

```sh
curl -fsSL https://github.com/meschoening/silkpool/releases/download/v<hub version>/install.sh | sudo sh -s -- <code>
```

`<hub version>` is the Hub's version, which the Add node page fills in for you, as does `sudo silkpool-hub code new`. On the Hub's machine, `sudo silkpool-hub version` prints it, on its `Hub` line.

`install.sh` downloads the release's `.pkg` from the Hub's own release, checks it against the release's `SHA256SUMS`, and installs it with `installer`. The `.pkg` is signed with Silkpool's Developer ID and notarized by Apple. The install starts the agent, and the tray app in the session at the Mac's screen, if an administrator is signed in there. It starts for other administrators when they sign in. Then `install.sh` waits up to 30 seconds for the agent and enrolls the Mac with the code.

To install without enrolling, leave the code out. Then enroll the Mac later with a code from the Add node page, or from `sudo silkpool-hub code new` on the Hub's machine:

```sh
sudo silkpool enroll <code>
```

The Mac enrolls under its host name. To give its node another name, end either command with `--name <name>`:

```sh
curl -fsSL https://github.com/meschoening/silkpool/releases/download/v<hub version>/install.sh | sudo sh -s -- <code> --name <name>
```

A name is 1 to 56 ASCII letters, digits and hyphens, starting and ending with a letter or digit, and no other node's, ignoring case. `silkpool enroll` checks it, once Silkpool is installed: if it refuses the name, `install.sh` stops there, failing, with Silkpool installed and the Mac not enrolled, and the code still unused. Enroll it with a name it takes:

```sh
sudo silkpool enroll <code> --name <name>
```

A code works once, for 24 hours. The Add node page and `code new` say when it expires, and the Add node page when each code was made, in the Hub machine's time zone, which they name, such as "expires tomorrow 5:15 PM UTC". A new node is **Paused indefinitely**, with auto-resume off and one slot.

A node runs jobs for **targets**: the repositories, and the organizations' runner groups, where its runners register. The Mac serves every target the Hub has, and any you add later, with nothing to set. Each free slot takes the oldest waiting job it can run, whichever target it's in, and an idle slot moves to where a job waits. If the Hub has no target yet, finish its setup, or add one on the dashboard's **Targets** page. `sudo silkpool-hub target list` lists them.

To keep a target's jobs off a node, **exclude** it there: on the node's dashboard page, under **Runs jobs for**, or on the Hub's machine:

```sh
sudo silkpool-hub node exclude <node> <target>
sudo silkpool-hub node include <node> <target>     # serve it again
```

Excluding a target retires the node's idle runners there. A running job finishes, and the target's folder of [the cache](#the-cache) is then deleted. `sudo silkpool-hub node list` shows which targets each node serves. A node can exclude every target, and then runs no jobs.

**If your Hub serves several GitHub accounts,** every node runs jobs of all of them, unless you exclude some. The slots on a machine aren't kept apart from each other: they run as one account. So a job of one GitHub account can read or change what another's jobs keep on that node: their cache, the files of a running job, and its runner's credentials. To keep two accounts apart, exclude the one's targets on the nodes that serve the other. A target you add later reaches every node, so exclude it where it doesn't belong.

Give Silkpool [Full Disk Access](macos-full-disk-access.md#what-to-set) before you resume the node. Until you do, the tray app, `silkpool status` and the node's page on the dashboard show the notice "Silkpool needs Full Disk Access", and once on duty, the node shows Degraded and takes no jobs. Then check its auto-resume and its slot limit, in the tray app or with the CLI, as [Everyday use](everyday-use.md) says, and put it on duty:

```sh
silkpool resume
```

`silkpool status` shows what the node is doing. Only the Mac's administrators can use `silkpool` and the tray app, and `enroll` and `remove` need `sudo`.

## What it puts on the machine

| | |
|---|---|
| `/usr/local/bin/silkpool` | the node's CLI, and its agent |
| `/Applications/Silkpool.app` | the tray app |
| `/Library/LaunchDaemons/io.github.meschoening.silkpool.agent.plist` | the agent's launchd job, which runs at boot and is restarted if it stops. It idles until the Mac is enrolled. |
| `/Library/LaunchAgents/io.github.meschoening.silkpool.tray.plist` | starts the tray app when an administrator signs in |
| `/var/db/silkpool` | the agent's state, in `state`, only root's; the runner application's installs; each slot's folder; the service account's home; and the cache, while it's on |
| `/Library/Logs/Silkpool` | the agent's log, and each runner's logs, only root's |
| `/var/run/silkpool` | the CLI's socket |
| `_silkpool` | Silkpool's service account, the account every slot runs as |

The package's receipt is `io.github.meschoening.silkpool`. Login Items lists the agent and the tray app under Silkpool. Switching the agent off there stops it starting at boot, so the node goes offline after the next restart.

## What a slot can and can't do

Every slot runs its jobs as Silkpool's service account, `_silkpool`: a role account that can't log in, isn't an administrator, and has no password. It's made when Silkpool is installed and deleted when it's uninstalled. Each slot's jobs run as a launchd job of their own.

- **Only authorized GitHub users' jobs run.** A job runs only if the user it's for, the user who started or re-ran it and, for a pull request, the pull request's author are all on the list of authorized users of its target's GitHub connection. Otherwise the slot ends the job before any of its steps, `if: always()` ones included, GitHub marks it failed, and the Hub's Activity names who wasn't listed. The list starts as you: see [Authorized users](install-hub-linux.md#authorized-users). It doesn't defend against a compromised dependency or action in a listed user's own code, or a listed user's stolen token. A node whose Hub sends no list, as an older Hub doesn't, takes no jobs, and shows Degraded until the Hub is upgraded.
- **Defended:** a job can't change the agent or its state. When its runner ends, nothing of the job is left running in its slot, and nothing in the slot's folders carries over to the next job.
- **Not defended:** kernel or OS privilege-escalation exploits, what a job can reach on your network, and one slot's job against another slot's on the same Mac. Since every slot runs as one account, a job can signal another slot's processes, and may reach its files. That's accepted because every slot on a node serves the same operator.
- **Cleaned when every slot is idle:** the service account's home, its temporary folders, what it scheduled with `cron` or `at`, and any process it still has outside a slot. Until then, what a job leaves in those can reach a later job on any slot.
- **The exposure check** runs as the service account whenever a slot is prepared, before it gets a runner. If the account could change something in the folders of the Mac's software, or open something it shouldn't on the system drive or in Silkpool's own folders, every slot closes and the node shows Degraded, "Slot can see files outside its own", naming the path. Fix its permissions or move it. While the node is paused, or doesn't want the slot for another reason, Silkpool runs the check again by itself, at least every few minutes, and the slot's notice clears once it passes.
- **Other drives never close a slot.** The check covers every local drive, internal or external, wherever it's mounted, but macOS's own volumes. It leaves network shares alone.
  - **A drive whose permissions hold is blocked.** Silkpool puts one entry in the access control list of the drive's top folder, which denies `_silkpool` and nobody else, so jobs can't open anything on the drive. `ls -lde /Volumes/Build` shows it. Uninstalling takes it off every drive that's attached then, turns ownership back off where Silkpool turned it on, and stops at one that can't be written to until you eject it or make it writable.
  - **An open drive** is one Silkpool can't keep jobs off: macOS ignores ownership on it, its file system, such as ExFAT or FAT, keeps no permissions, it can't be written to, or its top folder counts as every account's own. While it's attached, jobs can read it, and the node keeps serving and shows a notice in the tray, in `silkpool status` and on the Hub's dashboard, such as "Jobs can read /Volumes/LexarExternal (LexarExternal). macOS ignores ownership on it, so Silkpool can't keep jobs off it. Allow it for jobs, eject it, or block it with silkpool drives block /Volumes/LexarExternal." The notice can't be dismissed. It clears once you allow the drive for jobs, Silkpool can keep jobs off it, or it's gone.
  - **macOS ignores ownership on external drives by default,** so a USB drive is usually open until you allow or block it. Silkpool never turns ownership on by itself: only your `silkpool drives block` does.
  - **Blocking a drive with ownership ignored changes it for every account on this Mac.** `silkpool drives block /Volumes/LexarExternal` turns the drive's ownership on, as `sudo diskutil enableOwnership` does, then puts its entry on the drive, and says so. From then on the owners and permissions of the files on it apply to everyone who uses this Mac: a file another account made, or one made on another Mac, may not open for you until you change its permissions. macOS remembers the setting on this Mac, for this drive, so the drive is blocked the next time it's attached too, and other Macs still ignore its ownership. `silkpool drives allow` turns ownership back off, if Silkpool turned it on, and leaves it on if it was on already.
  - **A block that doesn't hold is undone.** If Silkpool can't show that jobs are kept off the drive, the command says why, puts the drive's ownership back as it was, and leaves the drive open. What was made while ownership was ignored may count as every account's own: if the drive's top folder does, Silkpool can't block it, and the command gives the one that fixes it.
  - **An allowed drive** is one you let jobs use. Silkpool takes its entry off, and a job reaches the whole drive by the drive's own permissions. Allow one at the node, as any administrator, without elevating: `silkpool drives allow /Volumes/LexarExternal`, by its mount point or by the ID `silkpool drives` shows, or the Allow for jobs button on an open drive's notice in the tray. `silkpool drives block` takes the allow back before the command returns; a job running then keeps the files it has open. Silkpool can't block an ExFAT, FAT or read-only drive, so blocking one only brings its notice back, and says why. The system drive can't be allowed.
  - **`silkpool drives`** lists each attached drive, and each allowed one that's away, with its mount point, label, file system and ID, as blocked, allowed or open. An allow belongs to the drive itself, not its mount point: it holds while the drive is away and wherever it's mounted next, but a reformatted drive is a new drive, and isn't allowed. The Hub's dashboard lists a node's drives too, and can't change them, so someone who gets into the Hub can't open a drive to jobs. Each allow and block is in the node's history, with who did it.
  - **Something Silkpool couldn't block on a drive** whose permissions hold is named in a notice too, with a fix, and closes nothing.
  - **Silkpool acts within seconds of a change:** when a drive is attached, ejected or reformatted, or its ownership is turned on or off, it blocks the drive, or raises or clears its notice. A running job isn't stopped for it. If you rename a drive that's mounted outside `/Volumes`, its new name shows at the next check, or when you run `silkpool drives`.
- **Jobs a slot can't run:** anything that needs a signed-in desktop session, such as opening an app's window, unless you turn on [desktop jobs](#desktop-jobs), which run in your own session instead.
- **Nothing else outlives a job, unless you turn the cache on.** Use GitHub's `actions/cache`, or turn on [the node's cache](#the-cache).
- Silkpool's runners never serve public repositories.

**Emergency stop** stops the node's running jobs. GitHub marks each one failed, and the node stays Paused indefinitely until you resume it. [Everyday use](everyday-use.md#emergency-stop) gives it in the tray app, the CLI and the dashboard.

## The cache

The cache is a folder that outlives jobs, for builds that need a warm disk to be fast. It's off until you turn it on:

```sh
silkpool cache on                                  # with a 50 GB cap
silkpool cache on --cap 100GB
silkpool cache on --folder /Library/SilkpoolCache
silkpool cache                                     # its cap, its size, and where it is
silkpool cache empty
silkpool cache off
```

The node's page on the dashboard has the same controls, except the folder.

- **Jobs find it as `$SILKPOOL_CACHE`.** Point build caches there, such as `CARGO_TARGET_DIR`, `UV_CACHE_DIR` or npm's cache. `$RUNNER_TOOL_CACHE` is in it too, so the `setup-*` actions keep what they download.
- **One folder for each repository or runner group the node serves.** Its jobs share the folder, whichever slot each runs on, and two may write to it at the same moment. Use tools that lock what they share, as cargo, uv and npm do, or give each job's entries names of their own.
- **A job is given its own target's folder,** never another's. While the node serves both targets, don't count on that to keep them apart: every slot runs as one account, so a job that looks for another target's folder may reach it. When the node stops serving a target, its folder is deleted before any other target's next job, which waits until no slot is running a job.
- **What it trusts:** any job of the target, from any branch or pull request, can change what later jobs of that target read. That's more than `actions/cache` allows, which keeps a pull request's cache from its base branch. Silkpool's runners only serve private repositories, so anyone who can start a job can already push code.
- **What it costs:** up to its cap in disk. Past the cap, whole top-level entries of the folder go, least recently used first, once no slot is running a job. Between those moments it can grow past the cap. Its size is measured then too, and shown in `silkpool status` and on the node's page.
- **Where it lives:** `/var/db/silkpool/cache`, unless you name a folder with `--folder`. Silkpool makes that folder, so it mustn't be there yet, and it can't be in `/var/db/silkpool` or `/Library/Logs/Silkpool`. Every folder above it must be one only root can change, so `/tmp`, `/var` (a link) and `/Library/Caches` won't do, and it can't be in `/Applications`, `/opt` or `/usr`. On another volume, such as `/Volumes/Build/SilkpoolCache`, the volume must not ignore ownership, which macOS does by default for an external disk: untick **Ignore ownership on this volume** in its Get Info window. Jobs then reach the cache there, and nothing else on that volume.
- **If its disk goes missing,** no slot gets a runner until it's back, since what's on it may be another target's. The node's page and `silkpool cache` say so.
- **Emptying it** with `silkpool cache empty` or the dashboard deletes everything in it once no slot is running a job. **Turning it off** deletes the folder then, and so does removing the node. Emergency stop leaves it alone.

## Desktop jobs

Opening an app's window needs a signed-in desktop session: XCUITest, an Electron or Tauri launch smoke, anything that screenshots its own UI. A slot's jobs run as `_silkpool`, which can't sign in, so they can't. **Desktop jobs** run in your own session instead, **as you**. They're off until you set them up, at the Mac itself:

```sh
silkpool desktop on                       # in your own session
sudo silkpool desktop on --account sam    # in another account's: root alone may offer it
silkpool desktop                          # whether they're on, and as whom
silkpool desktop approve                  # let the waiting desktop job run
silkpool desktop deny
silkpool desktop auto on                  # run them without asking
silkpool desktop off                      # off, keeping the desktop account
silkpool desktop forget                   # off, and forget the desktop account
```

The tray app has the same switches, and **Forget** for the desktop account.

- **The desktop account:** turning desktop jobs on at the Mac names the account they run as, the Mac's **desktop account**. The Mac keeps it while desktop jobs are off, so they can be turned on again as that account from anywhere: the tray, `silkpool desktop on`, the node's page on the dashboard, or `sudo silkpool-hub node desktop on <name>` on the Hub. Turning them on from the dashboard or the Hub always runs them as the desktop account: neither can name another, and neither can turn on running them without asking. Only the Mac names, changes or forgets the desktop account.
- **Turned on from the Hub:** the tray shows a notification saying desktop jobs were turned on from the Hub, and as which account. The tray runs only in an administrator's session, so a Mac where only a standard account is signed in shows none until an administrator signs in. It doesn't ask first. History shows who turned them on, and from where, as the Hub reported it.
- **Off keeps it:** `silkpool desktop off`, the tray's switch and the dashboard's button all turn desktop jobs off and keep the desktop account, and whether they run without asking, so the Hub can turn them on again. **`silkpool desktop forget`**, or **Forget** in the tray, turns them off and forgets the account, and is the only way to stop the Hub turning them on again. Until you run `silkpool desktop on` at the Mac again, the dashboard and the Hub can't turn them on.
- **What that trusts:** a Hub that's been taken over can never make a Mac with no desktop account run jobs as a person there. On a Mac that has one, it could turn desktop jobs on, and approve a job from the dashboard, as it could already approve one while they're on. Setting them up at the Mac is your consent to that; forget the desktop account when you no longer want it.
- **Slot 1 becomes the desktop slot,** inside the slot limit: with a limit of 3, that's 2 ordinary slots and the desktop slot. Its runner carries the label `silkpool-desktop` *in place of* `silkpool`, so a job asks for it with `runs-on: [silkpool-desktop, macos, arm64]`. Ordinary jobs never land on it, and desktop jobs never land on an ordinary slot. It carries none of the node's custom labels, so `self-hosted` can't bring other jobs there.
- **It runs only while that account is signed in at the console.** While it isn't, the desktop slot holds no runner, and desktop jobs wait on GitHub. A job's windows open on the screen, and some tests, such as XCUITest, fail while the screen is locked.
- **Each desktop job waits for you,** before its first step. The tray shows a notification, and the notice "*job* waits for your approval" shows in the tray, on the node's page and in `silkpool status`, with **Approve** and **Deny**. A job nobody answers within an hour is denied, and GitHub marks it failed. With `silkpool desktop auto on`, they run without asking.
- **What it costs:** Silkpool's promise that a job can't read or change your files doesn't hold for the desktop slot. A desktop job, or a compromised dependency or action in your own code, can do anything you can: read your files, your browser's data, and the keychain items any app may read. Only authorized users' jobs run, and you approve each one unless you've turned that off, but approving a job trusts everything it runs.
- **A light fence:** the runner starts under a Seatbelt profile that keeps what the job runs itself, such as an npm `postinstall`, from reading `~/.ssh`, `~/.aws`, `~/.config/gh`, `~/.gnupg` and your keychains, and from writing `~/Library/LaunchAgents` or your shell's startup files. Anything launchd starts for the job runs outside it: an app it opens with `open`, or an XPC service inside the app it built.
- **What the reset clears:** the job's launchd job and everything still running from the slot's folder, such as the app it built, and the slot's runner root and temporary folder. Nothing else of yours is deleted, since the reset can't tell the job's files from yours. If the job added a LaunchAgent, a crontab line or a login item, the notice "Desktop job left something" names it, for you to remove. Apps it opened from `/Applications` stay open, and what it wrote elsewhere in your home stays.
- **With the cache on,** the desktop slot gets a folder of its own for each target, which you own, under the same cap. It never shares `_silkpool`'s folder, so an ordinary job can't leave something there that a desktop job then runs as you.

## The machine's resources

A Mac node has no budget: macOS has no way to bound a group of processes' memory and CPU together without breaking common toolchains. The slot limit is the only lever, so set it for what the Mac can spare.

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

The agent's log is `/Library/Logs/Silkpool/agent.log`. Each runner's own logs are copied to `/Library/Logs/Silkpool/runners/<runner>/` when its job ends, and kept for 14 days, up to 1 GB in all, for an administrator to read there. The diagnostics report never includes them.

`silkpool diagnostics` prints the node's diagnostics report on the Mac, which works even when the Hub can't reach the node. While the node is connected, its page on the Hub's dashboard shows the same report: choose **Get its report** under Diagnostics. The Hub waits up to 30 seconds for it, and doesn't keep it.

## Upgrade it

Upgrade the Hub first, then its nodes. First copy the agent's state folder, with the agent stopped. The copy is a backup for troubleshooting and support:

```sh
sudo launchctl bootout system/io.github.meschoening.silkpool.agent
while sudo launchctl print system/io.github.meschoening.silkpool.agent >/dev/null 2>&1; do sleep 1; done
sudo cp -Rp /var/db/silkpool/state /var/db/silkpool-state.before-upgrade
sudo launchctl bootstrap system /Library/LaunchDaemons/io.github.meschoening.silkpool.agent.plist
```

`launchctl bootout` can return while launchd still stops the agent, so the loop waits until launchd has it no more. Running jobs carry on while the agent is stopped. Then run the install command of the Hub's new release, without a code:

```sh
curl -fsSL https://github.com/meschoening/silkpool/releases/download/v<hub version>/install.sh | sudo sh
```

`<hub version>` is the Hub's new version, since the Hub is upgraded first. On the Hub's machine, `sudo silkpool-hub version` prints it, on its `Hub` line.

The package restarts the agent and the tray app, and running jobs carry on through the restart. Once the new agent starts, it asks to retire each idle runner the old version started, and replaces it with one the new version sets up once it's retired. A runner that already holds a job, or takes one before its retirement goes through, finishes that job first, and its slot's next runner is the new version's. The node stays enrolled. One tray app runs afterwards, whether it was started at sign-in or opened by hand: a tray app opened while another runs in the same account quits at once.

Going back a version isn't supported: the package refuses to install an older version over a newer one. The copy isn't a way back either, so don't put it in place of the agent's state folder.

## Uninstall it

Remove the node from its Hub first:

```sh
sudo silkpool remove
```

It waits for running jobs to finish, resets the slots, and leaves the Hub for good. If the Hub is gone, use `sudo silkpool remove --force`, which removes the node on this Mac only, then remove it in the Hub too if you can. `remove` asks before it acts, and so does `remove --force`. Where there's no terminal to ask on, as in a script, give `--yes`: `sudo silkpool remove --yes`.

To move the machine to another Hub instead, enroll it there now, without uninstalling: [Move it to another Hub](everyday-use.md#move-it-to-another-hub) gives the steps, and what the Hub and the node don't keep.

macOS has no package uninstaller, so Silkpool has its own. macOS lets it delete the service account only from an app with Full Disk Access, so first give Terminal Full Disk Access, in System Settings ▸ Privacy & Security ▸ Full Disk Access, and quit and reopen it. Over SSH, turn on **Allow full disk access for remote users** in System Settings ▸ General ▸ Sharing ▸ Remote Login instead. Then:

```sh
sudo silkpool uninstall
```

It stops the tray app in every account, one opened by hand too, and deletes everything Silkpool put on the Mac: the program, the app, the launchd jobs, the service account, `/var/db/silkpool`, `/Library/Logs/Silkpool`, `/var/run/silkpool` and the package's receipt. While the Mac is still enrolled, it refuses and changes nothing. Unlike `remove`, it doesn't ask before it acts, with a terminal or without, and takes no `--yes`, so a script already running as root can run it as it is.

Once it has stopped the agent, it can still stop short, keeping the service account and the agent's state: without Full Disk Access, or while a process still runs as the service account. It says why. Fix that, start the agent again, and run it again:

```sh
sudo launchctl bootstrap system /Library/LaunchDaemons/io.github.meschoening.silkpool.agent.plist
until sudo silkpool status >/dev/null 2>&1; do sleep 1; done
sudo silkpool uninstall
```

The loop waits until the agent answers, since the uninstall asks it whether the Mac is enrolled.

It leaves the tray app's lock, an empty file at `~/Library/Caches/io.github.meschoening.silkpool/tray.lock` in the home of each account that ran it, which you can delete. It leaves Silkpool's own entry in the Full Disk Access list, which you can remove as [Full Disk Access](macos-full-disk-access.md#removing-it) says.
