---
title: Tour of the console
description: What each screen in the Forest console is for, and who can use it.
sidebar:
  order: 5
---

The menu on the left has every screen. On a narrow window it is behind a menu
button. What you can change depends on your [role](../manage/users-and-roles.md);
screens and buttons you cannot use are hidden or read-only.

## Around every screen

- **Search or jump to** (`Ctrl` + `K`, or `⌘` +
  `K` on a Mac) finds devices and opens screens.
- Your name and role are at the bottom of the menu, next to the theme button and
  **Sign out**. The theme button switches between following your system, light and
  dark.
- **Confirm access** or **Verify your identity** appears when you change
  something and have not confirmed who you are recently. See
  [confirming your identity](../manage/users-and-roles.md#confirming-your-identity).

## Main screens

| Screen | What it is for | Who sees it |
|---|---|---|
| **Overview** | Numbers for the whole fleet and what needs attention | Everyone |
| **Devices** | Find, filter and act on devices | Everyone |
| **People** | People and teams, and the devices they have | Everyone |
| **Groups** | Sets of devices that policies apply to | Everyone |
| **Policies** | Settings for groups, and the result on each device | Everyone |
| **Apps** | Your uploaded apps | Everyone |
| **Scripts** | Saved scripts | Operator, Admin |
| **Software** | Everything installed across the fleet | Everyone |
| **Commands** | Every command that was sent, with its result | Everyone |

## Administration screens

| Screen | What it is for | Who sees it |
|---|---|---|
| **Enrollment** | Links that let devices join | Everyone; viewers cannot see the links |
| **Setup** | Step-by-step guides for the server and each platform | Everyone; only admins can change things |
| **Audit log** | Who changed what, and when | Admin |
| **Settings** | Organization, accounts, API tokens and your own account | Everyone; accounts and tokens are for admins |

## Overview

The figures at the top count **Enrolled devices**, **Online now**, **Compliant**
and **Not compliant**. Below them:

- **By platform** and **Compliance** break the fleet down.
- **Needs attention** lists devices that do not meet a policy, and devices that
  have not been heard from in over a week.
- **Recent activity** shows the latest audit entries to admins. Others see
  **Recent commands**.

A card with **Continue setup** appears while setup is incomplete. When the fleet
is empty, **Overview** shows enrollment links and instructions in place of the
fleet figures.

## Devices

The list can be searched by name, serial number, model or owner, and filtered by
platform, status, compliance, group and connection. The filters are part of the
page address, so you can bookmark a view.

Select rows to **Send a command** to several devices or **Add to group**. Select a
name to open the device page, with the tabs **Overview**, **Software**,
**Policies and compliance**, **Commands** and **Activity**. Only admins can
read the audit entries in **Activity**.

More: [Devices](../manage/devices.md), [Commands](../manage/commands.md).

## People

Two tabs, **People** and **Teams**. Open a person to see their teams and devices,
or a team to see its people, its shared devices and the groups that follow it.

More: [People and teams](../manage/people-and-teams.md).

## Groups

Each group shows how its members are chosen: **Built in**, **A rule** or **By
hand**. The group page lists the members and the policies assigned to the group.

More: [Groups](../manage/groups.md).

## Policies

The list shows where each policy applies, its priority and an **On** switch. The
policy page has two tabs: **Settings** is the editor and **Devices** shows the
result on each device.

More: [Policies](../manage/policies.md).

## Apps, Scripts and Software

- **Apps** holds the files you uploaded. See the
  [app library](../manage/apps.md).
- **Scripts** holds scripts you can run again. See
  [scripts](../manage/scripts.md).
- **Software** lists each installed program and version with the number of devices
  that have it, as the devices reported it. It is for looking only.

## Commands

The history of commands, filtered by status, command or device. Open one to see
what was sent, the result, and **Cancel** or **Stop waiting** while it is
unfinished.

## Enrollment

Create a link with **New link**, then **Copy link** or **Show QR code**. Each link
is **Working**, **Revoked**, **Expired** or **Used up**.

More: [Enrollment links](../platforms/enrollment-links.md).

## Setup

**Set up Forest** covers the server itself: organization name, address, platforms
and first device. Below it, **What do you want to manage?** has a guide for each
platform, with **Set up**, **Continue** or **Review**. The rings beside **Setup**
in the menu show how many steps are left, and disappear when the server setup is
complete.

## Settings

| Tab | Contents |
|---|---|
| **General** | Organization name and server address |
| **Console access** | Accounts that can sign in |
| **API tokens** | Tokens for scripts and integrations |
| **AI assistant** | How to connect an MCP client |
| **Your account** | Your security, sessions, password and appearance |
| **About** | Version, database and channels |

More: [Settings](../manage/settings.md).

## Next

- [Learn the terms](concepts.md)
- [Create a policy](../manage/policies.md)
