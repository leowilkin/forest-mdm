---
title: Forest documentation
description: Install Forest, enroll devices and manage them. Guides, reference and help articles for administrators.
template: splash
hero:
  tagline: Run your own device management server. Install Forest, enroll Macs, iPhones, iPads, Windows PCs, Android devices and Linux computers, and manage them from one console.
  actions:
    - text: Start with the quickstart
      link: /docs/start/quickstart/
      icon: right-arrow
    - text: Get help
      link: /docs/help/troubleshooting/
      variant: minimal
---

## New to Forest

- [What Forest is](start/what-is-forest.md) and what it does on each platform.
- [Quickstart](start/quickstart.md): a server on your own computer and a signed-in console in a few minutes.
- [Concepts](start/concepts.md): devices, channels, people, teams, groups, policies and commands, and how they fit together.
- [Enroll your first device](start/first-device.md).

## Run the server

- [Choose how to deploy](self-hosting/overview.md), then follow [Docker Compose](self-hosting/compose.md) or [Kubernetes](self-hosting/kubernetes.md).
- [Give Forest a stable HTTPS address](self-hosting/https-and-proxies.md) before you enroll devices.
- [Configuration reference](self-hosting/configuration.md) and [security](self-hosting/security.md).
- [Back up and upgrade](self-hosting/backups-and-upgrades.md).

## Enroll devices

- [What each platform supports](platforms/overview.md).
- [Enrollment links](platforms/enrollment-links.md).
- [Apple](platforms/apple.md), [Windows](platforms/windows.md), [Android](platforms/android.md) and [Linux](platforms/linux.md).
- [The Forest agent](platforms/agent.md) for computers.

## Manage devices

- [Devices and inventory](manage/devices.md), [people and teams](manage/people-and-teams.md) and [groups](manage/groups.md).
- [Policies](manage/policies.md) and the [policy settings reference](manage/policy-settings.md).
- [Commands](manage/commands.md), [scripts](manage/scripts.md) and [apps](manage/apps.md).
- [Console users and roles](manage/users-and-roles.md).

## Automate

- [API overview](api/overview.md) and [authentication](api/authentication.md).
- [Connect an MCP client](api/mcp.md).
- [Every operation](api/operations.md).

## Get help

- [Troubleshooting](help/troubleshooting.md).
- [Frequently asked questions](help/faq.md).

## Work on Forest

- [Development setup](contributing/development.md).
- [Architecture](ARCHITECTURE.md).
