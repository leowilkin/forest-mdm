---
title: What is Forest?
description: What Forest manages, how it reaches your devices, and what it does not do.
sidebar:
  order: 1
---

Forest is a self-hosted device management (MDM) server. You run it on your own
machine or cluster, enroll your organization's computers, phones and tablets,
and then see their state, set rules for them and act on them from one web
console.

It is written for the person who looks after the devices of a school, a club or
a small company. You do not need to have used an MDM before.

## What you can do with it

- **See your devices.** Model, serial number, OS version, storage, encryption,
  installed software and when each device was last heard from. What is reported
  depends on the platform. See [devices](../manage/devices.md).
- **Set rules with policies.** Passcodes, disk encryption, the firewall, screen
  lock, updates, Wi-Fi, restrictions, apps and more, assigned to
  [groups](../manage/groups.md) of devices. See [policies](../manage/policies.md).
- **Check compliance.** Forest compares what devices report with what your
  policies ask for. See [compliance](../manage/compliance.md).
- **Act on a device.** Lock it, restart it, send a message, run a script, or
  erase it, where the platform allows. See [commands](../manage/commands.md).
- **Install your own apps** on iPhones, iPads, Macs and Android devices. See the
  [app library](../manage/apps.md).
- **Automate it.** Almost everything the console does is also available through
  a REST API and to AI assistants over MCP. See the
  [API overview](../api/overview.md).

## How it reaches devices

Forest talks to a device through a *channel*. There are four:

| Channel | Devices | What it needs |
|---|---|---|
| Forest agent | Linux, macOS and Windows computers, and Android devices set up with the agent as device owner | A server address the device can reach. No vendor account |
| Apple MDM | iPhone, iPad, Mac and Apple TV | A public HTTPS address and an Apple push certificate |
| Windows MDM | Windows 10 and 11 Pro, Enterprise and Education | A public HTTPS address |
| Android management | Android devices, through Google's Android Management API | A Google Cloud service account and a browser-reachable HTTPS address for setting up the enterprise |

One device can use two channels. A Mac, for example, can have Apple MDM for
settings and the Forest agent for scripts. The
[platform overview](../platforms/overview.md) compares what each one can do.

## What runs where

Forest is one program that contains the server, the console and the API. It
keeps its data in SQLite on a single machine, or in PostgreSQL if you want
several copies of the server. See the
[self-hosting overview](../self-hosting/overview.md).

## What it does not do

- **It is not a hosted service.** You run the server, keep it updated and
  [back it up](../self-hosting/backups-and-upgrades.md).
- **It cannot do more than the platform allows.** Each setting and command
  works only on some platforms. The policy editor shows where a setting is
  enforced, and the [settings reference](../manage/policy-settings.md) lists it
  in full.
- **The agent only checks some settings.** It cannot turn on disk encryption on a
  computer or set a passcode rule there, for example. It reports whether the
  computer meets the rule.
- **It does not store disk recovery keys.** No channel sends a FileVault or
  BitLocker recovery key to Forest today. Keep those somewhere else.
- **It cannot join WPA2 Enterprise networks from the Wi-Fi setting.** Use a
  platform-specific profile for those.
- **App removal depends on the platform.** Android Enterprise can uninstall apps
  when they leave the policy. Managed library apps on iPhone and iPad are removed
  when the device leaves management. See the [app library](../manage/apps.md).

## Next

- [Set up a server](quickstart.md)
- [Learn the terms](concepts.md)
- [Look around the console](console-tour.md)
