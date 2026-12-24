# Install a Hub on Linux

The Hub is the service your nodes connect to. It holds your pool's settings and its GitHub connections, shows each node's state, relays your commands, and gets each runner its registration from GitHub. You run one Hub, on a Linux machine that every node can reach over HTTPS. That machine can be a node too.

## Before you start

- **The machine:** a Hub has run on 2 vCPUs and 2 GB of RAM. That's a size known to work, not a measured minimum. Its disk holds the Hub's state folder, whose database grows with its history, 90 days of it by default. Its clock must be within a minute of GitHub's, which setup checks.
- **The network:** the Hub connects out over HTTPS to `api.github.com` and `github.com`, and installing or upgrading it downloads its release from `github.com` and `release-assets.githubusercontent.com`. Your nodes and your browser connect in, to the Hub's URL, on port 443 unless the URL names another, so open that port to them through any firewall. Behind a proxy, they reach the proxy's port instead.
- **GitHub:** your personal account, or an organization you're an owner of, since creating the organization's App and installing it take an owner. Setup's last step picks the Hub's first target. For a personal account, that's a private repository, so have it on GitHub before you start. For an organization, it's one of its runner groups, such as its Default group, and the group must not allow public repositories: Silkpool never serves public repositories.

## Install it

In a terminal on the Hub's machine, run the install command of the release you want, with `--hub`:

```sh
curl -fsSL https://github.com/meschoening/silkpool/releases/download/v<version>/install.sh | sudo sh -s -- --hub
```

`<version>` is the release's version. For a new Hub, take the latest release: the one the [releases page](https://github.com/meschoening/silkpool/releases) marks **Latest**, titled `Silkpool <version>`.

`install.sh` picks the `silkpool-hub` package for the machine, downloads it from that release, checks it against the release's `SHA256SUMS`, and installs it with apt-get, dnf or yum. You can also download the package and install it yourself.

Installing doesn't start the Hub. The package puts these on the machine:

| | |
|---|---|
| `/usr/bin/silkpool-hub` | the Hub's CLI, and its service |
| `/usr/lib/systemd/system/silkpool-hub.service` | the Hub's service |
| `/usr/lib/sysusers.d/silkpool-hub.conf` | the Hub's system user, `silkpool-hub`, which the package makes |

The service runs as `silkpool-hub`, never as root. Once the Hub is set up, it keeps:

- its database, its GitHub Apps' key files and its self-signed certificate in `/var/lib/silkpool-hub`, which only `silkpool-hub` can open;
- its CLI's socket at `/run/silkpool-hub/hub.sock`, which only root can use;
- its log in the journal: `journalctl -u silkpool-hub`.

Every `silkpool-hub` command runs as root, with `sudo`.

## Set it up

`silkpool-hub init` sets the Hub up and starts it. Give it the URL your nodes and your browser will reach it at, which must be `https://`:

```sh
sudo silkpool-hub init --url https://hub.example.com
```

A Hub without a name can use its IP address, such as `--url https://192.168.1.20`, and its self-signed certificate is then made for that address. Either way, give the exact address nodes and browsers reach the Hub at: enrollment codes send nodes to it, and GitHub sends your browser back to it when you sign in. To change it later, use [`set-url`](#its-url-and-its-key).

`init` prints a setup link. Open it in your browser to finish setting the Hub up, which connects it to GitHub. The link works until you sign in, or for 24 hours, and `init` and `setup-code` print when it expires in the Hub machine's time zone, which they name, such as "until tomorrow 6:06 AM UTC". For a fresh one, run `sudo silkpool-hub setup-code`.

**On a Mac,** from macOS 15, a browser such as Chrome needs Local Network access to reach a Hub on your local network. Without it, the setup link and the dashboard don't open, and Chrome says `ERR_ADDRESS_UNREACHABLE`, even though `curl` reaches the Hub. Turn the browser on in System Settings ▸ Privacy & Security ▸ Local Network, then quit it and open it again.

GitHub's form names the Hub's App `Silkpool <organization>` for an organization. For a personal account, it's `Silkpool` and the Hub's host name up to its first dot, or its IP address: `Silkpool hub` for `https://hub.example.com`. You can change the name on that form before you create the App. The App asks for Administration: write on your repositories (an organization's asks for Self-hosted runners: write instead), to register and remove runners; Actions: write, to read the jobs waiting for your pool and to cancel a run whose job GitHub still shows running after its runner is gone ([Emergency stop](everyday-use.md#emergency-stop) says when); and Metadata: read. Only the cancel uses Actions: write. Every other request asks for Actions: read. Renaming the App later on GitHub doesn't affect the connection, since the Hub works with the App through its ID and key, but the Hub's links to the App's pages on GitHub, such as those on the dashboard's Settings page, keep the address the App had when GitHub created it.

If GitHub says "we didn't find a manifest for your app" after you press **Create on GitHub**, typically once it has asked you to confirm access with a passkey or your password, go back to the Hub's setup page, which keeps your place, and press **Create on GitHub** again. [Adding another GitHub connection](#another-github-connection) sends the same form to GitHub, so if it says the same there, go back to Settings and add the connection again.

Setup's last step adds the Hub's first **target**: the repository, or the organization's runner group, where its nodes' runners register. Every node serves it, and every target you add later on the dashboard's **Targets** page or with `sudo silkpool-hub target add <target>`: a free slot takes the oldest waiting job, whichever target it's in. A node enrolled before the Hub has a target runs no jobs until it has one, with nothing more to set.

**Organization targets:** an organization connection's targets are its runner groups, never one of its repositories. A group's runners take jobs from the repositories the group serves on GitHub, as its **Repository access** sets it, whichever repositories you install the App on. The installation decides only whose jobs the Hub reads for [Jobs waiting for the pool](#jobs-waiting-for-the-pool): the private repositories that both the installation includes and the group serves. So install the App on all repositories, or at least on every one whose waiting jobs you want to see. To keep the runners to one repository, limit the group on GitHub: in the organization's **Settings**, choose **Actions**, then **Runner groups** and the group, and set **Repository access** to **Selected repositories**, with only that one.

The Hub serves your nodes and its dashboard on one listener, in one of three ways.

### Self-signed (the default)

```sh
sudo silkpool-hub init --url https://hub.example.com
```

`init` makes a key and a certificate for the URL's host in `/var/lib/silkpool-hub`, and the Hub serves them on port 443, or on the URL's port if it names one. Enrollment codes carry the Hub's key, so nodes check the Hub against it.

Your browser warns about this certificate. That's expected with a self-signed certificate, and it doesn't affect nodes, which check the Hub by its key alone. `init` prints the certificate's SHA-256 fingerprint: when your browser warns, open the certificate it shows, and go on only if its SHA-256 fingerprint is the one `init` printed.

- **In Chrome,** select **Not secure** in the address bar, then **Certificate details**, or in older versions **Certificate is not valid**. The fingerprint is the **Certificate** line under **SHA-256 Fingerprints**, not the **Public key** line.
- **In Safari,** select **Show Details** on the warning, then **view the certificate**, and open **Details**. The fingerprint is **SHA-256** under **Fingerprints**.

They show the same value in another form: `init` prints uppercase pairs between colons, Chrome lowercase letters with no colons, over two lines, and Safari uppercase pairs between spaces. Compare the letters and digits, and ignore their case, the colons and the spaces.

If you've lost what `init` printed, `sudo silkpool-hub status` prints the fingerprint again, on its `Certificate` line, in `init`'s form.

To stop the warnings, give the Hub a certificate your browsers already trust, as certificate files or behind a proxy, in one of the next two ways. On a Mac, trusting the self-signed certificate in Keychain Access doesn't stop the warning in Safari, or in anything else that checks certificates through macOS: the certificate is valid for 10 years, and macOS refuses a TLS server certificate valid for more than 825 days, even one you trust.

### Certificate files

```sh
sudo silkpool-hub init --url https://hub.example.com --cert /etc/letsencrypt/live/hub.example.com/fullchain.pem --key /etc/letsencrypt/live/hub.example.com/privkey.pem
```

The Hub serves a certificate and key you keep up to date, from `tailscale cert`, certbot or your own certificate authority. systemd reads the files as root and hands them to the Hub, so they can stay root's. When either file changes, the Hub restarts and serves the new ones, so a renewal needs no hook. Nodes check the Hub through the machine's trusted certificates.

### Behind a proxy

```sh
sudo silkpool-hub init --url https://hub.example.com --behind-proxy
```

The Hub listens on plain HTTP on `127.0.0.1:8780`, and your proxy, such as Caddy or `tailscale serve`, serves the URL with a publicly trusted certificate and passes the traffic on. The proxy must carry WebSockets, which nodes connect with. Nodes check the Hub through the machine's trusted certificates.

`--listen <address:port>` changes where the Hub listens, in any mode. Behind a proxy, it must be a loopback address.

The Hub can listen on port 443 without running as root: its service holds only the capability to bind low ports. Don't `setcap` the binary as well, which would take that capability away.

### Operators

The GitHub account you sign in with during setup becomes the Hub's **operator**, the one person who can sign in to its dashboard. The Hub records that account by its GitHub user ID, so renaming it doesn't lock you out. Anyone else who signs in is refused, and Activity names them. A Hub has one operator: you can't add a second one, or share the dashboard.

Whether it can change hands depends on the account setup connected, since everyone signs in through the App of the Hub's first GitHub connection. GitHub lets only an organization's members sign in through its private App, and only the owner through one a personal account owns.

- **Set up for an organization,** the Hub can be handed to another of its members, such as when you lose your account. On the Hub's machine, run `sudo silkpool-hub setup-code --reassign`. It prints a link. Open it in a browser that isn't signed in to the dashboard, such as a private window, and sign in to GitHub as the new account. It becomes the operator, and the old account is signed out and can't sign in again. Until someone signs in through it, the old account stays the operator. The link works for 24 hours, and replaces any setup link before it.
- **Set up for your personal account,** the Hub's operator can't change. For someone else to run the pool, they set up a Hub of their own, and each node is enrolled in it again.

The operator is who uses the dashboard. Whose jobs run is a separate list, each connection's [authorized users](#authorized-users): adding someone to it doesn't let them sign in, and handing the Hub to a new operator doesn't change it.

## Run a job on the pool

Every ordinary runner in the pool carries these labels, and no others:

- the **pool label**, `silkpool` unless you rename it;
- its operating system: `linux`, `macos` or `windows`;
- its architecture: `x64` or `arm64`;
- the node's own labels, if you've given it any.

A workflow chooses the pool's runners by naming the pool label in `runs-on`, with the operating system and architecture the job needs:

```yaml
jobs:
  linux:
    runs-on: [silkpool, linux, x64]
  macos:
    runs-on: [silkpool, macos, arm64]
  windows:
    runs-on: [silkpool, windows, x64]
```

GitHub gives a job to a runner that carries every label in its `runs-on`, so leave a label out to accept any value of it: `[silkpool, linux]` runs on a Linux node of either architecture. A Linux node is `x64` or `arm64`, a Mac is always `arm64`, and a Windows node is `x64`, or `arm64` on Windows on ARM64.

Don't add `self-hosted`. Silkpool's runners don't carry it unless you give it to a node as one of its own labels, so a job that asks for it, such as `runs-on: [self-hosted, silkpool, linux]`, runs only on such a node, and with none waits until GitHub cancels it. Keeping it off a node's own labels is also what keeps jobs meant for your other self-hosted runners off that node.

`sudo silkpool-hub target list`, and the dashboard's **Targets** page, show each target's `runs-on` lines. A node's own page shows the line its jobs use, with its own labels, ready to copy.

**A node's own labels** pick out particular machines, such as one with a GPU:

```sh
sudo silkpool-hub node label add gpu-box cuda
```

A job with `runs-on: [silkpool, linux, x64, cuda]` then runs only on Linux x64 nodes with the label `cuda`. `node label remove` takes a label off, and a node's page on the dashboard adds and removes them too. A label can't be an operating system or architecture word, the pool label or the desktop label. The node's idle runners are retired and minted again with the new labels, and busy ones finish their jobs first. `self-hosted` is allowed as a node's own label: with it, generic self-hosted jobs can reach that node too.

**The pool label** is `silkpool` until you rename it with `sudo silkpool-hub pool-label <label>`, or **Rename** under Pool label on the dashboard's Targets page. `sudo silkpool-hub pool-label` shows it. A rename retires every node's idle runners and mints them again with the new label, so change your workflows' `runs-on` to match.

**Desktop jobs** are the one exception. A Mac's desktop slot carries the desktop label, the pool label with `-desktop` after it, in place of the pool label, and none of the node's own labels, so a desktop job asks for it with `runs-on: [silkpool-desktop, macos, arm64]`. See [Desktop jobs](install-node-macos.md#desktop-jobs).

## Its URL and its key

- **To change the Hub's URL,** run `sudo silkpool-hub set-url <url>`. It prints the nodes to re-point, and on each of them, an administrator runs `sudo silkpool set-hub-url <url>`, or on Windows `silkpool set-hub-url <url>` in a PowerShell run as administrator. The Hub never moves its nodes itself.
- **Switching between the self-signed certificate and a trusted one, or losing the Hub's key,** means enrolling every node again: on each node, `sudo silkpool remove --force`, then `sudo silkpool enroll <code>` with a new code. On Windows, run them without `sudo`, in a PowerShell run as administrator.

## The Hub's machine

The Hub keeps its GitHub Apps' private keys in its state folder, which only its own account can open. A job on a node that shares the Hub's machine runs in a slot that can't see that folder. What isn't defended is a local privilege-escalation exploit on that machine: one that reaches root reaches the Apps' keys.

A machine that's both the Hub and a node installs both packages, `silkpool-hub` and `silkpool`, which share nothing. See [Install a node on Linux](install-node-linux.md), and [Everyday use of a node](everyday-use.md) for pausing and resuming it.

The Hub keeps 90 days of history by default. The dashboard's **Activity** page lists it, newest first, with filters for commands, problems, jobs, settings and connections. The commands filter lists what people sent, so a node's auto-resume appears under All, not under commands. An entry marked ↓ is one a node reported after it reconnected, shown at the time it happened. The **Nodes** page ends with the pool's six most recent entries, and each node's page lists its own history. While a node isn't connected, its history holds a "Not connected since" line at the time the Hub last heard from it. Its **All of … history** link opens Activity on that node alone, under the same filters. To keep more or less, at least 7 days, or to keep it forever, change **History** on the dashboard's Settings page. The change is in history itself, and each day the Hub drops what's older.

## Another GitHub connection

Each GitHub connection is a private GitHub App, which can be installed only on the account that owns it. So to serve both your personal repositories and an organization's runner group, or two organizations, the Hub needs a connection for each. On the dashboard's Settings page, choose **Add a GitHub connection…**, then your personal account or the organization. GitHub creates the new App from the Hub's form, with the name [setup describes](#set-it-up), which you can change on that form too, and the Hub lists it until you install it with **Install on GitHub**. Then add its targets, which every node serves at once ([Which targets a node serves](#which-targets-a-node-serves)). You keep signing in through the App setup made. A Hub holds one personal connection, and one connection per organization.

## Which targets a node serves

Every node serves every target the Hub has, whichever GitHub account it belongs to. To keep a target's jobs off a node, exclude it there, on the node's dashboard page or with the Hub's CLI:

```sh
sudo silkpool-hub node exclude <node> <target>
sudo silkpool-hub node include <node> <target>     # serve it again
sudo silkpool-hub node list                        # which targets each node serves
```

**Serving several accounts on one node has a risk.** The slots on a machine run as one account, so nothing keeps their jobs apart: a job of one GitHub account can read or change what another's keep on that node, which is their cache, the files of a running job, and its runner's credentials. That includes a compromised dependency in either one's code. To keep two accounts apart, exclude the one's targets on the nodes that serve the other, and do the same for each target you add later, since a new target reaches every node.

Excluding a target retires the node's idle runners there, and a running job finishes. `sudo silkpool-hub target remove <target>` takes a target off every node the same way.

An idle slot listens where it last ran a job, and moves to another target when a job waits there that no other runner is about to take, within about a minute of GitHub queuing it. If GitHub doesn't give a job to the runner that's there for it within 2 minutes, younger jobs go first. The Hub's log names each move; history doesn't.

## Authorized users

A node runs only authorized GitHub users' jobs. A job runs only if all of these are on the list of the GitHub connection its repository belongs to: its actor, the user who started it or re-ran it, and, for a pull request's event, the pull request's author. Otherwise the slot ends it before any of its steps, `if: always()` ones included. GitHub marks it failed, and Activity names who wasn't listed. Each GitHub connection has a list of its own, and it starts as its owner: your login for your personal account, and the login you sign in with for an organization. So on your own, you configure nothing. Bots run only if they're listed: add `dependabot[bot]` to run Dependabot's jobs, or `github-actions[bot]` for those a workflow's token starts.

Change it from the dashboard's Settings page, beside each connection, or with the Hub's CLI:

```sh
sudo silkpool-hub authorized                                       # every connection's list
sudo silkpool-hub authorized add --connection my-org ana dependabot[bot]
sudo silkpool-hub authorized remove --connection my-org ana
```

`--connection` can be left out while the Hub has one connection. A list can't be emptied. A change reaches each node's next job, even on a runner that's already waiting for one. A job already running finishes.

It's a check of who started a job, not of what the job runs. It doesn't defend against a compromised dependency or action in a listed user's own code, or against a listed user's stolen token. Every slot of a node runs as one account, so a listed user's compromised job can weaken the check for that node's other runners, and on a node that serves two accounts, someone listed for one can reach the other's files. GitHub gives the check logins, not account IDs, so a listed user who renames their account should be listed again under the new name, and their old login removed.

Upgrade the Hub before its nodes. An upgraded Hub gives no runners to a node whose Silkpool is too old to serve several targets, and a node that's newer than its Hub takes none: each shows "Agent and Hub versions don't match" and says which to upgrade.

## Jobs waiting for the pool

A job that names the pool label in `runs-on` ([Run a job on the pool](#run-a-job-on-the-pool)) waits on GitHub until a runner with every label it asks for takes it. The Hub reads those jobs from each of its targets, so you can see what's waiting and wake a node for it, such as a machine that sleeps or a VM you start on demand:

```sh
sudo silkpool-hub jobs
```

```text
acme/app · CI · build-windows
  Runs on    [silkpool, windows, x64]
  Queued     6:01 PM UTC, 3 min ago
  Nodes      win-vm · Paused indefinitely · Last known: Drained · not connected
  On GitHub  https://github.com/acme/app/actions/runs/12/job/13
```

Each job lists the nodes that could take it: those that serve its target, and have a slot, within their slot limit, whose runners carry every label it asks for, each with its intent, its state and whether it's connected. A job no node could take says so. GitHub doesn't say which runner group a waiting job asked for, so a job in an organization's repository is listed under each of the Hub's targets whose group serves that repository, with each one's nodes, even when its `runs-on` names a `group`. The dashboard's **Targets** page shows the same list above the targets, and keeps it up to date while it's open.

- **How fresh it is:** the Hub reads each GitHub connection's targets every 30 seconds, so a job shows within a minute of GitHub queuing it. It reads through the Actions permission your App already has, at a cost of a couple of GitHub API requests per repository and one per workflow run that's under way. It keeps those reads within a quarter of the connection's hourly limit, so an organization target that serves many repositories is read less often. A lost or refused target isn't read ([A target that turns public](everyday-use.md#a-target-that-turns-public)).
- **What counts as waiting:** a job GitHub holds queued for a runner. A job waiting for an environment's approval isn't listed until it's approved.
- **When a read fails,** such as while GitHub's rate limit is spent, the list keeps what the last read found, and says which target the Hub couldn't read, when, and why.
- **Nothing is kept:** the jobs aren't written to the Hub's history, and a restarted Hub reads them again.

### Jobs no node can take

When a job has waited at least 5 minutes and no node can take it now, the Hub says so and why, such as when the only node for it is stuck. It says so in amber at the top of the dashboard's **Nodes** page and on the job on the **Targets** page, and on the job's `Stuck` line in `sudo silkpool-hub jobs`. On **Nodes**, one repository's jobs that wait for the same reason share a line, which leads to **Targets**:

> 1 job in acme/app is waiting, and no node can take it. win-vm is Degraded: Slot can't start. Queued 21 min ago.

It says so when no node matches the job, or when at least one node that could take it is stuck and none of the others can take it or may still be starting. Each node counts by its slots that could take the job, whatever its other slots do:

- **It can take the job** if it's On duty and connected, and at least one of those slots isn't Degraded, even while that slot is busy, starting or waiting.
- **It's stuck** if it's On duty and connected, and every one of those slots is Degraded.
- **A node that's On duty and not connected may be starting,** such as a VM you start on demand, until it was last seen at least 15 minutes ago and the job has waited at least 15 minutes. From then on, it's stuck. While it may be starting, the Hub doesn't warn, even if another node is stuck.
- **A paused node, or one that has never reported,** counts as neither. A job only paused nodes could take gets no warning.

A job listed under several targets is judged once, across the nodes of them all, and counts as one job. The warning can't be dismissed: it clears once a node can take the job or the job is gone. Like the waiting jobs, it isn't written to the Hub's history, and nothing is sent out. A script can read it from [`jobs --watch --json`](#wake-a-node-from-a-script).

### Wake a node from a script

The Hub never runs anything to wake a node: that's for a script of yours. `sudo silkpool-hub jobs --watch --json` prints the whole list as one line of JSON, and again each time it changes, until you stop it. Each line has:

- `jobs`: each waiting job, oldest first, with its `target`, `repository`, `workflow`, `run`, `id`, `name`, `runs_on` labels, when it was `queued`, its `url`, and the `nodes` that could take it, each with its `name`, `intent`, `state` and whether it's `connected`. A job no node can take, by the rules in [Jobs no node can take](#jobs-no-node-can-take), also has `stuck`, which other jobs don't. Its `reason` is `no-node` if no node matches the job, or `stuck-nodes`, with the stuck `nodes`: each has its `name`, and the `failure` that keeps its slot from getting a runner, or when it was last `seen` if it isn't connected;
- `targets`: when the Hub last `read` each target, and `failed` with `failed_at` when its last read failed, or `lost` for a lost target, or `refused` for a refused one;
- `pool_label`.

A job two of the Hub's targets serve is listed once for each, so group the rows by repository and job ID before you look at its nodes. For example, a bash script that starts a VM whenever a job is waiting that only it could take:

```bash
#!/usr/bin/env bash
set -o pipefail
sudo silkpool-hub jobs --watch --json | while read -r line; do
  if printf '%s' "$line" | jq -e '[.jobs | group_by(.repository, .id)[] | [.[].nodes[].name] | unique] | any(. == ["win-vm"])' >/dev/null; then
    docker start win-vm
  fi
done
```

`--watch` stops with exit code 3 if the Hub stops, and `pipefail` makes the script end with it, so run the script under a service manager that restarts it. Every `silkpool-hub` command needs root. To let a script that runs as another account, here `poller`, read the list, give that account `sudo` for exactly the commands it runs, and nothing else. Make the file with `sudo visudo -f /etc/sudoers.d/silkpool-hub-jobs`, which checks it before it saves it:

```text
poller ALL=(root) NOPASSWD: /usr/bin/silkpool-hub jobs --json, /usr/bin/silkpool-hub jobs --watch --json
```

sudo then runs those two commands for `poller` without a password, with exactly those arguments, and no other.

## Upgrade it

Upgrade the Hub before its nodes. First copy its state folder, with the service stopped:

```sh
sudo systemctl stop silkpool-hub
sudo cp -a /var/lib/silkpool-hub /var/lib/silkpool-hub.before-upgrade
sudo systemctl start silkpool-hub
```

The Hub can't go back a version, so that copy is the way back. Restoring it loses everything since, and works only until you upgrade a node.

From a version where each node or slot had a target of its own, every node comes to serve all the targets of its account, whatever its slots were set to. Targets of other accounts start excluded on it, so an upgrade never mixes two accounts: include them to share it. The Hub gives a node no runners until that node is upgraded too.

Then run the install command of the newer release, with `--hub`:

```sh
curl -fsSL https://github.com/meschoening/silkpool/releases/download/v<newer version>/install.sh | sudo sh -s -- --hub
```

`<newer version>` is the version you upgrade to, from the [releases page](https://github.com/meschoening/silkpool/releases). `sudo silkpool-hub version` prints the version running now, on its `Hub` line.

The package restarts the running Hub, and nodes reconnect by themselves. It refuses to install an older version over a newer one.

## Uninstall it

```sh
sudo apt-get remove silkpool-hub
```

Removing the package stops and disables the Hub, and deletes its program and its service, but keeps `/var/lib/silkpool-hub`: it's the only copy of your GitHub Apps' keys and your pool. The package won't install an older version over that folder, since the Hub can't go back a version. To delete that folder too, with the units `init` wrote for certificate files, purge the package:

```sh
sudo apt-get purge silkpool-hub
```

With an `.rpm`, `sudo dnf remove silkpool-hub` removes the package and keeps the folder, and there's no purge: delete `/var/lib/silkpool-hub` yourself.

The `silkpool-hub` system user stays, as system users do.

## Install it again

When you install the package again over the `/var/lib/silkpool-hub` a removal kept, the package doesn't start the Hub, and `init` refuses, since the Hub is set up already. Start it yourself:

```sh
sudo systemctl enable --now silkpool-hub
```

If the Hub serves certificate files, the removal also disabled the unit that restarts it when they change. Start that unit with it:

```sh
sudo systemctl enable --now silkpool-hub-certs.path silkpool-hub
```

The Hub comes back with its pool, its GitHub connections and its key, and its nodes reconnect by themselves.
