---
title: Configuration reference
description: Look up every server environment variable and command, including defaults and precedence.
sidebar:
  order: 5
---

Forest reads its environment when it starts. Restart it after editing the service environment. Unset and empty values use the same defaults. For `FOREST_TRUST_PROXY` and `FOREST_DEV`, any nonempty value enables the setting, including `0` and `false`.

## Server environment

| Variable | Default | Effect |
| --- | --- | --- |
| `FOREST_ADDR` | `:8080` | Binds the plain HTTP listener. Use an address such as `127.0.0.1:8080` for a proxy on the same host. Also sets the address used by `forest healthcheck`. Update probes, port mappings and proxy backends if you change the port. |
| `FOREST_DATA_DIR` | `./data`, or `/data` in the image | Base directory for the default SQLite file and generated instance key. Relative paths resolve from the process working directory. |
| `FOREST_DATABASE_URL` | `sqlite:<data-dir>/forest.db` | Accepts a bare file path, `sqlite:` or `sqlite://` followed by a path, or a `postgres://` or `postgresql://` URL. For PostgreSQL use a role that can create and migrate Forest's tables. Percent-encode reserved characters in URL credentials. |
| `FOREST_PUBLIC_URL` | Saved public URL, initially empty | External origin with scheme, host and optional port, such as `https://forest.example.test`. Forest removes trailing slashes. A nonempty environment value takes precedence over the saved value and locks console edits to that field. Use [HTTPS](https-and-proxies.md) for devices. |
| `FOREST_SECRET_KEY` | Existing `<data-dir>/secret.key`, generated on first use if absent | Text used to derive the instance key. The environment value is used as supplied. Forest trims surrounding whitespace when reading the file. Preserve the same value with the database and share it across replicas. |
| `FOREST_SETUP_CODE` | An 80-bit random code generated per process | Authorizes the first administrator. Forest logs the code while the database has no users, including when you supply it yourself. |
| `FOREST_AGENT_DIR` | `<data-dir>/agents`, or `/agents` in the image | Directory for downloadable agent builds. For a source build, point it at `bin/agents` after running `make agents`. |
| `FOREST_TRUST_PROXY` | Off | Uses the last `X-Forwarded-For` entry for the client address, then `X-Real-IP` if the former header is absent or empty. Also marks session cookies Secure outside development. Restrict backend access before enabling it. |
| `FOREST_DEV` | Off | Allows setting a plain HTTP public URL for a non-loopback host in the console and suppresses the Secure flag on session cookies. Leave unset for production. |
| `FOREST_LOG_FORMAT` | Text | Exact value `json` selects structured JSON logs on standard error. The initial setup code is also printed as a plain-text line. |
| `FOREST_LOG_LEVEL` | Info | Exact value `debug` enables debug logs, including raw request paths. These paths can contain credentials. |
| `FOREST_METRICS_ADDR` | Empty, listener disabled | Starts a separate unauthenticated HTTP listener for `GET /metrics`, for example `127.0.0.1:9090`. Keep it on a private interface or network. |

With no `FOREST_PUBLIC_URL`, an administrator can save the address through instance settings. That form accepts HTTPS or plain HTTP for `localhost` and `127.0.0.1` outside development. The environment value bypasses the form validation. Supply a complete origin with no path, query, or fragment.

## Server commands and flags

| Invocation | Behavior |
| --- | --- |
| `forest` or `forest serve` | Starts the server. |
| `forest healthcheck` | Sends an HTTP GET to `/readyz` at `FOREST_ADDR`, with a three-second timeout. For a port-only address it uses `127.0.0.1`. Exits 0 on HTTP 200 and 1 on failure. |
| `forest version`, `forest --version`, `forest -v` | Prints the build version, which defaults to `dev` if the build did not set it. |
| An unknown command or option, including `forest --help` | Prints usage and exits 2. |

Forest uses only the first argument to choose a command and ignores subsequent arguments. Set options in the environment. The Compose interpolation variables are listed in [Docker Compose](compose.md#compose-variables). `FOREST_TEST_DATABASE_URL` is read by the test harness, and `FOREST_URL` and `FOREST_TOKEN` are read by agent tooling.
