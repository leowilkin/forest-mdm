---
title: Troubleshooting
description: Find the next step for a Forest setup, enrollment or device management problem.
sidebar:
  order: 2
---

Use the article that matches what you see. If you manage the server and several people report the same problem, first check whether Forest is reachable and ready.

| What you see | Where to start |
| --- | --- |
| The setup code is missing or rejected | [Find the current setup code](setup-code.md) |
| Sign-in fails or you forgot your password | [Get back into the console](sign-in.md) |
| A device says **Never seen** or **Last seen** stopped changing | [Restore device check-in](device-check-in.md) |
| **This link does not work any more** | [Fix an enrollment link](enrollment-link.md) |
| A command stays **Queued**, shows **Failed** or expires | [Check command delivery](command-delivery.md) |
| A device's policy shows **Nothing applies** or **Failed** | [Check policy status](policy-status.md) |
| The server shows a placeholder page or an agent download is missing | [Find the missing console or agent build](missing-builds.md) |
| `/readyz` fails or Forest never starts listening | [Check server readiness](server-readiness.md) |
| Devices stopped checking in after the server address changed | [Restore access after an address change](server-address-change.md) |
| MCP rejects the connection or a tool is missing | [Check the MCP connection](../api/mcp.md#if-something-goes-wrong) |
| Device traffic works but the metrics URL returns the console | [Check the metrics listener](../self-hosting/monitoring.md) |

When reporting a problem, include the Forest version, the platform and channel if it involves a device, the exact message and when it appeared. Share redacted logs privately. Remove credentials, setup codes, enrollment URLs, device identifiers and personal information.
