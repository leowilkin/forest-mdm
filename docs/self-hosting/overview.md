---
title: Self-host Forest
description: Choose a deployment, prepare storage and HTTPS, and build the server image.
sidebar:
  order: 1
---

Forest runs as one server binary. Its HTTP listener serves the console, REST API, MCP and device protocols. The database holds your fleet records and uploaded app files. An instance key protects stored secrets.

## Choose a deployment

| If you need | Start here | Requirements |
| --- | --- | --- |
| A trial on one computer | [Docker Compose on loopback](compose.md#try-forest-on-one-computer) | Docker with Compose v2, the source checkout or a compatible image, and a free local port. Uses SQLite. |
| A single host that devices can reach | [Docker Compose with Caddy](compose.md#publish-forest-over-https) | Docker with Compose v2, persistent volumes, a DNS name, and HTTPS. SQLite is the simplest option. |
| A deployment on an existing cluster | [Kubernetes](kubernetes.md) | Kubernetes 1.26 or later for the chart, an image your nodes can run, storage for SQLite or a PostgreSQL service, and an HTTPS entry point for devices. Use Helm for configurable deployments. |
| Several Forest servers | [Scaling](scaling.md) | One shared PostgreSQL database, one shared instance key, one device-facing origin and a proxy or load balancer. |
| A binary managed by your own service manager | Build from source using the steps below | Go 1.27.4 and Make, plus Node.js and pnpm to build the console. Provide persistent storage, environment variables and an HTTPS proxy. |

## Prepare an installation

1. Decide which [database](database.md) to use and where it will live. Reserve space for app uploads and backups as well as inventory and audit records.
2. Choose the [HTTPS address](https-and-proxies.md) devices will use before enrolling them. Check DNS and certificate trust from the networks where those devices run.
3. Restrict access to server logs before startup. Use the setup code to create the first administrator, then complete account verification in the console.
4. Save the [instance key and database together](backups-and-upgrades.md) and check [readiness](monitoring.md) before enrolling a device.

## Build and run the binary

From the repository root, build the console first so the server embeds it. Build the downloadable desktop agents if you use that enrollment method.

```sh
make ui
make agents
make build
FOREST_ADDR=127.0.0.1:8080 FOREST_AGENT_DIR="$PWD/bin/agents" ./bin/forest serve
```

Open `http://localhost:8080` for local setup and find `Forest setup code:` in the terminal. To run the server as a service, give it a writable data directory and set the [production environment](configuration.md) before enabling the [HTTPS proxy](https-and-proxies.md).
