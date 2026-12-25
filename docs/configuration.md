# Configuration

Forest reads environment variables on startup. Restart the process after
changes. Empty strings use the default. For presence flags, **even `0` and
`false` enable the flag**. Remove the variable to disable it.

| Variable | Default | Effect |
| --- | --- | --- |
| `FOREST_ADDR` | `:8080` | HTTP listen address, also used by `forest healthcheck` to call `/readyz`. Keep the image port unless changing probes and proxy together. |
| `FOREST_DATA_DIR` | `./data` (`/data` in the image) | Writable directory for local state. Mount durable storage for SQLite or a generated key. |
| `FOREST_DATABASE_URL` | `sqlite:<data>/forest.db` | SQLite file path, `sqlite:/data/forest.db`, `postgres://` or `postgresql://` URL. Use a dedicated database and a role that can migrate tables. Percent-encode credentials. |
| `FOREST_PUBLIC_URL` | Saved address from setup | External HTTPS origin, e.g. `https://mdm.example.org`. Overrides and locks the setting. No path prefix. Trailing slashes are removed. |
| `FOREST_SECRET_KEY` | Generated in `<data>/secret.key` | Exact text used to derive the instance key. Set once with `openssl rand -hex 32` and share across replicas. Preserve it with backups. |
| `FOREST_SETUP_CODE` | 80 random bits per process start | Code for creating the first administrator. Printed even when explicitly set. Set the same value across replicas before initialization or start just one. |
| `FOREST_AGENT_DIR` | `<data>/agents` (`/agents` in the image) | Directory containing the outputs of `make agents`. |
| `FOREST_TRUST_PROXY` | Off | Presence flag. Trusts the last `X-Forwarded-For` address, falling back to `X-Real-IP`, and enables secure cookies outside development. Only behind a trusted proxy. |
| `FOREST_DEV` | Off | Presence flag. Relaxes the Secure cookie requirement. Leave unset in production. |
| `FOREST_LOG_FORMAT` | Text | Set to `json` for structured logs. The setup code also prints as plain text. |
| `FOREST_LOG_LEVEL` | Info | `debug` logs request paths, which may contain enrollment secrets. |
| `FOREST_METRICS_ADDR` | Disabled | Separate HTTP listener serving `GET /metrics`. Use `127.0.0.1:9090` for a local scraper or an isolated network. No authentication. |
| `FOREST_TEST_DATABASE_URL` | Temporary SQLite per test | Test harnesses only. A throwaway PostgreSQL URL whose role can create and drop schemas. Each harness has a private search path. |
| `FOREST_TOKEN` | Unset | PowerShell enrollment command only. Holds the enrollment secret for the agent installer. The server does not read this variable. |

See [Compose](compose.md) for variables used by Compose itself and
[operations](operations.md) for migrating a generated key to a secret.
