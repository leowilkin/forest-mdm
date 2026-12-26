---
title: Enroll a Linux computer
description: Install the Forest agent on Linux, check that it runs, and see what it can manage.
sidebar:
  order: 10
  label: Linux
---

Linux has no built-in management, so Forest uses its [agent](agent.md). You need
an [enrollment link](enrollment-links.md), a computer with an x86-64 or 64-bit
ARM processor, and root access (`sudo`).

## Install

1. Open the enrollment link and choose "Install the Forest agent".
2. Run the command from the page in a terminal. It looks like this:

   ```sh
   curl -fsSL https://forest.example.test/agent/install.sh | sudo sh -s -- TOKEN
   ```

   Without `curl`:

   ```sh
   wget -qO- https://forest.example.test/agent/install.sh | sudo sh -s -- TOKEN
   ```

3. Check it:

   ```sh
   sudo /opt/forest-agent/forest-agent status
   ```

**Check:** the computer appears under **Devices**. Send **Refresh inventory** to
see it answer.

The installer sets up a service on systems with systemd or OpenRC. On others it
enrolls the computer, but you have to start the agent as root yourself:
`sudo /opt/forest-agent/forest-agent run --service`. Start it before testing
**Refresh inventory**.

## What Forest manages on Linux

| Setting | What happens |
| --- | --- |
| `scripts` | Run as root. |
| `firewall` | Turned on with ufw or firewalld, but only when the agent can prove that SSH stays reachable. Otherwise it is only checked. |
| `os_updates.auto_install` | Turned on where `unattended-upgrades` (apt) or `dnf-automatic` (dnf) is installed. The agent does not install them. |
| `screen_lock` | Set on GNOME. Reported as not met on other desktops. |
| `disk_encryption` | Checked (LUKS). Encrypt the disk when you install the system. |
| `passcode` | Checked in part: empty passwords, minimum length and maximum age. |

Everything else in a policy is left alone. The exact behavior is in
[the details that matter](agent.md#the-details-that-matter).

Commands: **Refresh inventory**, **Lock**, **Restart**, **Shut down**, **Send a
message**, **Run a script** and **Unenroll**. Lock works for graphical sessions
on systems with systemd-logind; text consoles and SSH sessions do not lock.
Forest cannot erase a Linux computer or install library apps on it. Use a
[script](../manage/scripts.md) to install packages.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| "this needs root. Run the same command with sudo in front of sh" | Copy the whole command again, with `sudo`. |
| "the downloaded agent does not run on this computer" | Temporary folders probably forbid running programs. Set `TMPDIR` to a folder that allows it. |
| "this computer has no systemd-logind" | Lock is not available on this computer. |
| The firewall policy is not met | The policy's status says what the agent could not confirm. Turn the firewall on yourself after you check that SSH is allowed. |

More messages are in the [agent reference](agent.md#if-something-goes-wrong).

## Next steps

- [Run a script](../manage/scripts.md)
- [Update the agent](agent.md#update)
- [Remove the agent](removing-devices.md#computers-with-the-forest-agent)
