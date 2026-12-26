---
title: Database
description: Choose SQLite or PostgreSQL and understand what Forest stores and migrates.
sidebar:
  order: 6
---

Forest opens its database at startup. Choose a database before setup and keep the original [instance key](security.md#protect-the-instance-key) with it.

| Database | Use it when | What to provide |
| --- | --- | --- |
| SQLite | One Forest process is enough and you want to run without a separate database service. | A durable writable local directory for the database and its SQLite sidecar files. The image defaults to `/data/forest.db`. |
| PostgreSQL | You need several replicas or already run a PostgreSQL service with backups and monitoring. | One shared database and an application role that can create tables and apply migrations. Budget for up to 20 open connections per Forest process, including any overlapping pods during rollouts. |

## Set up storage

1. For SQLite, mount durable storage at the data directory. Forest uses WAL and can open up to eight connections to the file within one process. Keep every other Forest process off that file.
2. For PostgreSQL, supply a `postgres://` or `postgresql://` URL in `FOREST_DATABASE_URL`. Use a database dedicated to Forest and verified TLS for remote connections. The [Compose PostgreSQL overlay](compose.md#use-postgresql) provisions PostgreSQL 17 on its private Compose network. [Helm](kubernetes.md) connects to a database you supply.
3. Start Forest, check the startup log for `database=sqlite` or `database=postgres` (or the equivalent JSON field), and check [readiness](monitoring.md#health-and-readiness).

Forest stores users, device and policy records, enrollment links, commands, audit events, channel state and uploaded app files in the database. App files are stored in chunks, so database storage and backups include the file contents. Downloadable desktop agent builds come from `FOREST_AGENT_DIR`. Save this directory separately if you provide custom builds.

## Schema migrations and database changes

Forest automatically applies pending schema migrations before opening the HTTP listener. Each migration runs in a transaction and is recorded in `schema_migrations`. PostgreSQL uses an advisory lock to serialize concurrent starts. SQLite uses its write lock. If the startup log begins with `forest: migrate:`, check the role's permissions, available storage, and the migration error before retrying.

Changing `FOREST_DATABASE_URL` opens the newly selected database. Forest has no SQLite-to-PostgreSQL or PostgreSQL-to-SQLite conversion command. A new empty database starts first-run setup and has no access to the previous database's fleet. Use the [backup and restore procedures](backups-and-upgrades.md) to recover data into the same database engine.
