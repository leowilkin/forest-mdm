---
title: Find the current setup code
description: Recover a missing or rejected first-run code while Forest is still uninitialized.
sidebar:
  order: 3
---

Use this if you run Forest and the console is asking you to create the first administrator.

1. Open `/api/v1/setup/status` on your Forest origin. If it returns `initialized: true`, open the console and sign in. The setup endpoint rejects another attempt with `this instance is already set up; sign in instead`.
2. If `initialized` is false, find the current process's `Forest setup code:` entry in its startup output. If your deployment sets `FOREST_SETUP_CODE`, use the current configured value instead. Share the same configured value across replicas.
3. Enter the code in the console or [submit it through REST](../api/authentication.md#create-the-first-administrator-through-rest). Confirm that `initialized` changes to true and finish account verification.

## If something goes wrong

- `setup_code: that is not the setup code from the server log` means the code differs from the current one. Forest generates a fresh code on restart when `FOREST_SETUP_CODE` is unset. You can restart an uninitialized instance to obtain a new generated code. Case, spaces and dashes do not affect the match. There is no timer on the setup code.
- If Forest says `too many wrong setup codes; wait a few minutes`, wait 15 minutes after the last failed attempts, then use the current code. Each replica counts wrong guesses per source address.
- If setup reappears after an upgrade or restart, check that Forest opened the expected database and volume before creating an account. See [database configuration](../self-hosting/database.md).
