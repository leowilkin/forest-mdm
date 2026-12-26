---
title: Check an unsupported or failed policy
description: Use the device result and capability list to correct a policy or its assignment.
sidebar:
  order: 8
---

Use this if a policy does not take effect on an enrolled device.

1. Open **Policies**, select the policy, then open its **Devices** tab. Check the device's **Result** and the channel shown under **Through**. If the console says `This policy is not assigned to a group yet, so it reaches no devices.`, assign it to the correct group. If it says `This policy is turned off, so it is not sent to devices.`, enable it if you want it distributed.
2. **Nothing applies** is the console label for `unsupported`. It means none of the settings in that policy apply through that channel for that platform. Check [supported settings](../manage/policy-settings.md) or `GET /api/v1/capabilities`. Use a supported setting, target a group of compatible devices, or add a channel that supports the setting when available.
3. For **Failed**, use the detail displayed with the result. It comes from the channel and depends on the failure. For example, an Android app compliance detail can include `the app is not installed`. Check the app and device requirements in the [apps guide](../manage/apps.md), then correct the policy or device condition. A changed policy spec creates a new version.
4. If it says **Waiting for device**, [check that the device can contact Forest](device-check-in.md). Review the updated result after the channel reports back.

## Check that it worked

Look for **Applied** on the expected channel and check the setting on the device. A channel can apply the parts it supports while leaving out other parts of the same policy. See [policy assignment](../manage/policies.md).
