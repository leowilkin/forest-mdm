---
title: Remove or unenroll a device
description: Stop managing a device on each platform, and choose between unenrolling, wiping and deleting its record.
sidebar:
  order: 12
  label: Removing devices
---

Decide first what should happen to the device. All three actions need the
administrator role and are in **More actions** on the device page.

| Action | What happens on the device | What happens in Forest |
| --- | --- | --- |
| **Unenroll** | Releases one channel. Android Enterprise removal can erase the whole device unless it is a confirmed personally owned work profile. | The record stays. After the last channel leaves, Forest marks it unenrolled. |
| **Wipe** | The device is erased, or only the work profile on a personal Android phone. | The record stays. |
| **Delete this record** | See below: it depends on the platform. | The record and its command history are gone. Audit log entries remain. |

:::caution[Deleting the record is not the same as unenrolling]
To stop managing a device, unenroll each channel, verify that management has been removed on the device,
and then delete the record.
:::

## Unenroll a device

1. Open the device and check its name.
2. Select **More actions > Unenroll** and confirm. For Android, check the
   [platform details below](#android-enterprise) before confirming. The console
   shows **Unenroll and erase** and asks for the device name when Android is
   marked supervised.
3. Follow the command on the **Commands** tab. Forest expires unfinished
   commands after seven days. On Android Enterprise, **Succeeded** means Google
   accepted the removal. The device can still be offline.
4. When the last channel is removed, the page says "This device is no longer
   managed".
5. Optional: select **More actions > Delete this record** to remove the history.

If a device has several channels, each has to be removed. Forest picks native
management first. Check the "Management" card under **Overview** and wait for
that channel to disappear before sending another unenroll command for the agent. Through the API, `channel` chooses which one.

## Wipe a device

:::danger[Wiping cannot be undone]
Wiping can erase the whole device. Only a confirmed personally owned Android
Enterprise work profile is removed without wiping the whole device. The console
uses the same work-profile label for company-owned work profiles.
:::

1. Select **More actions > Wipe** and verify which device and data will be
   erased. Type the device’s name and confirm.
2. For a Mac, open the command's result and write down the six-digit PIN.
3. Follow the command and verify the wipe on the device if possible. Google may
   accept an Android Enterprise wipe while the device is offline.

Forest cannot wipe Linux computers, or Macs and PCs that only have the agent.

## What happens on each platform

### Apple devices

- **Unenroll** removes the enrollment profile, and with it Forest's settings. On
  iPhone and iPad, library apps and their data are removed too.
- **On the device:** remove the Forest profile in **Settings > General > VPN &
  Device Management**, or on a Mac in **System Settings > General > Device
  Management**. Keep the device online so it can tell Forest.
- **Deleting the record** leaves the profile on the device. Remove it there.
- **Enrolling again:** if the device could not tell Forest that it left, for
  example because it was erased, delete the old record first. Otherwise
  enrollment stops with "This device is already managed."

### Windows PCs

- **Unenroll** takes effect at the PC's next check-in.
- **On the PC:** open **Settings > Accounts > Access work or school**, select the
  account and disconnect it. Windows tells Forest.
- **Deleting the record** does not remove management from the PC. Disconnect the
  account there.
- Disks stay encrypted and the firewall stays as it is.

### Computers with the Forest agent

- **Unenroll** puts back the settings the agent changed, removes its service and
  deletes its enrollment. The program file stays; it does nothing.
- **On the computer**, to remove everything:

  ```sh
  # Linux
  sudo /opt/forest-agent/forest-agent uninstall
  # macOS
  sudo /Library/PrivilegedHelperTools/forest-agent uninstall
  ```

  On Windows, in a Terminal (Admin):

  ```text
  & "$env:ProgramFiles\Forest\forest-agent.exe" uninstall
  ```

- **Deleting the record** makes the agent put back its settings and go quiet
  after about ten minutes. The service stays installed until you uninstall it.
- A firewall the agent turned on stays on, and what scripts did is not undone.

More in the agent reference: [Remove](agent.md#remove).

### Android Enterprise

- **Personally owned work profile:** **Unenroll** and **Wipe** both remove the
  work profile and leave personal apps and data. In the device’s **Overview**,
  check the extra reported facts for `management_mode` of `PROFILE_OWNER` and
  `ownership` of `PERSONALLY_OWNED`.
- **Fully managed, company-owned or unknown ownership:** removal can erase the
  whole device. Forest requires `{"erase": true}` for `unenroll` unless Google
  reports a personally owned work profile. The console sends that confirmation
  only for a device marked supervised. It can therefore refuse unenrollment of
  a company-owned work profile.
- **Company-owned device with a work profile:** to hand it to its user without
  erasing personal data, send the native command
  `{"type": "RELINQUISH_OWNERSHIP"}`.
- **Deleting the record** does not remove management. Forest finds the device at
  Google again and it comes back at the next sync, within about a minute.

### Android with the Forest agent

- **Unenroll** tells the agent to lift its kiosk and restrictions, clear its
  enrollment and give up device ownership. Installed apps and user data stay.
  The console can still show **Unenroll and erase** because it uses the same
  wording for all Android devices marked supervised.
- **Deleting the record** has the same effect at the agent's next contact.
- To enroll the device again, factory-reset it.

## When a device is lost

1. Turn on Lost Mode on a supervised iPhone or iPad, or a company-owned Android
   Enterprise device. Otherwise send **Lock**.
2. Create new credentials for accounts used on the device.
3. Send **Wipe** if you do not expect it back. Forest expires its command after
   seven days without a result. Google can accept an Android Enterprise wipe
   before the device comes online.
4. Keep the record while tracking the wipe. Deleting the record removes the
   command. Check what **Succeeded** means for your channel before relying on it.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| The command stays "Queued" or "Sent to device" | Check when the device last contacted Forest. If it is offline, turn it on and connect it. Read [command delivery](../help/command-delivery.md) if it is online. |
| The command is "Expired" | Seven days passed. Send it again when the device is online, or remove management on the device. |
| An Android device came back after you deleted it | Unenroll or wipe it instead. |
| A device cannot be enrolled again | Check whether the old management is still active on the device. Follow the platform steps above, then use a working [enrollment link](enrollment-links.md). |

## Next steps

- [Commands](../manage/commands.md)
- [Devices](../manage/devices.md)
