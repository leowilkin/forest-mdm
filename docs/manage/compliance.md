---
title: Compliance
description: How Forest decides whether a device meets its policies, and how to find and fix devices that do not.
sidebar:
  order: 6
---

Compliance answers one question: does this device meet the policies that apply to
it? Forest works it out from policy results and the facts the device last reported.
Everyone who can sign in can see it.

## The three answers

| Shown as | API value | When |
|---|---|---|
| **Compliant** | `true` | At least one policy applies, no result is outstanding and nothing is wrong |
| **Not compliant** | `false` | At least one check below fails |
| **No result yet** | `null` | The device is not enrolled, no policy applies to it, or it has not reported on every policy and nothing is wrong so far |

## What is checked

A device is not compliant when one of its policies has the status **Failed**. The
reason is the message from the channel, followed by the channel's name.

It is also not compliant when what it reports contradicts a policy, even if the
policy itself was applied:

| Policy setting | Message |
|---|---|
| Passcode required | `no passcode is set` |
| Disk encryption required | `the disk is not encrypted` |
| Firewall on | `the firewall is off` |
| Screen lock after some idle time | `the screen does not lock automatically` |
| Oldest OS version allowed | `OS version X is older than the required Y` |

A fact the device has not reported is not counted against it.

:::caution[What Compliant does not prove]
The server checks the facts above even when a channel cannot enforce the
settings. A device whose only policy shows **Nothing applies** can still be
compliant if its reported facts do not contradict that policy. Look at the
**Policies and compliance** tab to see which policies really took effect.
:::

## Find devices that need attention

- **Overview** shows the number of compliant and non-compliant devices, and lists
  some of them under **Needs attention**.
- On **Devices**, set the compliance filter to **Not compliant**.
- On a policy's **Devices** tab, look for **Failed**.

## Fix a device

1. Open the device and its **Policies and compliance** tab.
2. Read the entries under **Compliance**. Each one names the policy that asks for it.
3. Fix the cause. Some things can only be done at the device, such as choosing a
   passcode, or turning on disk encryption where the agent only checks it.
4. Select **Refresh inventory**, where the platform has it, to get new facts.

The result updates when the device reports. Forest does not send alerts and does
not block a device that is not compliant.

## Over the API

`devices.compliance` returns `compliant`, the list of `issues` and the status of
each policy. `devices.list` accepts the `compliant` filter. Both need the Viewer
role.

## Next

- [Policy statuses explained](policies.md#check-the-result)
- [What each platform enforces or only checks](policy-settings.md)
