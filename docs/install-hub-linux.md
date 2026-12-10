# Install a Hub on Linux

The Hub is the service your nodes connect to. It holds your pool's settings and its GitHub connections, shows each node's state, relays your commands, and gets each runner its registration from GitHub. You run one Hub, on a Linux machine that every node can reach over HTTPS. That machine can be a node too.

## Install it

In a terminal on the Hub's machine, run the install command of the release you want, with `--hub`:

```sh
curl -fsSL https://github.com/meschoening/silkpool/releases/download/v<version>/install.sh | sudo sh -s -- --hub
```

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

It prints a setup link. Open it in your browser to finish setting the Hub up, which connects it to GitHub. The link works until you sign in, or for 24 hours. For a fresh one, run `sudo silkpool-hub setup-code`.

Setup's last step adds the Hub's first **target**: the repository, or the organization's runner group, where its nodes' runners register. It becomes the Hub's default target, which each node that enrolls after that starts with, so finish setup before you enroll them. A node that enrolled before has no target, and can't resume until you choose one for it.

The Hub serves your nodes and its dashboard on one listener, in one of three ways.

### Self-signed (the default)

```sh
sudo silkpool-hub init --url https://hub.example.com
```

`init` makes a key and a certificate for the URL's host in `/var/lib/silkpool-hub`, and the Hub serves them on port 443, or on the URL's port if it names one. Enrollment codes carry the Hub's key, so nodes check the Hub against it.

Your browser warns about this certificate. That's expected with a self-signed certificate, and it doesn't affect nodes, which check the Hub by its key alone. `init` prints the certificate's SHA-256 fingerprint: when your browser warns, open the certificate it shows, and go on only if its SHA-256 fingerprint is the one `init` printed.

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

## Its URL and its key

- **To change the Hub's URL,** run `sudo silkpool-hub set-url <url>`. It prints the nodes to re-point, and on each of them, an administrator runs `sudo silkpool set-hub-url <url>`, or on Windows `silkpool set-hub-url <url>` in a PowerShell run as administrator. The Hub never moves its nodes itself.
- **Switching between the self-signed certificate and a trusted one, or losing the Hub's key,** means enrolling every node again: on each node, `sudo silkpool remove --force`, then `sudo silkpool enroll <code>` with a new code. On Windows, run them without `sudo`, in a PowerShell run as administrator.

## The Hub's machine

The Hub keeps its GitHub Apps' private keys in its state folder, which only its own account can open. A job on a node that shares the Hub's machine runs in a slot that can't see that folder. What isn't defended is a local privilege-escalation exploit on that machine: one that reaches root reaches the Apps' keys.

A machine that's both the Hub and a node installs both packages, `silkpool-hub` and `silkpool`, which share nothing. See [Install a node on Linux](install-node-linux.md), and [Everyday use of a node](everyday-use.md) for pausing and resuming it.

The Hub keeps 90 days of history by default. The dashboard's **Activity** page lists it, newest first, with filters for commands, problems, jobs, settings and connections. The commands filter lists what people sent, so a node's auto-resume appears under All, not under commands. An entry marked ↓ is one a node reported after it reconnected, shown at the time it happened. The **Nodes** page ends with the pool's six most recent entries, and each node's page lists its own history. While a node isn't connected, its history holds a "Not connected since" line at the time the Hub last heard from it. Its **All of … history** link opens Activity on that node alone, under the same filters. To keep more or less, at least 7 days, or to keep it forever, change **History** on the dashboard's Settings page. The change is in history itself, and each day the Hub drops what's older.

## Another GitHub connection

Each GitHub connection is a private GitHub App, which can be installed only on the account that owns it. So to serve both your personal repositories and an organization's runner group, or two organizations, the Hub needs a connection for each. On the dashboard's Settings page, choose **Add a GitHub connection…**, then your personal account or the organization. GitHub creates the new App from the Hub's form, as in setup, and the Hub lists it until you install it with **Install on GitHub**. Then add its target. You keep signing in through the App setup made. A Hub holds one personal connection, and one connection per organization.

## Authorized users

A node runs only authorized GitHub users' jobs. A job runs only if all of these are on the list of its target's GitHub connection: its actor, the user who started it or re-ran it, and, for a pull request's event, the pull request's author. Otherwise the slot ends it before any of its steps, `if: always()` ones included. GitHub marks it failed, and Activity names who wasn't listed. Each GitHub connection has a list of its own, and it starts as its owner: your login for your personal account, and the login you sign in with for an organization. So on your own, you configure nothing. Bots run only if they're listed: add `dependabot[bot]` to run Dependabot's jobs, or `github-actions[bot]` for those a workflow's token starts.

Change it from the dashboard's Settings page, beside each connection, or with the Hub's CLI:

```sh
sudo silkpool-hub authorized                                       # every connection's list
sudo silkpool-hub authorized add --connection my-org ana dependabot[bot]
sudo silkpool-hub authorized remove --connection my-org ana
```

`--connection` can be left out while the Hub has one connection. A list can't be emptied. A change reaches each node's next job, even on a runner that's already waiting for one. A job already running finishes.

It's a check of who started a job, not of what the job runs. It doesn't defend against a compromised dependency or action in a listed user's own code, or against a listed user's stolen token. Every slot of a node runs as one account, so a listed user's compromised job can weaken the check for that node's other runners. GitHub gives the check logins, not account IDs, so a listed user who renames their account should be listed again under the new name, and their old login removed.

Upgrade the Hub before its nodes. A node takes no jobs while its Hub sends it no list, and an upgraded Hub gives no runners to a node whose Silkpool is older than the list.

## Jobs waiting for the pool

A job that names the pool label in `runs-on` waits on GitHub until a runner with every label it asks for takes it. The Hub reads those jobs from each of its targets, so you can see what's waiting and wake a node for it, such as a machine that sleeps or a VM you start on demand:

```sh
sudo silkpool-hub jobs
```

```text
acme/app · CI · build-windows
  Runs on    [silkpool, windows, x64]
  Queued     6:01 PM, 3 min ago
  Nodes      win-vm · Paused indefinitely · Last known: Drained · not connected
  On GitHub  https://github.com/acme/app/actions/runs/12/job/13
```

Each job lists the nodes that could take it: those with a slot, within their slot limit, that uses its target, and whose runners carry every label it asks for, each with its intent, its state and whether it's connected. A job no node could take says so. GitHub doesn't say which runner group a waiting job asked for, so a job in an organization's repository is listed under each of the Hub's targets whose group serves that repository, with each one's nodes, even when its `runs-on` names a `group`. The dashboard's **Targets** page shows the same list above the targets, and keeps it up to date while it's open.

- **How fresh it is:** the Hub reads each GitHub connection's targets every 30 seconds, so a job shows within a minute of GitHub queuing it. It reads through the Actions permission your App already has, at a cost of a couple of GitHub API requests per repository and one per workflow run that's under way. It keeps those reads within a quarter of the connection's hourly limit, so an organization target that serves many repositories is read less often. A lost target isn't read.
- **What counts as waiting:** a job GitHub holds queued for a runner. A job waiting for an environment's approval isn't listed until it's approved.
- **When a read fails,** such as while GitHub's rate limit is spent, the list keeps what the last read found, and says which target the Hub couldn't read, when, and why.
- **Nothing is kept:** the jobs aren't written to the Hub's history, and a restarted Hub reads them again.

### Wake a node from a script

The Hub never runs anything to wake a node: that's for a script of yours. `sudo silkpool-hub jobs --watch --json` prints the whole list as one line of JSON, and again each time it changes, until you stop it. Each line has:

- `jobs`: each waiting job, oldest first, with its `target`, `repository`, `workflow`, `run`, `id`, `name`, `runs_on` labels, when it was `queued`, its `url`, and the `nodes` that could take it, each with its `name`, `intent`, `state` and whether it's `connected`;
- `targets`: when the Hub last `read` each target, and `failed` with `failed_at` when its last read failed, or `lost` for a lost target;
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

Then run the install command of the newer release, with `--hub`:

```sh
curl -fsSL https://github.com/meschoening/silkpool/releases/download/v<newer version>/install.sh | sudo sh -s -- --hub
```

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
