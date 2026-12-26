---
title: Kubernetes
description: Install Forest with Helm or the plain manifest and configure storage, networking and replicas.
sidebar:
  order: 3
---

Run these commands from the repository root with kubectl pointed at the intended cluster. Use Helm 3 for the chart, which requires Kubernetes 1.26 or later. Provide an image every eligible node can run, a writable PVC for SQLite or an external PostgreSQL database, and a TLS entry point for devices.

## Try one SQLite pod

1. Build the image and make it available to the cluster. For an existing kind cluster named `forest-test`:

   ```sh
   docker buildx build --load --provenance=false -t forest:local .
   kind load docker-image forest:local --name forest-test
   kubectl create namespace forest
   ```

2. Install the chart, or apply the plain manifest in a namespace where you have not installed the chart. The defaults use `forest:local`. On other clusters use `image.repository` and `image.tag`, or edit the plain manifest's image, to select an image the nodes can pull.

   ```sh
   helm install forest deploy/helm/forest -n forest --wait
   helm test forest -n forest
   ```

   To use the plain manifest instead:

   ```sh
   kubectl apply -n forest -f deploy/kubernetes/forest.yaml
   kubectl rollout status -n forest deployment/forest
   ```

3. Find the first-run code in the logs and forward the Service to your computer.

   ```sh
   kubectl logs -n forest deployment/forest
   kubectl port-forward -n forest service/forest 8080:8080
   ```

4. Open `http://localhost:8080` and create the administrator. The Helm test calls `/readyz` through the Service.

Both installs use a one-replica Deployment with the `Recreate` strategy and a 5 GiB ReadWriteOnce claim for `/data`. The claim holds the SQLite file and generated key. You need default dynamic provisioning, a suitable pre-provisioned volume, or a claim you supply as `persistence.existingClaim` with Helm. Helm keeps its chart-created claim on uninstall. On reinstall, explicitly point `persistence.existingClaim` to the retained claim. Deleting the namespace or deleting resources with the plain manifest can delete the claim. Back up first.

## Install with PostgreSQL

1. Provision an empty database or recover an existing Forest database with its original key. Allow the application role to create and migrate its own tables. Use verified TLS for remote connections and budget up to 20 connections per pod plus rollout capacity.
2. In the release namespace, provision an opaque Secret named `forest-db`. Include nonempty entries for `FOREST_DATABASE_URL`, `FOREST_SECRET_KEY` and `FOREST_SETUP_CODE`. Use a PostgreSQL URL. For a fresh install, generate separate values with `openssl rand -hex 32` for the key and `openssl rand -hex 16` for the setup code. If your secret manager supplies these as a private environment file, create the Secret from it:

   ```sh
   kubectl create secret generic forest-db -n forest --from-env-file=forest-secret.env
   ```

3. Install Helm using the Secret. This example assumes you already created the `forest` namespace and made the image available. It starts one replica so you can finish setup before adding replicas.

   ```sh
   helm install fleet deploy/helm/forest -n forest --wait \
     --set database.mode=postgres,existingSecret=forest-db
   kubectl logs -n forest deployment/fleet
   kubectl port-forward -n forest service/fleet 8080:8080
   ```

4. Check for `"database":"postgres"` in the startup log. Complete first-run setup through the restricted endpoint, then use [scaling](scaling.md) to add replicas.

PostgreSQL mode uses a rolling Deployment and ephemeral `/data`. For an inline Helm Secret, omit `existingSecret` and supply `database.url` and `secretKey` in a protected values file. Inline values enter Helm release history. If `setupCode` is omitted, the chart generates a 32-character alphanumeric code and looks up the previous Secret to preserve it on a live upgrade. Offline rendering cannot look it up. Use `existingSecret` for declarative workflows that render offline. Restart pods after changing an external Secret so they read the new environment.

## Expose the Service over HTTPS

1. Provision the Ingress controller and TLS Secret, or a Gateway with a trusted HTTPS listener that accepts the route. Create the DNS record. Save a values file such as the following. Replace selector labels with those of your actual controller.

   ```yaml
   publicURL: https://forest.example.test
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
     host: forest.example.test
     className: nginx
     tlsSecret: forest-tls
   ```

   For Gateway API, keep the public URL and proxy settings and substitute this section for `ingress`. Install the v1 HTTPRoute CRD and use a controller that supports the chart's 120-second request and backend timeouts.

   ```yaml
   httpRoute:
     enabled: true
     host: forest.example.test
     parentRefs:
       - name: external
         namespace: gateways
         sectionName: https
   ```

2. Pass the file with `-f` on install or upgrade alongside your saved database and image settings. With the plain manifest, configure the TLS proxy and DNS separately, route to Service port 8080, edit the Deployment environment for `FOREST_PUBLIC_URL` and proxy trust if needed, and update the NetworkPolicy to admit the proxy.
3. Confirm that the proxy overwrites the forwarded address and that your CNI enforces NetworkPolicy before enabling trust. Test [HTTPS and device paths](https-and-proxies.md) from the device network. For Windows discovery, route the additional discovery hostname with its own TLS coverage to the same Service.

By default, the policy permits same-namespace pods and the Helm test pod to reach HTTP. Restrict HTTP to the intended proxy and restrict pod creation in the namespace. The supplied policy limits ingress. Allow required database, DNS and device-channel egress if another policy restricts it. The public routes point to HTTP port 8080. [Metrics](monitoring.md) use a separate Service port if enabled.

## Chart values

| Value | Default | Effect |
| --- | --- | --- |
| `image.repository` | `forest` | Image repository used by the Deployment and Helm test. |
| `image.tag` | `local` | Appended to the repository to form the image name. |
| `image.pullPolicy` | `IfNotPresent` | Container pull policy. Also accepts `Always` and `Never`. |
| `replicaCount` | `1` | Deployment replica count. Autoscaling takes over when enabled. SQLite requires exactly one. |
| `publicURL` | `""` | Sets `FOREST_PUBLIC_URL` when supplied. The chart expects an HTTPS origin. |
| `trustProxy` | `false` | Sets `FOREST_TRUST_PROXY=1` when enabled. Secure the forwarding path first. |
| `database.mode` | `sqlite` | `sqlite` selects a PVC and Recreate. `postgres` selects external database credentials, an emptyDir and RollingUpdate. |
| `database.url` | `""` | Inline PostgreSQL URL. Required in PostgreSQL mode without `existingSecret`. Leave empty in SQLite mode. |
| `existingSecret` | `""` | Name of a pre-created Secret in the release namespace. Use this without any inline credentials. In SQLite mode the Secret must include `FOREST_SECRET_KEY` and may include `FOREST_SETUP_CODE`. PostgreSQL mode needs those two entries and `FOREST_DATABASE_URL`. |
| `secretKey` | `""` | Inline instance key. A nonempty value must have at least 32 characters. PostgreSQL mode requires it without `existingSecret`. |
| `setupCode` | `""` | Inline first-run code. If omitted with inline PostgreSQL credentials, Helm supplies a shared code. In SQLite mode without a supplied code the server generates one. |
| `persistence.existingClaim` | `""` | SQLite PVC to mount instead of creating one. |
| `persistence.size` | `5Gi` | Requested storage for the chart-created SQLite PVC. |
| `persistence.storageClass` | `""` | Storage class for the chart-created PVC. An empty value omits the field. |
| `resources` | See requests and limits below | Kubernetes resource requests and limits for the Forest container. |
| `resources.requests.cpu` | `100m` | CPU request and baseline for HPA utilization. |
| `resources.requests.memory` | `128Mi` | Memory request. |
| `resources.limits.memory` | `512Mi` | Memory limit. |
| `ingress.enabled` | `false` | Creates an Ingress forwarding the root path to the HTTP Service port. |
| `ingress.className` | `""` | Ingress controller class. An empty value omits the field. |
| `ingress.host` | `""` | Public hostname. Required when Ingress is enabled. |
| `ingress.tlsSecret` | `""` | Name of the existing TLS Secret. Required when Ingress is enabled. |
| `ingress.annotations` | See entries below | String annotations passed through to the Ingress. |
| `ingress.annotations["nginx.ingress.kubernetes.io/proxy-read-timeout"]` | `"120"` | NGINX Ingress upstream read timeout in seconds. |
| `ingress.annotations["nginx.ingress.kubernetes.io/proxy-send-timeout"]` | `"120"` | NGINX Ingress upstream send timeout in seconds. |
| `ingress.annotations["nginx.ingress.kubernetes.io/proxy-body-size"]` | `"32m"` | NGINX Ingress request body limit. Increase if you need larger app uploads. |
| `httpRoute.enabled` | `false` | Creates a Gateway API HTTPRoute targeting Service port 8080. |
| `httpRoute.host` | `""` | Route hostname. Required when HTTPRoute is enabled. |
| `httpRoute.parentRefs` | `[]` | Gateway attachment references. A nonempty list is required when the route is enabled. |
| `networkPolicy.enabled` | `true` | Creates an ingress NetworkPolicy for the Forest pods. Requires an enforcing CNI. |
| `networkPolicy.httpFrom` | `[{podSelector: {}}]` | HTTP source peers in addition to the test pod selector. By default any pod in the release namespace can connect. |
| `networkPolicy.metricsFrom` | `[{podSelector: {}}]` | Metrics source peers when metrics are enabled. Defaults to pods in the release namespace. |
| `metrics.enabled` | `false` | Starts a separate metrics listener at `:9090` and adds its Service port. |
| `metrics.serviceMonitor.enabled` | `false` | Creates a ServiceMonitor scraping `/metrics` every 30 seconds. Requires `metrics.enabled` and the Prometheus Operator CRD. |
| `metrics.serviceMonitor.labels` | `{}` | Labels on the ServiceMonitor for your Prometheus selector. |
| `autoscaling.enabled` | `false` | Creates a CPU-based HPA in PostgreSQL mode. Requires CPU requests and a working cluster metrics API. |
| `autoscaling.minReplicas` | `2` | HPA lower bound. |
| `autoscaling.maxReplicas` | `5` | HPA upper bound. Must be at least the minimum. |
| `autoscaling.targetCPU` | `70` | HPA target average CPU utilization as a percentage of requests. |
| `pdb.enabled` | `false` | Creates a PodDisruptionBudget for voluntary evictions in PostgreSQL mode. |
| `pdb.minAvailable` | `1` | Minimum healthy pods during voluntary eviction. Keep it below the minimum replica count if a drain needs to evict a pod. |

## If something goes wrong

- If the pod is Pending, inspect its events and PVC. Check the storage class and available volume. For `ImagePullBackOff`, confirm the image name and node access to the image.
- If Helm says `sqlite requires one replica, no database.url, no autoscaling and no PDB`, select one replica and disable those options, or use PostgreSQL with the required credentials.
- If Helm says `use either existingSecret or inline credentials`, remove the inline values when using a pre-created Secret. If a PostgreSQL pod reports SQLite instead, verify that the Secret contains a nonempty PostgreSQL URL. An empty value falls back to temporary SQLite storage in that pod.
- If readiness works through port forwarding but HTTPS fails, check the route hostname, TLS coverage and NetworkPolicy selectors. See [monitoring](monitoring.md) and [backups and upgrades](backups-and-upgrades.md) for running the cluster after setup.
