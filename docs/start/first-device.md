---
title: Enroll your first device
description: Create an enrollment link, connect a computer with the Forest agent and send it a first command.
sidebar:
  order: 4
---

This page connects one Linux, Mac or Windows computer with the Forest agent. It
is the quickest way to see Forest work, because it needs no Apple or Google
account. For phones, tablets and native management, start with the
[platform overview](../platforms/overview.md).

You need:

- a [running server](quickstart.md) and an administrator account
- a computer you can test on, with administrator rights on it. Linux computers
  need systemd or OpenRC
- a **Server address** that this computer can reach. An address of
  `http://localhost:8080` works only for the computer Forest runs on

The container image includes the agent for all three systems. If you built the
server yourself, [provide the agent downloads](../platforms/agent.md) first.

## 1. Create an enrollment link

1. Open **Enrollment** and select **New link**.
2. Fill in the fields:
   - **Name**: something you will recognize, such as `First devices`
   - **Add devices to a group**: optional; only static groups can be chosen
   - **Stops working after (days)**: 30 unless you change it
   - **Number of devices**: `1` is enough for this test
3. Select **Create link**, then **Copy link**.

Anyone with a working link can enroll a device. Send it privately.

## 2. Install the agent

Open the link on the computer. Select **Install the Forest agent** if the page offers several methods. Copy the command from the page, because it contains the token of
your link.

On Linux and macOS it looks like this, in a terminal:

```sh
curl -fsSL https://forest.example.test/agent/install.sh | sudo sh -s -- TOKEN
```

On Windows, open Terminal as administrator:

```text
$env:FOREST_TOKEN='TOKEN'; irm https://forest.example.test/agent/install.ps1 | iex
```

## 3. See the device appear

Open **Devices** after installation. The computer appears as **Online** once it
enrolls. Hardware details are sent at enrollment. Further inventory follows at
the agent’s first check-in.

Open it and look at the **Overview** and **Software** tabs.

## 4. Send a command

1. On the device page, select **Send a message**.
2. Type a short message and select **Send message**.
3. Check the **Commands** tab for **Succeeded**, or open a **Failed** result for
   the reason. On macOS and Windows, sign in at the computer first so the agent
   has a session in which to show the message.

A computer without a graphical session has nowhere to show a window. On Linux the
agent uses `wall` to send the message to open terminals when it is available.

## 5. Apply a policy

1. Open **Policies** and select **New policy**.
2. Name it, and choose the groups under **Applies to devices in**. To try it on
   this computer only, [create a static group](../manage/groups.md#static-groups)
   with the computer in it.
3. Turn on the **Screen lock** section and leave **Lock after (idle minutes)** at
   5.
4. Select **Create policy**.

On the device's **Policies and compliance** tab, the policy goes from **Waiting
for device** to **Applied**, or to **Failed** with the reason. On a Mac the
agent only checks the screen lock setting, so **Failed** means the Mac does not
meet it yet.

## Check the agent on the computer

On Linux:

```sh
sudo /opt/forest-agent/forest-agent status
```

On macOS:

```sh
sudo /Library/PrivilegedHelperTools/forest-agent status
```

On Windows, in Terminal as administrator:

```text
& "$env:ProgramFiles\Forest\forest-agent.exe" status
```

## If something goes wrong

| What you see | What to do |
|---|---|
| The device does not appear | Run the status command above. Check that the computer can open the server address in a browser |
| `This link does not work any more` | The link expired, was revoked, or reached its number of devices. Create a new one |
| `Enrollment is not ready yet` | Finish the platform's guide under **Setup** |
| `this device is already enrolled; remove it from Forest or unenroll it first` | Open the device and use **Unenroll**, or delete the old record if the computer was reinstalled |
| The installer says the server has no agent build for this system and processor | Check **Setup**, **Computers with the Forest agent**, **Agent downloads**. See the [agent reference](../platforms/agent.md) |

## Next

- [Find your way around the console](console-tour.md)
- [Organize devices into groups](../manage/groups.md)
- [Enroll other platforms](../platforms/overview.md)
- [Remove a device](../platforms/removing-devices.md)
