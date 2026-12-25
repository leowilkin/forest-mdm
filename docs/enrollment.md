# Enroll a device

Set the organization name and [stable HTTPS address](proxy.md) first.
Open the setup guides or call `GET /api/v1/setup/guides`. Check
`/api/v1/channels` for readiness and `/api/v1/capabilities` for the
platform's supported commands and settings. Test on one spare device before
assigning policies to a group.

An administrator creates an enrollment link under Enrollment or through
`POST /api/v1/enrollment-tokens`. Prefer a short expiry and one use, for
example `{"name":"Pilot","max_uses":1,"expires_in_days":1}`. Send it privately
to the intended device. Follow the method shown for its platform. Check the
device record and last contact after enrollment.

## Apple

For Macs, iPhones and iPads, use the Apple guide to generate a signing
request, obtain a vendor signature and upload the MDM push certificate.
Keep the private key private. Renew the original certificate with the same
account before expiry to preserve its topic. Open the enrollment link in
Safari, download the profile and approve installation in system settings.
Request an inventory refresh to test delivery through APNs.

## Windows

Use the Windows PCs guide for Windows 10 or 11 Pro, Enterprise or Education.
Set the enrollment domain and poll interval, then enable enrollment. Configure
[discovery DNS and TLS](compose.md) or enter the server address manually.
Open the enrollment link on the PC. Use the management-only enrollment option
under Accounts, Access work or school. Use the enrollment password shown by
Forest. PCs poll on a schedule. Use Info, Sync to check immediately.

## Android

Follow the Android Enterprise guide to configure a Google Cloud service
account and bind an enterprise. Forest uses Google's Android Management API.
Google processes managed inventory and policies. Choose the appropriate work
profile or fully managed method in the enrollment instructions. Allow a
couple of minutes for synchronization. Removing management from a fully
managed device erases it. On a personal device it removes the work profile.

## Linux and the computer agent

The agent channel covers Linux, macOS and Windows. Check the guide's list of
available downloads. Only use the install command when your build supplies
the agent and installer. A server-only build may show instructions even
though these components are absent. Do not run a downloaded HTML page as
a script. The agent cannot erase a computer.

## Add a second channel

To add the agent to a Mac or PC already in native management, an administrator
can create a single-use, expiring link for the existing device using
`enrollment_tokens.create` with `device_id`. Whoever redeems that link gets
a channel on that record. Keep it private.

Forest never merges records automatically by serial number or UUID. Inspect
`same_hardware` on `devices.get` and verify physical identity independently.
An administrator can use `devices.merge` for two records of the same platform
with no shared channel. Each device can have only one link per channel.
