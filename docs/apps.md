# App library

Upload your own apps to Forest, put them on devices with a policy, and Forest
keeps every device on the newest version. A library app can also be the
kiosk app for single-app mode.

What works today:

| Platform | File | How it gets there | Status |
|---|---|---|---|
| iPhone, iPad | `.ipa` | Apple MDM `InstallApplication` with a manifest Forest serves | Supported |
| Android | `.apk` | The Forest agent for Android, as device owner (no Google needed) | Supported |
| Android | `.apk` | The Forest companion app beside Google's Android Device Policy (Android Enterprise, fully managed) | Supported |
| Mac | `.pkg`, `.dmg` | The Forest agent installs both; Apple MDM `InstallEnterpriseApplication` installs signed `.pkg` files on Macs without the agent | Supported |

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

Android devices get library apps in one of two ways:

- through the Forest agent for Android, an app that becomes the device owner
  when a factory-reset device scans Forest's QR code. It needs no Google
  services. See [android.md](android.md);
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

As on iOS, taking an app out of a policy leaves it installed, and an agent
that is unenrolled leaves the apps it installed.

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
3. Enter its package name in Forest (`android.companion.set`; the default
   build is `se.alphabeti.forest.companion`).

From then on, a policy that lists a library APK under **Required apps** or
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

- through the Forest agent ([agent.md](agent.md)), which installs packages
  and disk images on every Mac it runs on;
- through Apple MDM, on Macs enrolled with Apple MDM that do not run the
  agent, for signed packages only.

On a Mac that has both, the agent installs every Mac app and MDM leaves them
alone, so nothing is installed twice.

### What Forest accepts

**Packages (`.pkg`).** Flat packages, as `pkgbuild` and `productbuild` make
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
after an hour, three times; after that the agent waits for a new version.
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
signature and packages without an app are marked failed with the reason; the agent can install all of them.

The package is installed as an ordinary app, not as a managed one, so it
stays when the Mac leaves Forest. Forest needs a public HTTPS address with a
certificate Macs trust.

### Single-app mode

Not on a Mac: the kiosk setting applies to iPhone, iPad, Apple TV and
Android only.

### What has been run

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

| Operation | What it does |
|---|---|
| `apps.upload` | `POST /api/v1/apps/upload?filename=Name.ipa` (or `.apk`, `.pkg`, `.dmg`) with the file as the raw body, or `?source_url=https://...` to have Forest download it (the only way over MCP). Links to private, loopback and link-local addresses are refused. For a disk image Forest cannot read, add `identifier` and `version` (and optionally `build`, `name`). |
| `apps.list`, `apps.get` | The library, and one app with all its versions and signing details |
| `apps.installs` | Every device Forest is installing the app on, with its status |
| `devices.apps` | Every library app on one device |
| `apps.rename`, `apps.delete`, `apps.versions.delete` | Housekeeping |

```sh
curl -H "Authorization: Bearer $FOREST_TOKEN" \
  --data-binary @Kiosk.ipa \
  "https://forest.example.test/api/v1/apps/upload?filename=Kiosk.ipa"
```
