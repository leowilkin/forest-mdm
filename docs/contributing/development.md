---
title: Development setup and testing
description: Build Forest locally and run the checks used by continuous integration.
sidebar:
  order: 1
---

Read the [architecture contract](../ARCHITECTURE.md) before changing Forest. The module is `forestmdm`. Install the Go version in `go.mod` (1.27.4). For console work, use Node 24 and pnpm 10.28.0 to match CI. Keep production Go builds compatible with `CGO_ENABLED=0`.

## Start a local server

1. Build the console and the desktop agent downloads if you need them.

   ```sh
   make ui
   make agents
   ```

2. Start the server. With the default configuration, the server listens on port 8080 and uses a local SQLite database. `make run` enables development mode and uses `bin/agents` for downloads.

   ```sh
   make run
   ```

3. Open `http://localhost:8080` and use the setup code printed on the first start. Confirm that `/readyz` returns `ok`.

| Command | Output or check |
| --- | --- |
| `make all` | Build the console, server and desktop agents. |
| `make ui` | Install console dependencies using the frozen lockfile, build the console and copy its output to `internal/webui/dist`. |
| `make build` | Build `bin/forest`. The current console assets are embedded at build time. |
| `make agents` | Cross-compile Linux, macOS and Windows agents for amd64 and arm64 into `bin/agents`. Windows files have the `.exe` suffix. |
| `make android` | With JDK 17+ and the Android SDK, build `bin/agents/forest-agent-android.apk`. |
| `make android-companion` | Build `bin/forest-companion-android.apk` for managed Google Play. |
| `make test` | Run `go test ./...`. |
| `make lint` | List Go files needing formatting, then run `go vet ./...`. CI fails if the formatting list is nonempty. |

If the console shows `The server is running, but this build does not include the web console.`, run `make ui` and rebuild or restart `make run`. See [missing builds](../help/missing-builds.md).

## Run the checks

1. Run the Go formatter check, vet, build and test suite.

   ```sh
   gofmt -l .
   go vet ./...
   make build
   go test -race -count=1 ./...
   ```

2. Run the suite again with `FOREST_TEST_DATABASE_URL` set to a local test PostgreSQL instance. CI uses PostgreSQL 17.

   ```sh
   FOREST_TEST_DATABASE_URL='postgres://forest:forest@127.0.0.1:5432/forest_test?sslmode=disable' \
     go test -count=1 ./...
   ```

3. For console changes, run the console checks.

   ```sh
   (
     cd web
     pnpm install --frozen-lockfile
     pnpm lint
     pnpm test
     pnpm build
   )
   ```

4. If you changed deployment packaging, CI lints the chart with Helm 3.19.0, compares the default rendered manifest to `deploy/kubernetes/forest.yaml`, renders the PostgreSQL scaling configuration and verifies that scaling SQLite to two replicas is refused. The image job builds the Linux amd64 and arm64 container.

## Write a test

Start with the harness in `internal/api/api_test.go`. Start the real HTTP handler with `httptest` and drive the same REST, MCP or device protocol entry point as a real caller. Use fictional identities and keep external requests out of tests. Stub dependencies that would normally talk to an external service. Use [the database test helper](storage-rules.md#test-both-databases) for SQLite and PostgreSQL coverage.
