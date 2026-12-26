---
title: Forest agent reference
description: What the Forest agent installs, collects, enforces and runs on Linux, macOS and Windows, and how to update and remove it.
sidebar:
  order: 11
  label: Agent reference
---

The agent is one small program, `forest-agent`, that Forest installs on Linux,
macOS and Windows computers. It keeps the computer in touch with your Forest
server: it reports what the computer is and what is installed on it, runs the
commands and scripts an administrator sends, and keeps a few settings in
place.

It is the only way Forest manages Linux. On macOS and Windows it works next to
the system's own management (Apple MDM, Windows MDM) and does not replace it:
the system only accepts some things, such as erasing the computer or password
rules on a Mac, from an MDM.

This page is the reference. For the steps, see [Linux](linux.md),
[Macs](macos.md#install-the-forest-agent) and
[Windows](windows.md#add-the-forest-agent). Android has its own agent, an app
described in [Android with the Forest agent](android-agent.md).

## What it does on each system

"Enforced" means the agent changes the computer to match the policy.
"Checked" means it looks, reports whether the computer matches, and changes
nothing. Either way the result shows on the policy and in the device's
compliance.

| Policy setting | Linux | macOS | Windows |
| --- | --- | --- | --- |
| `scripts` | run as root | run as root | run as SYSTEM |
| `firewall` | turned on with ufw or firewalld only when SSH provably stays reachable, otherwise checked; checked with nftables or iptables | enforced (application firewall, "block all", stealth mode) | enforced (Windows Defender Firewall, all profiles) |
| `os_updates.auto_install` | enforced on apt and dnf systems; reported as not met elsewhere | enforced | enforced, unless the Windows Update service is disabled |
| `screen_lock` | enforced on GNOME; reported as not met on other desktops; nothing to do without a desktop | checked | enforced |
| `disk_encryption` | checked (LUKS) | checked (FileVault) | checked (BitLocker) |
| `passcode` | checked, in part | not handled | checked |
| `apps` | not handled | library packages and disk images installed and kept at the right version ([Apps](../manage/apps.md)) | not handled |

| Command | Linux | macOS | Windows |
| --- | --- | --- | --- |
| `run_script` | sh, bash, zsh, python | sh, bash, zsh, python | PowerShell, cmd, python |
| `refresh` | yes | yes | yes |
| `restart`, `shutdown` | after one minute | after one minute | after one minute |
| `lock` | locks graphical sessions through systemd-logind; text consoles and SSH sessions do not lock | only when the Mac asks for its password immediately when the display turns off | disconnects every session to the lock screen; reports it when only some could be |
| `message` | desktop notification, or `wall` | dialog for the signed-in user | message box in every session |
| `unenroll` | yes | yes | yes |

The agent cannot erase a computer (`wipe`). It installs apps only on macOS,
and only apps from Forest's [app library](../manage/apps.md); it cannot block
apps. `restart` and `shutdown` are scheduled one minute ahead, so the answer
can reach Forest first.

### The details that matter

**Firewall.** The agent never turns a firewall off that it found on, not even
when the policy that asked for it is removed.

- Linux: turning a firewall on can lock an administrator out of a computer
  for good, so the agent does it only when it can prove that SSH stays
  reachable. With the firewall off and ufw or firewalld installed, it reads
  from the system which ports SSH answers on: the ports an SSH server is
  listening on now (`ss`), the ports `sshd -T` reports, and systemd's SSH
  sockets. It never assumes port 22. It allows those ports and, unless the
  policy sets `block_incoming`, every port that something is listening on for
  other computers right now; with firewalld it does so in the default zone and
  in every zone that firewalld's files, NetworkManager connections or `ifcfg`
  files assign. Then it turns the firewall on and reads back the rules in
  force. If SSH does not show as allowed there, it turns the firewall off
  again, and that is the one case in which it turns one off. Whenever any of
  this cannot be established (the SSH ports cannot be read, the listening
  ports cannot be listed, a rule is refused) the firewall stays off, the
  policy is reported as not met with the reason, and the agent only checks.
  A computer with no SSH server at all has nothing to keep open and gets its
  firewall turned on. On a computer with only nftables or iptables the agent
  reports whether rules are loaded and does not write rules. It does not
  install ufw or firewalld.
- `block_incoming` on Linux means: the firewall refuses incoming connections
  unless a rule allows them. It is reported as met only after the agent has
  read the rules in force, and the report lists what ufw or firewalld lets in.
  The agent never changes the default (it tells you to run `ufw default deny
  incoming` when ufw allows by default), never changes a zone and never
  removes a rule. With nftables or iptables it reports whether incoming
  connections are dropped by default and does not judge the exceptions. When
  it cannot read the rules the setting is reported as not in force.
- macOS: turns the application firewall on, and "block all incoming
  connections" and stealth mode when the policy asks. "Block all" also blocks
  Remote Login (SSH) and screen sharing; the agent stays reachable because it
  only makes outgoing connections. "Block all" is lifted again when the policy
  stops asking for it, if the agent was the one that set it. On a Mac whose
  firewall is set by an MDM profile, only the profile can change it; the agent
  reports that.
- Windows: turns the firewall on for every network profile. With
  `block_incoming` it sets the default for incoming connections to "block" on
  every profile; existing allow rules, Remote Desktop's included, keep
  working.
- `stealth_mode` is only acted on by the macOS agent.

**Automatic updates.**

- Linux with apt: needs `unattended-upgrades` installed. The agent writes
  `/etc/apt/apt.conf.d/99forest-auto-upgrades` and removes it when the policy
  goes away. It reports the setting as met only when apt's periodic run is not
  switched off (`APT::Periodic::Enable`), the package lists are refreshed,
  unattended upgrades are on, and something actually starts the run: the
  `apt-daily-upgrade.timer` on a systemd computer, `/etc/cron.daily/apt-compat`
  elsewhere. With dnf: needs `dnf-automatic`; the agent enables and starts its
  install timer, and when the policy goes away puts the timer back exactly as
  it found it (enabled or not, running or not). The agent does not install
  either package; it tells you which one is missing. With any other package
  manager the agent cannot tell or change anything: the policy is reported as
  not met, with that reason, and the fact stays unknown.
- macOS: turns on checking, downloading and installing of macOS, security and
  system data updates, and puts back the previous values when the policy goes
  away.
- Windows: installs updates by itself unless a policy says otherwise. The
  agent corrects the update policy values (`NoAutoUpdate`, and an `AUOptions`
  that only notifies or only downloads) when they prevent it, reads them back,
  and restores them when the policy goes away. A disabled Windows Update
  service also prevents updates; the agent reports that with the command that
  enables it and does not change the service.

`defer_days` and `deadline_days` are not handled by the agent. `min_version`
is judged by the server from the OS version the agent reports; the agent does
not install a particular version.

**Screen lock.**

- Linux: on GNOME the agent sets and locks the idle delay and "lock screen"
  for all users through the system dconf database (`/etc/dconf/db/local.d`)
  and compiles it with `dconf update`; if compiling fails it tries again on
  the next pass and reports the setting as not met until it worked. The
  profile `/etc/dconf/profile/user` must include `system-db:local`: the agent
  creates the profile when there is none, and does not edit one that exists
  without that line; it says what to add. It applies at the next sign-in at
  the latest. Other desktops keep this setting per user where the agent cannot
  manage it: the policy is reported as not met.
- macOS: the lock settings belong to the signed-in user and macOS accepts a
  change only from the user or a configuration profile. The agent reads them
  (idle time, and how soon the password is asked) and reports. The password
  delay has to be within the policy's `grace_seconds`. At the login window
  there is nothing to read; it is checked again on the next pass.
- Windows: sets the machine inactivity limit (`InactivityTimeoutSecs`), which
  takes effect after the next restart, and restores the previous value when
  the policy goes away. A limit that is already shorter is left alone.
  `grace_seconds` is not used on Windows.

**Disk encryption** is only ever checked. Encrypting a disk involves a
recovery key and, on Linux, the installation itself; the agent says what to do
instead. `escrow_key` is not handled by the agent.

**Password rules (`passcode`).** Linux: the agent checks that no local account
for a person (user id 1000 and up, with a sign-in shell and an entry in
`/etc/shadow`) has an empty password, the minimum length in `pwquality.conf`
and the maximum age in `login.defs`. It does not look at root, at system
accounts or at accounts from a directory, and the other rules are listed as
"not checked". Windows: it compares the local security policy (length,
complexity, age, history, lockout). It changes nothing on either. macOS: the
agent has no honest way to check password rules, so it does not claim the
setting and the server does not send it; use Apple management.

**Scripts in a policy** run once for each version of their text and
interpreter. One that fails is tried again an hour later, three times in all,
and then waits for its text to change. A script with `interval_minutes` runs
again every interval whether it succeeded or failed. Two scripts with the same
name in one policy are both run and reported separately. Removing a policy
does not run anything and does not undo what its scripts did. A script may run
for ten minutes.

**When several policies set the same thing**, the one with the highest
priority decides, and the others say so in their status.

**What "undone" means.** When a policy is removed, when the computer is
unenrolled, or when the server no longer knows it, the agent puts back what it
changed and can safely put back: the apt file, the dnf timer, the GNOME
settings, the macOS update preferences and "block all", the Windows registry
values. Before it changes a setting it writes the value it found to its state
directory, one setting at a time, so a crash halfway cannot lose it. It
forgets a value only after it has put it back and seen that it held. A setting
that could not be put back is kept and tried again on later passes, and is
named in the policy's status, in the answer to an unenroll command and by
`forest-agent uninstall`. The agent never turns off a firewall: one it found
on stays on, and one it turned on stays on too, with the SSH rule it added,
after the policy is removed or the computer is unenrolled. It has nothing to
undo for the settings it only checks.

## What it collects

Every four hours, at start, and after a `refresh` command:

- System: hostname, OS name, version and build, kernel, processor, number of
  cores, memory, size and free space of the system disk, uptime, battery
  level.
- Security state: disk encryption, firewall, Secure Boot, automatic updates
  and the number of pending updates, screen lock, whether every person's local
  account has a password (Linux). On macOS also System Integrity Protection
  and Gatekeeper. On Arch Linux the pending count comes from the package lists
  already on the computer; the agent does not refresh them.
- Network: the computer's own IP addresses and the hardware addresses of its
  physical interfaces. The agent contacts nothing but your Forest server; it
  does not look up a public address.
- The name of the person signed in at the screen, or the last one who was.
- Installed software: packages (dpkg, rpm, pacman, apk, snap, flatpak), macOS
  applications in `/Applications` and in users' `Applications` folders,
  Homebrew formulae and casks, and on Windows the programs installed for the
  whole machine (the uninstall entries in the registry). Programs a Windows
  user installed only for themselves and apps from the Microsoft Store are not
  listed. The list is sent at start and after that only when it has changed.
  A list that could not be collected is not sent, and the server keeps the
  last one; a list that was collected and is empty clears it.

Once, when the computer enrolls: serial number, hardware UUID, model and
manufacturer. The server shows these and uses them to *suggest* that two
records are the same computer; they are never proof of anything.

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

```sh
curl -fsSL https://forest.example.test/agent/install.sh | sudo sh -s -- TOKEN
```

On a Linux computer without curl:

```sh
wget -qO- https://forest.example.test/agent/install.sh | sudo sh -s -- TOKEN
```

Windows, in an elevated PowerShell:

```text
$env:FOREST_TOKEN='TOKEN'; irm https://forest.example.test/agent/install.ps1 | iex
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
seconds, one minute, then five minutes). The agent's own log files take at
most 10 MB: at 5 MB the file is renamed to `agent.log.1`, replacing the
previous one, and if it cannot be renamed it is emptied instead. The journal
has its own limits.

The program is installed where only root (or administrators) can write,
because the service runs it with full rights. That is why it is not placed in
`/usr/local/bin` directly: on many Macs that directory belongs to a normal
user. The link there is only made when the directory is root's alone;
otherwise use the full path. The install stops with an explanation if the
program's directory, or one above it, can be written by someone else; links
on the way are followed and checked the same way.

The state directory holds the server address, the install id and the secret
that proves this computer is that install. Only root can read it (mode 0700,
file 0600). On Windows the Forest directories under `%ProgramData%` are
created with an access list for SYSTEM and Administrators only. The installer
never removes a directory it did not create: if one of that name is already
there and is not restricted to SYSTEM and Administrators, it stops and tells you to
delete or rename it as an administrator and run the installer again.

On a Linux system with neither systemd nor OpenRC the agent is installed and
enrolled, and the installer prints the command to start from your own init
system: `/opt/forest-agent/forest-agent run --service`.

### Token on the command line

`curl ... | sudo sh -s -- TOKEN` puts the token in the shell history and,
briefly, in the process list. To avoid that, give it in the environment
instead: `FOREST_TOKEN=... sudo -E sh install.sh`, or use an enrollment link
that can be used once.

## Check that it works

```sh
sudo /opt/forest-agent/forest-agent status                    # Linux
sudo /Library/PrivilegedHelperTools/forest-agent status       # macOS
```

`sudo forest-agent status` works too wherever the link in `/usr/local/bin`
was made.

```text
Version:      1.4.0
Service:      running
Enrollment:   enrolled
Server:       https://forest.example.test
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

```sh
forest-agent enroll --url http://127.0.0.1:8080 --token TOKEN --state-dir ./agent-state
forest-agent run --state-dir ./agent-state
```

As a normal user the agent reports what it can read and says, for each policy
setting it cannot change, that it is not running as root.

## Update

The agent does not update itself. Run the install command again, with or
without a token. An enrolled computer keeps its install id, its secret and its record on the server: the installer
asks the server whether the stored enrollment is still valid and, when it is,
only replaces the program and restarts the service. No second device appears.
If the server cannot be reached at that moment, the enrollment is kept as it
is.

## Remove

From the console: send **Unenroll** from the device page. The agent puts back
its settings, reports what it did, and then deletes its enrollment and removes
its service. If a setting could not be put back, the command's answer names it
instead of claiming a clean removal. The program file and the link in
`/usr/local/bin` stay on disk, unused; `forest-agent uninstall` removes them.

On the computer:

```sh
sudo /opt/forest-agent/forest-agent uninstall
```

(on macOS `/Library/PrivilegedHelperTools/forest-agent`). This puts back the
settings, trying again any that could not be put back before and listing the
ones that still cannot, tells the server, and removes the service, the state,
the log, the link and the program. If the server cannot be told, the command
says so; remove the device in the console.

If you delete the device in the console instead, the agent learns at its next
check-in that it is no longer enrolled. Only the server's explicit answer
counts (the link is gone, or the secret does not match); a server that is
down, overloaded or unable to read its database answers `503` and the agent
simply tries again. The agent makes sure with five such answers spread over
ten minutes, puts back its settings and then goes quiet: the service stays
installed and runs nothing. So that a fleet that went quiet by mistake (a
restored backup, say) comes back without a visit to every computer, a quiet
agent asks the server about its enrollment again after an hour, then less and
less often, at most once a day, and returns to work if the server knows it.
Running the install command with a new token brings the same computer back
under its old install id.

## Who can make the agent run code

The agent runs what the server tells it to, as root or SYSTEM. So the question
is who can tell the server.

- **[Administrators](../manage/users-and-roles.md)** can send a script as a command (`run_script`), create and
  change policies (which may contain scripts), save scripts to the library,
  and send `unenroll`. The other commands that are for administrators only,
  `raw`, `install_app` and `wipe`, are not ones the agent on a computer accepts.
- **Operators** can run a script from the library on devices, so they run
  text an administrator wrote, and can send `refresh`, `restart`, `shutdown`,
  `lock` and `message`. They cannot send their own script text.
- **Viewers** cannot send anything.
- API tokens and the MCP endpoint carry one of these roles and are bound by
  the same rules.

Anyone who controls the server, or can act as an administrator on it,
controls every enrolled computer. Protect administrator accounts and API
tokens accordingly. The audit log records who submitted a command operation or ran a saved script.
The command history records individual device results.

### Limits on scripts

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
| `POST /agent/v1/checkin` | reports in, commands and policies out; with `reports_only` nothing comes out |
| `GET /agent/v1/status` | are these credentials still valid? Hands out no work |
| `POST /agent/v1/leave` | the agent is being uninstalled |
| `GET /agent/v1/download/{os}/{arch}` | the agent program (`linux`, `darwin`, `windows`; `amd64`, `arm64`) |
| `GET /agent/v1/download/{os}/{arch}/sha256` | its SHA-256, in `sha256sum` format |
| `GET /agent/install.sh`, `GET /agent/install.ps1` | the installers, with this server's address filled in |
| `GET /agent/android.apk` | the Android agent, for QR provisioning ([Android with the Forest agent](android-agent.md)) |

Every request but enroll and the downloads carries `Authorization: Bearer
<secret>` and `X-Forest-Install: <install id>`. The server stores only a hash
of the secret.

| Answer | Meaning |
| --- | --- |
| `401` with the code `unenrolled` | the server positively does not know this install id, or the secret does not match |
| `400 bad_request` | the request carried no credentials |
| `503 unavailable` | anything else, a storage failure included; the agent retries (`Retry-After: 30`) |
| `409 already_enrolled` | see "Enrolling" |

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

**Android.** The [Android agent](android-agent.md) enrolls with platform `android` and uses the
same requests. Its check-in answers also carry `apps`, the complete list of
library apps the device should have (package, version code, download URL,
SHA-256), sent together with the policies whenever the policy hash changes;
the hash covers both. Its check-ins carry `apps` reports: `installing`,
`installed` or `failed` with a reason, per app and version.

**Checking in.** A check-in carries whatever is ready: facts, the software
list, command results, policy results, and the hash of the policy set the
agent holds. The answer carries queued commands and, only when that hash
differs from what the server wants, the complete policy set. An empty set
means "remove everything". The agent asks the server to hold the request open
(`wait_seconds`, at most 50) until there is work, so commands arrive within a
second or two without the agent polling fast. Results are sent in a separate
short check-in as soon as they are ready.

Reports stay queued in the agent until the server has answered that it stored
them, and are sent again until then. The server stores a result it has seen
before without applying it twice. The queue is in memory: reports that were
not yet stored are lost when the agent stops, apart from the last ones, which
a stopping agent sends in a check-in marked `reports_only`. Such a check-in
hands out no commands and no policies, so a stopping agent never takes work it
will not do.

The server hands over a command only when it fits. An answer is at most 8 MB
and at most 20 commands; one command may take 4 MB, and one computer's
policies 3 MB together. A command that is too large is failed on the server
with a message that says so, instead of being sent and lost, and a policy that
does not fit is reported as not sent.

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

A command is delivered once. If the agent is stopped while running it (the
service is stopped, the computer shuts down), it stops the script and reports
the command as failed, saying that the agent was stopped. If the agent dies
without a chance to report (a crash, a power cut), the command stays "sent"
on the server until its expiry time. It then becomes "Expired" with an
explanation. A result that arrives after that is still recorded.

## If something goes wrong

Run the `status` command above first: "Last problem" and "Server says" name
most causes. Then look at the log. These are messages the installer and the
agent print:

| Message | What to do |
| --- | --- |
| `this needs root. Run the same command with sudo in front of sh` | Run the whole command as shown on the enrollment page, with `sudo`. |
| `this needs an elevated prompt.` | Right-click Start, choose "Terminal (Admin)" and run the command again. |
| `could not download the agent from ...` | Check that the computer can open the server address, and that **Setup** shows a build for its system and processor under "Agent downloads". |
| `the download is damaged (its checksum does not match the server's)` | Run the command again. If it repeats, look for a proxy that changes downloads. |
| `the downloaded agent does not run on this computer` | The computer probably forbids running programs from temporary folders. Set `TMPDIR` to a folder that allows it and run the command again. |
| `there is no Forest agent for ... processors` | Only x86-64 and 64-bit ARM are supported. |
| `an enrollment token is needed.` | Copy the full command from a working [enrollment link](enrollment-links.md). |
| `this enrollment link is no longer valid` | The link expired, was revoked or is used up. Create a new one. |
| `this computer is enrolled with ... Run forest-agent uninstall first` | The computer belongs to another server address. Uninstall the agent, then install it from the new server. |
| `... can be changed by users other than root` | Correct the owner and permissions with the command in the message, then install again. |
| `... already exists and is not restricted to SYSTEM and Administrators` | Look at what is in that folder, delete or rename it as an administrator, and install again. |
| `this system has neither systemd nor OpenRC` | The agent is enrolled but does not start by itself. Start `/opt/forest-agent/forest-agent run --service` from your init system. |

## Limits worth knowing

- The agent trusts the server it enrolled with, completely, and identifies it
  by its HTTPS certificate. There is no second signature on commands or on
  the agent program.
- The agent does not update itself. Updating is running the installer again.
  On Linux and macOS a script sent through Forest can do that: the installer
  notices it was started by the agent and steps out of the script's process
  group, so it is not stopped together with the service it restarts. The
  script command itself is then reported as stopped with the agent, which is
  expected. This has not been run against a real systemd or launchd service
  yet. On Windows the installer refuses to run from an agent script, because
  it has to stop the service that is running it; start it from outside the
  agent, for example with a scheduled task.
- Windows: the inventory needs PowerShell 5.1 or later, which every supported
  Windows has.
- macOS: the installer does not ask for Full Disk Access and the agent does
  not need it for anything listed here.
- Linux distributions differ a lot. The agent uses the standard tool where
  there is one and reports "unknown" where there is not.

## What has been run, and what has not

- macOS: the agent's tests run on a Mac, with the system's commands replaced
  by recorded answers where they would change the computer. The agent has not
  been installed as a LaunchDaemon, and no setting on a real Mac has been
  changed by it. Installing library apps (`installer`, `hdiutil`, `ditto`)
  is tested end to end with a real server and recorded command output only;
  no app has been installed on a real Mac by it.
- Linux: the installer, enrollment, inventory, the dpkg software list,
  scripts, policy scripts and unenroll ran for real on Debian without an init
  system. On Debian 12 with systemd, in a container: the installer with a
  temporary folder that forbids running programs, the systemd service
  (started, restarted by systemd after being killed, upgraded by running the
  installer again, removed by unenroll), a script command, and a firewall
  policy that turned ufw on with the SSH port kept open. Never run for real:
  the OpenRC service, firewalld, the file the agent writes for apt's
  automatic updates (the test computer already had them on), dnf,
  screen-lock enforcement, and rpm and the other package managers. Those are
  covered by tests against recorded command output only.
- Windows: the code is compiled and its tests run against recorded output;
  the PowerShell it generates was run with PowerShell 7 on another system.
  Nothing has run on Windows itself, with Windows PowerShell 5.1 or as a
  service.
