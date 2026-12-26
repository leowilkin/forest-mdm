---
title: Android Enterprise
description: Connect Forest to Google's Android Management API, then enroll company-owned devices and personal phones with a work profile.
sidebar:
  order: 8
---

Forest manages most Android devices through Google. It calls Google's Android
Management API from your server, and Google's Android Device Policy app applies
the settings on the device.

For devices without Google services, use the
[Forest agent for Android](android-agent.md) instead.

## Before you start

You need:

- the administrator role and an HTTPS [server address](../self-hosting/https-and-proxies.md);
- a Google account that is **not** the administrator of another Android
  Enterprise. A Gmail account works;
- devices with Google Play services.

:::note[What Google sees]
Google stores the model, serial number, IMEI, installed apps and policy of every
device. It also limits how many devices a new project may manage.
:::

## Connect Forest to Google

Open **Setup**, "Android phones and tablets", and follow its steps. The links to
Google's pages are there.

1. **Create or pick a Google Cloud project.** Enter a project name and choose
   **Create**. No billing account is needed.
2. **Enable the Android Management API.** Check that the right project is shown,
   then choose **Enable**.
3. **Create a service account and download its key.**
   1. Choose **Create service account**, name it, and choose **Create and
      continue**.
   2. Select the role **Android Management User**, then **Continue** and
      **Done**.
   3. Open the account, then **Keys > Add key > Create new key**. Keep **JSON**
      and choose **Create**.
4. **Upload the key.** Choose the file and select **Upload key**. Forest checks
   it with Google and stores it encrypted. Then delete the downloaded file: it
   works like a password.
5. **Connect an Android Enterprise.**
   1. Check "Organization name on devices", select **Create signup link** and
      open the link.
   2. Sign in with the Google account that should own the organization, and
      follow Google's steps.
   3. Google sends your browser back to Forest and the step is done.

If the project already has an enterprise, for example from an earlier Forest
server, you can select **Connect this enterprise** instead. Its devices appear
without enrolling again.

:::caution[Before you assign a policy to devices from an existing enterprise]
Nothing changes on them until you assign a Forest policy. Then apps that no
Forest policy lists are **uninstalled**, unless a policy sets
`restrictions.app_store` to true. Look at the installed apps first.
:::

## Choose how a device is managed

| | Company-owned device (fully managed) | Personal device (work profile) |
| --- | --- | --- |
| For | Devices the organization owns | A person's own phone |
| Start from | A new or factory-reset device | A phone in use |
| Forest manages | The whole device | Only the work profile |
| Restart, kiosk, library apps | Yes | No |
| Lost Mode | Yes | No |
| To leave management | The device is erased | The work profile is removed; personal data stays |

A company-owned device can also have a work profile, for example in an existing
enterprise. Forest treats it as company-owned: Lost Mode works, but restart,
kiosk and library apps do not.

## Enroll a company-owned device

1. Create an [enrollment link](enrollment-links.md) and open it on a computer.
   Choose Android, then "Company-owned device (fully managed)".
2. Start the new or factory-reset device. On the first screen, tap the same spot
   **six times**.
3. Connect to Wi-Fi if the device asks.
4. Scan the QR code from the page and follow the steps on the device.

## Enroll a personal phone

1. Open the enrollment link **on the phone** and choose "Personal device (work
   profile)".
2. Open **Set up the work profile**, or scan the page's QR code with the camera.
3. Follow the steps on the phone.

If neither works, open **Settings > Google > Set up & restore > Set up your work
profile** and enter the "Enrollment code" from the page.

Work apps have a briefcase badge. Personal apps and data stay private.

## Check that it worked

The device appears under **Devices** within a minute or two. To look now, open
the setup step "Enroll the first device" and select **Check for new devices
now**.

Forest reads devices from Google about once a minute, so changes on a device
take a little while to show. Commands and policy changes are normally sent at
once.

## Held devices

Forest holds a device when it cannot tell whether its enrollment link was valid
when it enrolled, for example after a backup was restored. It sends a held
device nothing.

Administrators see "Held devices" in the setup guide:

- **Accept** if you recognize the device. It then appears under **Devices**.
- **Remove** if you do not. This removes the work profile on a confirmed
  personally owned device. For any other device, Forest asks you to confirm
  that removal may erase the whole device.

If Forest can prove that the link had already stopped working when the device
enrolled, it removes the device by itself. That erases a company-owned device.

## Policies on Android Enterprise

- A policy with a higher priority wins setting by setting.
- In Google Play, people only see apps that a policy lists, unless
  `restrictions.app_store` is true.
- "Applied" means the device reported that it runs this version of the policy
  and reported no pending or failing settings for it.

| Setting | On Android Enterprise |
| --- | --- |
| `passcode.max_failed_attempts` | Too many wrong attempts **erase** the device or the work profile. |
| `screen_lock` | `grace_seconds` is not supported. |
| `disk_encryption` | Checked only. |
| `os_updates.defer_days` | Google's fixed 30-day postponement, whatever number you enter. |
| `os_updates.deadline_days` | Not supported. |
| `wifi` | Open networks, and WPA2 and WPA3 networks with a password. For enterprise sign-in use `custom.android_policy`. |
| `kiosk` | Fully managed devices only. The app must not be blocked by a policy. |
| `custom.android_policy` | Fields of Google's policy format, laid over the same policy's other settings. |

## Commands

- **Clear passcode** can fail on a work profile until the person has unlocked the
  device once after enrolling.
- **Turn on Lost Mode** works on company-owned devices.
- **Wipe** can erase the whole device. It removes only the work profile when
  Google reports personal ownership. The console says **Remove the work profile**
  for company-owned work profiles too. Verify ownership before proceeding.
- To give a company-owned device with a work profile to its user without erasing
  personal data, an administrator can send this native command:

  ```json
  {"type": "RELINQUISH_OWNERSHIP"}
  ```

There is no **Refresh inventory**, script, message or location command.

## Install apps from the Forest library

Google only installs apps from Google Play. For APKs in Forest's
[library](../manage/apps.md), Forest uses a small companion app that you publish
privately. The companion app builds for Android 7 or newer. It is for fully managed
devices, and Forest does not supply a finished build.

1. Build it on a computer with JDK 17 or newer and the Android SDK for API 36,
   signed with your own key:

   ```sh
   export FOREST_COMPANION_KEYSTORE=/path/to/companion.keystore
   export FOREST_COMPANION_KEYSTORE_PASSWORD='...'
   export FOREST_COMPANION_KEY_ALIAS=companion
   export FOREST_COMPANION_KEY_PASSWORD='...'
   make android-companion
   ```

   The result is `bin/forest-companion-android.apk`. **Keep the key**: later
   versions must be signed with it.
2. Publish the file as a private app for your enterprise in managed Google Play.
3. In the setup step "Install apps from the Forest library", enter the
   "Companion app package name", normally `se.alphabeti.forest.companion`, and
   select **Save**.
4. Add a library app to a policy and assign it to a fully managed device.

The device gets the companion app, which downloads the APK from your server over
HTTPS, checks it and has Android Device Policy install it. It looks for changes
every 15 minutes, at startup and when its list changes. Open it on the device to
see the wanted and installed versions.

## Disconnect from Google

By default, `android.enterprise.unbind` marks Android devices unenrolled in
Forest, deletes enrollment codes Forest created at Google and forgets the
connection. The enterprise and its devices keep their existing policies at Google.

:::danger[Two options erase devices]
`remove_devices` asks Google to remove every device. `delete_enterprise`
asks Google to delete the enterprise and its devices even if `remove_devices`
is off. Google can refuse enterprise deletion. Removing devices can erase
company-owned devices and deletes personally owned work profiles.
:::

## If something goes wrong

| What you see | What to do |
| --- | --- |
| Google says creating keys is disabled | Your Google Cloud organization has the policy "Disable service account key creation". Ask its administrator to lift it for this project, or use a project under a personal Google account. |
| The key is refused | Read the message. Usually the API is not enabled, the role is missing or the key belongs to another project. |
| Google's signup ends on an error page | Copy the `enterpriseToken` value from the browser's address bar and submit it under **Finish by hand**. |
| Google refuses the account | It already administers another Android Enterprise. Use another account. |
| The device does not appear | Select **Check for new devices now**, then look at "Reading devices from Google" and "Held devices". |
| "the Forest companion app is not set up; enter its package name in Forest's Android settings" | Finish the companion step above. |
| "this device is managed through a work profile; Google installs apps from outside Google Play only on fully managed devices" | Publish the app in Google Play instead, or enroll the device as fully managed. |
| "This is a fully managed device: Android only lets it leave management by being factory reset. Nothing was done." | See [Remove an Android device](removing-devices.md#android-enterprise). |

## Next steps

- [Policy settings](../manage/policy-settings.md)
- [Apps](../manage/apps.md)
- [Remove an Android device](removing-devices.md#android-enterprise)
