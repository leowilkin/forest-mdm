---
title: Docker Compose
description: Run Forest on one computer or publish it through Caddy with SQLite or PostgreSQL.
sidebar:
  order: 2
---

Use Docker with Compose v2 and the Forest checkout. Run the Compose commands from `deploy/compose`. Use the same Compose project name, file list and profiles on later commands so Docker finds the same containers and volumes.

## Try Forest on one computer

1. Build the image and start the loopback-only service.

   ```sh
   docker compose up --build -d --wait
   docker compose logs forest
   ```

2. Open `http://localhost:8080`. Use the latest `Forest setup code:` from the log to create the first administrator and complete account verification.
3. Check `http://localhost:8080/readyz` for `ok`. If another service already uses 8080, set `PORT=8081` when you start Forest and open that port instead.

This deployment saves SQLite and the generated key on the `data` volume. Devices on other computers need a reachable address. For a compatible prebuilt image, set `IMAGE` to an available tag, pull it with `docker compose pull forest` and start with `docker compose up --no-build -d --wait`.

## Publish Forest over HTTPS

For a fresh deployment, point a DNS hostname at the host and allow incoming TCP 80 and 443. Review the [proxy requirements](https-and-proxies.md) before opening access.

1. Create a private environment file.

   ```sh
   umask 077
   cp .env.example .env
   openssl rand -hex 32
   ```

   Edit `.env`. Set `DOMAIN` to your hostname without a scheme and paste the generated value into `FOREST_SECRET_KEY`. Save an exact copy of the key in your secret manager. Leave `TLS_MODE` empty for automatic public certificates.

2. Start the production file by itself for SQLite, or use the [PostgreSQL overlay](#use-postgresql).

   ```sh
   docker compose -f production.yaml up --build -d --wait
   docker compose -f production.yaml logs forest caddy
   ```

3. Open your HTTPS address, such as `https://forest.example.test`, and create the administrator using the latest setup code. Check DNS and TLS from a network where a device will use Forest. Then [enroll a test device](../start/first-device.md).

Caddy keeps certificate state in `caddy_data` and mounts `caddy_config` for its configuration state. Forest's port is private to the Compose network. Caddy forwards the entire site, replaces `X-Forwarded-For` with its immediate peer address and strips `X-Real-IP`. If you add another proxy in front, review which address Caddy sends before relying on Forest's audit addresses or rate limits.

For Windows automatic discovery, set `WINDOWS_HOST=enterpriseenrollment.example.test` using your users' email domain, add the DNS record and rerun `up` with the same files. Caddy serves both hostnames and requests certificates for both. Follow the [Windows setup](../platforms/windows.md) to enable and configure the channel separately.

## Use PostgreSQL

1. For a fresh install, generate a different random hex value with `openssl rand -hex 32` and store it as `POSTGRES_PASSWORD` in the protected `.env`. Keep your instance key in the same deployment.
2. Start both files with the PostgreSQL profile and keep those options on later commands.

   ```sh
   docker compose -f production.yaml -f postgres.yaml --profile postgres up --build -d --wait
   docker compose -f production.yaml -f postgres.yaml --profile postgres logs forest
   ```

3. Check for `database=postgres` in Forest's log before setup. Follow [scaling](scaling.md) if you need more than one Forest process.

The overlay provisions PostgreSQL 17 in `postgres_data`, with plain TCP on the Compose network and no published database port. Keep unrelated containers off that network. Setting a different `POSTGRES_PASSWORD` later does not change the role password in an initialized volume. For an external database, start from `production.yaml` and supply `FOREST_DATABASE_URL` using a separate Compose override. Use verified TLS for the external connection.

## Move a loopback installation behind Caddy

1. [Back up the SQLite volume](backups-and-upgrades.md#back-up-and-restore-sqlite). Save the text of its `secret.key` as `FOREST_SECRET_KEY` in the production environment.
2. Stop the loopback deployment. Start `production.yaml` with the same project name so it reuses `data`. Use the SQLite deployment to keep that database.
3. Open the HTTPS address and sign in. Check that the existing inventory and policies open. Use the original origin for any devices already enrolled there, or plan how to reconnect them before removing it.

## Compose variables

| Variable | Default | Where it applies |
| --- | --- | --- |
| `IMAGE` | `forest:local` | Forest image in both base files. |
| `PORT` | `8080` | Host loopback port in `compose.yaml`. |
| `DOMAIN` | Required | Production Caddy site and the hostname in Forest's advertised HTTPS origin. |
| `FOREST_SECRET_KEY` | Required | Instance key in `production.yaml`. Preserve the original value for an existing database. |
| `FOREST_SETUP_CODE` | Empty | Initial administrator code. Forest generates one per process if empty. |
| `WINDOWS_HOST` | Empty | Optional production Caddy hostname for Windows discovery. |
| `TLS_MODE` | Empty | Caddy global directive. Use `local_certs` only for testing with clients configured to trust Caddy's local CA. |
| `HTTP_PORT` | `80` | Host mapping for Caddy HTTP (container port 8080). |
| `HTTPS_PORT` | `443` | Host mapping for Caddy HTTPS (container port 8443). Port mappings do not change the device URL constructed from `DOMAIN`. |
| `POSTGRES_PASSWORD` | Required with the overlay | Initial database role password. Use a random hex string so it is safe to interpolate in the URL. |

## If something goes wrong

- If Compose reports `set DOMAIN in .env` or `generate a key and save it in .env`, check the corresponding value in `deploy/compose/.env`.
- If Caddy cannot obtain a certificate, inspect its logs, confirm the DNS record and check reachability on ports 80 and 443. For a loopback-only TLS test, use `TLS_MODE=local_certs` and test DNS pointing to loopback. You can set `HTTP_PORT=127.0.0.1:8081` and `HTTPS_PORT=127.0.0.1:8443`. Browse to the HTTPS port explicitly. The advertised origin still uses the hostname with its default HTTPS port.
- If Forest reports `that is not the setup code from the server log`, read the current container's log. By default a newly started process prints a new code for an empty database.

## Build the image separately

Run this from the repository root.

```sh
docker buildx build --load -t forest:local \
  --build-arg VERSION="$(git describe --always --tags --dirty)" .
```

The build embeds the console and packages Linux, macOS and Windows agent binaries for amd64 and arm64. To serve the Android agent APK, see [Android agent setup](../platforms/android-agent.md). The runtime has no shell. If you run it outside Compose, give UID/GID 65532 writable storage at `/data`, use a read-only root filesystem and allow a 90-second stop timeout. See [backups and upgrades](backups-and-upgrades.md) before replacing the image.
