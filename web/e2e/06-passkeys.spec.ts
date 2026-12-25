import { test, expect } from "@playwright/test";
import { ADMIN, SERVER, adminApi } from "./support";

test("register and verify a passkey with user verification", async ({ page, request }) => {
  const call = await adminApi(request);
  const origin = "https://forest.example.test";
  await call("PATCH", "/settings", { public_url: origin });
  // Keep the synthetic secure origin entirely inside Chromium.
  await page.route(origin + "/**", (route) =>
    route.fulfill({ contentType: "text/html", body: "<title>Forest</title>" }),
  );
  await page.goto(origin);
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("WebAuthn.enable");
  await cdp.send("WebAuthn.addVirtualAuthenticator", {
    options: {
      protocol: "ctap2",
      transport: "internal",
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
      automaticPresenceSimulation: true,
    },
  });
  const perform = async (register: boolean) => {
    const start = await call<{ options: string }>("POST", "/auth/security", {
      action: register ? "register" : "login",
    });
    const credential = await page.evaluate(
      async ({ register, options }) => {
        const opts = JSON.parse(options).publicKey;
        const key = register
          ? await navigator.credentials.create({ publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(opts) })
          : await navigator.credentials.get({ publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(opts) });
        return JSON.stringify(key);
      },
      { register, options: start.options },
    );
    await call("POST", "/auth/security", { action: register ? "create" : "assert", credential });
  };
  await perform(true);
  const res = await request.post(SERVER + "/api/v1/auth/login", { data: ADMIN, headers: { "X-Forest-Request": "1" } });
  expect(res.ok()).toBeTruthy();
  expect((await request.get(SERVER + "/api/v1/settings")).status()).toBe(403);
  await perform(false);
  expect((await request.get(SERVER + "/api/v1/settings")).ok()).toBeTruthy();
});
