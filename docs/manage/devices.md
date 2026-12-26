---
title: Devices
description: Find a device, read what it reports, assign it, connect another channel, merge duplicate records and delete old ones.
sidebar:
  order: 1
---

**Devices** lists every device that was ever enrolled and not deleted. Everyone
who can sign in can see it. Editing details and sending most commands needs the
Operator role. Merging and deleting records needs the Admin role.

## Find a device

Search matches the name, serial number, model and owner. Narrow the list with the
filters for platform, status, compliance, group and connection. **Clear filters**
resets them. The page address holds the filters, so you can bookmark or share a
view with someone who can sign in.

| Column | What it shows |
|---|---|
| **Name** | The name in Forest, with the model and serial number |
| **Platform** | macOS, iOS, iPadOS, tvOS, Android, Windows or Linux |
| **OS version** | As last reported |
| **Owner** | The person or team the device is assigned to |
| **Compliance** | **Compliant**, **Not compliant** or **No result yet**. See [compliance](compliance.md) |
| **Last seen** | **Online** if Forest heard from the device in the last 15 minutes, otherwise when it was last heard from |

The status filter has three values:

- **Enrolled**: connected through at least one channel.
- **Unenrolled**: no longer managed. The record and its history are kept.
- **Waiting for approval**: reserved. Forest has no approval step today, so no
  device needs you to approve it.

To act on several devices, select their rows. You can then **Send a command** or
**Add to group** (static groups only). See [commands](commands.md) for what can be
sent to many devices at once.

## Read the device page

| Tab | What it shows |
|---|---|
| **Overview** | Hardware, system, security, network, how the device is managed, and notes |
| **Software** | Installed software, with a filter |
| **Policies and compliance** | Reasons the device is not compliant, and the status of each policy |
| **Commands** | Commands sent to this device, with results |
| **Activity** | Audit entries about this device (Admin only) |

A fact that is missing was not reported. Forest does not guess: if a channel cannot
tell whether the disk is encrypted, the value stays unknown and is not held
against the device.

These are the facts a device can report. No platform reports all of them.

| Area | Facts |
|---|---|
| Hardware | Architecture, processor and cores, memory, disk size and free space, battery |
| System | Hostname, OS name, version and build, kernel, last user, uptime, agent version |
| Security | Disk encryption, firewall, passcode, automatic screen lock, supervision, secure boot, automatic updates and pending updates, rooted or jailbroken |
| Network | IP addresses, MAC addresses, public address, IMEI, phone number |

*Supervised* means an Apple device in supervised mode, or an Android device that
is fully managed. Many Apple settings need it.

**View everything else the device reported** opens values that have no field of
their own.

### Get fresh details

Select **Refresh inventory**. The request is sent the next time the device checks
in. Devices also report on their own: the agent and each platform have their own
schedule. Android devices managed through Google have no refresh command.

### Installed software

The **Software** tab lists name, version, publisher and source. For the whole
fleet, open **Software** in the menu, which lists each program
and version with the number of devices that have it.

On Windows, the list of installed software needs the Forest agent.

## Edit details

1. Open the device, then **More actions** and **Edit details**.
2. Change what you need:
   - **Name**: used in Forest only. It does not rename the device itself.
   - **Assigned to**: the [person](people-and-teams.md) who uses it.
   - **Team**: assign the device directly to one team. A device can also have
     a person, whose teams still count for dynamic groups.
   - **Older owner label**: appears only when the device still has an owner
     written as free text. Choosing a person or a team clears it.
   - **Notes**: anything your team should know.
3. Save.

Assignments can change which [dynamic groups](groups.md#dynamic-groups) the
device is in, and so which policies apply to it.

Forest usually keeps the name you set. An inventory report can still replace
it with the hostname if the name equals the serial number or ends in ` device`.

## Connect a second channel

A computer can have both its platform's own management and the Forest agent. The
agent adds scripts, for example, and native management adds settings the agent can
only check.

1. On the device page, find **More ways to manage this device** above the tabs.
2. Select **Connect** for the channel you want, then **Create the link**.
3. Open that link on the device itself and follow the steps.

The link works once and expires after a day. The new channel is added to this
record. If you use an ordinary enrollment link instead, you get a second record
and can merge the two.

## Merge two records of one device

When another record of the same platform reports the same serial number or
hardware identifier, the device page says that **another record reports the same
hardware**.

1. Check that both really are the same machine. Some manufacturers ship several
   machines with the same serial number.
2. Open the record you want to keep.
3. Select **Merge into this device**, then **Merge records**.

The channels, commands, software and group memberships of the other record move to
this one, and blank details are filled in from it. The other record is removed.
Merging cannot be undone.

## Delete a record

:::caution
To release a device, send **Unenroll** for each channel first and verify that
management has been removed. Deleting a record has different effects on
[each platform](../platforms/removing-devices.md).
:::

1. Open the device, then **More actions** and **Delete this record**.
2. Confirm.

This removes the device's details, software list, command history and policy
results. Audit log entries remain. [Removing devices](../platforms/removing-devices.md) explains what
unenrolling does on each platform.

## If something goes wrong

| Message | What to do |
|---|---|
| `choose two different devices` | Pick another record to merge |
| `these devices run different platforms (...) and cannot be the same machine` | They cannot be merged. Delete the record you no longer need |
| `both devices are connected through the X channel, so they are two different enrollments` | Unenroll one of them. If the machine was reinstalled, delete the old record |
| `that device is already connected this way; remove the old connection first` | The device already has this channel. Unenroll it before connecting again |
| `this enrollment link was made for a X device` | Open the link on the device it was made for |

## Operations

| Operation | Role |
|---|---|
| `devices.list`, `devices.get`, `devices.summary` | Viewer |
| `devices.software`, `devices.compliance`, `devices.apps`, `software.list` | Viewer |
| `devices.update` | Operator |
| `devices.merge`, `devices.delete` | Admin |

`devices.list` can also filter by `person_id` (use `none` for devices without a
person), `team_id` and `channel`, and sort by `name`, `platform`, `os_version`,
`model`, `status`, `user`, `last_seen`, `enrolled` or `created`. Put `-` in front
to reverse the order.

## Next

- [Send a command](commands.md)
- [Assign devices to people](people-and-teams.md)
