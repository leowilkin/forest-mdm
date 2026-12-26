---
title: Apple devices
description: What Forest manages on Macs, iPhones, iPads and Apple TVs, and what needs supervision or another tool.
sidebar:
  order: 3
---

Forest uses the management client built into Apple's systems. Nothing extra is
installed for it: the device installs an enrollment profile and then answers
Forest directly. Apple's push service only wakes the device up; commands,
settings and inventory travel between the device and your server.

## Before you enroll anything

1. Give Forest a permanent public [HTTPS address](../self-hosting/https-and-proxies.md)
   with a certificate that devices already trust. Do not change this address
   later: enrolled devices keep using it.
2. If a proxy stands in front of Forest, forward `/mdm/apple/`, allow `PUT`
   requests, and pass the `Mdm-Signature` header through unchanged.
3. Allow outgoing HTTPS from the server to Apple's push service, and let the
   devices' networks reach Apple's push services.
4. [Get an Apple push certificate](apple-push-certificate.md).

**Setup**, "Set up Apple devices" shows the state of these steps. Then follow
the page for your device:

- [Enroll a Mac](macos.md)
- [Enroll an iPhone or iPad](iphone-and-ipad.md)

## How enrollment works, and what is missing

Forest supports **profile enrollment**: someone opens an enrollment link on the
device and installs a profile.

| Not available | What it means for you |
| --- | --- |
| Automated Device Enrollment (Apple Business Manager, Apple School Manager) | Devices do not enroll by themselves during Setup Assistant. Install the profile by hand. |
| Making a device supervised | Forest uses supervision when a device has it but cannot turn it on. Supervise iPhones, iPads and Apple TVs first, for example with Apple Configurator. |
| Preventing removal of management | The person using the device can remove a profile they installed by hand. |
| Volume purchasing | App Store licenses are not handled. |
| Declarative device management | Settings are sent as configuration profiles. See [below](#policies-and-profiles). |
| Settings for one Mac user | Forest manages the device, not the separate user channel on a Mac. |

## What supervision changes

These need a supervised iPhone or iPad. Restart and kiosk also apply to a
supervised Apple TV.

- Commands: Lost Mode, Locate, Restart, Shut down.
- Settings: `kiosk`, `os_updates.defer_days`, and the restrictions
  `app_store`, `unknown_sources`, `airdrop`, `factory_reset`, `add_accounts` and
  `usb_storage`.
- Library apps install without asking the person.

Macs do not need supervision for Restart and Shut down. Sending one of these
commands to a device that is not supervised fails with "this command requires a
supervised device".

## Policies and profiles

Forest turns each policy into one configuration profile and installs it. When
you change the policy, the profile is replaced; when you remove it, the profile
is removed. "Applied" means the device accepted the profile. A profile that
failed is tried again after six hours.

If one part of a policy cannot be used on the device, the whole policy fails
there. Put settings for supervised devices in their own policy and assign it to
a [group](../manage/groups.md) of supervised devices.

Limits that matter:

| Setting | On Apple devices |
| --- | --- |
| `screen_lock` | On iPhone and iPad the idle time is at most 15 minutes, even if the policy asks for more. |
| `disk_encryption` | Mac only. FileVault turns on when the user signs in, and the recovery key is shown to that user. Forest does not store the key. |
| `firewall` | Mac only. |
| `os_updates.auto_install` | Mac only, before macOS 27. |
| `os_updates.defer_days` | Macs and supervised devices, at most 90 days, before version 27. |
| `os_updates.deadline_days` | Not supported. |
| `kiosk` | Supervised devices that are not Macs, exactly one app, already installed, given by its bundle identifier. |
| `wifi` | Open, WPA2 and WPA3 networks. For anything else use a custom profile. |
| `restrictions.unknown_sources` | On a Mac, turning it off allows only apps from the App Store. |
| `custom.apple_mobileconfig` | Your own complete configuration profile in XML. |

Version 27 and later of Apple's systems need declarative update settings, which
Forest does not have yet. A policy that uses `auto_install` or `defer_days`
fails there; set updates another way on those devices.

All settings are explained in [Policy settings](../manage/policy-settings.md).

### If a policy fails

| Message | What to do |
| --- | --- |
| "supervise this device before assigning these restrictions" | Remove the restrictions listed above, or supervise the device. |
| "select one installed app and supervise this device for kiosk mode" | Choose exactly one app that is on the device, and supervise the device. |
| "automatic mobile installs and deadlines need declarative management" | Turn off `auto_install` for iPhone, iPad and Apple TV, and remove the deadline. |
| "OS 27 requires declarative update settings" | Take the update settings out of the policy for these devices. |
| "update deferral needs a Mac or supervised device and at most 90 days" | Use 90 days or fewer, or supervise the device. |
| "enter an SSID and use none, WPA2 or WPA3, or supply a custom Wi-Fi profile" | Correct the Wi-Fi entry, or use a custom profile. |
| "provide a complete XML configuration profile with payloads" | Paste the whole profile, not one payload from it. |

## Commands

- **Lock** and **Wipe** on a Mac create a six-digit PIN. It is shown in the
  command's result on the **Commands** tab, and someone needs it to use the Mac
  again. Administrators see both PINs; operators see the one for Lock.
- **Turn on Lost Mode** needs a message, a phone number or both; the console
  asks for a message. **Locate** only works while Lost Mode is on.
- **Clear passcode** works on iPhone and iPad once the device has given Forest
  its unlock token. If it has not, the command says "the device has not supplied
  a passcode unlock token".
- **Install an app** installs once from the App Store ID, or from the HTTPS
  address of an app manifest. To keep an app installed, use a policy with an app
  from the [library](../manage/apps.md).
- **Send a native command** takes an MDM command as an XML property list with a
  `RequestType`. Only administrators can send it.

A locked device can answer that it is busy. Forest tries again after five
minutes.

## Inventory

Forest reads device details, security state and installed apps at enrollment,
then every 24 hours. Use **Refresh inventory** to read them now.

## Apple TV

Forest can manage an Apple TV, but the enrollment page has no method for it.

1. Create a link on **Enrollment** and copy its last part, after `/enroll/`.
2. On a Mac, download the profile from this address, with your server and that
   part filled in:

   ```text
   https://forest.example.test/mdm/apple/enroll/forest.mobileconfig?token=TOKEN
   ```

3. Within 30 minutes, install the profile on the Apple TV, for example with
   Apple Configurator. Download a new copy for each device.
4. Check that the Apple TV appears under **Devices**.

An Apple TV supports Wi-Fi, the camera restriction, deferred updates, kiosk and
custom profiles, and the commands in the
[overview](overview.md#phones-tablets-and-apple-tv).

## Next steps

- [Get an Apple push certificate](apple-push-certificate.md)
- [Remove an Apple device](removing-devices.md#apple-devices)
