---
title: HTTPS and reverse proxies
description: Put Forest behind TLS and keep device traffic, logs and client addresses working.
sidebar:
  order: 4
---

Forest serves plain HTTP. Use a reverse proxy or load balancer for TLS. Before enrollment, choose a stable origin such as `https://forest.example.test` with no path prefix. Devices need to resolve the name, reach the port and trust the certificate chain from the networks where they operate.

## Configure and verify the proxy

1. Terminate TLS at the proxy. Use the full certificate chain and a certificate that the devices trust. A local CA is suitable for a controlled test with trust installed on every client.
2. Set `FOREST_PUBLIC_URL` to the final origin, or save the origin in instance settings if the variable is unset. Forward paths and queries unchanged to Forest, preserving methods, authorization headers and request bodies. Keep device paths free of a proxy login challenge and disable caching for authenticated and token-bearing requests.
3. Set proxy read, send and idle limits to at least 120 seconds for general traffic. Agent check-ins can wait up to 50 seconds and accept inventory bodies up to 32 MiB. Preserve streaming and set larger body and upload time limits where you use library uploads. Forest accepts app files up to 4 GiB and extends authorized REST upload reads to two hours. Check the proxy and load balancer limits as well as Forest's.
4. If Forest should record the real client address, restrict the backend so only trusted proxies can reach it. At the final proxy, overwrite `X-Forwarded-For` with a verified client address and remove untrusted `X-Real-IP`. Set `FOREST_TRUST_PROXY=1` and restart Forest.
5. Open the console at the HTTPS origin from the intended client network. Make a change and check the recorded address in the [audit log](../manage/audit-log.md). Test a real device enrollment and check-in for each channel you plan to use.

When proxy trust is enabled, Forest takes the **last** entry in `X-Forwarded-For`. If the header is absent or empty, Forest uses `X-Real-IP` if present. Otherwise it uses the immediate peer address. Forest does not check the proxy's IP against a trusted list or use `X-Forwarded-Proto` to infer the public URL. In a chain, have the last proxy resolve the client address using only trusted hops. Leaving the peer address in place can make everyone share one limit. Passing unverified headers lets clients spoof audit and rate-limit addresses.

## Paths devices and enrollment users need

The supplied Caddyfile and chart routes forward the whole site. If you restrict access by path, account for the following on every applicable hostname.

| Client | Paths and requirements |
| --- | --- |
| Enrollment browser | `/enroll/<secret>`, `/api/v1/enroll/<secret>` and the console assets and supporting requests the page makes. Check the browser's network requests when testing a restricted deployment. |
| Forest agent | Allow `/agent/` for enroll, check-in, status, leave, installers, binaries and checksums, including `/agent/android.apk` when serving the Android agent. Preserve `Authorization` and `X-Forest-Install`. |
| Apple MDM | Allow `/mdm/apple/` for enrollment profile downloads, SCEP, signed check-in and connection requests, and app manifests. Preserve `Mdm-Signature` and the exact signed request body. |
| Windows MDM | Allow `/EnrollmentServer/` and `/ManagementServer/`. Preserve response `Content-Length` and avoid requiring a TLS client certificate at the proxy. For automatic discovery route `enterpriseenrollment.example.test` for the users' email domain and include it in TLS coverage. |
| Android Enterprise | Allow the administrator's browser to reach `/android/signup/callback` for signup. Management through Google also needs outbound access from Forest. |
| Library app downloads | Allow `/dl/apps/` wherever installing devices operate. The download URL itself contains a credential. |

Restrict administration, `/mcp`, and operational endpoints to trusted networks where practical. Apply the same restrictions to the Windows discovery hostname. Keep the separate metrics listener private. Omit sensitive paths, queries, headers and bodies from proxy logs.

## If something goes wrong

| Symptom | Check |
| --- | --- |
| The console reports `the address is set by FOREST_PUBLIC_URL; change it in your deployment`. | Update the variable where the service runs and restart it. |
| Apple or Windows setup cannot proceed, or an Android release agent cannot connect. | Check that the advertised address is HTTPS, the device trusts its certificate and paths are forwarded. Apple and Windows require HTTPS for channel setup. The Android release agent requires HTTPS. Plain HTTP desktop agent traffic exposes tokens, scripts and output. |
| Passkey registration reports `set the permanent HTTPS address in Settings before using passkeys`. | Set the public HTTPS origin and open the console at that same origin before enrolling a passkey. |
| Devices stop checking in or enrollment downloads fail after an address change. | Compare the address in the device's enrollment or agent configuration with the new origin. Apple profiles and Windows provisioning include endpoints, and the Forest agent stores the server address used at enrollment. Keep the previous origin reachable until affected devices can be reconfigured or re-enrolled. |
| Agent check-ins time out near a fixed interval or uploads fail at a fixed size. | Inspect the limits at each proxy hop and test again after changing the relevant limit. |

Continue with [security](security.md) and [monitoring](monitoring.md).
