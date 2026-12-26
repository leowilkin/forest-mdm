---
title: Settings
description: Change the organization name and server address, manage access, connect an AI assistant and look up the version.
sidebar:
  order: 12
---

**Settings** has six tabs. Everyone can open them and manage their own account. Only
administrators can change the organization, accounts and tokens.

## General

| Field | What it is for |
|---|---|
| **Organization name** | Shown to people on the enrollment page and on managed devices |
| **Server address** | The address devices use to reach Forest. Enrollment links are built from it |

Select **Save** when you are done.

If `FOREST_PUBLIC_URL` is set in your deployment, the address is read-only here. Change
it there. See [configuration](../self-hosting/configuration.md).

:::caution[Changing the address]
Devices that are already enrolled keep using the old address. Change it only if the old
address keeps working, or you are ready to enroll them again. See
[changing the server address](../help/server-address-change.md).
:::

An address such as `http://localhost:8080` works only for the agent on the same
computer. Apple and Windows MDM need a trusted HTTPS address the devices can
reach. Android Enterprise signup uses HTTPS for the browser callback, and
library apps need an HTTPS address the Android devices can reach.

## Console access

The accounts that can sign in, and what each role can do. See
[console users and roles](users-and-roles.md).

## API tokens

Tokens for scripts, integrations and assistants. See
[API tokens](users-and-roles.md#api-tokens).

## AI assistant

Connects an assistant that supports the Model Context Protocol (MCP):

1. Create an [API token](users-and-roles.md#api-tokens). Its role and scopes are the
   most the assistant can do. Start with a Viewer token without write scopes.
2. Copy the **MCP address**, or one of the ready-made configurations, and put your
   token in place of the placeholder.
3. Ask the assistant something, such as which devices have not checked in this week.

The tab also has the address of the OpenAPI document for the REST API. See
[MCP](../api/mcp.md) and the [API overview](../api/overview.md).

## Your account

- **Account security**: second factor, recovery codes, sign-out after inactivity and
  active sessions. See [second factor](users-and-roles.md#second-factor).
- **Change your password**: signs you out everywhere else.
- **Appearance**: **Match my device**, **Light** or **Dark**, for this browser.

## About

The Forest version, the database in use, the server address and the ways to manage
devices that this server has. Include the version when you ask for help.

## If something goes wrong

| Message | What to do |
|---|---|
| `the address is set by FOREST_PUBLIC_URL; change it in your deployment` | Change the environment variable and restart Forest |

## Operations

| Operation | Role |
|---|---|
| `settings.get`, `server.info` | Viewer |
| `settings.update` | Admin |

## Next

- [Add people to the console](users-and-roles.md)
- [Set up HTTPS](../self-hosting/https-and-proxies.md)
