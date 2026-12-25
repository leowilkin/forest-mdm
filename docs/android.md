# Android with the Forest agent

Forest manages Android two ways:

- **Android Enterprise**, through Google's Android Management API (the
  `android` channel). Needs a Google Cloud project and Google services on
  every device. See the setup guide in the console.
- **The Forest agent for Android** (this page). An app Forest builds itself
  (`android/` in the repository) that becomes the device owner of a
  factory-reset device, in the style of Headwind MDM. It needs nothing from
  Google, so it also covers devices without Google services, and it installs
  apps from the Forest [app library](apps.md).

A device uses one or the other: Android allows one device owner.

## What it does

| | |
|---|---|
| Enroll | Scan a QR code on the first setup screen. Android 7 and newer. |
| Inventory | Name, model, Android version and build, security patch, storage, memory, battery, encryption, screen lock, IP addresses, installed apps. |
| Apps | Installs library APKs silently and installs each new version as it is uploaded. |
| Kiosk | Single-app or multi-app lock task mode, with the agent as the home screen. |
| Settings | Passcode rules, screen lock timeout, automatic system updates, and the restrictions camera, screenshots, factory reset, adding accounts, USB file transfer, unknown sources, developer options, Bluetooth and tethering. |
| Commands | Refresh, lock, restart, wipe, message, unenroll. |

Not done by the agent: Wi-Fi networks, custom Android Management API
policies, scripts, lost mode and location. Those parts of a policy are left
alone on these devices.

The official container image does not include the Android agent yet; build
it with `make android` (below).

## Enrolling a device

1. Give the server its Android agent build: `make android` puts it in
   `bin/agents/forest-agent-android.apk`, which the server serves from
   `FOREST_AGENT_DIR`. The console's agent guide shows whether it found one.
2. Create an enrollment link. Its page now shows **Set up with the Forest
   agent (no Google)** with a QR code.
3. On a new or factory-reset device, tap the first setup screen six times,
   connect to Wi-Fi if asked, and scan the code. The device downloads the
   agent from your server, checks its signature against the checksum in the
   code, makes it device owner and enrolls.

A device that is already set up cannot be enrolled this way. Android lets an
app become device owner only during first setup.

The QR code holds the server address and the enrollment token. Treat a
printed code like the token itself. The server needs an HTTPS address: a
release build of the agent refuses plain HTTP, both for check-ins and for
app downloads. Only a debug build accepts `http://`, for test networks and
emulators.

## Building and signing the agent

```sh
make android
```

needs a JDK (17 or newer) and the Android SDK; `android/local.properties`
or `ANDROID_HOME` tells Gradle where the SDK is. The app depends on nothing
but the Kotlin standard library.

Set `FOREST_ANDROID_KEYSTORE`, `FOREST_ANDROID_KEYSTORE_PASSWORD`,
`FOREST_ANDROID_KEY_ALIAS` and `FOREST_ANDROID_KEY_PASSWORD` to sign it with
your key. Without them it is signed with the debug key, which is fine for a
test device. **Keep the key.** Devices only accept updates of the agent
signed with the key they were set up with, and the QR code's checksum is
that key's: a new key means new QR codes and devices set up again.

## Testing on an emulator

An emulator has no camera for the QR code. With a debug build:

```sh
adb install android/app/build/outputs/apk/debug/app-debug.apk
adb shell dpm set-device-owner se.alphabeti.forest.agent/.AdminReceiver
adb shell am start -n se.alphabeti.forest.agent/.HomeActivity \
  --es forest_server http://10.0.2.2:8080 --es forest_token TOKEN
```

`set-device-owner` works only on an emulator with no accounts. Release
builds ignore the two extras, and only debug builds talk plain HTTP.

## How it talks to the server

It speaks the agent protocol in [agent.md](agent.md), with platform
`android`, plus two fields: check-in answers carry `apps`, the library apps
the device should have, and check-ins carry `apps` reports with where each
install stands.

## Removing a device

**Unenroll** from the console lifts the kiosk and the restrictions and gives
up device ownership. Apps it installed stay. **Wipe** erases the device.
Deleting the device in the console has the same effect as unenroll at the
agent's next check-in.
