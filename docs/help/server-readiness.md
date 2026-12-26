---
title: Check server readiness
description: Diagnose a running process whose database is unavailable or a server that fails to start.
sidebar:
  order: 10
---

You need access to the Forest process or its deployment logs. Run these checks from a trusted local route or port-forward. Change the origin if your local listener differs.

1. Check liveness and readiness.

   ```sh
   forest=http://localhost:8080
   curl -i "$forest/healthz"
   curl -i "$forest/readyz"
   ```

2. If `/healthz` returns `200` with `ok` and `/readyz` returns `503` with `database unavailable`, the server is listening but its database ping failed. Verify the configured `FOREST_DATABASE_URL`. For PostgreSQL, check routing and credentials. For SQLite, check that the database and its directory are accessible on the expected writable volume.
3. If the server never starts listening, open its startup logs. Errors beginning with `forest: database:` or `forest: migrate:` point to an initial connection or migration failure. Check the database or volume and whether the database user can apply migrations before restarting. `forest: start windows channel: cipher: message authentication failed` means the instance key does not match the database: [restore the original key](../self-hosting/security.md#protect-the-instance-key).
4. Confirm that `/readyz` returns `200` with `ok`. In the server environment, `forest healthcheck` also exits successfully when its local readiness check gets a 200.

Readiness checks the database connection. See [monitoring](../self-hosting/monitoring.md) and [database configuration](../self-hosting/database.md) for deployment details.
