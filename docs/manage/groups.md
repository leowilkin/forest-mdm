---
title: Groups
description: Collect devices by hand or with a rule, so that policies apply to the right ones.
sidebar:
  order: 3
---

Policies are assigned to groups. A device gets every policy assigned to any group
it is in.

Creating, editing and deleting groups needs the Admin role. Operators can add
devices to static groups and remove them.

| Kind | Shown as | Members |
|---|---|---|
| Built in | **Built in** | **All devices**. It cannot be changed or deleted |
| Static | **By hand** | The devices you add |
| Dynamic | **A rule** | Every device that matches the rule |

## Create a group

1. Open **Groups** and select **New group**.
2. Enter a **Name**, and a **Description** if you like.
3. Under **Members**, choose **I choose them** or **A rule chooses them**. You cannot
   change this later.
4. For a rule, fill in the fields described under [Dynamic groups](#dynamic-groups).
   The sentence below the fields says in words what the rule matches.
5. Save.

## Static groups

Open the group and select **Add devices**. To take devices out, select them in the
list and choose **Remove from group**. You can also select devices on the
**Devices** screen and use **Add to group**.

An [enrollment link](../platforms/enrollment-links.md) can put new devices in a
static group, so that they get its policies as soon as they enroll.

## Dynamic groups

Forest works out the members of a dynamic group itself, when a device reports
something new and when you edit the device, a person, a team or the rule.

A device must match **every** field you fill in. Fields left empty are ignored, and
a rule with no fields matches every device.

| Field | API name | Matches when |
|---|---|---|
| **Platform is any of** | `platforms` | The device runs one of the chosen platforms |
| **Name contains** | `name_contains` | The device name contains this text |
| **Model contains** | `model_contains` | The model contains this text |
| **OS version at least** | `os_version_min` | The OS version is this one or newer |
| **OS version at most** | `os_version_max` | The OS version is this one or older |
| **Owner contains** | `assigned_user_contains` | The name or email of the assigned person contains this text, or the older owner label does |
| **On any of these teams** | `team_ids` | The device belongs to one of the teams, itself or through its person |
| **Supervised** | `supervised` | The device is supervised, or is not |
| Not in the console | `person_ids` | The device is assigned to one of these people |

- Text matches ignore upper and lower case.
- Versions are compared number by number, so `15.10` is newer than `15.9`. A device
  that has not reported a version does not match a version field.
- A device that has not reported whether it is supervised matches neither
  **Supervised only** nor **Not supervised**.
- `person_ids` can be set only through the API. The console keeps the value when you
  edit other fields.

For example, this rule matches Macs on macOS 15 or later that belong to one team:

```json
{
  "platforms": ["macos"],
  "os_version_min": "15.0",
  "team_ids": ["TEAM_ID"]
}
```

## What happens when members change

When a device joins a group, it is sent the group's policies the next time it
checks in. When it leaves, policies that no longer reach it are withdrawn. What
withdrawing does depends on the setting and platform: see
[what happens when a policy stops applying](policies.md#when-a-policy-stops-applying).

The group page lists the **Policies assigned to this group**.

## Delete a group

Open the group and select **Delete**. The devices stay in Forest, but they lose the
policies they had only through this group.

## If something goes wrong

| Message | What to do |
|---|---|
| `give the group a name` | Fill in the name |
| `a group named "NAME" already exists` | Use another name |
| `membership of this group is automatic` | Change the rule instead of adding or removing devices |
| `a static group cannot be turned into a dynamic one; create a new group` | Create a dynamic group and assign the same policies to it |
| `the built-in group cannot be changed`, `the built-in group cannot be deleted` | Create your own group |
| A device is missing from a dynamic group | Compare its details with each rule field. A detail the device has not reported does not match |

## Operations

| Operation | Role |
|---|---|
| `groups.list`, `groups.get` | Viewer |
| `groups.add_devices`, `groups.remove_devices` | Operator |
| `groups.create`, `groups.update`, `groups.delete` | Admin |

## Next

- [Create a policy](policies.md)
