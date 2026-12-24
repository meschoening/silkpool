# Install a node on Windows

A node is a machine enrolled in your Hub, whose slots run your GitHub Actions jobs. Each slot runs one job at a time, and every slot runs as one dedicated account, Silkpool's service account. On Windows, a node has a tray app in the notification area for the machine's administrators, beside the `silkpool` CLI and the Hub's dashboard.

## Before you install

- **Microsoft Defender's exclusions:** Defender can mistake Silkpool's programs, which aren't signed, for malware and quarantine them, which breaks the node. Installing a Windows node includes a step for that: before the install command, exclude Silkpool's two folders from Defender's scans, as [Microsoft Defender's exclusions](windows-defender.md#before-you-install-add-the-exclusions) gives. **That weakens Defender's protection of the machine,** and of what your jobs check out, build and run there: read [what the exclusions cost](windows-defender.md#what-the-exclusions-cost) first.
- **PowerShell's execution policy:** on a Windows client, the policy out of the box runs no scripts, so every PowerShell step of your jobs fails. Set it as [PowerShell's execution policy](windows-execution-policy.md) says, before or after the install. The install itself works under that default, run as Add node gives it.
- **Smart App Control must be off.** It blocks programs that aren't signed and that Microsoft doesn't know, GitHub's runner application among them, whether or not Silkpool is signed. While it's on, the node shows Degraded, "Smart App Control is on", and runs no jobs. Turn it off in Windows Security ▸ App & browser control.
- **Policies that run only signed or approved programs,** such as App Control for Business or AppLocker, block Silkpool's programs and GitHub's runner application, which aren't signed. Silkpool isn't tested under such a policy. On a machine your organisation manages, ask whoever manages it.
- **Network:** the node connects out to your Hub's URL, and downloads GitHub's runner application from `github.com` and `release-assets.githubusercontent.com`. The install downloads Silkpool's release from the same two hosts. To take jobs, its runners also reach the GitHub Actions hosts that GitHub lists for [self-hosted runners](https://docs.github.com/en/actions/reference/runners/self-hosted-runners#requirements-for-communication-with-github). The node accepts no connections in, so it works behind NAT. If it reaches its Hub over Tailscale, turn on [Tailscale's unattended mode](windows-tailscale.md), or after a restart it can't reach the Hub until someone signs in.
- **Toolchains go in the folders of the machine's software,** such as `C:\Program Files`, installed for all users by an administrator, with their folders on the machine's `Path`, the one under System variables. A job's environment is the service account's, so it finds what's on the machine's `Path`, not what's on yours. A toolchain installed for one user, in their home, doesn't work in jobs. Don't put one at the top of a drive, such as `C:\tools` or `C:\msys64`, either: the exposure check takes away the account's access to such a folder, so a job can't list it. Install git, such as Git for Windows: without git on the machine's `Path`, `actions/checkout` quietly downloads the repository through GitHub's REST API instead, with no `.git`, so later steps that need a git repository, such as `git describe`, fail. Install PowerShell 7 too, for all users, with `pwsh` on the machine's `Path`: its MSI package does both, as `winget install --id Microsoft.PowerShell --installer-type wix` installs it. WinGet's default, the MSIX package, installs it for one user only. Without it on the machine's `Path`, steps with no `shell:` run in Windows PowerShell 5.1, and `shell: pwsh` steps fail.
- **Clone a machine before you enroll it, never after.** An enrolled machine's copy carries the same node key, and the Hub shows "This node's key is in use on two machines" until you remove the node and enroll each copy.

## Install and enroll it

In a PowerShell run as administrator, add Defender's exclusions first:

```powershell
Add-MpPreference -ExclusionPath 'C:\Program Files\Silkpool', 'C:\ProgramData\Silkpool'
```

Then run the command the Hub's **Add node** page shows for this machine, with a new enrollment code in it, in the same PowerShell:

```powershell
& ([scriptblock]::Create((irm https://github.com/meschoening/silkpool/releases/download/v<hub version>/install.ps1))) -Code <code>
```

`<hub version>` is the Hub's version, which the Add node page fills in for you, as does `sudo silkpool-hub code new`. On the Hub's machine, `sudo silkpool-hub version` prints it, on its `Hub` line.

`install.ps1` picks the zip for the machine, x64 or ARM64, downloads it from the Hub's own release into a temporary folder, checks it against the release's `SHA256SUMS`, and runs `silkpool.exe install` from there, which installs Silkpool and starts its service. The install also starts the tray app for you, unelevated, as signing in would, and other administrators get it when they sign in. Installed with no desktop, as over SSH, it starts at the next sign-in, or from the Start menu's **Silkpool**. Then it waits up to 30 seconds for the service and enrolls the machine with the code. Run it as a command, as Add node gives it, not as a saved script file, so that the execution policy doesn't stop it. If Defender flags the install itself, which the exclusions don't cover, install from a folder of your own as [If Defender flags the install itself](windows-defender.md#if-defender-flags-the-install-itself) says.

To install without enrolling, leave out `-Code` and the code. Then enroll the machine later, from a new PowerShell run as administrator, with a code from the Add node page, or from `sudo silkpool-hub code new` on the Hub's machine:

```powershell
silkpool enroll <code>
```

The machine enrolls under its host name. To give its node another name, end the install command with `-Name <name>`, or `silkpool enroll` with `--name <name>`:

```powershell
& ([scriptblock]::Create((irm https://github.com/meschoening/silkpool/releases/download/v<hub version>/install.ps1))) -Code <code> -Name <name>
```

A name is 1 to 56 ASCII letters, digits and hyphens, starting and ending with a letter or digit, and no other node's, ignoring case. `silkpool enroll` checks it, once Silkpool is installed: if it refuses the name, `install.ps1` stops there, failing, with Silkpool installed and the machine not enrolled, and the code still unused. Enroll it with a name it takes, from a new PowerShell run as administrator:

```powershell
silkpool enroll <code> --name <name>
```

A code works once, for 24 hours. The Add node page and `code new` say when it expires, and the Add node page when each code was made, in the Hub machine's time zone, which they name, such as "expires tomorrow 5:15 PM UTC". A new node is **Paused indefinitely**, with auto-resume off and one slot.

A node runs jobs for **targets**: the repositories, and the organizations' runner groups, where its runners register. The machine serves every target the Hub has, and any you add later, with nothing to set. Each free slot takes the oldest waiting job it can run, whichever target it's in, and an idle slot moves to where a job waits. If the Hub has no target yet, finish its setup, or add one on the dashboard's **Targets** page. `sudo silkpool-hub target list`, on the Hub's machine, lists them.

To keep a target's jobs off a node, **exclude** it there: on the node's dashboard page, under **Runs jobs for**, or on the Hub's machine:

```sh
sudo silkpool-hub node exclude <node> <target>
sudo silkpool-hub node include <node> <target>     # serve it again
```

Excluding a target retires the node's idle runners there. A running job finishes, and the target's folder of [the cache](#the-cache) is then deleted. `sudo silkpool-hub node list`, on the Hub's machine, shows which targets each node serves. A node can exclude every target, and then runs no jobs.

**If your Hub serves several GitHub accounts,** every node runs jobs of all of them, unless you exclude some. The slots on a machine aren't kept apart from each other: they run as one account. So a job of one GitHub account can read or change what another's jobs keep on that node: their cache, the files of a running job, and its runner's credentials. To keep two accounts apart, exclude the one's targets on the nodes that serve the other. A target you add later reaches every node, so exclude it where it doesn't belong.

Check its auto-resume and its slot limit, in the tray app or with the CLI, then put it on duty:

```powershell
silkpool resume
```

`silkpool status` shows what the node is doing. A PowerShell opened before the install doesn't find `silkpool` yet, so open a new one. Only the machine's administrators can use `silkpool` and the tray app, and `enroll` and `remove` need a PowerShell run as administrator.

## Its first few minutes on duty

As the agent first starts, just after the install, Silkpool works out where its service account can write outside its own folders, and adds the entries that [What it puts on the machine](#what-it-puts-on-the-machine) describes. Until that's done, every slot fails closed, so a node put on duty soon after its install runs no jobs for its first few minutes:

- For the first minute, the node shows Starting, "Getting a runner ready for jobs.", or "Getting runners ready for jobs." with more than one slot, and each slot's row reads "Getting a runner ready…", with "Slot can't start" and its next try below it.
- After that, the node shows Degraded, "Slot can't start.", and says "The shared places, where the service account can write outside its own folders, are being worked out, which takes a few minutes, and a slot can start once they are." Each slot's row reads "No runner", with its attempt and its next try below it.

The node also downloads GitHub's runner application, once the Hub names its version, whether the node is paused or not. A slot waits for that download too, so it can add to the wait.

It takes a few minutes, and longer on a desktop with many programs installed. Where installers let every account change large folders in Program Files, Silkpool adds an entry to each folder in them: on one such desktop, about 75,000 folders.

It clears by itself, so there's nothing to do. Each slot tries again on its own, at most 5 minutes apart, and once every slot's runner is listening for a job, the node shows Available, "Ready for jobs."

If it doesn't clear, or the node says instead "The last survey couldn't work out where the service account can write outside its own folders", with why, run:

```powershell
silkpool diagnostics
```

Its Slots and Exposure lines give each slot's failure in full, its Runner app line whether the runner application is installed, and the end of the report gives the agent's own log's last lines. If the node shows Degraded, "Slot can see files outside its own", the exposure check found something: see [What a slot can and can't do](#what-a-slot-can-and-cant-do).

## What it puts on the machine

| | |
|---|---|
| `C:\Program Files\Silkpool` | `silkpool.exe`, the node's CLI and its agent, and `silkpool-tray.exe`, the tray app |
| the `Silkpool` service | the agent, which runs as LocalSystem, starts at boot and is restarted if it fails. It idles until the machine is enrolled. |
| `C:\ProgramData\Silkpool` | the agent's state, in `state`; its logs, in `logs`; the runner application's installs; each slot's folder, its runner and its temporary folder; and the cache, while it's on. Only SYSTEM and administrators can change it. |
| `silkpool` | Silkpool's service account, the account every slot runs as, and its profile |
| a service for each slot | `SilkpoolSlot` and the slot's number, which hosts the slot's runner as the service account |
| the system `Path` | `C:\Program Files\Silkpool`, so a new PowerShell finds `silkpool` |
| the Run entry and the Start menu's **Silkpool** | the tray app, started when an administrator signs in, and by the install for the administrator who runs it |
| the Apps entry **Silkpool** | its Uninstall runs `silkpool uninstall` |

Before its slots get runners, Silkpool also adds entries that deny its service account changing the folders in Program Files that every account may change, as some installers leave them, and reading what its read check finds it could read in the places it checks, such as the entries at the top of each drive. That includes removable drives formatted NTFS, which carry the entries with them to other machines: the uninstall can only remove them from a drive that's attached then. Every other account keeps what it had. If the account could still change or read something the check looks at, the exposure check below says so. It doesn't look everywhere, so keep data that jobs mustn't read out of folders that every account may read. The uninstall removes the entries Silkpool added.

## What a slot can and can't do

Every slot runs its jobs as Silkpool's service account, `silkpool`: a standard local account that isn't an administrator, made when Silkpool is installed and deleted when it's uninstalled. Its password is random, and never stored. Each slot's processes run in a job object of their own.

- **Only authorized GitHub users' jobs run.** A job runs only if the user it's for, the user who started or re-ran it and, for a pull request, the pull request's author are all on the list of authorized users of its target's GitHub connection. Otherwise the slot ends the job before any of its steps, `if: always()` ones included, GitHub marks it failed, and the Hub's Activity names who wasn't listed. The list starts as you: see [Authorized users](install-hub-linux.md#authorized-users). It doesn't defend against a compromised dependency or action in a listed user's own code, or a listed user's stolen token. A node whose Hub sends no list, as an older Hub doesn't, takes no jobs, and shows Degraded until the Hub is upgraded.
- **Defended:** a job can't change the agent or its state. When its runner ends, nothing of the job is left running in its slot, and nothing in the slot's folders or its temporary folder carries over to the next job.
- **Not defended:** kernel or OS privilege-escalation exploits, what a job can reach on your network, and one slot's job against another slot's on the same machine. Since every slot runs as one account, a job can end another slot's processes, and may reach its files. That's accepted because every slot on a node serves the same operator.
- **Cleaned when every slot is idle:** the service account's profile, its scheduled tasks, its Recycle Bin, and any process it still has outside a slot. Until then, what a job leaves in those can reach a later job on any slot.
- **The exposure check** runs as the service account whenever a slot is prepared, before it gets a runner, with Silkpool's own survey as the agent starts and daily, and on the drives a few seconds after one is attached, ejected or reformatted, or gets or loses a letter. If the account could still change something in the folders of the machine's software, or open something it shouldn't on the system drive or in Silkpool's own folders, every slot closes and the node shows Degraded, "Slot can see files outside its own", naming the path. Fix its permissions or move it. While the node is paused, or doesn't want the slot for another reason, Silkpool runs the check again by itself, at least every few minutes, and the slot's notice clears once it passes. For reading, the check looks at what's at the top of each drive, outside Windows' own folders, and at each home folder in `C:\Users`, and takes away the account's access to each one it could read. A job then can't list such a folder. It can still read a file below it by its full path if the file's own permissions let the account read it, as Windows' standard permissions on a data drive do.
- **Other drives never close a slot.** The check covers every local drive: internal, USB, SD cards and discs, with a drive letter or without. Windows' own partitions, such as the EFI system partition and the recovery partition, it leaves alone.
  - **An open drive** is one Silkpool can't keep jobs off: its file system, such as exFAT or FAT32, keeps no permissions, or it can't be written to, such as a disc or a write-protected card. While it's attached, jobs can read it, and the node keeps serving and shows a notice in the tray, in `silkpool status` and on the Hub's dashboard, such as "Jobs can read I: (LEXARSSD). Its file system, exFAT, keeps no permissions, so Silkpool can't keep jobs off it. Allow it for jobs, eject it, or reformat it as NTFS." The notice can't be dismissed. It clears once you allow the drive for jobs, or a check finds it gone or formatted NTFS.
  - **Something Silkpool couldn't guard on another drive,** such as a folder with no permissions at all, is named in a notice too, with the Security tab's fix, and closes nothing.
  - A drive attached, ejected or reformatted shows, or clears, within a few seconds, whether or not a slot is being prepared, and an NTFS drive's entries are guarded then, unless you allowed the drive. Runners keep listening, and a job that's running isn't stopped, though it keeps any file on the drive it opened before. If Silkpool can't follow the drives as they change, its log says so, and it looks at them at the next slot's preparation or its next daily survey instead.
  - **An allowed drive** is one you let jobs use. Silkpool stops guarding it and takes off the entries it added there, with the copies of them on what's inside a folder it guarded, and a job reaches the whole drive by the drive's own permissions. Allow one at the node, as any administrator, without elevating: `silkpool drives allow I:`, by its letter or by the ID `silkpool drives` shows, or the Allow for jobs button on an open drive's notice in the tray. `silkpool drives block I:` takes the allow back, and Silkpool guards the drive again before the command returns; a job running then keeps the files it has open. Silkpool can't block an open drive, so blocking one only brings its notice back, and says why. The system drive can't be allowed. An entry exactly like one of Silkpool's, denying its service account the same rights with the same inheritance, on a file or folder inside a folder Silkpool guarded, counts as Silkpool's and comes off with them, even one you wrote yourself. Any other entry stays, such as one for another account, for other rights, or for this folder only.
  - **`silkpool drives`** lists each attached drive, and each allowed one that's away, with its letter, label, file system and ID, as blocked, allowed or open. An allow belongs to the drive itself, not its letter: it holds while the drive is away and under any letter it comes back with, but a reformatted drive is a new drive, and isn't allowed. The Hub's dashboard lists a node's drives too, and can't change them, so someone who gets into the Hub can't open a drive to jobs. Each allow and block is in the node's history, with who did it.
- **Jobs a slot can't run:**
  - container jobs and service containers, which GitHub runs on Linux runners only;
  - anything that needs a signed-in desktop session.
- **Nothing else outlives a job, unless you turn the cache on.** Use GitHub's `actions/cache`, or turn on [the node's cache](#the-cache).
- Silkpool's runners never serve public repositories.

**Emergency stop** stops the node's running jobs. GitHub marks each one failed, and the node stays Paused indefinitely until you resume it. [Everyday use](everyday-use.md#emergency-stop) gives it in the tray app, the CLI and the dashboard.

## The cache

The cache is a folder that outlives jobs, for builds that need a warm disk to be fast. It's off until you turn it on:

```powershell
silkpool cache on                                   # with a 50 GB cap
silkpool cache on --cap 100GB
silkpool cache on --folder "D:\Silkpool cache"
silkpool cache                                      # its cap, its size, and where it is
silkpool cache empty
silkpool cache off
```

The node's page on the dashboard has the same controls, except the folder.

- **Jobs find it as `$env:SILKPOOL_CACHE`.** Point build caches there, such as `CARGO_TARGET_DIR`, `UV_CACHE_DIR` or npm's cache. `RUNNER_TOOL_CACHE` is in it too, so the `setup-*` actions keep what they download.
- **One folder for each repository or runner group the node serves.** Its jobs share the folder, whichever slot each runs on, and two may write to it at the same moment. Use tools that lock what they share, as cargo, uv and npm do, or give each job's entries names of their own.
- **A job is given its own target's folder,** never another's. While the node serves both targets, don't count on that to keep them apart: every slot runs as one account, so a job that looks for another target's folder may reach it. When the node stops serving a target, its folder is deleted before any other target's next job, which waits until no slot is running a job. A job can pass through the cache's folder and its target's, and read their attributes, but can't list either.
- **What it trusts:** any job of the target, from any branch or pull request, can change what later jobs of that target read. That's more than `actions/cache` allows, which keeps a pull request's cache from its base branch. Silkpool's runners only serve private repositories, so anyone who can start a job can already push code.
- **What it costs:** up to its cap in disk. Past the cap, whole top-level entries of the folder go, least recently used first, once no slot is running a job. Between those moments it can grow past the cap. Its size is measured then too, and shown in `silkpool status` and on the node's page.
- **Where it lives:** `C:\ProgramData\Silkpool\cache`, unless you name a folder with `--folder`, such as one on a faster or bigger drive. It can't be in `C:\ProgramData\Silkpool` or the profile of Silkpool's service account. Silkpool makes that folder, so it mustn't be there yet, and gives it permissions of its own, so what the drive grants every account doesn't reach it. The folder above it must be there already. The drive must be a fixed NTFS or ReFS drive, and no junction, link or mounted folder may lead to the folder.
- **If its disk goes missing,** no slot gets a runner until it's back, since what's on it may be another target's. The node's page and `silkpool cache` say so.
- **Emptying it** with `silkpool cache empty` or the dashboard deletes everything in it once no slot is running a job. **Turning it off** deletes the folder then, and so do removing the node and uninstalling Silkpool. Emergency stop leaves it alone.

## The machine's resources

Slots always give way on CPU to the machine's other work: once a slot's runner is listening, its processes run at below-normal priority. Each runner starts at normal priority, which takes a few seconds of CPU, so a busy machine can't keep it from coming online. You can also give a node a **budget**: the most memory and CPU its slots may use together.

```powershell
silkpool budget --memory 4GB --cpus 2
silkpool budget --none
```

- A budget bounds memory and CPU only, never disk or IO, so a runaway job can fill the disk.
- The memory budget counts the memory the slots' processes have committed, including what Windows has paged out.
- The budget is shared by every slot, so running out can end a process in another slot's job.

## When a slot waits, or gets stuck

Two parts of a slot's preparation wait until every slot on the machine is idle, since every slot runs as the one service account:

- **The service account's clean.** Once the clean has been due for a day while other slots stayed busy, the next slot being prepared waits for every slot to be idle, then runs it.
- **A cache folder of a target the node no longer serves.** While one is there, a slot being prepared waits for every slot to be idle, then deletes it.

While a slot waits, the node drains itself so the wait can end: it retires every runner that has no job at once, lets each runner with a job finish it, and gives no slot a new runner until the wait is over. So a wait lasts at most as long as the longest job running when it began. Then every slot gets its runner again.

The waiting slot's row says what it waits for and for how long, such as "Waiting for slot 3's job to finish · 25 min", with "Then Silkpool cleans the service account" below it, and the node says why, such as "Slots 1 and 2 wait for slot 3's job to finish, so the service account can be cleaned." `silkpool status` and its `--json`, `silkpool diagnostics`, the tray and the node's page on the dashboard all show it. Once every slot is idle, the row says "Waiting while Silkpool cleans the service account" until the clean has run, and no slot gets a runner before then. A wait is expected and ends by itself, so it never makes the node Degraded. The agent's log notes it as it starts, every 10 minutes while it lasts, and as it ends.

The rest of a slot's preparation, such as the exposure check or the clean once every slot is idle, may take 15 minutes. Past that, the agent stops it, logs the step it was stuck at, and the slot fails with "Slot's preparation got stuck", naming the step. It tries again by itself, and the node shows Degraded if it keeps failing. If the stuck step won't stop, the slot stays failed rather than start a second preparation beside it.

**If a slot fails with "another program is holding the service account's registry hive",** something other than Silkpool has the service account's part of the registry open, so Silkpool can't delete the account's profile between jobs, and no slot starts until it can. Silkpool waits a minute for Windows to unload it, then tries once to unload it itself, and tries again by itself with the slot's next attempts. It never closes the other program. The message names the program, with the service it runs for Windows if there is one, such as "svchost.exe (ProfSvc)". Close that program, or restart the machine, and the slot's next attempt goes on. If the message says Silkpool couldn't tell which program holds it, restart the machine. `agent.log` has the rest: the error Windows gave, whether the account is still logged on, each program's process ID, services and one of the keys it holds, and how many processes Silkpool couldn't look into, any of which may hold it too.

**If a slot looks stuck,** pause the node and resume it:

```powershell
silkpool pause
silkpool resume
```

Pausing retires every idle runner and lets running jobs finish, so any wait ends once they have.

## Logs and diagnostics

The agent's log is `C:\ProgramData\Silkpool\logs\agent.log`. Each runner's own logs are copied to `C:\ProgramData\Silkpool\logs\runners\<runner>\` when its job ends, and kept for 14 days, up to 1 GB in all, for an administrator to read there. The diagnostics report never includes them.

When a stop's Ctrl+C reaches a runner whose job's worker is running, its `listener.log` there ends with a line saying how the worker ended, read from its exit code. A stopped job ends failed on GitHub only once it's reported. If the worker's exit code says it reported nothing, or it still ran as the listener ended, `agent.log` warns `a stopped runner's worker ended without reporting its job to GitHub`, with the runner, the job and the code. GitHub may then show the job running until its own timeout, and keep the runner's registration until then.

`silkpool diagnostics` prints the node's diagnostics report on the machine, which works even when the Hub can't reach the node. On Windows it also shows each PowerShell's execution policy. While the node is connected, its page on the Hub's dashboard shows the same report: choose **Get its report** under Diagnostics. The Hub waits up to 30 seconds for it, and doesn't keep it.

## Upgrade it

Upgrade the Hub first, then its nodes. First copy the agent's state folder, with the service stopped, in a PowerShell run as administrator. The copy is a backup for troubleshooting and support. It holds the node's key, so it goes in your own profile, which other accounts can't read, and not elsewhere in `C:\ProgramData`, which every account can. If an earlier upgrade's copy is still in your profile, delete it first, so the two don't mix:

```powershell
Stop-Service Silkpool
New-Item -ItemType Directory "$HOME\silkpool-state.before-upgrade" | Out-Null
Get-ChildItem -Force 'C:\ProgramData\Silkpool\state' | Where-Object Name -ne runner | Copy-Item -Recurse -Destination "$HOME\silkpool-state.before-upgrade"
Start-Service Silkpool
```

The copy leaves out the state folder's `runner` folder. That's the runner application, which only the agent can read, so even an administrator's copy of it fails with "Access is denied". It doesn't belong in the copy: it holds nothing of the node's own, and the node downloads it again when it needs it.

Running jobs carry on while the agent is stopped: each slot's runner is a service of its own. Then run the install command of the Hub's new release, without `-Code`:

```powershell
& ([scriptblock]::Create((irm https://github.com/meschoening/silkpool/releases/download/v<hub version>/install.ps1)))
```

`<hub version>` is the Hub's new version, since the Hub is upgraded first. On the Hub's machine, `sudo silkpool-hub version` prints it, on its `Hub` line.

It stops and restarts only the agent's service, and running jobs carry on through the restart. Once the new agent starts, it asks to retire each idle runner the old version started, and replaces it with one the new version sets up once it's retired. A runner that already holds a job, or takes one before its retirement goes through, finishes that job first, and its slot's next runner is the new version's. The node stays enrolled. A tray app that's open starts itself again on the new version, and if yours isn't open, the install starts it. The old programs Windows still held are deleted when it next starts.

Going back a version isn't supported: the install refuses an older version over a newer one. The copy isn't a way back either, so don't put it in place of the agent's state folder.

## Uninstall it

Remove the node from its Hub first, in a PowerShell run as administrator:

```powershell
silkpool remove
```

It waits for running jobs to finish, resets the slots, and leaves the Hub for good. If the Hub is gone, use `silkpool remove --force`, which removes the node on this machine only, then remove it in the Hub too if you can. `remove` asks before it acts, and so does `remove --force`. Where there's no terminal to ask on, as in a script, give `--yes`: `silkpool remove --yes`.

To move the machine to another Hub instead, enroll it there now, without uninstalling: [Move it to another Hub](everyday-use.md#move-it-to-another-hub) gives the steps, and what the Hub and the node don't keep.

Then uninstall Silkpool from **Settings ▸ Apps ▸ Installed apps ▸ Silkpool**, or with `silkpool uninstall` in a PowerShell run as administrator. That deletes everything Silkpool put on the machine: the service account and its profile, the slots' services, the agent's service, the entries above, `C:\ProgramData\Silkpool` and the programs. It refuses, and changes nothing, while the machine is still enrolled, while a slot's service runs, or while a process still runs as the service account. Unlike `remove`, `silkpool uninstall` doesn't ask before it acts, with a terminal or without, and takes no `--yes`, so a script run as administrator can run it as it is. Run without elevation, as the Apps entry runs it, it starts itself again elevated, which can have Windows ask for an administrator's consent, in a window of its own that waits for Enter once it's done.

The uninstall closes the tray app wherever it's open, for every account signed in. Windows can't delete a program that's still running, such as the `silkpool.exe` the uninstall runs from. The uninstall moves each such program into your temporary folder, says where, and marks it for Windows to delete when the machine next starts. `C:\Program Files\Silkpool` itself is gone, unless another program still has it open, such as a PowerShell whose current folder it is: then the uninstall says so, and Windows deletes the empty folder when the machine next starts.

Then remove Defender's exclusions, as [Removing the exclusions](windows-defender.md#removing-the-exclusions) says.
