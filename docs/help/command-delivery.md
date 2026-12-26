---
title: Check a queued or failed command
description: Read a command's result, restore delivery and decide whether to send it again.
sidebar:
  order: 7
---

Use this if you sent an action from Forest and the target has not responded as expected.

1. Open **Commands** and select the command. **Queued** means the device has yet to take it. **Sent to device** means Forest is awaiting an outcome. For a device managed through Android Enterprise, Forest hands the command to Google, and Google delivers it. A wipe or unenroll shows **Succeeded** as soon as Google accepts it, which can be before the device is online to carry it out. See [removing devices](../platforms/removing-devices.md#what-happens-on-each-platform). Check the device's last contact and [restore check-in](device-check-in.md) if needed. If Apple commands stay queued, check the [push certificate](../platforms/apple-push-certificate.md).
2. If the command is **Failed**, read its error and fix the reported issue. For example, `Windows did not return inventory. Try another refresh.` means you can retry the inventory action after checking the PC's connection. If Forest refuses the command with `none of this device's channels supports the "refresh" command` or the same message for another command type, check the device's supported commands before choosing another action.
3. For a command you no longer want delivered, choose **Cancel** while it is queued. After dispatch, **Stop waiting** marks it canceled in Forest. The command result says `Canceled after the device had taken it. The device may already have carried it out.`
4. If the status is **Expired**, check the message before sending a replacement. Forest expires commands after seven days. It can still record a later device response.

   - `The device did not pick this command up before it expired.`
   - `The device took this command and did not answer before it expired. It may or may not have run.`

## Check that it worked

When you send a replacement, open the new command and look for **Succeeded** or read its result. For actions that erase data or disrupt a device, confirm what happened on the device before repeating a command with an uncertain result. See [commands](../manage/commands.md).
