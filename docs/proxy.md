# Reverse proxy and TLS

Forest serves plain HTTP. Terminate HTTPS on a reverse proxy and set
`FOREST_PUBLIC_URL` to the final origin, such as `https://mdm.example.org`.
Use a stable DNS name and a publicly trusted certificate with the full chain
for devices. Enrolled devices keep using the original address. A local CA
is suitable only for a controlled test where clients trust it.

Forward the original path, query, method, body and authorization headers
without caching. Do not put a browser login challenge in front of device
requests. The [Compose Caddyfile](../deploy/compose/Caddyfile) and chart
routes pass the whole site by default. For a restricted deployment, allow the
following from networks where the relevant devices operate, including the
internet for roaming clients.

| Client | Paths and requirements |
| --- | --- |
| Enrollment page | `/enroll/<secret>`, `/api/v1/enroll/<secret>` and the console assets needed by the page. Check the built UI for extra asset and bootstrap requests. |
| Agent | `POST /agent/v1/enroll`, `POST /agent/v1/checkin`, `GET /agent/v1/status`, `POST /agent/v1/leave`, `GET /agent/v1/download/<os>/<arch>` and `.../sha256`, `GET /agent/install.sh`, `GET /agent/install.ps1`. Allowing everything under `/agent/` covers them. Preserve `Authorization` and `X-Forest-Install`. A check-in stays open for up to 50 seconds. |
| Apple | `/mdm/apple/enroll/forest.mobileconfig`, `/mdm/apple/scep`, `/mdm/apple/checkin`, `/mdm/apple/connect`. Allow GET, POST and PUT. Preserve `Mdm-Signature` and exact signed bodies. |
| Windows | `/EnrollmentServer/` and `/ManagementServer/`, including SOAP and SyncML requests. Preserve response `Content-Length`. Do not require a TLS client certificate. For discovery also route `enterpriseenrollment.<domain>` with trusted TLS. |
| Android | The administrator's browser needs `/android/signup/callback` during signup. Android management uses outbound Google API calls. There is no Android check-in path on Forest. |

Keep administrative console pages, the rest of `/api/v1/` including OpenAPI,
`/mcp`, `/healthz` and `/readyz` on trusted networks where practical. Keep
the separate metrics port private. Restrict administration on **both**
hostnames when enabling Windows discovery. Avoid logging URLs with enrollment
tokens, signup queries, credentials, profile contents or device reports.

Set proxy read, send and idle timeouts to at least 120 seconds end to end.
Agent long polls last up to 50 seconds. Allow 32 MiB request bodies for
agent inventory and preserve streaming responses. Use a longer limit for any
other long-lived clients. Give Forest 90 seconds to stop before killing it.

Set `FOREST_TRUST_PROXY=1` behind the proxy. Restrict direct access to the
backend, overwrite client-provided `X-Forwarded-For` with the verified client
address, and strip untrusted `X-Real-IP`. Forest reads the **last** forwarded
address. For several proxy hops, configure the last proxy to resolve the
original address from trusted hops. Otherwise users can spoof audit addresses
or all share a proxy's sign-in and setup limits. Verify the address in the
audit log after a test change.
