---
title: App library
description: Upload your own iPhone, iPad, Android and Mac apps, install them with a policy and keep devices on the newest version.
sidebar:
  order: 9
---

The app library holds app files that your organization builds or is allowed to
distribute. Upload a file once, list the app in a policy, and Forest installs it
on the devices the policy applies to and updates them when you upload a new
version. A library app can also be the kiosk app on iPhone, iPad and Android.

Everyone who can sign in can look at the library. Uploading, renaming and
deleting need the Admin role.

| Platform | File | How it gets there |
|---|---|---|
| iPhone, iPad | `.ipa` | Apple MDM, with a manifest Forest serves |
| Android | `.apk` | The Forest agent for Android, as device owner (no Google services needed) |
| Android | `.apk` | The Forest companion app on fully managed Android Enterprise devices |
| Mac | `.pkg`, `.mpkg`, `.dmg` | The Forest agent installs both packages and disk images; Apple MDM installs signed packages on Macs without the agent |

There is no app library for Windows or Linux. Use a [script](scripts.md) there.

## Upload an app

1. Open **Apps** and select **Upload an app**.
2. Choose the file. Files up to 4 GB are accepted.
3. Forest reads the name, identifier, version and signature from the file. If it
   cannot read a disk image, it asks for **Bundle identifier**, **Version**, and
   optionally **Build** and **Name**. Fill them in and select **Upload again**.

The app then appears in the list with its newest version and the platforms it
runs on. Open it to see its versions, signing details and devices.

A file is recognized as a new version when its identifier matches an app that is
already in the library.

## Install an app on devices

1. Open **Policies** and create a policy, or open an existing one.
2. Go to the **Apps** section.
3. Under **Keep these installed**, select **Add a required app** and choose
   **From the app library**.
4. Pick the app. Leave **Version** on **Newest** to follow each upload, or pick
   one version to stay on it.
5. Check **Applies to devices in**, then save.

Over the API, the two choices look like this:

```json
{
  "apps": {
    "required": [
      { "app_id": "APP_ID" },
      { "app_id": "OTHER_APP_ID", "version_id": "VERSION_ID" }
    ]
  }
}
```

When several policies list the same app, the version in the policy with the
higher priority wins.

To check the result, open the app. The **Devices** card lists every device
Forest is installing the app on, with one of these states:

| State | Meaning |
|---|---|
| Installing | Forest has asked the device to install it and is waiting for the version to show |
| Installed | The device reported the version it should have |
| Failed | The install did not work; the reason is shown |

## Update an app

Select **Upload a new version** on the app's page. Devices that follow the newest
version are sent it. Devices whose policy names one version stay on that version.

Every upload needs a version and build that is not in the library yet.

## Rename or delete an app

- **Rename** changes the name shown in Forest only. The next upload sets it back
  to the name inside the app.
- **Delete** removes the app and its files from the library. Forest refuses while
  a policy still lists the app.
- To delete one version, use **Delete** beside it under **Versions**. You cannot
  delete the only version, or one that a policy names.

Deleting the newest version makes the previous one the newest. Devices that
follow the newest are then asked to install that one, and they may refuse to go
back to an older version.

Taking an app out of a policy does not uninstall it on iPhones, iPads, Macs, or
Android devices with the Forest agent. Android Enterprise devices differ: see
[Android Enterprise devices](#android-enterprise-devices).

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

Every device that follows the newest version is woken and sent each upload. iOS
may refuse to go back to an older version.

### Removing apps

Forest does not uninstall iOS apps on its own. A managed app is removed when the
device leaves management.

### Watch the profile expiry

An Enterprise or Ad Hoc app stops opening once its provisioning profile
expires. The app's page shows the expiry date, and warns from 30 days before.
Upload a build signed with a renewed profile before then.

## Android apps

Android devices get library apps in one of two ways:

- through the Forest agent for Android, an app that becomes the device owner
  when a factory-reset device scans Forest's QR code. It needs no Google
  services. See [Android with the Forest agent](../platforms/android-agent.md);
- on devices managed through Android Enterprise (Google's Android Management
  API), through the Forest companion app. See
  [Android Enterprise devices](#android-enterprise-devices) below.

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

An agent that is unenrolled leaves the apps it installed on the device.

### Android Enterprise devices

Google installs only Google Play apps on devices it manages, never an APK
from a URL. For anything else Google offers custom apps: the app goes into
the device's policy as a `CUSTOM` app, and an app of yours holding Android's
`COMPANION_APP` role hands the APK to Google's Android Device Policy through
Google's AMAPI SDK. The Forest companion app is that app.

Set it up once:

1. Build it: `make android-companion` writes
   `bin/forest-companion-android.apk`. Sign it with your own key
   (`FOREST_COMPANION_KEYSTORE`, `FOREST_COMPANION_KEYSTORE_PASSWORD`,
   `FOREST_COMPANION_KEY_ALIAS`, `FOREST_COMPANION_KEY_PASSWORD`) and keep the
   key: managed Google Play only accepts later uploads signed with it.
2. Publish it as a private app for your enterprise in managed Google Play
   (the Play console's private app upload, or managed Google Play in your
   EMM settings). Only your enterprise sees it.
3. Open **Setup**, then the Android Enterprise guide, and enter the package name
   under **Install apps from the Forest library**, field **Companion app package
   name**. Over the API this is `android.companion.set`.

From then on, a policy that lists a library APK under **Keep these installed** or
**Kiosk mode** puts it into the device's Android policy as a custom app with
its signing certificate, and force-installs the companion app with the
`COMPANION_APP` role. The companion reads the list of apps from its managed
configuration, which Forest writes into the same policy: package, version
code, a download link to Forest, size and SHA-256. It downloads each missing
or older app, checks it, and asks Android Device Policy to install it.

What to know:

- It works on **fully managed** devices only. Google does not offer custom
  apps on work profiles, so a library app on a work profile device stays
  uninstalled and is reported as failed.
- Devices download from Forest's public URL, which must be HTTPS: the
  release build of the companion refuses plain HTTP.
- Forest learns the outcome from Google's app reports, about once a minute:
  **installing**, then **installed** once the device reports the version
  code it should have, or **failed** with Google's reason. The companion's
  own screen ("Forest apps" on the device) shows each app's last attempt.
  Failed installs are retried after 15 minutes, then less often, up to every
  six hours.
- A new upload changes the managed configuration, and the companion installs
  it. Android never installs an older build over a newer one: pinning an
  older version than the device has is reported as failed.
- As the single kiosk app, a library app is pinned with Google's `KIOSK`
  role. Google accepts that role for a custom app only once it is installed,
  so the kiosk starts after the first install, and the policy shows as
  pending until then.
- Removing an app from every policy takes it out of the device's Android
  policy. Google documents that such an app is uninstalled unless the
  device's Play Store mode allows apps that are not listed (set
  `restrictions.app_store` to true to keep it).
- The companion uses Google's AMAPI SDK, which brings Google Play services
  libraries and Google's data transport library with it.

## Mac apps

Macs get library apps in one of two ways:

- through the Forest agent ([agent reference](../platforms/agent.md)), which installs packages
  and disk images on every Mac it runs on;
- through Apple MDM, on Macs enrolled with Apple MDM that do not run the
  agent, for signed packages only.

On a Mac that has both, the agent installs every Mac app and MDM leaves them
alone, so nothing is installed twice.

### What Forest accepts

**Packages (`.pkg`, `.mpkg`).** Flat packages, as `pkgbuild` and `productbuild` make
them, signed or not. Forest reads the Distribution file and every component's
PackageInfo: the apps the package puts in `/Applications` (bundle identifier
and version), the component package identifiers (the receipts `pkgutil`
lists), the title, the oldest macOS it allows, and the signature. A signature
is checked against the package's table of contents, and every file against
the checksum the table records, so a package changed after signing is
refused. Forest then checks that the certificate chains to an Apple root.
Only then does it show the team that signed it and whether the certificate
is a Developer ID Installer certificate; a certificate Apple did not issue
is shown as such, with no team, because anyone can write any name into one.

Which identifier and version the library uses:

- a package that installs one app is that app: its bundle identifier and
  `CFBundleShortVersionString` (build: `CFBundleVersion`);
- otherwise the product identifier and version from the Distribution file;
- otherwise the first component's identifier and version.

A package that states no version anywhere is refused, because Forest could
not tell one upload from the next. Old bundle-style packages (folders) cannot
be uploaded; build a flat package.

**Disk images (`.dmg`).** An image with one app at its top level (copied to
`/Applications`) or one package (installed with `installer`). The usual link
to `/Applications` beside the app is fine. Forest opens the image itself and
reads the app's `Info.plist` or the package inside:

- images compressed with zlib (`UDZO`, the default), bzip2 (`UDBZ`), or not at
  all, with an HFS+ or APFS volume, are read;
- images compressed with LZFSE (`ULFO`) or LZMA (`ULMO`), and encrypted
  images, cannot be read. The upload then asks for the bundle identifier and
  version (over the API: the answer is `422 details_needed`; send the file
  again with `identifier` and `version`, and optionally `build` and `name`).
  The agent finds the app or package when it opens the image, and checks the
  installed app against what you gave. Re-making the image with
  `hdiutil convert in.dmg -format UDZO -o out.dmg` avoids the question.

An image with several apps, or with the app inside a folder, is refused: put
each app in its own image, at the top level.

### How the agent installs them

The agent downloads the version from Forest and checks its size and SHA-256
against what the server sent with the policies before it runs anything.

- A package: `installer -pkg ... -target /`.
- A disk image: attached read-only and hidden (`hdiutil attach -nobrowse`),
  the app copied with `ditto` into the agent's own folder (which only root
  can enter), given to root and the admin group, and only then moved into
  `/Applications` in place of the old copy; or the package inside
  installed. Then the image is detached.

Afterwards it reads the `Info.plist` of every app the version puts in
`/Applications` and compares the bundle identifier and version. A package
that puts no app there is checked by its receipts and by the agent's record
that the installer finished for this version.

The agent checks every hour. An app someone deleted, or replaced with
another version, is installed again. An install that fails is tried again
after an hour, up to three attempts in all. After that the agent waits for a
new version.
Taking an app out of every policy leaves it installed.

Apps copied from a disk image are not quarantined, so Gatekeeper does not
check them when they first open. Only upload apps you trust; Forest does not
check the code signature of an app inside an image.

### How Apple MDM installs them

On a Mac without the agent, Forest sends `InstallEnterpriseApplication` with
a manifest that names the package and its SHA-256, for packages that:

- are signed with a **Developer ID Installer** certificate (macOS refuses
  unsigned packages and packages signed with any other certificate over MDM;
  packages signed for Mac App Store submission never install outside the
  App Store);
- put at least one app in `/Applications`, because Forest checks the install
  by asking the Mac for that app's version (`InstalledApplicationList`).

macOS accepts the command before it downloads anything and never reports why
an install failed, so Forest asks for the app's version a few times over the
next hours and calls the install failed if it never shows, with the most
likely causes. Disk images, packages without a Developer ID Installer
signature and packages without an app are marked failed with the reason. The
agent can install all of them.

The package is installed as an ordinary app, not as a managed one, so it
stays when the Mac leaves Forest. Forest needs a public HTTPS address with a
certificate Macs trust.

### Single-app mode

Not on a Mac: the kiosk setting applies to iPhone, iPad, Apple TV and
Android only.

### Testing status

The package and disk image readers are tested on packages Forest builds and
on images made with `hdiutil` (HFS+ and APFS, zlib, bzip2, LZFSE), and they
were run on real third-party images and packages. The agent's install code
runs in tests against recorded command output, end to end with a real
server; it has not installed anything on a real Mac yet. The MDM path is
tested against a simulated Mac, not a real one.

## Storage

App files are stored in the database in 4 MB chunks, so every replica can
serve them without a shared volume. Back up the database and you have backed
up the library. Files up to 4 GB are accepted. An upload that was cut off is
cleaned up after a day.

## API and MCP

| Operation | Role | What it does |
|---|---|---|
| `apps.upload` | Admin | `POST /api/v1/apps/upload?filename=Name.ipa` with the file as the raw body, or `?source_url=https://...` to have Forest download it (the only way over MCP). For a disk image Forest cannot read, add `identifier` and `version`, and optionally `build` and `name` |
| `apps.list`, `apps.get` | Viewer | The library, and one app with all its versions and signing details |
| `apps.installs` | Viewer | Every device Forest is installing the app on, with its status |
| `devices.apps` | Viewer | Every library app on one device |
| `apps.rename`, `apps.delete`, `apps.versions.delete` | Admin | Rename an app, delete it, or delete one version |

```sh
curl -H "Authorization: Bearer $FOREST_API_TOKEN" \
  --data-binary @Kiosk.ipa \
  "https://forest.example.test/api/v1/apps/upload?filename=Kiosk.ipa"
```

A download link must start with `https://`, must not redirect more than five
times, and must point to a public address. The file has to download without
signing in.

## If something goes wrong

| Message | What to do |
|---|---|
| `Forest accepts iPhone and iPad apps (.ipa), Android apps (.apk), and Mac packages (.pkg) and disk images (.dmg)` | Upload one of those file types |
| `this is an Android App Bundle, which only Google Play can install` | Build an APK instead |
| `Forest does not unpack zip files` | Put the app in a disk image or package and upload that |
| `the file is larger than 4 GB` | Make the file smaller; the limit is fixed |
| `NAME VERSION is already in the library` | Raise the version or build as the message says, build again and upload |
| `this APK is signed with a different certificate than ...` | Sign with the same key. If you lost it, delete the app from the library, remove the old app from the devices, and upload again |
| `the policy "NAME" still lists APP; take the app out of it first` | Edit that policy, then delete the app |
| `the policy "NAME" pins version VERSION; pin another version or follow the newest first` | Change the version in that policy, then delete the version |
| `this is the only version of the app; delete the app instead` | Use **Delete** on the app itself |
| `give an https:// link to the file` | Use a link that starts with `https://` |

## Next

- [Create the policy](policies.md)
- [Kiosk mode and the other app settings](policy-settings.md#apps)
- [Set up Apple devices](../platforms/apple.md) or [Android](../platforms/android.md)
