# Operating Forest

## Recovery essentials

Back up the database **and the matching instance key** for the same
installation. Without the key you lose channel credentials, policy contents,
command payloads, output and error text. Keep encrypted copies off the server
with restricted access. Record the Forest version, public URL and deployment
settings. Retain external secrets and Caddy state separately. Never attach a
test restore to production devices or push services.

If you used a generated `/data/secret.key`, the file contains the text to
use as `FOREST_SECRET_KEY` when moving to managed secrets. Copy it without
trailing whitespace and keep its original encoding. If the environment
variable was set, that value takes precedence over any key file.
Generating a new value is not a rotation procedure.

### SQLite

Stop every writer before copying the entire directory, including any WAL
files. For the quick start, run these commands from `deploy/compose`. Protect
the backup directory because it can contain the instance key.

```sh
umask 077
backup=$(mktemp -d)
docker compose stop forest
docker compose cp forest:/data/. "$backup/"
docker compose start forest
```

For a restore use an **empty** volume in an isolated project. With the same
image available locally and `$backup` pointing at the recovered directory, run

```sh
docker compose -p restore create --no-build forest
docker compose -p restore cp "$backup/." forest:/data/
```

In the runtime image there are no maintenance utilities. For volume ownership
use a temporary helper with the restore volume mounted, then start the server
on a free loopback port.

```sh
docker run --rm -v restore_data:/data alpine:3.22 chown -R 65532:65532 /data
PORT=8081 docker compose -p restore up -d --no-build --wait
```

Use the same active Compose files and restore the original key environment
variable if one was used. For Kubernetes, stop the SQLite Deployment, snapshot
the PVC with your storage provider and restore to a new claim. Reference it
with `persistence.existingClaim`. Confirm the mounted files are writable by
65532 before starting.

### PostgreSQL

Use a PostgreSQL client compatible with the server. Set `PGDATABASE`,
`PGHOST` and `PGUSER` for the source, supply credentials securely and keep
the dump private. Pause writes for a coordinated cutover. A custom-format
dump gives a consistent database snapshot.

```sh
umask 077
pg_dump --format=custom --no-owner --file=forest.dump
pg_restore --list forest.dump
```

For the Compose profile, prefix commands with the same files and profile
used at install. The equivalent backup command is

```sh
docker compose -f production.yaml -f postgres.yaml --profile postgres \
  exec -T postgres pg_dump -U forest -Fc forest > forest.dump
```

Restore to a new, empty database owned by the Forest role. After setting
the connection variables for the destination, run

```sh
pg_restore --exit-on-error --no-owner --no-privileges --dbname=forest_restore forest.dump
```

Point an isolated instance of the recorded version at the restored database,
with its original key. For either database verify readiness, sign in, check
inventory totals, open an encrypted policy and check channel status. A green
readiness probe only verifies database connectivity. Review pending commands,
revoked links and credentials that may have been restored to an earlier state
before reconnecting clients. Rehearse restoration regularly.

## Upgrades

1. Back up first. Read the release notes for schema compatibility. Keep the
   same public address, instance key, database and volume.
2. For a published image, set `IMAGE` to the new version and run
   `docker compose pull forest` then `docker compose up -d --no-build --wait`.
   Use the same project, files and profile each time. For source builds,
   update the checkout and run `docker compose up --build -d --wait`.
   For Helm, update image values and use `helm upgrade` with the same release,
   namespace and saved values.
3. Forest applies pending migrations on startup. PostgreSQL serializes
   migrations with an advisory lock. Roll one replica at a time where versions
   can coexist. Otherwise stop writers and bring up one updated instance
   before scaling out. SQLite upgrades require downtime.
4. Check `/readyz`, logs, channel status and a device check-in. If a migration
   prevents rolling back the binary, restore the matching backup and key
   before running the older release. This loses writes since the backup.

## Replicas

Only PostgreSQL supports multiple Forest servers. Share the database, public
URL, `FOREST_SECRET_KEY` and `FOREST_SETUP_CODE`. A generated setup code
belongs to one process. Complete setup once through a restricted endpoint.
Use the [chart](kubernetes.md) for rolling updates. For Compose with the
PostgreSQL profile, set the same secrets in the protected `.env` before
scaling. Keep every backend behind Caddy. Agent polls check for work queued
by another replica about every five seconds.

Each process counts failed sign-ins in memory, up to 10 per address or email
per 15 minutes. Wrong setup codes are also limited per address on each
replica. Configure `FOREST_TRUST_PROXY` and [forward verified client
addresses](proxy.md). Apply a shared edge limit if you need a fleet-wide cap.

## Monitoring and shutdown

`/healthz` checks the HTTP server. `/readyz` also pings storage.
`forest healthcheck` calls readiness with a three-second timeout. On SIGTERM
the main listener stops accepting requests and lets active requests finish for
up to 75 seconds. Give the process 90 seconds before forcefully stopping it.

Metrics are disabled by default. Fleet totals and versions are operational
data, so `FOREST_METRICS_ADDR` starts a separate, unauthenticated HTTP server.
Scrape `GET /metrics` only from trusted networks. Never send public traffic
to this listener. The public URL at that path can return console HTML.

| Series | Interpretation |
| --- | --- |
| `forest_http_requests_total` | Request counter by registered route pattern and status. Parameters like enrollment secrets stay out of labels. |
| `forest_http_request_duration_seconds_sum` and `_count` | Cumulative time and count per route and status. Divide their rates for mean latency. Expect long agent check-ins. |
| `forest_devices` | Current count by platform and status. |
| `forest_commands` | Current count by status. |
| `forest_database_up` | 1 when fleet queries succeed, 0 on error or timeout. Fleet gauges are omitted on error. |
| `forest_build_info` | Version label with value 1. |

Scrape each replica, for example every 30 seconds. Sum request rates across
replicas. Use one replica or the maximum per label set for shared database
counts to avoid double counting. Empty groups produce no series.
