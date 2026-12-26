---
title: Enroll a Mac
description: Connect a Mac through Apple management, the Forest agent, or both.
sidebar:
  order: 5
  label: Macs
---

This page is for administrators and for the person sitting at the Mac. You need
an [enrollment link](enrollment-links.md) and an administrator password for the
Mac.

## Choose Apple management, the agent, or both

| | Apple management | Forest agent |
| --- | --- | --- |
| Needs | HTTPS and a [push certificate](apple-push-certificate.md) | Only the server address |
| Wipe, and lock with a PIN | Yes | No |
| Password rules, Wi-Fi, restrictions, custom profiles | Yes | No |
| FileVault and screen lock | Turns them on | Checks only |
| Scripts and messages | No | Yes |
| Library apps | Signed packages that install an app in Applications | Packages and disk images |

Use both for full management. On a Mac with both, commands go through Apple
management when it supports them, scripts go through the agent, and the agent
installs all library apps.

Enroll the first channel with an ordinary link and add the second from the
device page, so you do not get two records.

## Enroll with Apple management

If the Mac is managed by another MDM, remove that first.

1. On the Mac, open the enrollment link and choose "Apple management for Mac".
2. Select **Download enrollment profile**. Install it within 30 minutes. Each
   Mac needs its own download.
3. Open `forest.mobileconfig` in Downloads.
4. Open **System Settings > General > Device Management**. Under "Downloaded",
   double-click the Forest profile.
5. Select **Continue**, then **Install** or **Enroll**, and enter an
   administrator password.

The profile is not signed, so macOS can show it as unsigned. Only continue if
you downloaded it from your own organization's Forest address.

**Check:** the Forest profile is listed in Device Management on the Mac, and the
Mac appears under **Devices**.

## Install the Forest agent

The agent works on Macs with Apple silicon and Intel processors.

1. On the Mac, open the enrollment link and choose "Install the Forest agent".
   If the Mac is already in Forest, use a
   [link made for that device](enrollment-links.md#connect-another-channel-to-a-device).
2. Open Terminal, paste the command from the page and enter an administrator
   password. It looks like this:

   ```sh
   curl -fsSL https://forest.example.test/agent/install.sh | sudo sh -s -- TOKEN
   ```

3. Check it:

   ```sh
   sudo /Library/PrivilegedHelperTools/forest-agent status
   ```

**Check:** the device page shows "Forest agent" under **Overview**,
"Management".

What the agent does, collects and stores is in the
[agent reference](agent.md).

## Things to know about managed Macs

- **PINs.** Lock and Wipe through Apple management create a six-digit PIN. Read
  it in the command's result before you hand the Mac to anyone.
- **Locking with only the agent** works only when the Mac asks for its password
  as soon as the display turns off. Otherwise the command fails and says so.
- **FileVault** turns on when the user next signs in. The recovery key is shown
  to them; Forest does not keep a copy. Tell them to store it safely.
- **Firewall "block all"** also blocks Remote Login and screen sharing.
- **A Mac's user can remove** a profile they installed by hand.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| "Use a current enrollment link." | The link does not work any more. Create a new one. |
| An error about the certificate while installing | The download is older than 30 minutes or was used before. Download the profile again. |
| "Too many profiles are waiting for installation. Install a recent download or try again in 30 minutes." | The link has many unused downloads. Install one of them or wait. |
| "This device is already managed. Remove the old enrollment before installing a new profile." | [Remove the old management](removing-devices.md#apple-devices). If the Mac was erased, an administrator deletes its old record first. |
| The Mac appears but commands stay "Sent to device" | Check that the push certificate is valid and the Mac's network can reach Apple's push services. |
| A problem with the agent | See [the agent's messages](agent.md#if-something-goes-wrong). |

## Next steps

- [Deploy apps](../manage/apps.md)
- [Run a script](../manage/scripts.md)
- [Remove a Mac](removing-devices.md#apple-devices)
