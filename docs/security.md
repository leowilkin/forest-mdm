# Security overview

Treat Forest as an administrative system with control over devices.
Restrict administrator access and log access before first startup.
The first user needs the setup code, printed even when configured.
Generated codes contain 80 random bits and change on restart until setup.
Limit access to the setup endpoint until the first administrator exists.

| Role | Access |
| --- | --- |
| Viewer | Inspect inventory, compliance, setup and command status. Sensitive command output and saved scripts are restricted. |
| Operator | Also issue permitted device commands, read and run saved scripts, and see script and native command output and errors. |
| Administrator | Manage access, tokens, policies, channel setup and saved scripts. Required for `run_script`, `raw`, `install_app`, `wipe` and `unenroll`. |

The role required to send a command also limits who can read its payload.
Secret fields such as a new passcode are hidden even from administrators.
Policy script text and custom payloads are administrator-only. Wi-Fi
passwords are never returned. The API reports whether a password is set.
Devices receive only policy sections their channel enforces.

Forest hashes passwords with Argon2id. Browser sessions use HttpOnly,
SameSite=Lax cookies. Cookie-authenticated writes require `X-Forest-Request`.
Use HTTPS, leave `FOREST_DEV` unset and configure [proxy trust](proxy.md).
Changing a password ends the user's other sessions. API bearer tokens are
stored hashed. Give integrations separate expiring tokens with the smallest
role they need. Revoke lost tokens immediately.

Secret settings, policy specs, command payloads, results and errors are
encrypted with the instance key. Other data, including inventory and audit
metadata, still needs protected storage. Limit access to databases, backups,
environment variables and Kubernetes Secrets. Keep the key recoverable with
the [database backup](operations.md). Do not store secrets in saved scripts.
Treat enrollment links as credentials and revoke them after use.

Review administrative changes through `GET /api/v1/audit`. Avoid debug
logging in production. Audit logs, request paths and client reports can be
sensitive. Review each channel's data flows before enabling it, especially
Android's use of Google's management service.
