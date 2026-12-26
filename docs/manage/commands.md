---
title: Commands
description: Lock, restart, message, erase and otherwise act on devices, and see what each platform supports and what the person at the device notices.
sidebar:
  order: 7
---

A command is a one-time action on a device. It waits in a queue until the device
checks in or the channel hands it to Google. A command without a result expires
7 days after creation. Forest can still record a late result.

Operators can send most commands. **Run a script** that you type yourself,
**Install an app**, **Send a native command**, **Unenroll** and **Wipe** need the
Admin role.

## Send a command to one device

1. Open the device.
2. Select **Refresh inventory**, **Lock** or **Send a message**, or open **More
   actions** for the rest. Only commands the device supports are offered.
3. Fill in the form or confirm.

You may be asked to
[confirm your identity](users-and-roles.md#confirming-your-identity) first. **Wipe**,
**Unenroll** and **Send a native command** ask every time.

## Send a command to several devices

1. On **Devices**, select the rows. Filter first if the list is long.
2. Select **Send a command** and choose it.
3. Read the result. Devices that cannot run the command are skipped and listed with
   the reason.

**Wipe** and **Unenroll** cannot be sent to several devices at once.

## Follow the result

Open the device's **Commands** tab, or **Commands** in the menu for all devices.

| Status | API value | Meaning |
|---|---|---|
| **Queued** | `queued` | Waiting for the device to check in |
| **Sent to device** | `sent` | The channel has taken the command for delivery. The device may not have received it yet |
| **Succeeded** | `succeeded` | The device or provider accepted or completed the action. Read the result for details |
| **Failed** | `failed` | The device refused or could not do it. The reason is shown |
| **Canceled** | `canceled` | Someone stopped it |
| **Expired** | `expired` | The command was not picked up or did not get a result within 7 days |

While a command is queued, **Cancel** stops it. After it was sent, **Stop waiting**
only ends the wait: the device may already have carried it out.

## What each platform supports

### Through the platform's own management

| Command | iPhone, iPad | Mac | Apple TV | Windows | Android (Google) |
|---|---|---|---|---|---|
| Refresh inventory | Yes | Yes | Yes | Yes | No |
| Lock | Yes | Yes | No | No | Yes |
| Restart | Supervised | Yes | Supervised | Yes | Fully managed |
| Shut down | Supervised | Yes | No | No | No |
| Turn on or off Lost Mode | Supervised | No | No | No | Fully managed or company-owned work profile |
| Locate | Supervised, in Lost Mode | No | No | No | No |
| Clear passcode | With an unlock token | No | No | No | Yes |
| Install an app | Yes | Yes | Yes | No | No |
| Send a native command | Yes | Yes | Yes | Yes | Yes |
| Unenroll | Yes | Yes | Yes | Yes | Yes |
| Wipe | Yes | Yes | Yes | Yes | Yes |

### Through the Forest agent

| Command | Linux, macOS, Windows | Android (Forest agent) |
|---|---|---|
| Refresh inventory | Yes | Yes |
| Lock | Yes, with limits | Yes |
| Restart | Yes | Yes |
| Shut down | Yes | No |
| Send a message | Yes | Yes |
| Run a script | Yes | No |
| Unenroll | Yes | Yes |
| Wipe | No | Yes |

A device with two channels can use the commands of both. Forest uses the
platform's own management first and the agent otherwise. Scripts always prefer the
agent. Over the API, `channel` chooses one.

## The commands

### Refresh inventory

Type `refresh`. Asks the device for its details and software. Nobody at the device
notices it.

### Lock

Type `lock`. Locks the screen.

- **Mac, through Apple MDM**: the Mac locks with a six-digit PIN. The PIN is in the
  command's result. Without it the Mac cannot be used, so note it before you hand
  the Mac back.
- **Mac, through the agent**: turns the display off, and works only when the Mac
  asks for its password immediately after that.
- **Linux**: locks graphical sessions. Text consoles and SSH sessions stay open.
- **Windows, through the agent**: every session goes to the lock screen.

### Restart and Shut down

Types `restart` and `shutdown`. Unsaved work may be lost. Through the agent, the
computer waits one minute first; on Linux and Windows people see a warning that
says `Requested by your administrator through Forest`. A device that was shut down
has to be switched on by hand.

### Send a message

Type `message`. The computer agent truncates messages to 2,000 bytes. The person sees a
notification or window. If Linux cannot show a notification, the agent sends
the message to open terminals when `wall` is available.

### Run a script

Type `run_script`. See [scripts](scripts.md).

### Lost Mode

Types `lost_mode_on` and `lost_mode_off`. Locks the device and shows a message, with
an optional phone number and footnote. On iPhone and iPad the device must be
supervised.

### Locate

Type `locate`. Asks a supervised iPhone or iPad for its position. Turn on Lost Mode
first; Apple refuses otherwise.

### Clear passcode

Type `clear_passcode`. On iPhone and iPad it removes the passcode, and works only
when the device has given Forest an unlock token. On Android you can enter a new
passcode. After Forest queues the command, the console shows the requested
passcode once. Note it, select **I have noted it**, then check the command
result to see whether the change took effect.

### Install an app

Type `install_app`, on Apple devices only. The payload takes one of:

| Field | Meaning |
|---|---|
| `id` | The bundle identifier of an App Store app |
| `itunes_store_id` | Its number in the App Store |
| `url` | The HTTPS address of an app **manifest**, not of the app file |

The form's text about other installers does not apply: Windows, Linux and Android
do not support this command. For your own apps use the [app library](apps.md).

### Send a native command

Type `raw`. Passes a command through in the platform's own format, for things Forest
has no button for. Forest checks the payload format. The platform decides
whether it can run the request.

| Channel | Payload |
|---|---|
| Apple MDM | `{"plist": "..."}` with the command dictionary as XML |
| Windows MDM | `{"syncml": "..."}` |
| Android management | An Android Management API command as JSON |

### Unenroll

Type `unenroll`. Removes management. The record and history stay in Forest.

:::danger
Unenrolling a fully managed Android Enterprise device **erases** it. For a
company-owned work profile or unknown ownership, removal can also erase the
whole device. Only a confirmed personally owned work profile is safe to remove
without accepting that risk. See [removing devices](../platforms/removing-devices.md#android-enterprise).
:::

See [removing devices](../platforms/removing-devices.md) for each platform.

### Wipe

Type `wipe`.

:::danger[Wiping cannot be undone]
Wiping can erase the whole device. For Android Enterprise, verify that Google
reports a personally owned device with a work profile before relying on
work-profile-only removal. Check the name and serial number first.
:::

Type the name of the device and select **Wipe this device**. The console says
**Remove the work profile** for any Android Enterprise work profile, including
company-owned devices. That label does not establish ownership. A Mac that is
wiped may ask for the six-digit PIN in the command’s result.

The Forest agent cannot erase a Linux, macOS or Windows computer.

## Who can see what was sent

The payload is hidden from roles that could not have sent the command, with the note
**What was sent is hidden for your role.** Output of scripts and native commands is
visible to operators and admins. Secrets are shown as **Hidden**.

## If something goes wrong

| Message | What to do |
|---|---|
| `none of this device's channels supports the "X" command` | Connect [another channel](devices.md#connect-a-second-channel), or use a different command |
| `this device cannot run "X" through the Y channel` | Leave out `channel`, or choose another |
| `this command requires a supervised device` | The device has to be supervised, which is set up when the device is prepared |
| `the device has not supplied a passcode unlock token` | The passcode cannot be cleared remotely |
| `provide an HTTPS app manifest URL` | Give the address of the manifest |
| `wipe cannot be sent in bulk; send it to one device at a time` | Open each device |
| `this command is already STATUS, so there is nothing left to cancel` | Nothing; it finished first |
| It stays on **Queued** | The device has not checked in. See [command delivery](../help/command-delivery.md) |

## Operations

| Operation | Role |
|---|---|
| `commands.list`, `commands.get` | Viewer |
| `devices.command`, `commands.bulk`, `commands.cancel` | Operator, and Admin for the commands named above |

```sh
curl -X POST https://forest.example.test/api/v1/devices/DEVICE_ID/commands \
  -H "Authorization: Bearer $FOREST_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"type": "message", "payload": {"text": "Please restart before Friday."}}'
```

## Next

- [Save scripts to run again](scripts.md)
- [Keep a setting in force with a policy](policies.md)
