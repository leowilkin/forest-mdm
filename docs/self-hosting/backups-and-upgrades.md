---
title: Backups, restore and upgrades
description: Save the database and its instance key, verify recovery, and preserve the fleet when upgrading.
sidebar:
  order: 8
---

Keep a copy of the database and the exact instance key for that installation. Also record the Forest version, public URL and deployment settings. Protect database credentials, proxy certificate state and custom agent builds separately. Encrypt backups and keep recoverable copies away from the server. Use an isolated environment to rehearse restore.

## Back up and restore SQLite

1. Stop every writer and copy the whole directory containing the SQLite database, including any WAL and sidecar files. With the default loopback Compose deployment, run this from `deploy/compose`:

   ```sh
   umask 077
   backup=$(mktemp -d)
   docker compose stop forest
   docker compose cp forest:/data/. "$backup/"
   docker compose start forest
   printf '%s\n' "$backup"
   ```

   Use the same Compose files and project name as your deployment. For a native service, stop it and copy the database directory. If the key file lives in a different directory, copy it separately. If you set `FOREST_SECRET_KEY`, save the environment value even if a key file is present.

2. To restore, use the recorded image and an empty volume in an isolated project. Set `backup` to the recovered directory before running the example. Arrange network isolation before starting the restored process, including blocking its access to production push and management services.

   ```sh
   docker compose -p forest-restore create --no-build forest
   docker compose -p forest-restore cp "$backup/." forest:/data/
   docker run --rm -v forest-restore_data:/data alpine:3.22 chown -R 65532:65532 /data
   PORT=8081 docker compose -p forest-restore up -d --no-build --wait
   ```

   The Forest image has no shell or file maintenance utilities. The helper container sets ownership for the runtime user. If the original used an environment key instead of a key file, provide that exact value to the restore service.

3. On Kubernetes, scale the SQLite Deployment to zero and wait for the pod to stop. Use the storage provider to snapshot or back up the claim. Restore to a new claim and set `persistence.existingClaim` on an isolated Helm release. Ensure the mounted files are writable by UID/GID 65532.

## Back up and restore PostgreSQL

1. Use a PostgreSQL client compatible with the database server. Set `PGHOST`, `PGUSER` and `PGDATABASE` for the source and supply credentials securely. A custom-format dump gives a consistent database snapshot. Stop Forest writers for a coordinated cutover where the last changes must be included.

   ```sh
   umask 077
   pg_dump --format=custom --no-owner --file=forest.dump
   pg_restore --list forest.dump
   ```

   For the bundled Compose PostgreSQL service, the equivalent backup is:

   ```sh
   umask 077
   docker compose -f production.yaml -f postgres.yaml --profile postgres \
     exec -T postgres pg_dump -U forest -Fc forest > forest.dump
   docker compose -f production.yaml -f postgres.yaml --profile postgres \
     exec -T postgres pg_restore --list < forest.dump
   ```

2. Create an empty destination database owned by the Forest role. Set PostgreSQL connection options for that destination and connect as the Forest role. With `--no-owner`, the restored tables belong to the role that runs the restore, and Forest needs to own them to apply migrations. Then restore:

   ```sh
   pg_restore --exit-on-error --no-owner --no-privileges --dbname=forest_restore forest.dump
   ```

3. Run an isolated instance of the recorded Forest version with `FOREST_DATABASE_URL` pointing to the restored database and the original `FOREST_SECRET_KEY` value. For a test with a key file, mount the original file at the expected data path or supply its trimmed text through the environment.

## Verify the restore

1. Keep test restores off production device networks and block egress to production push and management services. A restored instance can have valid channel credentials and background jobs start with the server.
2. Check [readiness](monitoring.md), sign in, compare device totals, open an encrypted policy and check the stored channel settings. The readiness check itself tests only the database. Use a working second-factor method for the test. A passkey tied to the production origin requires that origin.
3. Before replacing production, review pending commands, enrollment links, revoked sessions and credentials that may have reverted to an earlier state. Stop the old server or servers before routing clients to the recovered deployment.

If Forest exits at startup with `forest: start windows channel: cipher: message authentication failed`, the instance key does not match the database, whether or not you manage Windows PCs. Messages that contain `was FOREST_SECRET_KEY changed?` have the same cause. Check that the restore uses the key from the same database. If the service shows first-time setup for an expected populated instance, stop and check the selected filename, volume, claim or database URL.

## Upgrade Forest

1. Read the release notes for migration and mixed-version compatibility. Back up the database and key. Save the active configuration and keep the same public address.
2. Update the image with the same project, volume and database settings.

   | Deployment | How to update |
   | --- | --- |
   | Compose with a prebuilt image | Set `IMAGE` to the new tag. Run `docker compose pull forest` and `docker compose up -d --no-build --wait` using the active project, files and profile. |
   | Compose building from source | Update the checkout to the intended release and run `docker compose up --build -d --wait` with the active options. |
   | Helm | Update the saved image values. Run `helm upgrade` with the same release, namespace, chart, values and Secret. Use `--wait` and follow pod readiness. |
   | Plain Kubernetes manifest | Update its Deployment image and apply your manifest with the existing namespace and claim. Check `kubectl rollout status deployment/forest -n forest`. |
   | Native binary | Replace the binary with the intended version and restart the service with its saved environment and data directory. |

3. Forest applies pending migrations at startup. Plan downtime for SQLite. With PostgreSQL, use rolling updates only when the versions can coexist against the same schema. When compatibility is unknown, stop writers first and start one upgraded replica before scaling back out.
4. Check `/readyz`, logs and channel status. Test a real device check-in. If the previous version cannot read the upgraded database, restore the pre-upgrade backup and matching key before starting the older binary. Restoring to that snapshot loses changes made after it.
