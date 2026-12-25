# App library

Upload your own apps to Forest, put them on devices with a policy, and Forest
keeps every device on the newest version. A library app can also be the
kiosk app for single-app mode.

What works today:

| Platform | File | How it gets there | Status |
|---|---|---|---|
| iPhone, iPad | `.ipa` | Apple MDM `InstallApplication` with a manifest Forest serves | Supported |
| Android | `.apk` | The Forest agent for Android, as device owner (no Google needed) | Supported |
| Android | `.apk` | A companion app beside Google's Android Device Policy | Planned |
| Mac | `.pkg`, `.dmg` | Apple MDM for signed `.pkg`, the Forest agent for `.dmg` | Planned |

## iPhone and iPad apps

### What Apple allows

MDM can install an `.ipa` from a file only if it is signed for
**Enterprise (in-house)** distribution (Apple Developer Enterprise Program,
installs on any device) or **Ad Hoc** / development distribution (installs
only on the devices whose UDIDs are in its provisioning profile).

Apple does not let MDM install App Store or TestFlight builds from a file.
Forest refuses them on upload and says why. To distribute those, use
Apple Business Manager.

Forest also refuses Simulator builds, apps with no provisioning profile, and
apps whose profile has already expired.

### Exporting from Xcode

Product, Archive, then Distribute App, and choose Enterprise or Ad Hoc
(called Release Testing in newer Xcode). Raise the build number
(`CFBundleVersion`) for every upload: Forest refuses a second upload with the
same version and build.

### Requirements on the server

- iOS downloads apps only over HTTPS from a certificate it trusts. Forest's
  public URL must be reachable from the devices and use such a certificate.
  A self-signed certificate does not work.
- Devices download the manifest from `/mdm/apple/apps/...` and the file from
  `/dl/apps/...`. Both URLs carry a token made with the instance key that
  works for that version only, because the iOS installer presents no device
  identity. Anyone holding the link can download that build, so treat
  in-house builds that way.

### Putting an app on devices

Add the app to a policy under **Apps, Keep these installed**, choosing
**From the app library**. Leave the version on **Newest** to follow each
upload, or pick one version to pin it. Over the API that is:

```json
{"apps": {"required": [{"app_id": "<app id>"}]}}
{"apps": {"required": [{"app_id": "<app id>", "version_id": "<version id>"}]}}
```

When several policies list the same app, the higher-priority policy's
version wins.

### Single-app mode

Put the library app under **Kiosk mode** as the only app. Forest installs it
(you do not have to list it under Apps as well) and sends the single-app mode
profile after the install. Single-app mode needs a supervised device.

### What happens on the device

1. Forest sends `InstallApplication`. The app becomes a managed app and is
   removed with its data when the device leaves management. An app the
   person installed themselves is taken over as managed.
2. The device downloads and installs it on its own. Forest asks for the
   app's version after 2 minutes, then less and less often.
3. When the device reports the version it should have, the app shows as
   **installed** on the app's page and on the device.
4. If the version never shows up (after about seven hours), the install is
   marked **failed** with the reason and Forest tries again 6 hours later.

Supervised devices install and update silently. On a device that is not
supervised the person using it must agree, and the install can sit waiting
until they do.

Forest does not send an install that the device would refuse anyway. Those
show as failed straight away with the reason: an Ad Hoc build whose profile
does not list the device, or an app that needs a newer iOS than the device
runs.

### Updates

Upload a new version and every device that follows the newest version is
woken and sent it. Deleting the newest version makes the previous one the
newest. Devices that follow the newest are then sent that one, and iOS may
refuse to go back to an older version.

### Removing apps

Taking an app out of a policy leaves it on the device. Forest does not
uninstall iOS apps on its own. The app is removed when the device leaves
management. An app or a version cannot be deleted from the library while a
policy still lists the app or pins the version.

### Watch the profile expiry

An Enterprise or Ad Hoc app stops opening once its provisioning profile
expires. The app's page shows the expiry date, and warns from 30 days before.
Upload a build signed with a renewed profile before then.

## Android apps

Android devices get library apps through the Forest agent for Android, an app
that becomes the device owner when a factory-reset device scans Forest's QR
code. See [android.md](android.md) for enrolling. Devices managed through
Android Enterprise (Google's Android Management API) cannot install library
apps yet.

### What Forest accepts

A signed `.apk`. Forest reads the package name, `versionCode`,
`versionName`, `minSdkVersion`, the app's label and the signing certificate.
It refuses, and says why:

- app bundles (`.aab`), which only Google Play installs. Build an APK, or make
  a universal APK with `bundletool build-apks --mode=universal`;
- split APKs (one piece of an app);
- test-only APKs (`android:testOnly`), as builds started with Run in Android
  Studio are. Use Build, Generate Signed App Bundle or APK;
- unsigned APKs;
- a new version signed with a different certificate than the previous one,
  because Android refuses that update;
- a second upload with the same `versionName` and `versionCode`.

A build signed with the Android debug key is accepted and shown as `debug`.

### What happens on the device

The agent downloads the APK from `/dl/apps/...`, checks its SHA-256 against
the library and installs it with Android's PackageInstaller, silently. The
app shows as **installing**, then **installed** within seconds. Every new
upload goes out at the device's next check-in, which is at once for a device
that is online.

Android never installs an older `versionCode` over a newer one. A device with
a newer build than the one it should have, or one that runs an Android
version older than the app's `minSdkVersion`, reports **failed** with the
reason instead of retrying. Other failures are retried an hour later.

### Single-app and multi-app kiosk

List one library app under **Kiosk mode** for single-app mode: the agent
pins it with Android's lock task mode, hides the status and navigation bars
and makes itself the home screen, so the device starts into the app and
reopens it if it closes. With several apps the device shows a plain list of
them and a home button that returns to it. Apps listed by package name
instead of from the library must already be on the device. Turning the kiosk
off returns the device to its normal home screen.

### Removing apps

As on iOS, taking an app out of a policy leaves it installed, and an agent
that is unenrolled leaves the apps it installed.

## Storage

App files are stored in the database in 4 MB chunks, so every replica can
serve them without a shared volume. Back up the database and you have backed
up the library. Files up to 4 GB are accepted. An upload that was cut off is
cleaned up after a day.

## API and MCP

| Operation | What it does |
|---|---|
| `apps.upload` | `POST /api/v1/apps/upload?filename=Name.ipa` (or `.apk`) with the file as the raw body, or `?source_url=https://...` to have Forest download it (the only way over MCP). Links to private, loopback and link-local addresses are refused. |
| `apps.list`, `apps.get` | The library, and one app with all its versions and signing details |
| `apps.installs` | Every device Forest is installing the app on, with its status |
| `devices.apps` | Every library app on one device |
| `apps.rename`, `apps.delete`, `apps.versions.delete` | Housekeeping |

```sh
curl -H "Authorization: Bearer $FOREST_TOKEN" \
  --data-binary @Kiosk.ipa \
  "https://forest.example.test/api/v1/apps/upload?filename=Kiosk.ipa"
```
