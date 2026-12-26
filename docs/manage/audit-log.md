---
title: Audit log
description: See who changed what in Forest, when, and from which address.
sidebar:
  order: 11
---

The audit log records most successful changes made through the console, the API or MCP, and events
such as devices enrolling. Only administrators can read it. Entries cannot be edited
in Forest.

## Read the log

Open **Audit log**. The newest entries are first.

| Column | What it shows |
|---|---|
| **When** | The time |
| **Who** | The account, the API token, the device, or Forest itself |
| **What** | The action. **Details** opens more, where there is more |
| **From** | The IP address |

Behind a reverse proxy, the address is only right when the proxy is configured as
described in [HTTPS and proxies](../self-hosting/https-and-proxies.md).

Use **Show** to narrow the list: **Everything**, **Sign-ins**, **Devices**,
**Commands**, **Groups**, **Policies**, **Enrollment links**, **Scripts**, **People**,
**API tokens**, **Settings** or **Android setup**.

:::note
**People** here means accounts that sign in to the console. Changes to people, teams
and apps have no filter of their own. Find them under **Everything**, or over the API.
:::

The **Activity** tab on a device shows the entries about that device.

## What is recorded

- Successful write operations such as `policies.update`. Operations such as
  `android.sync` skip the automatic audit entry.
- Password checks at sign-in: `auth.password_verified` and `auth.password_failed`.
- Changes and checks of account security: `auth.security`.
- Devices joining and leaving: `devices.enroll` and `devices.unenroll`.
- Connecting the Android enterprise, and devices that Forest accepted, rejected or
  removed there.

Reading is not recorded, and neither is signing out. A change that was refused is not
recorded in the automatic log. Password and selected account-security checks
are logged separately, including failures. An entry names what was changed, but
does not hold the old and new values.

## Over the API

`audit.list` needs the Admin role:

```sh
curl -H "Authorization: Bearer $FOREST_API_TOKEN" \
  "https://forest.example.test/api/v1/audit?action=policies.&limit=50"
```

| Parameter | Matches |
|---|---|
| `action` | Actions that start with this text, such as `people.` or `policies.update` |
| `actor_id` | One account, token or device |
| `target_id` | One device, policy or other record |

Forest has no setting that deletes old entries and no export button. To keep a copy
elsewhere, read the log over the API or include it in your
[database backup](../self-hosting/backups-and-upgrades.md).

## Next

- [Console users and roles](users-and-roles.md)
