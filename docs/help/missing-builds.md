---
title: Restore missing console or agent builds
description: Replace a server without the embedded console or supply a missing agent download.
sidebar:
  order: 9
---

Use this if Forest opens a placeholder page or an agent download fails. If someone else runs Forest, send them the exact message and your device platform.

1. If the page says `The server is running, but this build does not include the web console.`, build the console with `make ui`, then build the server with `make build` and restart with the rebuilt binary. The console is embedded during the Go build. You can also use the [API](../api/overview.md) while the placeholder is present.
2. If the agent setup guide says `This server has no agent builds, so the install commands cannot download anything yet.`, run `make agents`. Point `FOREST_AGENT_DIR` at the directory containing the files and restart if you changed the configured directory. The Makefile writes them to `bin/agents`.
3. If a download reports `this server has no agent build for linux/amd64`, or the same text for another platform, check the corresponding filename in **Setup → Computers with the Forest agent → Agent downloads**. For Linux amd64 the expected file is `forest-agent-linux-amd64`.
4. If you see `this server has no Android agent build`, build the APK with `make android` and place `forest-agent-android.apk` in the agent directory. Follow the [Android agent guide](../platforms/android-agent.md).

## Check that it worked

Reload the console and check **Agent downloads** for the target platform. Open the enrollment link again and follow the new download instructions. See [build commands](../contributing/development.md).
