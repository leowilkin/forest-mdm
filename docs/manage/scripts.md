---
title: Scripts
description: Save scripts, run them on computers with the Forest agent, and read their output.
sidebar:
  order: 8
---

Scripts run on Linux, macOS and Windows computers that have the Forest agent. They
run as root, or as SYSTEM on Windows, so they can change anything on the computer.

Admins write scripts. Operators can read and run saved ones. Viewers do not see the
**Scripts** screen.

## Save a script

1. Open **Scripts** and select **New script**.
2. Fill in:
   - **Name**
   - **What it does**: operators read this before they run it
   - **Script**: the text
   - **Interpreter**: leave the default for `sh` on Linux and macOS (or the
     interpreter named in the script's first line) and PowerShell on Windows. `sh`,
     `bash` and `zsh` do not run on Windows
   - **Meant for**: macOS, Windows or Linux
3. Save.

Do not put passwords in a script. Operators can read it.

## Run a saved script

1. On **Scripts**, select **Run** beside the script.
2. Choose the computers. Only enrolled devices of the platforms under **Meant for**
   are listed.
3. Confirm.

Computers that could not take the script are listed with the reason. You can also
start from a device through **More actions**, **Run a script**. Administrators
choose **A saved script**. Operators get the **Saved script** picker directly.

## Run something once

Admins can run text without saving it: open a device, or select several, choose
**Run a script** and then **Write one now**.

**Stop after (seconds)** limits how long it may run. Empty means 5 minutes, and the
longest is 6 hours.

## Read the output

Results are under **Commands** and on the device's **Commands** tab. Up to 256 KB of
output is kept. A script that ends with an exit code other than 0 is shown as
**Failed**.

Deleting a script keeps the results of earlier runs.

## Saved script or policy script?

| | Saved script | Script in a policy |
|---|---|---|
| Runs on | The computers you choose | Every computer the policy applies to, now and later |
| When | When you run it | Once for each version of its text and interpreter, or at an interval |
| Time limit | 5 minutes, up to 6 hours | 10 minutes |
| On failure | Nothing more happens | Tried again after an hour, three times in all; with an interval, at the next one |
| Who can read it | Operators and admins | Admins |

The two are separate. Changing a saved script does not change a policy. See
[policy scripts](policy-settings.md#scripts).

## Example

This script for Linux and macOS shows how full the main disk is:

```sh
#!/bin/sh
set -eu
df -h /
```

## If something goes wrong

| What you see | What to do |
|---|---|
| `none of this device's channels supports the "run_script" command` | [Install the Forest agent](../platforms/agent.md) on the computer |
| `no devices given` | Choose at least one device, or a group that has members |
| `give the script a name` | Fill in the name |
| Your computer is missing from the list | Check **Meant for**, and that the device is enrolled |
| It works in your terminal and not here | The script runs as root or SYSTEM, not as the signed-in person. Use full paths, and do not rely on that person's settings |

## Operations

| Operation | Role |
|---|---|
| `scripts.list`, `scripts.get`, `scripts.run` | Operator |
| `scripts.create`, `scripts.update`, `scripts.delete` | Admin |

`scripts.run` takes `device_ids` or a `group_id`. It does not check **Meant for**:
the script is sent to every computer you name that has the agent.

## Next

- [Commands](commands.md)
- [Run a script on every computer in a group](policies.md)
