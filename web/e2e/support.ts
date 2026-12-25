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
  await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
}

/** Calls the API as the administrator, for arranging things a test is not about. */
export async function adminApi(request: APIRequestContext) {
  const headers = { "X-Forest-Request": "1" };
  const login = await request.post(`${SERVER}/api/v1/auth/login`, { data: ADMIN, headers });
  expect(login.ok(), await login.text()).toBeTruthy();
  const call = async <T>(method: "GET" | "POST" | "PATCH" | "PUT" | "DELETE", path: string, data?: unknown): Promise<T> => {
    const res = await request.fetch(`${SERVER}/api/v1${path}`, { method, data, headers });
    const text = await res.text();
    expect(res.ok(), `${method} ${path}: ${text}`).toBeTruthy();
    return (text ? JSON.parse(text) : undefined) as T;
  };
  return call;
}

import { enroll, report } from "../scripts/fake-agent.ts";
import type { FakeDevice, FakeSpec } from "../scripts/fake-agent.ts";

/** Enrolls a pretend device through the real agent protocol, with the first working enrollment link. */
export async function enrollFake(request: APIRequestContext, spec: FakeSpec): Promise<FakeDevice> {
  const call = await adminApi(request);
  const links = await call<{ items: { name: string; secret: string; device_id?: string }[] }>("GET", "/enrollment-tokens");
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
