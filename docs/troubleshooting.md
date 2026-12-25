# Troubleshooting

Start with `curl -i http://localhost:8080/healthz` and `/readyz` from a
trusted local route or port-forward. Inspect the latest server logs privately.
With Compose use the same project and files used at startup. With Kubernetes
check `kubectl get pods,pvc` and `kubectl describe pod` in the release namespace.

| Symptom | What to check |
| --- | --- |
| No setup code | Check `/api/v1/setup/status`. An initialized server expects a sign-in. Otherwise use the current pod's code or the shared setup Secret. Logs can include obsolete codes. |
| Setup or sign-in returns 429 | Wait for the 15-minute window and check proxy forwarding. Each replica counts attempts independently. |
| Sign-in succeeds then disappears | Open the configured HTTPS origin. Secure cookies require HTTPS. Verify proxy trust and that all replicas use the same database. |
| Health passes but readiness fails | Check database credentials, network, storage space and migration permissions. Confirm the expected database type in startup logs. |
| SQLite permission errors or pending pod | Verify the storage class, writable volume ownership for 65532 and that only one server mounts the file. |
| Setup reappears after an upgrade | Stop and check the project name, claim, database URL and Secret. Do not create a second account on a blank database by mistake. |
| A policy or command cannot be decrypted | Stop writes and recover the exact original instance key. Restart every replica with it. |
| Agent poll disconnects early | Increase proxy and load balancer timeouts to at least 120 seconds and check graceful shutdown settings. |
| Enrollment page or download missing | Check the public address, link expiry, channel readiness and embedded console. Check agent filenames in `FOREST_AGENT_DIR`. Rebuild with the missing sources. |
| Windows discovery fails | Verify DNS, certificate names, case-sensitive paths, enrollment enablement and the configured domain. Try the manual address. |
| Apple commands remain queued | Check push certificate expiry, original topic, APNs connectivity and forwarding of signed requests. |
| Android does not appear | Check the enterprise connection, outbound access, link status and held devices in `android.status`. |
| MCP has no tools | Use Streamable HTTP at `/mcp`, verify the bearer header and token expiry, then list tools again. |
| Metrics return HTML | Use the separate metrics port and allow the scraper through NetworkPolicy. |

When reporting a problem include the server version, database type and
redacted status or error. Remove setup codes, credentials, enrollment URLs,
device identifiers and personal information.
