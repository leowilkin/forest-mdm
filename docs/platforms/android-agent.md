---
title: Android with the Forest agent
description: Manage Android devices without Google by building Forest's own agent app and enrolling factory-reset devices by QR code.
sidebar:
  order: 9
  label: Android without Google
---

The Forest agent for Android is an app that becomes the owner of a factory-reset
device. It needs nothing from Google, so it also covers devices without Google
services, and it installs apps from the Forest [library](../manage/apps.md).

A device uses either this agent or [Android Enterprise](android.md), because
Android allows one device owner.

You need:

- Android 7 or newer, on a new device or one you can **factory-reset**;
- a trusted [HTTPS address](../self-hosting/https-and-proxies.md) the device can reach;
- an agent build on your server. **The official container image does not include
  one**, so build it first.

## What it does

| Area | What the agent does |
| --- | --- |
| Inventory | Name, model, Android version and build, security patch, storage, memory, battery, encryption, screen lock, IP addresses and installed apps. |
| Apps | Installs library APKs silently, and each new version as you upload it. |
| Kiosk | One app or several, with the agent as the home screen. |
| Settings | Passcode rules, screen lock time, automatic system updates, and the restrictions camera, screenshots, factory reset, adding accounts, USB storage, unknown sources, developer options, Bluetooth and tethering. |
| Commands | Refresh inventory, Lock, Restart, Wipe, Send a message, Unenroll. |

It does not do Wi-Fi networks, custom Android Management API policies, scripts,
Lost Mode or location. Those parts of a policy are left alone.

## Build the agent

You need the Forest source, a JDK (17 or newer) and the Android SDK for API 36.
`android/local.properties` or `ANDROID_HOME` tells the build where the SDK is.

1. Set your signing key:

   ```sh
   export FOREST_ANDROID_KEYSTORE=/path/to/forest-agent.keystore
   export FOREST_ANDROID_KEYSTORE_PASSWORD='...'
   export FOREST_ANDROID_KEY_ALIAS=forest-agent
   export FOREST_ANDROID_KEY_PASSWORD='...'
   ```

   Without these the app is signed with a debug key, which is only suitable for
   test devices.
2. Build it:

   ```sh
   make android
   ```

3. Copy `bin/agents/forest-agent-android.apk` into the server's
   [`FOREST_AGENT_DIR`](../self-hosting/configuration.md), next to the other
   agents.
4. Open **Setup**, "Computers with the Forest agent". "Android agent" shows
   whether the server found the file.

:::caution[Keep the signing key]
Devices only accept updates signed with the key they were set up with. With a
new key you have to erase the devices and set them up again.
:::

## Enroll a device

1. Create an [enrollment link](enrollment-links.md) and open it on a computer.
   Choose Android, then "Set up with the Forest agent (no Google)".
2. Start the new or factory-reset device and tap the first setup screen **six
   times**.
3. Connect to Wi-Fi if the device asks.
4. Scan the QR code. The device downloads the agent from your server, checks its
   signature and enrolls.

The code contains the server address and the enrollment token. Treat a printed
copy like a password.

A device that is already set up cannot be enrolled this way. Factory-reset it
first.

**Check:** the device appears under **Devices**, and shows the permanent
notification "This device is managed by your organization". The app "Forest" on
the device shows the server and the last contact.

## How it behaves

- It starts with the device, even before the first unlock, and keeps a
  connection open so commands arrive quickly. Without a connection it tries
  again after 30 seconds, then less often, up to every 10 minutes.
- It reports device details every hour.
- Policies apply in order of priority. If part of one fails, the agent tries
  again after 15 minutes.
- When a policy goes away, Android's defaults return.

| Setting | With the agent |
| --- | --- |
| `passcode` | If the current passcode is too weak, the person is asked to change it. Until then the policy reports "the device's screen lock does not meet the rules yet". `max_failed_attempts` erases the device. |
| `screen_lock` | Sets the longest time before the device locks. `grace_seconds` is not used. |
| `os_updates` | Only `auto_install`. |
| `apps` | Library apps are installed. A failed install is tried again every hour. |
| `kiosk` | One app opens by itself. Several show as a list with a home button. Library apps are installed first; an app named only by its package name must already be on the device. |

In a kiosk, "Getting this device ready…" stays on the screen while its app
installs.

## Commands

Before **Restart**, **Wipe** or **Unenroll**, the agent tries to report success.
It attempts the action even if the report fails. Check the device to verify
that the action finished. **Send a message** shows a notification
titled "Message from your organization".

## Test on an emulator

An emulator has no camera for the QR code. With a debug build, on an emulator
without any accounts:

```sh
./android/gradlew -p android :app:assembleDebug
adb install android/app/build/outputs/apk/debug/app-debug.apk
adb shell dpm set-device-owner se.alphabeti.forest.agent/.AdminReceiver
adb shell am start -n se.alphabeti.forest.agent/.HomeActivity \
  --es forest_server http://10.0.2.2:8080 --es forest_token TOKEN
```

Release builds ignore the two extra values and refuse `http://` addresses.

## How it talks to the server

It uses the [agent protocol](agent.md#how-the-agent-talks-to-the-server) with
platform `android`. Check-in answers also carry `apps`, the library apps the
device should have, and check-ins carry `apps` with the state of each install.

## If something goes wrong

Open the "Forest" app on the device to see the last problem.

| What you see | What to do |
| --- | --- |
| The enrollment page has no "Set up with the Forest agent (no Google)" | The server has no Android build. Check "Android agent" in the setup guide. |
| The enrollment page warns that the server's address is not encrypted | Set an HTTPS server address first. A release build of the agent does not work without it. |
| "The enrollment code was refused: ... Create a new enrollment link in Forest and set the device up again." | Create a new link, factory-reset the device and scan the new code. |
| "Cannot reach the Forest server: ..." | Check the device's network and the server's address and certificate. |
| "The Forest agent is not this device's owner. Factory-reset the device and set it up with the QR code from Forest." | The app was installed by hand. Reset the device and use the QR code. |
| An app does not install | The device page names the reason: a newer build is present, another signing key, an Android version that is too old, or too little storage. |

## Next steps

- [Deploy apps and kiosks](../manage/apps.md)
- [Remove a device](removing-devices.md#android-with-the-forest-agent)
