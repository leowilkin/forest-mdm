---
title: Platforms and enrollment
description: See what Forest can do on each kind of device and choose how to connect it.
sidebar:
  order: 1
  label: Overview
---

Forest manages devices through **channels**. A channel is one way of talking to
a device: the management built into its operating system, or an agent Forest
installs. Use this page to choose a channel for each kind of device and to see
what it can and cannot do.

## Choose how to connect

| Device | Channel to use | What you need first | Steps |
| --- | --- | --- | --- |
| Mac | "Apple devices" and "Forest agent", ideally both | HTTPS and an Apple push certificate for Apple management; only the server address for the agent | [Enroll a Mac](macos.md) |
| iPhone, iPad | "Apple devices" | HTTPS and an Apple push certificate | [Enroll an iPhone or iPad](iphone-and-ipad.md) |
| Apple TV | "Apple devices" | The same, plus a way to install the profile, such as Apple Configurator | [Apple devices](apple.md#apple-tv) |
| Windows 10 or 11 Pro, Enterprise, Education | "Windows PCs" and "Forest agent", ideally both | HTTPS and an enrollment domain for Windows management | [Windows](windows.md) |
| Windows Home | "Forest agent" | The server address | [Windows](windows.md#add-the-forest-agent) |
| Linux | "Forest agent" | The server address | [Linux](linux.md) |
| Android with Google services | "Android phones and tablets" | HTTPS for signup, a Google Cloud project and an Android Enterprise | [Android Enterprise](android.md) |
| Android without Google services | "Forest agent" | HTTPS and an Android agent build on the server | [Android with the Forest agent](android-agent.md) |

Every platform is enrolled with the same kind of
[enrollment link](enrollment-links.md). A link offers a method only when its
channel is ready; the **Setup** page shows which ones are.

An address such as `http://localhost:8080` works for testing the agent on a
computer. Apple and Windows MDM need a trusted
[HTTPS address](../self-hosting/https-and-proxies.md) reachable by the device.
Android Enterprise signup needs HTTPS reachable by your browser. Library app
downloads need HTTPS reachable by the device.

## Use more than one channel on a device

A device can be connected through several channels, but only once through each.
This is useful on Macs and Windows PCs:

- Native management erases the computer and applies settings the system
  accepts only from management.
- The agent runs scripts, shows messages and reports details that native
  management does not.

When you send a command, Forest uses native management if it supports the
command and the agent otherwise. Scripts always prefer the agent. Through the
API you can force one with `channel`.

Each channel receives the parts of a policy it supports, so the same policy can
show one status per channel on the device page, under **Policies and
compliance**.

To add a second channel, see
[Connect another channel to a device](enrollment-links.md#connect-another-channel-to-a-device).

An Android device uses either Android Enterprise or the Forest agent, not both,
because Android allows one device owner.

## Commands on each platform

The names are the ones the API uses; the console label is in brackets. "Yes"
means the channel accepts the command. "Supervised" and "fully managed" are
explained on the platform pages.

### Computers

| Command | Linux, agent | Mac, agent | Mac, Apple | Windows, agent | Windows, native |
| --- | --- | --- | --- | --- | --- |
| `refresh` (Refresh inventory) | Yes | Yes | Yes | Yes | Yes |
| `lock` (Lock) | Yes | Only if the Mac asks for its password at once | Yes, with a PIN | Yes | No |
| `restart` (Restart) | Yes | Yes | Yes | Yes | Yes |
| `shutdown` (Shut down) | Yes | Yes | Yes | Yes | No |
| `message` (Send a message) | Yes | Yes | No | Yes | No |
| `run_script` (Run a script) | Yes | Yes | No | Yes | No |
| `install_app` (Install an app) | No | No | Yes | No | No |
| `wipe` (Wipe) | No | No | Yes, with a PIN | No | Yes |
| `unenroll` (Unenroll) | Yes | Yes | Yes | Yes | Yes |
| `raw` (Send a native command) | No | No | Yes | No | Yes |

### Phones, tablets and Apple TV

| Command | iPhone, iPad | Apple TV | Android Enterprise | Android, agent |
| --- | --- | --- | --- | --- |
| `refresh` (Refresh inventory) | Yes | Yes | No, Forest reads devices from Google about once a minute | Yes |
| `lock` (Lock) | Yes | No | Yes | Yes |
| `restart` (Restart) | Supervised | Supervised | Fully managed | Yes |
| `shutdown` (Shut down) | Supervised | No | No | No |
| `message` (Send a message) | No | No | No | Yes |
| `clear_passcode` (Clear passcode) | With an unlock token | No | Yes | No |
| `lost_mode_on`, `lost_mode_off` (Turn on or off Lost Mode) | Supervised | No | Fully managed, or company-owned with a work profile | No |
| `locate` (Locate) | Supervised, in Lost Mode | No | No | No |
| `install_app` (Install an app) | Yes | Yes | No | No |
| `wipe` (Wipe) | Yes | Yes | Yes | Yes |
| `unenroll` (Unenroll) | Yes | Yes | Yes. Removes a personal work profile or can erase the whole device | Yes, releases ownership |
| `raw` (Send a native command) | Yes | Yes | Yes | No |

`install_app` sends a single install. To keep apps installed, put them in a
policy: see [Apps](../manage/apps.md).

## Policy settings on each platform

A setting a channel does not list is left alone on that device. "Checked" means
Forest reports whether the device matches and changes nothing. What each
setting means is in the
[policy settings reference](../manage/policy-settings.md).

### Computers

| Setting | Linux, agent | Mac, agent | Mac, Apple | Windows, agent | Windows, native |
| --- | --- | --- | --- | --- | --- |
| `passcode` | Checked in part | No | Yes | Checked | Yes |
| `screen_lock` | GNOME only | Checked | Yes | Yes | Yes |
| `disk_encryption` | Checked | Checked | Yes | Checked | Yes |
| `firewall` | Yes, when SSH stays reachable | Yes | Yes | Yes | Yes |
| `os_updates` | Automatic install with apt or dnf | Automatic install | [Partial](../manage/policy-settings.md#os-updates) | Automatic install | Yes |
| `wifi` | No | No | Yes | No | Yes |
| `apps` | No | Yes | Yes | No | No |
| `scripts` | Yes | Yes | No | Yes | No |
| `restrictions.camera` | No | No | Yes | No | Yes |
| `restrictions.screenshots` | No | No | Yes | No | Yes |
| `restrictions.app_store` | No | No | Yes | No | Yes |
| `restrictions.unknown_sources` | No | No | Yes | No | Yes |
| `restrictions.usb_storage` | No | No | No | No | Yes |
| `restrictions.bluetooth` | No | No | No | No | Yes |
| `restrictions.airdrop` | No | No | Yes | No | No |
| `restrictions.cloud_backup` | No | No | No | No | Yes |
| `restrictions.factory_reset` | No | No | Yes | No | Yes |
| `restrictions.add_accounts` | No | No | Yes | No | Yes |
| `restrictions.developer_options` | No | No | No | No | Yes |
| `restrictions.tethering` | No | No | No | No | Yes |
| `restrictions.voice_assistant` | No | No | Yes | No | Yes |
| `restrictions.remove_management` | No | No | No | No | Yes |
| `custom.apple_mobileconfig` | No | No | Yes | No | No |
| `custom.windows_csp` | No | No | No | No | Yes |

### Phones, tablets and Apple TV

| Setting | iPhone, iPad | Apple TV | Android Enterprise | Android, agent |
| --- | --- | --- | --- | --- |
| `passcode` | Yes | No | Yes | Yes |
| `screen_lock` | Yes | No | Yes | Yes |
| `disk_encryption` | No | No | Checked | No |
| `os_updates` | [Partial](../manage/policy-settings.md#os-updates) | [Partial](../manage/policy-settings.md#os-updates) | Automatic install or 30-day deferral | Automatic install |
| `wifi` | Yes | Yes | Yes | No |
| `apps` | Yes | No | Yes | Yes |
| `kiosk` | Supervised, one app | Supervised, one app | Fully managed | Yes |
| `restrictions.camera` | Yes | Yes | Yes | Yes |
| `restrictions.screenshots` | Yes | No | Yes | Yes |
| `restrictions.app_store` | Supervised | No | Yes | No |
| `restrictions.unknown_sources` | Supervised | No | Yes | Yes |
| `restrictions.usb_storage` | Supervised | No | Yes | Yes |
| `restrictions.bluetooth` | No | No | Yes | Yes |
| `restrictions.airdrop` | Supervised | No | No | No |
| `restrictions.cloud_backup` | Yes | No | Yes | No |
| `restrictions.factory_reset` | Supervised | No | Yes | Yes |
| `restrictions.add_accounts` | Supervised | No | Yes | Yes |
| `restrictions.developer_options` | No | No | Yes | Yes |
| `restrictions.tethering` | No | No | Yes | Yes |
| `restrictions.voice_assistant` | Yes | No | No | No |
| `custom.apple_mobileconfig` | Yes | Yes | No | No |
| `custom.android_policy` | No | No | Yes | No |

A "yes" does not mean every part of a setting is available. The limits are on
the page for each platform.

## Check your own server

The matrix above comes from what each channel declares. Your server gives the
same information for the version you run:

```sh
curl -H "Authorization: Bearer $FOREST_API_TOKEN" \
  https://forest.example.test/api/v1/capabilities
```

`GET /api/v1/channels` shows which channels are ready, and
`GET /api/v1/setup/guides` returns the setup steps the console shows. A
device's own list is in `supported_commands` on `GET /api/v1/devices/{id}`.
See [Authentication](../api/authentication.md) for how to get a token.

## Next steps

- [Create an enrollment link](enrollment-links.md)
- [Remove a device](removing-devices.md)
- [Write a policy](../manage/policies.md)
