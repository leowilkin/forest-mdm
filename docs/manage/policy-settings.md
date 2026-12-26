---
title: Policy settings reference
description: Every policy setting, its name in the API, and what each platform enforces, only checks or ignores.
sidebar:
  order: 5
---

This page lists every setting of a policy. The first table shows where each one
works. The sections after it explain the fields and the limits on each platform.

The policy editor shows the same support information under each setting, for the
channels you have set up. Over the API, `policies.capabilities` returns it.

## Where each setting works

- **Yes**: the channel can enforce the setting. The device may still need a
  supported edition, mode or OS version.
- **Checks**: Forest looks, reports whether the device matches, and changes nothing.
- **Partly**: see the section for that setting.
- **No**: left out for that device. The policy's status does not mention it.

### Through the platform's own management

| Setting | iPhone, iPad (Apple MDM) | Mac (Apple MDM) | Apple TV (Apple MDM) | Windows MDM | Android management (Google) |
|---|---|---|---|---|---|
| `passcode` | Yes | Yes | No | Yes | Yes |
| `disk_encryption` | No | Yes | No | Yes | Checks |
| `firewall` | No | Yes | No | Yes | No |
| `screen_lock` | Yes | Yes | No | Yes | Yes |
| `os_updates` | Partly | Partly | Partly | Yes | Partly |
| `restrictions` | [See below](#restrictions) | [See below](#restrictions) | Camera only | [See below](#restrictions) | [See below](#restrictions) |
| `wifi` | Yes | Yes | Yes | Yes | Yes |
| `apps` | Library apps | Library packages | No | No | Yes |
| `kiosk` | One app, supervised | No | One app, supervised | No | Yes |
| `scripts` | No | No | No | No | No |
| `custom` | Apple profiles | Apple profiles | Apple profiles | CSP settings | Android policy JSON |

### Through the Forest agent

| Setting | Linux | macOS | Windows | Android (Forest agent) |
|---|---|---|---|---|
| `passcode` | Checks, in part | No | Checks | Yes |
| `disk_encryption` | Checks | Checks | Checks | No |
| `firewall` | Partly | Yes | Yes | No |
| `screen_lock` | On GNOME | Checks | Yes | Yes |
| `os_updates` | With apt or dnf | Yes | Yes | Automatic install only |
| `restrictions` | No | No | No | [See below](#restrictions) |
| `wifi` | No | No | No | No |
| `apps` | No | Library packages and disk images | No | Library apps |
| `kiosk` | No | No | No | Yes |
| `scripts` | Yes | Yes | Yes | No |
| `custom` | No | No | No | No |

The oldest OS version allowed (`os_updates.min_version`) is compared by the server
with what the device reports, on every platform.

## Passcode

API name: `passcode`.

| In the console | Field | Meaning |
|---|---|---|
| **A passcode is required** | `required` | The device must have a passcode or password |
| **Shortest length** | `min_length` | 0 to 64 characters; 0 sets no minimum |
| **Must mix letters and numbers** | `require_alphanumeric` | Letters and digits |
| **Must include a symbol** | `require_complex` | At least one symbol |
| **Must change every (days)** | `max_age_days` | The passcode expires after this many days |
| **Wrong attempts allowed** | `max_failed_attempts` | What happens at the limit depends on the platform |
| **Remember previous passcodes** | `history` | This many old passcodes cannot be used again |

:::danger[Wrong attempts can erase a device]
On iPhone, iPad and fully managed Android, this can erase the device. Android
Enterprise can instead erase the work profile. Leave the field empty to avoid
setting a wipe threshold.
:::

- **Windows MDM** applies the extra DeviceLock password rules only when
  **A passcode is required** is selected. **Must include a symbol** maps to a
  requirement for three character categories.
- **Android**: with `require_complex` Forest asks for a complex passcode with
  a symbol. On the Forest agent, select **A passcode is required** to apply
  the extra rules. The Forest agent for Android reports `the device's screen lock does not
  meet the rules yet; the person using it is asked to set a new one` until the
  person has chosen one.
- **Linux agent** checks for local accounts without a password, the minimum length
  in `pwquality.conf` and the maximum age in `login.defs`. It does not check the
  other rules.
- **Windows agent** compares the local security policy and changes nothing.
- **macOS agent** does not support the setting. Use Apple MDM.

## Disk encryption

API name: `disk_encryption`.

| In the console | Field | Meaning |
|---|---|---|
| **The disk must be encrypted** | `required` | Turn on encryption, or check that it is on |
| **Keep a recovery key in Forest** | `escrow_key` | Has no effect: no channel sends recovery keys to Forest today |

- **Mac (Apple MDM)** turns on FileVault when the person next signs in and shows
  them the recovery key. Ask them to store it safely, because Forest does not have
  it.
- **Windows MDM** requires BitLocker device encryption. Forest does not receive the
  recovery key.
- **Android management** checks that storage is encrypted.
- **The agent** checks LUKS, FileVault or BitLocker.

Removing the policy does not decrypt a disk.

## Firewall

API name: `firewall`.

| In the console | Field | Meaning |
|---|---|---|
| **The firewall must be On** | `enabled` | Turn the firewall on |
| **Block all incoming connections** | `block_incoming` | Refuse incoming connections |
| **Stealth mode** | `stealth_mode` | Do not answer probes such as ping |

:::caution
On a Mac, **Block all incoming connections** also blocks remote login (SSH) and
screen sharing.
:::

- **Linux agent** turns on `ufw` or `firewalld` only when it can prove that SSH stays
  reachable. Otherwise it leaves the firewall off and reports `the firewall is off
  and the agent did not turn it on, because ...`. With only nftables or iptables it
  checks. `block_incoming` is only checked.
- **Windows agent** turns on Windows Defender Firewall for every network profile.
  With `block_incoming`, existing allow rules keep working.
- **Windows MDM** sets all three profiles. With `block_incoming`, allow rules are
  overridden too.
- `stealth_mode` works through Apple MDM on a Mac, Windows MDM, and the macOS agent.
- The agent never turns off a firewall because a policy says off or is removed.

## Screen lock

API name: `screen_lock`.

| In the console | Field | Meaning |
|---|---|---|
| **Lock after (idle minutes)** | `max_idle_minutes` | Lock after this much inactivity |
| **Ask for the passcode after (seconds)** | `grace_seconds` | Time after locking in which no passcode is needed |

- **iPhone and iPad**: at most 15 minutes; a higher number is treated as 15. The
  grace time is rounded down to whole minutes. The setting also makes a passcode
  required.
- **Mac (Apple MDM)** sets the screen saver delay and asks for the password. The
  **macOS agent** only checks.
- **Windows**: the grace time is not used. Through the agent, the limit takes effect
  after the next restart. With Windows MDM, a passcode section in the same policy
  controls whether the password requirement is enabled.
- **Android**: the grace time is not used; the device asks as soon as it locks.
- **Linux**: enforced on GNOME. A computer without a desktop passes. Other desktops
  are reported as not meeting the policy.

## OS updates

API name: `os_updates`.

| In the console | Field | Meaning |
|---|---|---|
| **Download and install OS updates automatically** | `auto_install` | Let the device update itself |
| **Hold new updates back for (days)** | `defer_days` | Hide new updates for this long |
| **Must be installed within (days)** | `deadline_days` | Force the update after this long |
| **Oldest OS version allowed** | `min_version` | A version for each platform. An older device is not compliant |

`min_version` does not install anything. Over the API it is an object, such as
`{"macos": "15.0", "windows": "10.0.22631"}`.

| Platform | `auto_install` | `defer_days` | `deadline_days` |
|---|---|---|---|
| iPhone, iPad, Apple TV | Fails the policy | Up to 90, supervised devices, before OS 27 | Fails the policy |
| Mac (Apple MDM) | Can enable or disable before macOS 27. Enabling on 27 or later fails | Up to 90, before macOS 27 | Fails the policy |
| Windows MDM | Yes | Yes | Yes |
| Android management | Yes, when no deferral is set | Always a fixed 30 days | Not available |
| Agent on Linux | apt (with `unattended-upgrades`) and dnf (with `dnf-automatic`) | Ignored | Ignored |
| Agent on macOS and Windows | Yes | Ignored | Ignored |
| Agent on Android | Yes | Ignored | Ignored |

On Android managed through Google, Forest also sets a minimum API level in the
Android policy when it can map the requested OS version to a known API level.

Messages you may see on Apple devices:

| Message | What to do |
|---|---|
| `automatic mobile installs and deadlines need declarative management` | Remove the deadline. On iPhone, iPad and Apple TV, turn automatic installation off too |
| `OS 27 requires declarative update settings` | Forest cannot set this on OS 27 or later. Use a separate policy for those devices without it |
| `update deferral needs a Mac or supervised device and at most 90 days` | Use at most 90 days, and supervise iPhones and iPads |

## Restrictions

API name: `restrictions`. Each one has three positions: **Not managed** (leave the
field out), **Allow** (`true`) or **Block** (`false`).

| In the console | Field | iPhone, iPad | Mac (Apple MDM) | Windows MDM | Android management | Android agent |
|---|---|---|---|---|---|---|
| **Camera** | `camera` | Yes | Yes | Yes | Yes | Yes |
| **Screenshots** | `screenshots` | Yes | Yes | Yes | Yes | Yes |
| **App store** | `app_store` | Supervised | Yes | Enterprise, Education | Yes | No |
| **Apps from outside the store** | `unknown_sources` | Supervised | Yes | Yes | Yes | Yes |
| **USB storage** | `usb_storage` | Supervised | No | Yes | Yes | Yes |
| **Bluetooth** | `bluetooth` | No | No | Yes | Yes | Yes |
| **AirDrop** | `airdrop` | Supervised | Yes | No | No | No |
| **Cloud backup** | `cloud_backup` | Yes | No | Yes | Yes | No |
| **Factory reset** | `factory_reset` | Supervised | Yes | Yes | Yes | Yes |
| **Adding accounts** | `add_accounts` | Supervised | Yes | Yes | Yes | Yes |
| **Developer options** | `developer_options` | No | No | Yes | Yes | Yes |
| **Tethering** | `tethering` | No | No | Yes | Yes | Yes |
| **Voice assistant** | `voice_assistant` | Yes | Yes | Cortana only | No | No |
| **Removing management** | `remove_management` | No | No | Yes | No | No |

On Apple TV only **Camera** is supported. The agent on Linux, macOS and Windows
supports none of them.

*Supervised* means the policy fails on other iPhones and iPads with `supervise this
device before assigning these restrictions`. This happens whether you choose Allow
or Block. Keep those restrictions in a policy for a group with the rule
**Supervised only**.

Details that may surprise you:

- **App store** blocked on a Mac leaves only software updates in the App Store. On
  Android managed through Google, people see only the apps the policy lists.
- **Apps from outside the store** on a Mac: *Block* allows App Store apps only, so
  apps from identified developers are refused as well. *Allow* turns Gatekeeper's
  check off. Leave it at **Not managed** to keep the normal macOS behavior.
- **USB storage** also covers SD cards on Windows and Android managed through
  Google. With the Android agent it controls USB file transfer.
- **Adding accounts** on Windows covers other mail accounts and Microsoft accounts.

## Wi-Fi

API name: `wifi`, a list of networks.

| In the console | Field | Meaning |
|---|---|---|
| **Network name (SSID)** | `ssid` | Exactly as the access point sends it |
| **Security** | `security` | `none`, `wpa2`, `wpa3` or `wpa2_enterprise` |
| **Password** | `password` | Write-only. Reading the policy returns `password_set` instead |
| **Join automatically** | `auto_join` | Connect whenever the network is in range |
| **Hidden network** | `hidden` | The network does not announce its name |

**WPA2 Enterprise** can be selected and saved, but no channel can apply it. On Apple
devices and Windows the policy fails; on Android the network is skipped with a
note. Use a configuration profile, a CSP setting or the Android policy under
[Advanced](#advanced) instead.

| Message | What to do |
|---|---|
| `enter an SSID and use none, WPA2 or WPA3, or supply a custom Wi-Fi profile` | Choose another security type, or add a profile |
| `provide the Wi-Fi password` | Enter the password again and save |
| `use a Wi-Fi network name of 1 to 32 bytes` | Correct the name |

## Apps

API name: `apps`.

| In the console | Field | Meaning |
|---|---|---|
| **Keep these installed** | `required` | Install these apps |
| **Never allow these** | `blocked` | Block these apps |

An app under **Keep these installed** is either **From the app library**, with the
version **Newest** or one version, or **By identifier**.

| Field | Meaning |
|---|---|
| `app_id` | The ID of an app in the [library](apps.md) |
| `version_id` | One version of it. Leave it out to follow the newest |
| `platform`, `id`, `name` | For an app by identifier: the platform, its package name or bundle identifier, and a label |
| `url` | **Installer address**. No channel uses it for a policy today; Android ignores it with a note |

| Channel | From the library | By identifier | Blocked apps |
|---|---|---|---|
| Android management | Yes, on fully managed devices with the [companion app](apps.md#android-enterprise-devices) | Installed from Google Play | Yes |
| Apple MDM | Yes | Ignored, without a message | Ignored, without a message |
| macOS agent | Yes | The policy fails: `the agent installs only apps from the Forest app library` | The policy fails: `blocking apps: the agent cannot block apps on a Mac` |
| Android agent | Yes | Not installed | Ignored, without a message |

In short: blocking an app works only on Android devices managed through Google.

## Kiosk mode

API name: `kiosk`.

| In the console | Field | Meaning |
|---|---|---|
| **Kiosk mode is on** | `enabled` | Limit the device to the apps below |
| **Apps people can use** | `apps` | At least one app, from the library or by identifier |

- **iPhone, iPad and Apple TV**: exactly one app, on a supervised device. Otherwise
  the policy fails with `select one installed app and supervise this device for
  kiosk mode`.
- **Android agent**: one app fills the screen; several are shown as a list with a
  home button. An app named by package name must already be on the device.
- **Android management**: one app is pinned; several are offered from a restricted
  home screen. If another policy blocks a kiosk app, the kiosk is not applied and
  the detail says so.
- Mac, Windows and Linux have no kiosk mode in Forest.

Test a kiosk on one device before you assign it to a group.

## Scripts

API name: `scripts`. Runs through the Forest agent on Linux, macOS and Windows.

| In the console | Field | Meaning |
|---|---|---|
| **Name** | `name` | Shown in the result |
| **Interpreter** | `interpreter` | Console choices are `sh`, `bash`, `zsh`, `powershell` and `python`. The API also accepts `cmd` on Windows. The default uses PowerShell on Windows and the script’s interpreter line or `sh` on Linux and macOS |
| **Script** | `run` | The text to run, as root or SYSTEM |
| **Run on** | `platforms` | macOS, Windows or Linux |
| **Run again every (minutes)** | `interval_minutes` | Empty runs it once |

- Without an interval, a script runs once for each version of its text and
  interpreter. If it
  fails, it is tried again an hour later, three times in all.
- With an interval, it runs again each time whether it succeeded or not.
- A script may run for 10 minutes.
- Removing the policy does not undo what a script did.

The text is visible to administrators only. To run something once on chosen devices,
use a [saved script](scripts.md) instead.

## Advanced

API name: `custom`. These settings are passed on as you wrote them, for things Forest
has no setting for. Only administrators can read them back.

| In the console | Field | Works on |
|---|---|---|
| **Apple configuration profiles** | `apple_mobileconfig` | Apple devices, through Apple MDM |
| **Apple declarations** | `apple_declarations` | Nothing yet. They are saved but not sent |
| **Windows CSP settings** | `windows_csp` | Windows, through Windows MDM |
| **Android Management API policy** | `android_policy` | Android, through Google |

- An Apple profile must be complete XML with payloads. If not, the policy fails with
  `provide a complete XML configuration profile with payloads`. Use **Paste a
  profile** or **Choose a .mobileconfig file**.
- A Windows CSP setting has an **OMA-URI** (`loc_uri`) that starts with `./`, a
  **Type** (`format`: `chr`, `int`, `bool`, `b64` or `xml`) and a **Value**
  (`data`).
- Android JSON can override generated fields from the same policy. Fields that
  a higher-priority policy already won are retained. Forest handles apps and
  Wi-Fi networks by entry and ignores top-level `name` and `version`.

## Next

- [Create a policy](policies.md)
- [Compare the platforms](../platforms/overview.md)
