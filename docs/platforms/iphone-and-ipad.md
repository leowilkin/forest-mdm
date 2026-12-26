---
title: Enroll an iPhone or iPad
description: Install Forest's enrollment profile with Safari and check that the device is managed.
sidebar:
  order: 6
  label: iPhone and iPad
---

This page is for administrators and for the person holding the device. You need:

- a finished [Apple setup](apple.md#before-you-enroll-anything), with a push
  certificate;
- an [enrollment link](enrollment-links.md);
- the device's passcode.

To use Lost Mode, kiosk or the stricter restrictions, supervise the device
before you enroll it. Forest cannot do that for you. See
[What supervision changes](apple.md#what-supervision-changes).

## Enroll

1. Open the enrollment link in **Safari** on the device, or scan its QR code
   with the camera. The page shows "Apple management for iPhone and iPad".
2. Select **Download enrollment profile** and tap **Allow**.
3. Open **Settings** within eight minutes. Tap "Profile Downloaded" or "Enroll
   in your organization". If neither is there, go to **General > VPN & Device
   Management** and tap the Forest profile.
4. Tap **Install** and enter the passcode. Read what the profile allows, then
   confirm **Install** and **Trust**.
5. Tap **Done**.

Each device needs its own download.

**Check:** the Forest profile is listed under **General > VPN & Device
Management**, and the device appears under **Devices** in Forest.

## What the person will notice

- Your organization can see device details and the list of installed apps, lock
  or erase the device, and change the settings in its policies.
- A library app asks before it installs, unless the device is supervised.
- They can remove management in the same settings screen. Library apps and their
  data are then removed.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| No "Profile Downloaded" in Settings | The download was not opened in time. Download it again in Safari. |
| The device refuses to install the profile because of Stolen Device Protection | Try again at a location the device knows, such as home or work. |
| An error about the certificate while installing | The download is older than 30 minutes or was used before. Download it again. |
| "Use a current enrollment link." | The link does not work any more. Create a new one. |
| "Too many profiles are waiting for installation. Install a recent download or try again in 30 minutes." | Many downloads of this link were not used. Install one of them or wait. |
| "This device is already managed. Remove the old enrollment before installing a new profile." | [Remove the old management](removing-devices.md#apple-devices). If the device was erased, an administrator deletes its old record first. |
| "this command requires a supervised device" | The command only works on supervised devices. |

## Next steps

- [Deploy apps](../manage/apps.md)
- [Write a policy](../manage/policies.md)
- [Remove an iPhone or iPad](removing-devices.md#apple-devices)
