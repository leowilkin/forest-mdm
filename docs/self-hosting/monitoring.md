---
title: Monitoring
description: Use health checks, private Prometheus metrics and logs to monitor a Forest server.
sidebar:
  order: 9
---

Monitor the main HTTP listener and the database separately. Use the private metrics listener for trends and check an actual device check-in when investigating channel problems.

## Health and readiness

| Check | Expected result | What it probes |
| --- | --- | --- |
| `GET /healthz` | HTTP 200 with `ok` | The HTTP listener answers. Use it for liveness. |
| `GET /readyz` | HTTP 200 with `ok`, or 503 with `database unavailable` | The HTTP listener answers and the database ping succeeds. Use it to decide whether to send traffic. |
| `forest healthcheck` | Exit 0 on HTTP 200, otherwise exit 1 | Calls `/readyz` at `FOREST_ADDR` with a three-second timeout. The image uses it as its container health check. |
| `helm test forest -n forest` | The test pod succeeds | Runs the same readiness command through the release Service. |

For a local deployment, run:

```sh
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
```

If readiness responds `database unavailable`, check storage connectivity, the selected database and server logs. A successful readiness response does not test encrypted data, HTTPS at the edge, push credentials or device check-ins.

## Scrape metrics

1. For a host process, set `FOREST_METRICS_ADDR=127.0.0.1:9090` for a local scraper, or bind to an isolated network. Restart Forest. In Kubernetes, set `metrics.enabled=true` to open the listener on port 9090 and add the Service port. Set `networkPolicy.metricsFrom` to permit your scraper. If using Prometheus Operator, enable `metrics.serviceMonitor.enabled` and set labels that match its selector.
2. Verify `GET /metrics` on the **metrics** port, for example `curl -fsS http://127.0.0.1:9090/metrics` on the host. You should see Prometheus text that includes `forest_build_info`. The console listener can return HTML at that path. Keep the unauthenticated metrics port off your public route.
3. Scrape each replica. Sum request rates across replicas and use one replica or a maximum by label set for shared database counts. Summing fleet gauges would count the same fleet several times.

| Series | Type and labels | Meaning |
| --- | --- | --- |
| `forest_build_info` | Gauge, `version` | Value 1 for the running build. |
| `forest_http_requests_total` | Counter, `route`, `status` | Requests served by this process, grouped by the registered route pattern and response status. Tokens in request paths are kept out of the route label. |
| `forest_http_request_duration_seconds_sum` and `forest_http_request_duration_seconds_count` | Summary components, `route`, `status` | Total duration and request count. Divide their rates for mean latency. Agent long polls contribute their wait time. |
| `forest_database_up` | Gauge | 1 when fleet queries complete successfully, 0 when they fail. Those queries have a three-second timeout. |
| `forest_devices` | Gauge, `platform`, `status` | Current device count per platform and status. |
| `forest_commands` | Gauge, `status` | Current command count per status. |

Fleet gauges omit groups without rows and are omitted altogether if a fleet query fails. On a database query error, the metrics response can still succeed over HTTP with `forest_database_up 0`. Check the gauge as well as scrape success.

## Read the logs

1. Read standard error from the host service, `docker compose logs forest` with the active Compose files, or `kubectl logs -n forest deployment/forest`. In a multi-pod deployment, inspect logs for the particular pod where the request failed.
2. Look for the startup version, database driver and listener address. Set `FOREST_LOG_FORMAT=json` for structured ingestion. The chart and plain manifest set JSON format. First-run startup still prints the setup code as a plain-text line.
3. Keep log access restricted. `FOREST_LOG_LEVEL=debug` writes method, request path, status and elapsed time for requests other than the health probes. Request paths can contain enrollment or download credentials. Restore the default log level after troubleshooting.

On an interrupt or SIGTERM, Forest stops accepting HTTP requests on the main listener and allows active requests time to finish using a 75-second shutdown deadline. The supplied deployments allow 90 seconds before forceful termination.
