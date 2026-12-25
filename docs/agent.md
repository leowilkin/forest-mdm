# The Forest agent

The agent is one small program, `forest-agent`, that Forest installs on Linux,
macOS and Windows computers. It keeps the computer in touch with your Forest
server: it reports what the computer is and what is installed on it, runs the
commands and scripts an administrator sends, and keeps a few settings in
place.

It is the only way Forest manages Linux. On macOS and Windows it works next to
the system's own management (Apple MDM, Windows MDM) and does not replace it:
the system only accepts some things, such as erasing the computer or password
rules on a Mac, from an MDM.

The program is in `internal/agentd`, its entry point in `cmd/forest-agent`,
and the server's side in `internal/channel/agent`.

## What it does on each system

"Enforced" means the agent changes the computer to match the policy.
"Checked" means it looks, reports whether the computer matches, and changes
nothing. Either way the result shows on the policy and in the device's
compliance.

| Policy setting | Linux | macOS | Windows |
| --- | --- | --- | --- |
| `scripts` | run as root | run as root | run as SYSTEM |
| `firewall` | enforced with ufw or firewalld; checked with nftables or iptables | enforced (application firewall, "block all", stealth mode) | enforced (Windows Defender Firewall, all profiles) |
| `os_updates.auto_install` | enforced on apt and dnf systems; reported as not met elsewhere | enforced | enforced |
| `screen_lock` | enforced on GNOME; reported as not met on other desktops; nothing to do without a desktop | checked | enforced |
| `disk_encryption` | checked (LUKS) | checked (FileVault) | checked (BitLocker) |
| `passcode` | checked | not handled | checked |

| Command | Linux | macOS | Windows |
| --- | --- | --- | --- |
| `run_script` | sh, bash, zsh, python | sh, bash, zsh, python | PowerShell, cmd, python |
| `refresh` | yes | yes | yes |
| `restart`, `shutdown` | after one minute | after one minute | after one minute |
| `lock` | locks every session through systemd-logind | only when the Mac asks for its password as soon as the display turns off | disconnects every session to the lock screen |
| `message` | desktop notification, or `wall` | dialog for the signed-in user | message box in every session |
| `unenroll` | yes | yes | yes |

The agent cannot erase a computer (`wipe`) or install apps on any system.

### The details that matter

**Firewall.** The agent never turns a firewall off, not even when the policy
that asked for it is removed.

- Linux: when the firewall is off and ufw or firewalld is installed, the agent
  first opens the SSH port (from `sshd -T`, else `sshd_config`, else 22) and,
  unless the policy sets `block_incoming`, every port below 32768 that is
  listening for other computers right now. Only then does it turn the
  firewall on. If it cannot list the listening ports it leaves the firewall
  off and says so, rather than risk cutting off the computer. With
  `block_incoming` only SSH stays open. On a computer with only nftables or
  iptables the agent reports whether rules filter incoming traffic and does
  not write rules. It does not install ufw or firewalld.
- macOS: turns the application firewall on, and "block all incoming
  connections" and stealth mode when the policy asks. "Block all" is lifted
  again when the policy stops asking for it, if the agent was the one that set
  it. On a Mac whose firewall is set by an MDM profile, only the profile can
  change it; the agent reports that.
- Windows: turns the firewall on for every network profile, and sets the
  default for incoming connections to "block" with `block_incoming`.

**Automatic updates.**

- Linux with apt: needs `unattended-upgrades` installed. The agent writes
  `/etc/apt/apt.conf.d/99forest-auto-upgrades` and removes it when the policy
  goes away. With dnf: needs `dnf-automatic`; the agent enables its install
  timer and disables it again if it was the one that enabled it. The agent
  does not install either package; it tells you which one is missing. With
  any other package manager the agent cannot tell or change anything: the
  policy is reported as not met, with that reason, and the fact stays unknown.
- macOS: turns on checking, downloading and installing of macOS, security and
  system data updates, and puts back the previous values when the policy goes
  away.
- Windows: installs updates by itself unless a policy says otherwise. The
  agent corrects the update policy keys (`NoAutoUpdate`, `AUOptions`) when
  they prevent it, and restores them when the policy goes away.

`defer_days` and `deadline_days` are not handled by the agent. `min_version`
is judged by the server from the OS version the agent reports; the agent does
not install a particular version.

**Screen lock.**

- Linux: on GNOME the agent sets and locks the idle delay and "lock screen"
  for all users through the system dconf database (`/etc/dconf/db/local.d`).
  The profile `/etc/dconf/profile/user` must include `system-db:local`; the
  agent says so when it does not. It applies at the next sign-in at the
  latest. Other desktops keep this setting per user where the agent cannot
  manage it: the policy is reported as not met.
- macOS: the lock settings belong to the signed-in user and macOS accepts a
  change only from the user or a configuration profile. The agent reads them
  (idle time, and how soon the password is asked) and reports. At the login
  window there is nothing to read; it is checked again on the next pass.
- Windows: sets the machine inactivity limit (`InactivityTimeoutSecs`), which
  takes effect after the next restart, and restores the previous value when
  the policy goes away.

**Disk encryption** is only ever checked. Encrypting a disk involves a
recovery key and, on Linux, the installation itself; the agent says what to do
instead. `escrow_key` is not handled by the agent.

**Password rules (`passcode`).** Linux: the agent checks that no account that
can sign in has an empty password, the minimum length in `pwquality.conf` and
the maximum age in `login.defs`; the other rules are listed as "not checked".
Windows: it compares the local security policy (length, complexity, age,
history, lockout). It changes nothing on either. macOS: the agent has no
honest way to check password rules, so it does not claim the setting and the
server does not send it; use Apple management.

**Scripts in a policy** run once for each version of their text and
interpreter, and again every `interval_minutes` when that is set. A script
that fails is tried again an hour later, at most three times, then waits for
its text to change. Removing a policy does not run anything and does not undo
what its scripts did. A script may run for ten minutes.

**When several policies set the same thing**, the one with the highest
priority decides, and the others say so in their status.

**What "undone" means.** When a policy is removed, when the computer is
unenrolled, or when the server no longer knows it, the agent puts back what it
changed and can safely put back: the apt file, the dnf timer, the GNOME
settings, the macOS update preferences and "block all", the Windows registry
values. It remembers the previous values in its state directory. It never
turns a firewall off, and it has nothing to undo for the settings it only
checks.

## What it collects

Every four hours, at start, and after a `refresh` command:

- Identity: hostname, serial number, hardware UUID, model, manufacturer. The
  server shows these and uses them to *suggest* that two records are the same
  computer; they are never proof of anything.
- System: OS name, version and build, kernel, processor, number of cores,
  memory, size and free space of the system disk, uptime, battery level.
- Security state: disk encryption, firewall, Secure Boot, automatic updates
  and the number of pending updates, screen lock, whether every account has a
  password (Linux). On macOS also System Integrity Protection and Gatekeeper.
- Network: the computer's own IP addresses and the hardware addresses of its
  physical interfaces. The agent contacts nothing but your Forest server; it
  does not look up a public address.
- The name of the person signed in at the screen, or the last one who was.
- Installed software, sent only when the list changed: packages (dpkg, rpm,
  pacman, apk, snap, flatpak), macOS applications in `/Applications` and in
  users' `Applications` folders, Homebrew formulae and casks, and the programs
  Windows lists under "installed apps".

A value the agent cannot determine is left out. It is never reported as
"false": a computer whose firewall state could not be read does not show as
"firewall off".

The agent does not collect files, browser history, keystrokes, screen
contents, location or what programs are running. It reads documents of no
kind. Scripts an administrator sends can of course read anything; see "Who can
make the agent run code".

## Install

Create an enrollment link in the console under **Enrollment**. It shows the
command with the token filled in.

Linux and macOS, in a terminal:

```
curl -fsSL https://forest.example.org/agent/install.sh | sudo sh -s -- TOKEN
```

Windows, in an elevated PowerShell:

```
$env:FOREST_TOKEN='TOKEN'; irm https://forest.example.org/agent/install.ps1 | iex
```

The script comes from your server with the server's address already in it. It
finds out the system and processor, downloads the matching agent from your
server, compares its SHA-256 with the one the server publishes, and runs
`forest-agent install`. The checksum catches a damaged or cut-off download. It
is not a signature: it comes from the same server as the program, so the
protection against tampering is the HTTPS connection to your server. Do not
enroll computers over plain `http://` outside a test network.

`forest-agent install --url <server> --token <token>` then:

1. enrolls the computer (a wrong token or address stops here and changes
   nothing),
2. copies itself into place,
3. registers and starts the service.

| | Linux | macOS | Windows |
| --- | --- | --- | --- |
| Program | `/opt/forest-agent/forest-agent` | `/Library/PrivilegedHelperTools/forest-agent` | `%ProgramFiles%\Forest\forest-agent.exe` |
| On the PATH | `/usr/local/bin/forest-agent` (a link) | `/usr/local/bin/forest-agent` (a link) | no |
| State | `/var/lib/forest-agent` | `/Library/Application Support/ForestAgent` | `%ProgramData%\Forest\Agent` |
| Service | systemd unit `forest-agent.service`, or an OpenRC service | LaunchDaemon `forestmdm.agent` | Windows service `ForestAgent` |
| Runs as | root | root | SYSTEM |
| Log | the journal (`journalctl -u forest-agent`); with OpenRC `/var/log/forest-agent.log` | `/Library/Logs/ForestAgent/agent.log` | `%ProgramData%\Forest\Agent\agent.log` |

The service restarts when it fails (after 15 seconds; on Windows after 15
seconds, one minute, then five minutes). Log files are kept under 10 MB: at
5 MB the file is renamed to `agent.log.1`, replacing the previous one. The
journal has its own limits.

The program is installed where only root (or administrators) can write,
because the service runs it with full rights. That is why it is not placed in
`/usr/local/bin` directly: on many Macs that directory belongs to a normal
user. The link there is only made when the directory is root's alone;
otherwise use the full path. The install stops with an explanation if the
program's directory, or one above it, can be written by someone else.

The state directory holds the server address, the install id and the secret
that proves this computer is that install. Only root can read it (mode 0700,
file 0600). On Windows the Forest directories under `%ProgramData%` are
created with an access list for SYSTEM and Administrators only; a directory of
that name that somebody else made beforehand is removed and created again.

On a Linux system with neither systemd nor OpenRC the agent is installed and
enrolled, and the installer prints the command to start from your own init
system: `/opt/forest-agent/forest-agent run --service`.

### Token on the command line

`curl ... | sudo sh -s -- TOKEN` puts the token in the shell history and,
briefly, in the process list. To avoid that, give it in the environment
instead: `FOREST_TOKEN=... sudo -E sh install.sh`, or use an enrollment link
that can be used once.

## Check that it works

```
sudo forest-agent status
```

```
Version:      1.4.0
Service:      running
Enrollment:   enrolled
Server:       https://forest.example.org
Device:       0193c1f0-...
Last contact: 2026-01-12 10:04:11 (31s ago)
Server says:  enrolled
```

On Windows: `& "$env:ProgramFiles\Forest\forest-agent.exe" status` in an
elevated PowerShell. "Last contact" is the last completed check-in; while the
agent waits for work one check-in stays open for up to 45 seconds, so a value
under a minute is normal.

In the console the computer appears under **Devices** within seconds of
installing, and its inventory fills in within a minute.

To watch it without installing anything, for example when testing:

```
forest-agent enroll --url http://127.0.0.1:8080 --token TOKEN --state-dir ./agent-state
forest-agent run --state-dir ./agent-state
```

As a normal user the agent reports what it can read and says, for each policy
setting it cannot change, that it is not running as root.

## Update

Run the install command again, with or without a token. An enrolled computer
keeps its install id, its secret and its record on the server: the installer
asks the server whether the stored enrollment is still valid and, when it is,
only replaces the program and restarts the service. No second device appears.
If the server cannot be reached at that moment, the enrollment is kept as it
is.

## Remove

From the console: send **Unenroll** from the device page. The agent reports
back, undoes its settings, deletes its state and removes its service. The
program file stays on disk, unused.

On the computer:

```
sudo forest-agent uninstall
```

This undoes the settings, tells the server, and removes the service, the
state, the log and the program. If the server cannot be told, the command says
so; remove the device in the console.

If you delete the device in the console instead, the agent learns at its next
check-in that it is no longer enrolled. It makes sure (three answers, twenty
seconds apart), undoes its settings and then stops working: the service stays
installed and idle, sends nothing, and waits. Running the install command with
a new token brings the same computer back under its old install id.

## Who can make the agent run code

The agent runs what the server tells it to, as root or SYSTEM. So the question
is who can tell the server.

- **Administrators** can send a script as a command (`run_script`), create and
  change policies (which may contain scripts), save scripts to the library,
  and send `unenroll`. The other commands that are for administrators only,
  `raw`, `install_app` and `wipe`, are not ones the agent accepts.
- **Operators** can run a script from the library on devices, so they run
  text an administrator wrote, and can send `refresh`, `restart`, `shutdown`,
  `lock` and `message`. They cannot send their own script text.
- **Viewers** cannot send anything.
- API tokens and the MCP endpoint carry one of these roles and are bound by
  the same rules.

Anyone who controls the server, or can act as an administrator on it,
controls every enrolled computer. Protect administrator accounts and API
tokens accordingly. Every command is in the audit log with who sent it.

A script command runs for five minutes unless `timeout_seconds` says
otherwise (at most six hours). When time is up the script and everything it
started are stopped. Output is cut to 256 KB, keeping the beginning and the
end. Scripts are written to a private directory inside the state directory
and deleted after the run. One command or policy pass runs at a time.

A command type the agent does not know fails with a message that names it; it
is never guessed at.

## How the agent talks to the server

JSON over HTTPS, always started by the agent. The server never connects to a
computer, so the agent works behind NAT and firewalls and needs only outgoing
HTTPS to your server. The types are in `internal/agentd/wire`.

| Request | Purpose |
| --- | --- |
| `POST /agent/v1/enroll` | token in, device id and secret out |
| `POST /agent/v1/checkin` | reports in, commands and policies out |
| `GET /agent/v1/status` | are these credentials still valid? Hands out no work |
| `POST /agent/v1/leave` | the agent is being uninstalled |
| `GET /agent/v1/download/{os}/{arch}` | the agent program (`linux`, `darwin`, `windows`; `amd64`, `arm64`) |
| `GET /agent/v1/download/{os}/{arch}/sha256` | its SHA-256, in `sha256sum` format |
| `GET /agent/install.sh`, `GET /agent/install.ps1` | the installers, with this server's address filled in |

Every request but enroll and the downloads carries `Authorization: Bearer
<secret>` and `X-Forest-Install: <install id>`. The server stores only a hash
of the secret.

**Enrolling.** The agent makes up a random install id (it is never derived
from the serial number or anything else that could be guessed) and sends it
with the token and what the computer says about itself. The server answers
with a device id and a secret, shown once. The install id and the secret are
stored together.

When an agent whose enrollment the server no longer accepts enrolls again, it
sends its install id and its old secret as `previous_secret`. An install id
that is still enrolled is only handed over to someone who proves they hold
its secret; otherwise the server answers `409 already_enrolled`. The agent
then enrolls once under a new install id, as a new device, and says in one
line that the old record stays until an administrator removes or merges it.
It does not try again after that. Any other refusal, such as a link that was
made for one device and has been used, is printed as the server worded it.

**Checking in.** A check-in carries whatever is ready: facts, the software
list, command results, policy results, and the hash of the policy set the
agent holds. The answer carries queued commands and, only when that hash
differs from what the server wants, the complete policy set. An empty set
means "remove everything". The agent asks the server to hold the request open
(`wait_seconds`, at most 50) until there is work, so commands arrive within a
second or two without the agent polling fast. Results are sent in a separate
short check-in as soon as they are ready.

The server sends the agent only the parts of a policy the agent declares for
that system (the table at the top). Wi-Fi passwords and payloads meant for
other channels never reach it.

**When things go wrong.** If the server cannot be reached the agent waits and
tries again, doubling the wait from two seconds up to five minutes, with
random variation so that a fleet does not return all at once. Policies it
already holds stay enforced and are re-checked every hour; reports wait in
memory. An answer of `401` with the error code `unenrolled` means the server
does not know this computer any more. A bare 401 from something in between (a
proxy asking for a password) is treated as an ordinary failure.

A command is delivered once. If the agent stops while running it, the result
is lost and the command stays "sent" on the server until it expires.

## Limits worth knowing

- The agent trusts the server it enrolled with, completely, and identifies it
  by its HTTPS certificate. There is no second signature on commands or on
  the agent program.
- The agent does not update itself. Updating is running the installer again
  (which a script sent through Forest can do).
- Windows: the inventory needs PowerShell 5.1 or later, which every supported
  Windows has.
- macOS: the installer does not ask for Full Disk Access and the agent does
  not need it for anything listed here.
- Linux distributions differ a lot. The agent uses the standard tool where
  there is one and reports "unknown" where there is not.
