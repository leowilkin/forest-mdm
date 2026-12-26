---
title: Storage rules
description: Keep queries, migrations and tests compatible with SQLite and PostgreSQL.
sidebar:
  order: 4
---

Forest uses SQLite for a single instance or PostgreSQL for multiple replicas. The [architecture contract](../ARCHITECTURE.md#storage-rules) defines the common SQL subset. Use the shared `Store` and `Tx` query methods under `internal/store`.

| Concern | Rule |
| --- | --- |
| Parameters | Use `?` placeholders. The store rebinds them to `$1`, `$2` and so on for PostgreSQL. |
| IDs and JSON | Use `TEXT` for IDs and serialized JSON. |
| Timestamps | Use Unix milliseconds in `BIGINT` columns and handle conversion with `core.Time`. |
| Booleans and bytes | Use `BOOLEAN` and `BLOB`. The migration runner rewrites `BLOB` as `BYTEA` for PostgreSQL. |
| Upserts | Use `ON CONFLICT (...) DO UPDATE SET x = excluded.x`. Avoid dialect-specific expressions, implicit type coercion and `RETURNING *` shortcuts. |
| Rows | Read and close result sets before another query. Use `collect` for common scan loops. |
| Large files | Use `Store.WriteBlob` and `Store.OpenBlob`. The store keeps large files in `blobs` and `blob_chunks`, writing one statement per chunk of up to 4 MiB. |

## Add a schema change

1. Add a new numbered SQL file to `internal/store/migrations`. Keep applied migration files as they are.
2. Make changes compatible with existing rows and with both engines. The runner applies files in filename order, records completed migrations and serializes each migration across processes. Use a transaction for application changes that must succeed together.
3. Test the change on both databases, including any upgrade behavior for existing databases.

## Test both databases

1. Use `testdb.URL(t)` from `forestmdm/internal/testdb` to allocate a database for a harness. With no override, this returns a temporary SQLite file. With `FOREST_TEST_DATABASE_URL`, it creates an isolated PostgreSQL schema and sets it as the search path.
2. Reuse the returned URL for connections that must share data. Register cleanup for those connections after calling the helper so they close before it drops the schema.
3. Run `make test` once with the variable unset and once with a local PostgreSQL test URL. The account used for the latter needs permission to create schemas. See the [CI commands](development.md#run-the-checks).
