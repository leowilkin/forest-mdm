# Docker Compose

Run commands from `deploy/compose` with Docker Compose v2. Use a different
project name (`-p`) for each independent installation. Preserve that name on
upgrades so Compose finds the existing volumes.

## One machine

```sh
docker compose up --build -d --wait
docker compose logs forest
```

Open http://localhost:8080 and use the latest setup code. Set `PORT` if
8080 is taken. Only loopback is published. This uses SQLite on the `data`
volume, with an automatically generated key. For a prebuilt image, set
`IMAGE` to the image and tag available to you and use `up --no-build`
after pulling it.

## HTTPS for devices

For a **fresh** deployment, point a DNS name at the host and allow inbound
TCP 80 and 443. Review [proxy requirements](proxy.md). The supplied Caddyfile
proxies the entire site. Restrict administration at the edge if necessary.

```sh
umask 077
cp .env.example .env
openssl rand -hex 32
```

Set `DOMAIN` in `.env` to your hostname without a scheme. Paste the generated
text into `FOREST_SECRET_KEY`. Secure a backup now. Keep `TLS_MODE` unset
for automatic public certificates. For local tests only, use `TLS_MODE=local_certs`
and a reserved test hostname mapped to loopback. Caddy then uses its own CA.
To avoid binding public interfaces locally, set `HTTP_PORT=127.0.0.1:8081`
and `HTTPS_PORT=127.0.0.1:8443` and browse directly to the HTTPS port. That
test configuration does not change the advertised device URL.

Pick one database before starting. For SQLite run

```sh
docker compose -f production.yaml up --build -d --wait
docker compose -f production.yaml logs forest
```

For PostgreSQL, generate a **different** random hex string and set
`POSTGRES_PASSWORD`. Use the overlay and profile together on every command.

```sh
docker compose -f production.yaml -f postgres.yaml --profile postgres up --build -d --wait
docker compose -f production.yaml -f postgres.yaml --profile postgres logs forest
```

The profile runs PostgreSQL 17 with a named volume and no published database
port. Its connection uses plain TCP on the Compose network. Keep unrelated
containers off it. For an external database use an override setting
`FOREST_DATABASE_URL` with verified TLS instead of the profile. Switching
databases does not copy data. Changing the initial password in the environment
does not change a database role that already exists.

For several replicas, first set a shared `FOREST_SETUP_CODE` in the protected
`.env` using `openssl rand -hex 16`. Use a secret manager to provision the
file on production hosts. Keep the same `FOREST_SECRET_KEY` and PostgreSQL
database on every replica. Start with the profile command above and add
`--scale forest=3` after `up`. Preserve that flag when recreating containers.
Check the logs for the same setup code and `database=postgres` on all
replicas before creating one administrator. Never scale the SQLite service.

Open `https://<DOMAIN>`, create the administrator and finish setup.
Caddy stores certificates and keys in `caddy_data`. Forest trusts only the
last forwarded address and has no published ports. The proxy overwrites
incoming address headers. Put Caddy directly on the edge for accurate addresses.

For Windows discovery, set `WINDOWS_HOST=enterpriseenrollment.example.org`
using the users' email domain, add its DNS record and repeat `up -d` with the
same files. Caddy serves both hosts and obtains certificates for both. Leave
the variable empty to disable the alias. It only routes requests. Check the
Windows channel in your build before using it.

When converting an existing local installation, reuse the volume and its
original `secret.key` value. Read [backup and upgrade steps](operations.md)
before changing the deployment. Never generate a replacement key for existing data.

## Image build

From the repository root, `docker buildx build --load -t forest:local
--build-arg VERSION="$(git describe --always --tags --dirty)" .` builds for
the host. Use `--platform linux/amd64,linux/arm64 --output type=oci,dest=forest.tar`
in place of `--load` with an OCI-capable builder for a multi-platform archive.
The build uses a frozen pnpm lockfile when `web/package.json` exists, then
embeds the console. With Go sources in `cmd/forest-agent` it builds Linux,
macOS and Windows downloads for amd64 and arm64. The runtime has no shell.
Run with `--read-only`, a `<volume>:/data` mount writable by UID/GID 65532
and `--stop-timeout 90`.
