---
title: Enrollment links
description: Create a link that lets devices join Forest, limit who can use it, and connect a second channel to a device you already manage.
sidebar:
  order: 2
---

An enrollment link lets a device join your organization. One link works for
every platform: the page it opens detects the device and shows the steps for
it. You need the administrator role to create links, and the server address has
to be set.

:::caution[A link is a secret]
Anyone who has a working link can enroll a device. Send it privately, let it
expire, and limit how many devices can use it.
:::

## Create a link

1. Open **Enrollment** and select **New link**. If the page says "Set the
   server address first", do that under **Settings**.
2. Fill in the form:

   | Field | What it does |
   | --- | --- |
   | Name | How you recognize the link later. Required. |
   | Add devices to a group | Devices that enroll with the link join this group. Only static groups can be chosen. Optional. |
   | Stops working after (days) | 30 unless you change it. Leave it empty for a link that never expires. |
   | Number of devices | How many devices may use the link. Leave it empty for no limit. |

3. Select **Create link**.
4. Copy the "Enrollment link", or show the QR code to the person holding the
   device. **Preview the page devices will see** opens the page.

For one device, use 1 for "Number of devices" and a short expiry.

## What the person sees

The link opens a page that needs no account. It is headed "Set up this device
for" and your organization's name.

1. Forest tries to detect the device ("This looks like a Mac"). If the guess
   is wrong, select **Not right?** when shown, or choose from "Which device
   are you setting up?" when the picker is already open.
2. The page shows the first method for that device. Other methods are listed
   under "Another way".
3. They follow the steps. The device then appears under **Devices**.

| Device | Methods, when the channel is ready |
| --- | --- |
| Mac | "Apple management for Mac", "Install the Forest agent" |
| iPhone, iPad | "Apple management for iPhone and iPad" |
| Windows | "Windows PCs", "Install the Forest agent" |
| Linux | "Install the Forest agent" |
| Android | "Company-owned device (fully managed)", "Personal device (work profile)", "Set up with the Forest agent (no Google)" |

There is no method for Apple TV on this page. See
[Apple TV](apple.md#apple-tv).

### About the QR codes

The QR code in the console holds the link; scan it with a camera app. The codes
on the enrollment page for setting up a **new Android device** are different.
They are read by Android's own setup screen, so open the enrollment page on
another device and hold it in front of the one you are setting up.

## Manage your links

The list shows the state of each link:

| State | Meaning |
| --- | --- |
| Working | Devices can use it. |
| Revoked | An administrator stopped it. |
| Expired | Its time is up. |
| Used up | It has reached its number of devices. |

Use **Copy link** and **Show QR code** on a row to share it again. The row's
menu has:

- **Stop this link working**: nobody can enroll with it any more. It stays in
  the list.
- **Delete**: removes it from the list as well.

Devices that already enrolled stay enrolled in both cases.

Operators can see and share general links. They can see the record for a
device-specific link, but only administrators get its URL. Only administrators
can create, stop or delete links. Viewers cannot list them.

## Connect another channel to a device

Add the agent to a Mac or PC that is already in native management, or the other
way round, without getting a second record. You need the administrator role, and
the device must be enrolled.

1. Open the device. Under "More ways to manage this device", select **Connect**
   followed by the channel’s name, for example **Connect Forest agent**. The
   section appears above the device tabs when another channel is ready for that
   platform.
2. Select **Create the link**. The link is for this device only, works once and
   expires in one day.
3. Open it **on that device** and follow the steps.
4. Check **Overview**, "Management": both channels are listed.

:::danger[Open this link only on the device it was made for]
A compatible device that completes enrollment with this link is connected to
this record and treated as that device.
:::

Through the API, create the same link by giving `device_id`:

```sh
curl -X POST https://forest.example.test/api/v1/enrollment-tokens \
  -H "Authorization: Bearer $FOREST_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name": "Agent for LAB-01", "device_id": "DEVICE_ID"}'
```

`max_uses` is always 1 for such a link, and `expires_in_days` is 1 unless you
give another number.

## Merge two records of the same machine

If a machine enrolled through two channels with ordinary links, it has two
records. Forest never joins them by itself, because a serial number is only what
a device says about itself.

1. Open the record you want to keep. If the other one reports the same serial
   number or hardware identifier, you see "Another record reports the same
   hardware".
2. Make sure they really are the same machine.
3. Select **Merge into this device**, then **Merge records**.

The other record's connections, commands and history move to this device and the
other record is removed. This cannot be undone. Both records must be the same
platform, and they cannot share a channel.

## Create a link through the API

```sh
curl -X POST https://forest.example.test/api/v1/enrollment-tokens \
  -H "Authorization: Bearer $FOREST_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name": "Pilot", "max_uses": 1, "expires_in_days": 1}'
```

| Field | Meaning |
| --- | --- |
| `name` | Required, unless `device_id` is given. |
| `group_id` | A static group that devices join. |
| `device_id` | Makes the link for one existing device. |
| `max_uses` | 0 or left out means no limit on a general link. A device-specific link is always single-use. |
| `expires_in_days` | 0 or left out means no expiry on a general link and one day on a device-specific link. The console’s 30-day default for general links does not apply here. |

The answer has the link in `url`. It is empty until the server address is set.
The other operations are `enrollment_tokens.list`, `enrollment_tokens.revoke`
and `enrollment_tokens.delete`; see [Operations](../api/operations.md).

## If something goes wrong

| Message | What to do |
| --- | --- |
| "This link does not work any more" | It expired, was stopped or is used up. Create a new link. |
| "Enrollment is not ready yet" | No channel is ready. Finish a platform under **Setup**. |
| "This looks like ..., which ... does not enroll with this link." | The channel for that platform is not set up. Finish it under **Setup**, or choose the right device. |
| "We could not check this link" | The page could not reach the server. Check the connection and try again. |
| "this enrollment link was made for a ... device" | The link was made for one device on another platform. Use an ordinary link. |
| "that device is already connected this way; remove the old connection first" | The device already has this channel. [Remove it](removing-devices.md) before connecting again. |
| "this device is already enrolled; remove it from Forest or unenroll it first" | [Unenroll the device](removing-devices.md), then use the link again. |
| "the device this enrollment link was made for no longer exists" | Its record was deleted. Use an ordinary link. |
| "both devices are connected through the ... channel, so they are two different enrollments" | These records cannot be merged. Unenroll the one you no longer need. |

## Next steps

- [Enroll your first device](../start/first-device.md)
- [Groups](../manage/groups.md)
- [Devices](../manage/devices.md)
