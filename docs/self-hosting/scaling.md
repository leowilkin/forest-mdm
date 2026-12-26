---
title: Run several Forest replicas
description: Share PostgreSQL and the instance key, then verify traffic and device check-ins across replicas.
sidebar:
  order: 10
---

Use several Forest processes when you need more than one server behind a proxy or load balancer. All replicas must share a PostgreSQL database and the same exact instance key. The database and shared entry point also need their own availability plan.

## Before scaling up

1. Verify the current Forest startup log reports PostgreSQL. If it reports SQLite, keep a single Forest process against that database. See [database options](database.md) before changing the backend.
2. Share `FOREST_DATABASE_URL`, `FOREST_SECRET_KEY` and the public origin across replicas. Use consistent agent binaries and keep node clocks synchronized for time-limited enrollment, verification and device challenges.
3. For a new installation, complete first-admin setup through one restricted replica, then scale up. If several replicas start before setup, supply one `FOREST_SETUP_CODE` so they all accept the same code, and direct the one setup request to a single replica. The setup mutex is process-local.
4. Keep backends private and use [verified client forwarding](https-and-proxies.md) at the edge. Reserve up to 20 PostgreSQL connections per Forest process plus capacity for rollout overlap.

## Add replicas

- **Helm.** Upgrade the existing PostgreSQL release with the same settings and `replicaCount: 3` in the values file. The chart uses rolling updates in PostgreSQL mode. With working cluster CPU metrics and CPU requests, you can instead enable `autoscaling.enabled` and set minimum and maximum replica counts. Use `pdb.minAvailable` to control voluntary eviction. Keep enough spare capacity for drains and upgrades.
- **Compose on one host.** Use the [production PostgreSQL files](compose.md#use-postgresql) and the shared instance key from the existing deployment. Keep the same scale argument on later `up` commands.

  ```sh
  docker compose -f production.yaml -f postgres.yaml --profile postgres \
    up -d --wait --scale forest=3
  ```

  Check that your proxy actually distributes traffic across healthy containers. The supplied Caddyfile targets the `forest:8080` service name as its upstream. Adding containers on one host does not provide host-level failover.

- **Other deployments.** Put all replicas behind the same private proxy target group, use `/readyz` to select ready instances, and allow at least 90 seconds for container shutdown.

## Verify scale-out

1. Check readiness and the startup version and database driver on every replica. Sign in through the shared HTTPS origin, open an encrypted policy and confirm a device can check in and receive a queued command.
2. Observe scrape targets and request rates by replica. Database fleet counts are shared. [Monitoring](monitoring.md#scrape-metrics) explains how to aggregate each metric.
3. Check agent response timing. A queued command wakes a poll immediately when both actions reach the same process. When they land on different replicas, the poll rechecks the database about every five seconds. The resume interval can be visible even with healthy replicas.

Sign-in and setup guess limits are process-local. Configure a shared edge limit if you need enforcement across the deployment. Forest coordinates concurrent schema migrations through PostgreSQL and uses database locks or leases for shared channel work. Keep the original key and the same public address when [upgrading replicas](backups-and-upgrades.md#upgrade-forest).
