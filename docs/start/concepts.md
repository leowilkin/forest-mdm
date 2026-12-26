---
title: Concepts
description: The terms Forest uses, and how devices, groups, policies, commands and people fit together.
sidebar:
  order: 3
---

Read this once before you set up policies. It explains the words the console
uses and how the parts depend on each other.

In short: an **enrollment link** brings a **device** into Forest through a
**channel**. **Groups** collect devices. **Policies** apply to groups and
describe the state you want. **Compliance** is the comparison between that
state and what the device reports. **Commands** are one-time actions.

## Device

A device is one record for one computer, phone, tablet or Apple TV. The
platforms are macOS, iOS, iPadOS, tvOS, Android, Windows and Linux.

The record holds the name, model, serial number, OS version, notes, who the
device is assigned to, and the facts the device last reported. A device is
normally *enrolled* or *unenrolled*. An unenrolled device keeps its record
until an administrator deletes it. Android Enterprise devices held for review
have no device record until they are accepted.

A device counts as online when Forest heard from it in the last 15 minutes.

More: [Devices](../manage/devices.md).

## Channel

A channel is a way of managing a device: the Forest agent, Apple MDM, Windows
MDM, or Google's Android management. Each channel supports its own set of
commands and policy settings on each platform.

A device can be connected through more than one channel, for example a PC with
both Windows MDM and the agent. Then:

- a policy is sent through every channel that supports something in it, and has
  one result for each channel
- a command goes through the platform's own management first and through the
  agent otherwise, except scripts, which prefer the agent

A device has at most one connection per channel. It becomes unenrolled when its
last channel is gone.

More: [Platform overview](../platforms/overview.md).

## People and teams

A **person** is someone who uses devices. A person cannot sign in to Forest
because of this record; people who sign in have a separate
[account](../manage/users-and-roles.md).

A **team** is a set of people, plus any shared devices given to the team itself.
A device can be assigned to one person and to one team.

More: [People and teams](../manage/people-and-teams.md).

## Group

A group is a set of devices. Policies are assigned to groups, never to single
devices or to people.

- A **static** group contains the devices you add by hand.
- A **dynamic** group has a rule, such as "platform is macOS and on the team
  Workshop". Forest works out the members, and they change when devices, people, teams or the rule change.
- **All devices** is built in and cannot be changed or deleted.

To give a policy to a team, create a dynamic group whose rule names the team and
assign the policy to that group.

More: [Groups](../manage/groups.md).

## Policy

A policy is a named set of settings, assigned to one or more groups, with a
priority. It describes a lasting state: Forest sends it to devices that join the
group later, and withdraws it from devices that leave.

When two policies on one device set the same thing, the one with the higher
priority decides. Apple devices are an exception: they get one profile for each
policy and combine them themselves. Give each setting to one policy there.

A saved change to the policy spec makes a new *version*. Forest tracks a result
for each device and channel:

| Status in the console | Status in the API | Meaning |
|---|---|---|
| Waiting for device | `pending` | The device has not reported a result yet |
| Applied | `applied` | The channel carried out, or checked, everything it supports |
| Failed | `failed` | Something could not be applied, or the device does not meet the rule |
| Nothing applies | `unsupported` | No setting in the policy works through this channel on this platform |

:::caution[Applied covers only the supported settings]
If a policy has settings that a device's channel does not support, Forest leaves
them out for that device and does not say so in the status. Check where each
setting works in the policy editor or in the
[settings reference](../manage/policy-settings.md).
:::

More: [Policies](../manage/policies.md).

## Compliance

A device is *compliant* when none of its policies failed and nothing it reports
contradicts them. It has *no result yet* while results are outstanding, or when
no policy applies to it.

More: [Compliance](../manage/compliance.md).

## Command

A command is a one-time action on one or more devices, such as locking the
screen or running a script. Commands wait in a queue until the device checks in
and expire after 7 days.

More: [Commands](../manage/commands.md).

## Script

A saved script can be run on computers as a command. A policy can also contain
scripts, which run on every computer the policy applies to. Those are written in
the policy and are separate from the saved ones.

More: [Scripts](../manage/scripts.md).

## Library app

A library app is an app file you uploaded, with its versions. A policy lists the
app, and Forest installs it on the devices that policy applies to.

More: [App library](../manage/apps.md).

## Enrollment link

An enrollment link opens a page with instructions for connecting a device. It
can expire, be limited to a number of devices, and put new devices in a static
group. A link does not carry policies; those follow from the device's groups.

More: [Enrollment links](../platforms/enrollment-links.md).

## Roles

Everyone who signs in has one role:

| Role | Can |
|---|---|
| Viewer | See devices, people, groups, policies and results. Change nothing |
| Operator | Also act on devices: send most commands, run saved scripts, manage group members and people |
| Admin | Also change policies, groups, scripts, apps, accounts and setup, and erase or unenroll devices |

More: [Console users and roles](../manage/users-and-roles.md).

## Operation

An operation is one thing the server can do, such as `devices.list` or
`policies.create`. The console and REST API use the same operations. MCP exposes those available
to API clients. Operation names appear in audit entries and in API token
write scopes.

More: [All operations](../api/operations.md).

## How it fits together

1. An administrator creates a policy and assigns it to the group *Laptops*.
2. Someone opens an enrollment link on a new laptop and installs the agent.
3. The laptop appears in Forest, and the rule of *Laptops* matches it.
4. Forest sends the policy through the channel. The status is **Waiting for
   device**.
5. The laptop reports back. The status becomes **Applied** or **Failed**, and the
   device becomes **Compliant** or **Not compliant**.

## Next

- [Enroll your first device](first-device.md)
- [Create a policy](../manage/policies.md)
