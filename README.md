<img src="assets/icon.svg" width="64" height="64" alt="">

# Forest MDM

[forest.alphabeti.se](https://forest.alphabeti.se) · [documentation](https://forest.alphabeti.se/docs/) · [website source](marketing/)

Forest is a self-hosted device management server for teams that run mixed
fleets. Track inventory, group devices, assign policies, check compliance and
queue commands from the console, REST API or an MCP client.

The channel model covers Macs, iPhones, iPads, Android, Windows and Linux.
Availability depends on the build and platform. Check the
[platform overview](docs/platforms/overview.md) and the live capabilities before
planning a rollout. Source snapshots can ship without a console, agent binaries
or working native channels.

## Five minutes with Docker

Install Docker with Compose v2 and run this from the repository root.

```sh
docker compose -f deploy/compose/compose.yaml up --build -d --wait
docker compose -f deploy/compose/compose.yaml logs forest
```

1. Find the latest `Forest setup code` line. Anyone with the code can claim
   a fresh server. Keep the logs private.
2. Open [the local console](http://localhost:8080), enter the code and create
   your administrator. Choose a password of at least 10 characters. If the
   page says this build lacks the console, use [API setup](docs/api/authentication.md).
3. Check `curl -fsS http://localhost:8080/readyz` for `ok`. The
   [OpenAPI document](http://localhost:8080/api/v1/openapi.json) describes this build.
4. Set the organization name. Before enrolling other machines, deploy at a
   stable [HTTPS address](docs/self-hosting/https-and-proxies.md) and follow the setup guides.

This starts one loopback-only server with SQLite. The named volume holds the
database and instance key. `docker compose -f deploy/compose/compose.yaml down`
keeps the volume. Adding `-v` destroys it.

## Run Forest

- [Compose with Caddy and optional PostgreSQL](docs/self-hosting/compose.md)
- [Kubernetes with Helm or plain manifests](docs/self-hosting/kubernetes.md)
- [Configuration reference](docs/self-hosting/configuration.md) and [security](docs/self-hosting/security.md)
- [Backups and upgrades](docs/self-hosting/backups-and-upgrades.md), [replicas](docs/self-hosting/scaling.md) and [monitoring](docs/self-hosting/monitoring.md)
- [API and MCP](docs/api/overview.md) and [troubleshooting](docs/help/troubleshooting.md)

The documentation is the markdown in [docs/](docs/index.md), published at
[forest.alphabeti.se/docs](https://forest.alphabeti.se/docs/). `make site` builds it
with the website into `dist/site`.

For development, read the [architecture](docs/ARCHITECTURE.md). Use Go
1.27.4 and `make test`. Run `make ui` before `make build` when the console
sources and pnpm are available. `make agents` needs the agent sources.

## License

the forest source code and website are available under the [apache licence, version 2.0](LICENSE).
