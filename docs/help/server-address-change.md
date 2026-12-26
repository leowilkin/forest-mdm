---
title: Restore access after a server address change
description: Recover devices that still contact the address they received at enrollment.
sidebar:
  order: 11
---

Use this if devices stopped checking in after you moved Forest or changed its public address. Existing installations and native enrollment profiles can keep using the old address. Changing Forest's public address controls newly generated enrollment instructions and URLs.

1. If you can, restore DNS and HTTPS routing for the old hostname to the same Forest deployment. Keep a certificate trusted by devices for that hostname and use the established proxy configuration for your channels. See [HTTPS and proxies](../self-hosting/https-and-proxies.md).
2. Confirm that a device on its normal network can reach the old origin and that **Last seen** starts updating. For computers with the agent, `forest-agent status` shows the stored address under **Server**.
3. If you cannot restore the old route, make the new public address reachable over trusted HTTPS. Set it in **Setup**. If Forest says `the address is set by FOREST_PUBLIC_URL; change it in your deployment`, update that setting in your deployment and restart. There is no console operation to rewrite an enrolled device's stored server address. Use the platform's [removal](../platforms/removing-devices.md) and enrollment procedures to enroll again from a fresh link at the new origin.
4. Open the new link, confirm that it displays the expected platform steps, then confirm the newly enrolled device checks in and has the group and policy assignments it needs.

## If something goes wrong

If you use a passkey tied to the old origin, use an enrolled authenticator or an unused recovery code to verify after signing in on the new origin. Configure a passkey there once you can access **Settings → Your account**. If Forest rejects the certificate or connection on the device, check the [proxy and HTTPS setup](../self-hosting/https-and-proxies.md) before trying enrollment again.
