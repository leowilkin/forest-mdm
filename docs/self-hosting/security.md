---
title: Secure a Forest server
description: Protect initial setup, administrator sessions, the instance key and deployment credentials.
sidebar:
  order: 7
---

Forest holds device inventory and can send administrative commands. Before exposing it, protect the setup path, server logs, and the storage used for the database and instance key.

## Create the first administrator

1. Start the server with console access limited to your administrative network or a local port forward. Restrict access to deployment logs and the setup endpoint `POST /api/v1/setup/admin`.
2. Read the current `Forest setup code:` from the server log. Enter it under **Setup code**, provide the account details, then select **Create administrator**. Forest requires a password of at least 10 characters.
3. Complete account verification. Set up an authenticator or a passkey. Passkeys require the configured permanent HTTPS address and are tied to that origin. Save the recovery codes privately.
4. Sign in again to check that you can use the second factor and that the console loads. When adding replicas, complete this setup with one process running. See [scaling](scaling.md).

Forest generates an 80-bit setup code on each process start unless `FOREST_SETUP_CODE` is set. During first-run startup it prints either value to the log. It ignores case, dashes and whitespace when comparing the entered code. Once a user exists, the endpoint responds `this instance is already set up; sign in instead`.

## Protect the instance key

Set `FOREST_SECRET_KEY` to a strong generated value at deployment time, or persist the generated `secret.key` file. This is separate from the setup code. Protect it in the runtime environment, Secret store and backups. If you move a generated file key to the environment, use the same text without surrounding whitespace.

Forest encrypts these values with the instance key:

| Data | Examples |
| --- | --- |
| Policy specs | Wi-Fi credentials, script text and custom payloads in the stored policy. |
| Command data | Payloads, results and error text. |
| Account security state | Factor data and session verification state, including pending challenges. |
| Channel credentials and protocol state | Apple private keys and encrypted channel state, Windows enrollment and management credential material, and Android service account credentials and stored enrollment-code data. |

The instance key also authenticates the tokens in library app download URLs and Apple manifest URLs. Passwords are hashed with Argon2id. Browser session tokens, API bearer tokens and agent secrets are stored as hashes. Treat the entire database as sensitive. Inventory, audit metadata, saved scripts, enrollment secrets and uploaded binaries are examples of data that need storage protection even though Forest seals selected fields. Older unsealed policy and command records can still be read by the store.

A replacement key cannot decrypt existing encrypted data. With a database it has already used, Forest then exits at startup with `forest: start windows channel: cipher: message authentication failed`. If you see that, or a message that contains `was FOREST_SECRET_KEY changed?`, recover the original value or key file and restart. Keep the matching key recoverable with the [database backup](backups-and-upgrades.md).

## Roles and sessions

| Role | Access |
| --- | --- |
| Viewer (`viewer`) | Read inventory, compliance, setup and command status as allowed by each operation. |
| Operator (`operator`) | Also sends permitted device commands, reads and runs saved scripts, and can see restricted script or native command output where permitted. |
| Administrator (`admin`) | Manages access, tokens, policies, channel setup and saved scripts. Required to send commands such as `run_script` with new code, `raw`, `install_app`, `wipe` and `unenroll`. |

Command payload visibility follows command permissions. Secret payload fields such as new passcodes are redacted. Policy script text and custom payloads are limited to administrators, and policy responses report whether a Wi-Fi password is set without returning it.

Browser sessions use an HttpOnly, SameSite=Lax cookie. Use [HTTPS](https-and-proxies.md) with `FOREST_DEV` unset for Secure cookies. Cookie-authenticated writes require `X-Forest-Request`. Sessions expire after 14 days and have a default 30-minute inactivity limit, configurable per account from 5 to 480 minutes. Changing a password ends other sessions for the account. Administrators must complete second-factor verification and other users must verify when they have added a factor. Protected browser writes require verification within five minutes. Certain sensitive actions require a one-use approval for that action within one minute.

Use a separate expiring bearer token for each REST or MCP integration. Choose the smallest role it needs, grant only the write operation IDs it must call, and revoke lost tokens. A token with no write scopes is read-only. See [API authentication](../api/authentication.md) and [users and roles](../manage/users-and-roles.md).

## Rate limits and network access

| Action | Limit |
| --- | --- |
| Incorrect setup code | 10 failures per client address in 15 minutes per Forest process. |
| Failed password sign-in | 10 failures per client address or normalized email in 15 minutes per Forest process. |
| Failed account verification | The account verification handler limits counted failures to eight in a five-minute window. |

If a user sees `too many failed sign-ins; wait a few minutes`, verify the proxy is reporting the correct client address and let the window clear. For a shared cap across replicas, apply a limit at the trusted edge.

1. Restrict access to administration and MCP where practical, and permit device and enrollment requests on the [paths they need](https-and-proxies.md#paths-devices-and-enrollment-users-need).
2. Keep the database and metrics on private networks. Limit access to the data volume, environment, database credentials, backups and server logs. Treat enrollment and app download links as credentials.
3. Keep debug logging off in production and omit sensitive URL paths and queries from proxy logs. Review changes in the [audit log](../manage/audit-log.md).
4. Run the supplied container as its non-root user with the read-only root filesystem and dropped capabilities provided by the deployment files. Allow the channels you use to reach their required services. Review [platform setup](../platforms/overview.md) for channel-specific dependencies.
