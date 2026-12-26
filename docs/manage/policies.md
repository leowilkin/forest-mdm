---
title: Policies
description: Create a policy, assign it to groups, read the result on each device and understand what happens when you change or remove it.
sidebar:
  order: 4
---

A policy is a set of settings that Forest keeps in force on the devices of one or
more [groups](groups.md). Everyone can read policies. Creating, changing and
deleting them needs the Admin role.

Before you start, enroll one device you can test on and put it in a static group
of its own.

## Create a policy

1. Open **Policies** and select **New policy**.
2. Under **Name and assignment**, fill in:
   - **Name**, and a **Description** if you like
   - **Applies to devices in**: choose the groups that should get the policy. A
     policy with no groups can be saved but applies to no devices
   - **Priority**: a number. The higher one wins when policies disagree
   - **Status**: **On: sent to devices**, or **Off: kept here, not sent** while you
     are still working on it
3. Switch sections with a **Not managed** toggle to **Managed** and fill them
   in. For sections such as **Apps** and **Wi-Fi**, add entries directly. Under
   **Restrictions**, choose **Allow** or **Block** for each restriction you
   want to manage.
4. Read the line under each setting. It says where the setting is **Enforced on**,
   where it would work **once** another channel is set up, and where it is **Not
   on**.
5. Select **Create policy**.

Every setting is explained in the
[policy settings reference](policy-settings.md).

:::tip
Make several small policies, such as *Passcode*, *Updates* and *Office Wi-Fi*,
instead of one large one. On Apple devices one setting that cannot be applied makes
the whole policy fail.
:::

## Check the result

Open the policy and its **Devices** tab, or a device's **Policies and compliance**
tab.

| Status | What it means | What to do |
|---|---|---|
| **Waiting for device** | The device has not reported on this version yet | Wait for it to check in. Windows and Android can take longer; see [Windows](../platforms/windows.md) and [Android](../platforms/android.md) |
| **Applied** | The channel applied or checked every setting it supports | Nothing. The detail may hold notes |
| **Failed** | Something could not be applied, or the device does not meet the rule | Read the detail; it says what is wrong |
| **Nothing applies** | Nothing in the policy works through this channel on this platform | Check whether another channel or platform supports it |

The **Through** column identifies which connection each result came through.

:::caution[Applied does not mean every setting works there]
Forest sends each device only the settings its channel supports. The others are left
out, and the status can still be **Applied**. Check the
[support tables](policy-settings.md#where-each-setting-works).
:::

## Which policy wins

When several policies set the same thing on a device:

| Channel | What decides |
|---|---|
| Forest agent | The policy with the highest priority decides each setting. The others say `decided by the higher-priority policy "NAME"` |
| Windows MDM | The highest priority decides each Windows setting |
| Android management | Forest builds one Android policy, filled field by field, highest priority first |
| Apple MDM | Every policy becomes its own configuration profile, and the device combines them. Forest does not choose between them |

On Apple devices, avoid setting the same thing in two policies.

## Change a policy

Open the policy, change it and select **Save changes**. Changing a setting makes a
new version, which is sent to every device it applies to. Changing only the name,
groups or priority does not make a new version.

Until a device reports on the new version, the policy's **Devices** tab marks its
row **For an earlier version of this policy**.

Wi-Fi passwords are never shown again after saving. Leave the field alone to keep
the saved password, or select **Change** to replace it. If you rename the network,
enter the password again.

## Turn off, unassign or delete

- The **On** switch in the list turns a policy off without losing it.
- Removing a group from **Applies to devices in** stops it for that group.
- **Delete** removes the policy.

All three stop the policy on the devices concerned.

## When a policy stops applying

| Channel | What happens |
|---|---|
| Forest agent | Settings the agent changed go back to what they were. A firewall that was turned on stays on. What scripts did is not undone |
| Apple MDM | The configuration profile is removed, and its settings with it |
| Windows MDM | The settings are deleted from the PC. The firewall switches stay as they are, and disks stay encrypted |
| Android management | The settings leave the device's Android policy |

Apps usually stay installed. See
[the app library](apps.md#rename-or-delete-an-app) for the exceptions.

## Who can see what

Viewers and operators see the settings. The text of scripts and the content of
**Advanced** settings are hidden from everyone but administrators.

## If something goes wrong

| Message | What to do |
|---|---|
| `Give the policy a name.` | Fill in the name |
| `a policy named "NAME" already exists` | Use another name |
| `network N needs an ssid` | Fill in the network's name |
| `network "NAME": security must be none, wpa2, wpa3 or wpa2_enterprise` | Correct `security` in your API call |
| `must be between 0 and 64` | Correct the passcode length |
| `kiosk mode needs at least one app` | Add an app under **Apps people can use** |
| `This is not valid JSON. Check for a missing comma, quote or bracket.` | Correct the text under **Advanced** |
| `no app with id ID in the app library` | The app was deleted. Choose another |
| `block an app by its identifier, not by a library app_id` | Enter the package name or bundle identifier |

For problems on the device, look up the message in the
[settings reference](policy-settings.md) or in
[Troubleshooting](../help/troubleshooting.md).

## Operations

| Operation | Role |
|---|---|
| `policies.list`, `policies.get`, `policies.status`, `policies.capabilities` | Viewer |
| `policies.create`, `policies.update`, `policies.delete` | Admin |

This request creates a passcode policy for one group:

```sh
curl -X POST https://forest.example.test/api/v1/policies \
  -H "Authorization: Bearer $FOREST_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "Passcode",
    "group_ids": ["GROUP_ID"],
    "spec": {"passcode": {"required": true, "min_length": 8}}
  }'
```

## Next

- [Every policy setting](policy-settings.md)
- [How compliance is decided](compliance.md)
