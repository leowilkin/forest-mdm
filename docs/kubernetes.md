# Kubernetes

Use a cluster with a default storage class for SQLite, or supply PostgreSQL.
Use Helm 3 and kubectl with the intended context. Run from the repository root.
The source chart and [plain manifests](../deploy/kubernetes/forest.yaml) use
`forest:local`. Build and load the image on every eligible node or set
`image.repository` and `image.tag` to a version your nodes can pull.

## Local SQLite trial

With a running kind cluster named `forest-test`, run

```sh
docker buildx build --load --provenance=false -t forest:local .
kind load docker-image forest:local --name forest-test
kubectl create namespace forest
helm install forest deploy/helm/forest -n forest --wait
helm test forest -n forest
kubectl logs -n forest deployment/forest | grep 'Forest setup code'
kubectl port-forward -n forest service/forest 8080:8080
```

Open http://localhost:8080. Use [API setup](api.md) for a build without the
console. The test calls readiness through the Service. Without Helm, first
load the image and create the namespace, then run `kubectl apply -n forest
-f deploy/kubernetes/forest.yaml` and use the same logs and port-forward commands.

SQLite uses a one-replica Deployment with `Recreate`. Upgrades stop the
old pod before starting the new one. Never attach a second server to the
same file. The chart rejects other replica counts, autoscaling and disruption
budgets in this mode. The 5 GiB ReadWriteOnce PVC holds both database and
generated key. Set `persistence.storageClass` or `persistence.existingClaim`
if needed. Helm keeps the claim on uninstall. On reinstall, point
`persistence.existingClaim` at that claim. Deleting the namespace or deleting
the plain manifests can delete the claim. Back up first.

## PostgreSQL and multiple replicas

Use a separate release and an empty database for a fresh install. Provision
PostgreSQL separately. Allow the application role to create and migrate its
own tables. Plan for up to 20 connections per replica plus rollout capacity.
Use certificate verification for remote connections.

Keep the replicas' clocks in step (NTP, as cluster nodes normally are). A
Windows PC answers a sign-in challenge that is valid for a few minutes, and a
replica whose clock is more than a minute off refuses challenges the others
issued, so the PC only syncs when it happens to reach the same replica twice.

Provide one Secret to **all replicas**. Store a backup of the exact
`FOREST_SECRET_KEY` with the matching database backup, under separate access
controls. A replacement key cannot open policy specs, channel credentials,
command payloads, results or errors. For an existing database recover its
original key. For a new installation, use a private terminal and a protected
directory outside the checkout. Supply the connection URL through your secret
manager as `DATABASE_URL`. The following creates a new Secret once.

```sh
umask 077
credentials=$(mktemp)
printf 'FOREST_DATABASE_URL=%s\n' "$DATABASE_URL" > "$credentials"
printf 'FOREST_SECRET_KEY=%s\n' "$(openssl rand -hex 32)" >> "$credentials"
printf 'FOREST_SETUP_CODE=%s\n' "$(openssl rand -hex 16)" >> "$credentials"
kubectl create secret generic forest-db -n forest --from-env-file="$credentials"
```

Save the values in your secret manager and remove the temporary file. All
three keys must be nonempty. The database URL must start with `postgres://`
or `postgresql://`. A missing or empty URL can select temporary SQLite
storage. Check the startup log for `database=postgres` or its JSON equivalent.

```sh
helm install fleet deploy/helm/forest -n forest --wait \
  --set database.mode=postgres,existingSecret=forest-db,replicaCount=3,pdb.enabled=true
kubectl get secret forest-db -n forest -o jsonpath='{.data.FOREST_SETUP_CODE}' | base64 -d
echo
kubectl port-forward -n forest service/fleet 8080:8080
```

Use the shared code to create the first administrator. The chart also accepts
`database.url`, `secretKey` and `setupCode` through a protected values file.
These values enter Helm release history. In PostgreSQL mode with inline
credentials, Helm generates a setup code if omitted and reuses it on live
upgrades via `lookup`. Offline rendering cannot read the old Secret. Use
`existingSecret` for GitOps. In SQLite mode an existing Secret needs the
instance key and may include the setup code. Restart pods after changing an
external Secret. Never change an instance key without re-encrypting data.

PostgreSQL uses rolling updates and ephemeral `/data`. With a metrics server
and CPU requests, set `autoscaling.enabled=true` to let the HPA manage
replicas. Keep `pdb.minAvailable` below the minimum count when drains must
be possible. Review [multi-replica operations](operations.md).

## Expose HTTPS

The ClusterIP service listens on 8080. Use one of the following values
overlays. Add it with `-f` to the same install or upgrade command. Replace
names and labels to match your cluster. Only trust forwarding headers after
restricting the backend to the proxy and checking what it sends.

```yaml
publicURL: https://mdm.example.org
trustProxy: true
networkPolicy:
  httpFrom:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: ingress
      podSelector:
        matchLabels:
          app: controller
ingress:
  enabled: true
  host: mdm.example.org
  className: nginx
  tlsSecret: mdm-tls
```

Provision the TLS Secret separately. For Gateway API, keep the public URL,
proxy trust and appropriate network selectors. Replace the `ingress` section
with the following. The Gateway must expose a trusted HTTPS listener and
accept this route.

```yaml
httpRoute:
  enabled: true
  host: mdm.example.org
  parentRefs:
    - name: external
      namespace: gateways
      sectionName: https
```

The route needs the v1 HTTPRoute CRD and controller support for timeouts.
The chart sets 120 seconds on the route and through NGINX annotations.
Set equivalent controller and load balancer limits where needed. See
[device paths and TLS](proxy.md). For Windows discovery configure another
Ingress or HTTPRoute for the discovery host with its own TLS coverage,
targeting the same Service. Keep the 90-second pod termination grace period.

NetworkPolicy limits HTTP and, when enabled, metrics to the release namespace
by default. The test pod also has HTTP access. Use a CNI that enforces
NetworkPolicy and restrict creation of pods in that namespace. The policy
does not limit egress. Allow DNS, the database and required channel services.
Set `metrics.enabled=true` for port 9090, `networkPolicy.metricsFrom` for
scraper access and `metrics.serviceMonitor.enabled=true` if the Prometheus
Operator CRD is installed. Match its selector with
`metrics.serviceMonitor.labels`. Neither public route publishes this port.

See [values.yaml](../deploy/helm/forest/values.yaml) for resource requests,
limits and all configuration options.
