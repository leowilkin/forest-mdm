// Takes a screenshot of every screen in light and dark, at desktop and phone
// width, from a seeded development server (see seed.ts).
//
//   node scripts/shots.ts [only-this-name ...]
//
// BASE is the console address (the Vite dev server by default). Pictures go
// to screenshots/<variant>/<name>.png.
import { chromium } from "@playwright/test";
import fs from "node:fs";

const BASE = process.env.BASE ?? "http://127.0.0.1:5173";
const EMAIL = process.env.FOREST_EMAIL ?? "admin@example.test";
const PASSWORD = process.env.FOREST_PASSWORD ?? "correct-horse-battery";
const OUT = process.env.OUT ?? "screenshots";
const only = process.argv.slice(2);

const VARIANTS = [
  { name: "desktop-light", width: 1360, height: 900, theme: "light" as const },
  { name: "desktop-dark", width: 1360, height: 900, theme: "dark" as const },
  { name: "phone-light", width: 390, height: 844, theme: "light" as const },
  { name: "phone-dark", width: 390, height: 844, theme: "dark" as const },
].filter((v) => !process.env.VARIANT || process.env.VARIANT.split(",").includes(v.name));

const browser = await chromium.launch();
let problems = 0;

if (!process.env.FOREST_OTP) throw new Error("Set FOREST_OTP to a fresh development authenticator or recovery code.");
const session = await browser.newContext({ baseURL: BASE });
  const login = await session.request.post("/api/v1/auth/login", { data: { email: EMAIL, password: PASSWORD }, headers: { "X-Forest-Request": "1" } });
  if (!login.ok()) throw new Error(`could not sign in to ${BASE}: ${login.status()} ${await login.text()}`);
const verified = await session.request.post("/api/v1/auth/security", {
  data: { action: "verify", code: process.env.FOREST_OTP }, headers: { "X-Forest-Request": "1" },
});
if (!verified.ok()) throw new Error("Account verification failed.");
const storageState = await session.storageState();
await session.close();

for (const v of VARIANTS) {
  const ctx = await browser.newContext({ storageState, viewport: { width: v.width, height: v.height }, colorScheme: v.theme, baseURL: BASE });
  const get = async (path: string) => (await (await ctx.request.get("/api/v1" + path)).json()) as { items: { id: string; name: string; secret?: string; builtin?: boolean }[] };
  const devices = await get("/devices?limit=100");
  const policies = await get("/policies");
  const groups = await get("/groups");
  const tokens = await get("/enrollment-tokens");
  const failing = devices.items.find((d) => d.name === "juniper") ?? devices.items[0];
  const scripted = devices.items.find((d) => d.name === "cedar") ?? devices.items[0];
  const policy = policies.items.find((p) => p.name === "Office Wi-Fi") ?? policies.items[0];
  const group = groups.items.find((g) => !g.builtin) ?? groups.items[0];
  const secret = tokens.items.find((t) => t.secret)?.secret ?? "missing";

  const pages: [name: string, path: string][] = [
    ["overview", "/"],
    ["devices", "/devices"],
    ["devices-filtered", "/devices?platform=macos&sort=name"],
    ["device-overview", `/devices/${failing?.id}`],
    ["device-software", `/devices/${failing?.id}?tab=software`],
    ["device-policies", `/devices/${failing?.id}?tab=policies`],
    ["device-commands", `/devices/${scripted?.id}?tab=commands`],
    ["device-activity", `/devices/${scripted?.id}?tab=activity`],
    ["groups", "/groups"],
    ["group", `/groups/${group?.id}`],
    ["policies", "/policies"],
    ["policy", `/policies/${policy?.id}`],
    ["policy-new", "/policies/new"],
    ["enrollment", "/enrollment"],
    ["enroll-public", `/enroll/${secret}`],
    ["scripts", "/scripts"],
    ["software", "/software"],
    ["commands", "/commands"],
    ["audit", "/audit"],
    ["setup", "/setup"],
    ["setup-agent", "/setup/agent"],
    ["setup-apple", "/setup/apple"],
    ["setup-windows", "/setup/windows"],
    ["setup-android", "/setup/android"],
    ["settings-general", "/settings/general"],
    ["settings-people", "/settings/people"],
    ["settings-tokens", "/settings/tokens"],
    ["settings-assistant", "/settings/assistant"],
    ["settings-account", "/settings/account"],
    ["settings-about", "/settings/about"],
    ["dev-guide", "/dev/guide"],
  ];

  fs.mkdirSync(`${OUT}/${v.name}`, { recursive: true });
  const page = await ctx.newPage();
  let where = "";
  page.on("console", (m) => {
    if (m.type() === "error") {
      problems++;
      console.log(`[${v.name}] ${where}: console error: ${m.text()}`);
    }
  });
  page.on("pageerror", (e) => {
    problems++;
    console.log(`[${v.name}] ${where}: page error: ${e.message}`);
  });
  page.on("request", (r) => {
    const u = new URL(r.url());
    if (u.origin !== new URL(BASE).origin && u.protocol !== "data:" && u.protocol !== "blob:") {
      problems++;
      console.log(`[${v.name}] ${where}: request to another origin: ${r.url()}`);
    }
  });
  for (const [name, path] of pages) {
    if (only.length > 0 && !only.includes(name)) continue;
    where = name;
    await page.goto(path, { waitUntil: "networkidle" });
    await page.waitForTimeout(250);
    const wide = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    if (wide > 1) {
      problems++;
      console.log(`[${v.name}] ${name}: the page scrolls sideways by ${wide}px`);
    }
    await page.screenshot({ path: `${OUT}/${v.name}/${name}.png`, fullPage: true });
  }
  await ctx.close();
}
await browser.close();
console.log(problems === 0 ? "done, no console errors, no sideways scroll, no outside requests" : `done with ${problems} problems`);
