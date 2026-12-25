import type { APIRequestContext, Page } from "@playwright/test";
import { expect } from "@playwright/test";

export const SERVER = "http://127.0.0.1:18206";
export const SETUP_CODE = "0A1B2-C3D4E-5F607-18293";
export const ADMIN = { email: "admin@example.test", password: "correct-horse-battery" };
export const OPERATOR = { email: "operator@example.test", password: "operator-horse-battery" };
export const VIEWER = { email: "viewer@example.test", password: "viewer-horse-battery" };

export async function signIn(page: Page, who: { email: string; password: string }, path = "/"): Promise<void> {
  await page.goto(path);
  await page.getByLabel("Email").fill(who.email);
  await page.getByLabel("Password").fill(who.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  if (who.email === ADMIN.email) {
    await page.getByLabel("Authenticator or recovery code").fill(nextCode());
    await page.getByRole("button", { name: "Verify" }).click();
  }
  await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
}

/** Calls the API as the administrator, for arranging things a test is not about. */
export async function adminApi(request: APIRequestContext) {
  const headers = { "X-Forest-Request": "1" };
  const login = await request.post(`${SERVER}/api/v1/auth/login`, { data: ADMIN, headers });
  expect(login.ok(), await login.text()).toBeTruthy();
  const call = async <T>(
    method: "GET" | "POST" | "PATCH" | "PUT" | "DELETE",
    path: string,
    data?: unknown,
  ): Promise<T> => {
    const res = await request.fetch(`${SERVER}/api/v1${path}`, { method, data, headers });
    const text = await res.text();
    expect(res.ok(), `${method} ${path}: ${text}`).toBeTruthy();
    const body = text ? JSON.parse(text) : undefined;
    // Any change to the admin's factors (a new passkey, fresh recovery codes)
    // replaces every recovery code, so keep the pool in step with the server.
    if (path === "/auth/security" && body?.codes?.length) writeFileSync(codesPath, JSON.stringify(body.codes));
    return body as T;
  };
  await call("POST", "/auth/security", { action: "verify", code: nextCode() });
  if (JSON.parse(readFileSync(codesPath, "utf8")).length < 5) {
    await call("POST", "/auth/security", { action: "recovery" });
  }
  return call;
}

import { enroll, report } from "../scripts/fake-agent.ts";
import type { FakeDevice, FakeSpec } from "../scripts/fake-agent.ts";

/** Enrolls a pretend device through the real agent protocol, with the first working enrollment link. */
export async function enrollFake(request: APIRequestContext, spec: FakeSpec): Promise<FakeDevice> {
  const call = await adminApi(request);
  const links = await call<{ items: { name: string; secret: string; device_id?: string }[] }>(
    "GET",
    "/enrollment-tokens",
  );
  const link = links.items.find((l) => l.name === "First devices");
  if (!link) throw new Error("the First devices enrollment link is missing; run the whole suite in order");
  const dev = await enroll(SERVER, link.secret, spec);
  await report(dev);
  return dev;
}

export const laptop = (hostname: string, n: number, extra: Partial<FakeSpec> = {}): FakeSpec => ({
  platform: "linux",
  hostname,
  serial: `SER-${String(n).padStart(4, "0")}`,
  hardware_uuid: `00000000-0000-4000-8000-${String(n).padStart(12, "0")}`,
  model: "Example Book 14",
  manufacturer: "Example Computers",
  os_version: "24.04",
  facts: { os_name: "Ubuntu", disk_encrypted: true, firewall_enabled: true },
  ...extra,
});

// The suite runs serially against one disposable server.
import { readFileSync, writeFileSync } from "node:fs";
import { createHmac } from "node:crypto";
const codesPath = ".e2e-data/recovery.json";
function nextCode() {
  const codes: string[] = JSON.parse(readFileSync(codesPath, "utf8"));
  const code = codes.shift()!;
  writeFileSync(codesPath, JSON.stringify(codes));
  return code;
}
export async function enrollAdmin(page: Page) {
  await page.getByRole("button", { name: "Add authenticator app" }).click();
  await page.getByLabel("Current password").fill(ADMIN.password);
  await page.getByRole("button", { name: "Verify" }).click();
  const secret = await page.locator("code.copyfield__value").first().innerText();
  const bits = [...secret]
    .map((c) => "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567".indexOf(c).toString(2).padStart(5, "0"))
    .join("");
  const key = Buffer.from(bits.match(/.{8}/g)!.map((b) => parseInt(b, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30000)));
  const mac = createHmac("sha1", key).update(counter).digest();
  const otp = (mac.readUInt32BE(mac[19]! & 15) & 0x7fffffff) % 1000000;
  await page.getByLabel("Six-digit code").fill(String(otp).padStart(6, "0"));
  await page.getByRole("button", { name: "Verify" }).click();
  await expect(page.getByText("Recovery codes", { exact: true })).toBeVisible();
  writeFileSync(codesPath, JSON.stringify((await page.locator("code.copyfield__value").innerText()).split("\n")), {
    mode: 0o600,
  });
  await page.getByText("I saved my codes").click();
}
