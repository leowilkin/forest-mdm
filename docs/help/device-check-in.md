---
title: Restore device check-in
description: Find out why a managed device stopped contacting Forest.
sidebar:
  order: 5
---

Use this if **Last seen** stopped changing. **Online** means Forest heard from the device in the last 15 minutes. An enrolled device outside that window shows when it was seen or shows **Never seen**.

1. Wake the device, connect it to its usual network and check that its browser can reach the expected Forest HTTPS address. If the address changed, [restore access to the old address](server-address-change.md).
2. In **Devices**, open the record and check **Last seen** and the management channel. If it says **This device is no longer managed**, use a new enrollment link to manage it again. An Android device set up with the [Forest agent](../platforms/android-agent.md#enroll-a-device) must be factory-reset first: it can only be enrolled by scanning the QR code on its first setup screen.
3. For an agent-managed computer, run `forest-agent status` with the privileges used to install the agent. Check the **Server**, **Last contact** and **Last problem** lines if shown. `Server says:  no answer` means the agent could not complete its status request. `Server says:  not enrolled any more` means it needs enrollment again. Follow the [agent guide](../platforms/agent.md).
4. For native management, check the relevant [platform guide](../platforms/overview.md). Apple push depends on a valid push certificate. Native Windows PCs contact Forest on their configured polling interval, which defaults to 60 minutes. A PC can therefore show an older **Last seen** timestamp between normal check-ins. For Android Enterprise, check the Google connection in **Setup** and use the Android sync operation to read device state from Google.

## Check that it worked

Watch **Last seen** for a new timestamp. For an Android Enterprise device, also check whether it appears under held devices if it never entered the fleet. If multiple devices are affected, [check server readiness](server-readiness.md).
