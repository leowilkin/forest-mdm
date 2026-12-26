---
title: Windows PCs
description: Turn on Windows management, enroll a PC through Settings, and add the Forest agent for scripts and software.
sidebar:
  order: 7
  label: Windows
---

Forest can use the management client built into Windows, the Forest agent, or
both. This page covers both.

| | Built-in management | Forest agent |
| --- | --- | --- |
| Works on | Windows 10 and 11 Pro, Enterprise and Education | The same, and Home |
| Password rules, BitLocker | Enforces | Checks only |
| Restrictions, Wi-Fi, custom settings | Yes | No |
| Wipe | Yes | No |
| Lock, shut down, messages, scripts | No | Yes |
| Installed software | No | Yes |
| Contact | On a schedule | Uses long polling, so it can pick up commands without waiting for a native check-in |

Neither installs library apps on Windows; use a [script](../manage/scripts.md)
through the agent. No Microsoft tenant is needed.

## Turn on Windows management

You need the administrator role and a domain you control.

1. Give Forest a public [HTTPS address](../self-hosting/https-and-proxies.md)
   without a path, with a certificate the PCs trust.
2. If a proxy stands in front of Forest, forward `/EnrollmentServer/` and
   `/ManagementServer/` without a sign-in page or a client certificate
   requirement. Keep `Content-Length` on responses, and keep request bodies out
   of the proxy's logs.
3. Open **Setup**, "Windows PCs", "Enable Windows enrollment" and fill in:

   | Field | Meaning |
   | --- | --- |
   | Enrollment domain | The part after `@` that people type when they enroll, for example `example.test`. |
   | Minutes between check-ins (1 to 1440) | How often PCs contact Forest. 60 unless you change it. |
   | Allow new Windows enrollments | Turn it on. Turning it off later keeps existing PCs managed. |

4. Select **Save Windows settings**.
5. Optional: create a CNAME record from `enterpriseenrollment.example.test`,
   with your domain, to your Forest host name. The server has to answer for both
   names with a trusted certificate. Without it, people type the server address
   once.

## Enroll a PC

You need an [enrollment link](enrollment-links.md) and an administrator account
on the PC. If another organization manages the PC, get its approval and
disconnect it first.

1. Open the link on the PC, choose "Windows PCs" and copy the "Enrollment
   password".
2. In Edge, select **Open Windows enrollment**. In another browser, open
   **Settings > Accounts > Access work or school > Enroll only in device
   management**.
3. Enter the "Email address" from the page, such as `pc@example.test`. Any
   address at the enrollment domain works; no mail is sent.
4. If Windows asks for a server, paste "Server address if asked".
5. Paste the enrollment password and select **Next**.

:::caution[Never enter your Windows password]
The password asked for here is the one on the enrollment page. Check that the
server address is your organization's.
:::

**Check:** the account is listed under **Access work or school**, and the PC
appears under **Devices**.

## When a PC contacts Forest

The PC checks in after enrollment, at sign-in and on the schedule you set.
Forest cannot wake it up, so a command waits until then. To check in now, open
**Access work or school**, select the account, then **Info > Sync**.

A check-in delivers up to 10 commands. Inventory is read at most every six
hours, or when you send **Refresh inventory**.

## What policies do on Windows

When several policies set the same thing, the one with the highest priority
wins. Removing a policy removes its settings where Windows allows it.

| Setting | On Windows |
| --- | --- |
| `passcode`, `screen_lock` | Follow Windows' own complexity rules. `grace_seconds` is not used. Too many failed sign-ins can start BitLocker recovery. |
| `disk_encryption` | Requires device encryption. Forest does not store recovery keys. Removing the policy leaves disks encrypted. |
| `firewall` | Applies to all three network profiles. It stays as it is when the policy is removed. |
| `os_updates.min_version` | Forest compares the version and reports it; it does not install that version. |
| `wifi` | Open, WPA2 Personal and WPA3 Personal. Use a custom profile for enterprise sign-in. |
| `restrictions.app_store` | Needs Enterprise or Education. |
| `restrictions.unknown_sources` | Covers sideloaded packaged apps, not ordinary installers. |
| `restrictions.add_accounts` | Covers email and Microsoft accounts. |
| `restrictions.usb_storage` | Also covers SD cards. |
| `restrictions.voice_assistant` | Covers Cortana only. |
| `restrictions.cloud_backup` | Controls Windows Backup on versions that support it. |
| `custom.windows_csp` | Your own settings by their configuration service provider (CSP) path. |

The settings are explained in [Policy settings](../manage/policy-settings.md).

## Commands

Built-in management runs **Refresh inventory**, **Restart**, **Wipe**,
**Unenroll** and **Send a native command**. "Succeeded" for a restart or a wipe
means that Windows accepted the request, not that it has finished.

A native command takes one XML command in `syncml`. Forest gives it its ID:

```json
{
  "syncml": "<Get><Item><Target><LocURI>./DevInfo/Mod</LocURI></Target></Item></Get>"
}
```

## Add the Forest agent

Use this for scripts and software, or as the only channel on Windows Home. It
needs an x86-64 or ARM64 PC.

1. On the PC, open an enrollment link and choose "Install the Forest agent". If
   the PC is already in Forest, use a
   [link made for that device](enrollment-links.md#connect-another-channel-to-a-device).
2. Right-click **Start** and choose **Terminal (Admin)**.
3. Paste the command from the page. It looks like this:

   ```text
   $env:FOREST_TOKEN='TOKEN'; irm https://forest.example.test/agent/install.ps1 | iex
   ```

**Check:** the device page shows "Forest agent" under **Overview**,
"Management". Details are in the [agent reference](agent.md).

The agent's Windows code has not been run on a real Windows PC by the project
yet; its tests use recorded output. Try it on one PC first.

## Certificates

Each PC gets a device certificate for one year, and Forest does not renew it.
Forest identifies the PC in another way and does not check the expiry, but
Windows may ask for a new enrollment.

## If something goes wrong

| Message | What to do |
| --- | --- |
| "enter a domain such as example.test without an address or protocol" | Enter only the domain: no `https://` and no `@`. |
| "choose 1 to 1440 minutes" | Enter a number in that range. |
| "Use an address at the configured enrollment domain." | The part after `@` must be your enrollment domain. |
| "Check the enrollment address and copy a valid Forest enrollment password." | Copy the password again. If the link has expired, create a new one. |
| "Start enrollment again with a valid device ID and signed RSA request." | Close the Windows enrollment window and start again. |
| Windows cannot find the server | Enter the server address by hand, and check the DNS record and its certificate. |
| "Windows returned SyncML status ... for ..." | Windows refused that setting or command. Check that its edition and version support it. |
| "Windows did not confirm this command before the session ended. Check the PC before retrying." | It may have run. Look at the PC before you send it again. |
| "Windows did not return inventory. Try another refresh." | Send **Refresh inventory** again. |

## Next steps

- [Write a policy](../manage/policies.md)
- [Remove a PC](removing-devices.md#windows-pcs)
