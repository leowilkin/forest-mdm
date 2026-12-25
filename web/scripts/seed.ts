// Fills a development server with a believable small fleet, so every screen
// of the console has something to show.
//
//   pnpm seed                      (server on http://127.0.0.1:18105)
//   FOREST_URL=http://127.0.0.1:8080 FOREST_SETUP_CODE=... pnpm seed
//
// It creates the first administrator if the server is fresh (it then needs the
// setup code from the server log), signs in, and enrolls pretend devices
// through the real agent protocol. All names and numbers are made up. It only
// talks to a server on this machine.
import { createInterface } from "node:readline/promises";
import { assertLocal, checkin, enroll, report, work } from "./fake-agent.ts";
import type { FakeDevice, FakeSpec } from "./fake-agent.ts";

const BASE = (process.env.FOREST_URL ?? "http://127.0.0.1:18105").replace(/\/$/, "");
const EMAIL = process.env.FOREST_EMAIL ?? "admin@example.test";
const PASSWORD = process.env.FOREST_PASSWORD ?? "correct-horse-battery";
const SETUP_CODE = process.env.FOREST_SETUP_CODE ?? "DEV-CODE";
const GB = 1024 ** 3;

let cookie = "";

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(`${BASE}/api/v1${path}`, {
    method,
    headers: { "Content-Type": "application/json", "X-Forest-Request": "1", ...(cookie ? { Cookie: cookie } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const set = res.headers.getSetCookie?.() ?? [];
  if (set.length > 0) cookie = set.map((c) => c.split(";")[0]).join("; ");
  const text = await res.text();
  if (!res.ok) throw new Error(`${method} ${path} answered ${res.status}: ${text}`);
  return (text ? JSON.parse(text) : undefined) as T;
}

const mac = (hostname: string, n: number, model: string, os: string, extra: Record<string, unknown> = {}): FakeSpec => ({
  platform: "macos",
  hostname,
  serial: `SER-${String(n).padStart(4, "0")}`,
  hardware_uuid: `00000000-0000-4000-8000-${String(n).padStart(12, "0")}`,
  model,
  manufacturer: "Apple",
  os_version: os,
  facts: { os_name: "macOS", arch: "arm64", cpu: "Apple M3", cpu_cores: 8, memory_bytes: 16 * GB, disk_total_bytes: 494 * GB, disk_free_bytes: 212 * GB, battery_percent: 81, disk_encrypted: true, firewall_enabled: true, passcode_set: true, screen_lock: true, auto_updates: true, updates_pending: 0, last_user: "staff01", uptime_seconds: 277_000, ip_addresses: [`10.20.0.${n}`], ...extra },
  software: [
    { name: "Firefox", version: "141.0", source: "app", vendor: "Mozilla" },
    { name: "LibreOffice", version: "25.2.4", source: "app", vendor: "The Document Foundation" },
    { name: "Signal", version: "7.60.0", source: "app", vendor: "Signal Messenger" },
    { name: "git", version: "2.50.1", source: "brew" },
  ],
});

const win = (hostname: string, n: number, model: string, os: string, extra: Record<string, unknown> = {}): FakeSpec => ({
  platform: "windows",
  hostname,
  serial: `SER-${String(n).padStart(4, "0")}`,
  model,
  manufacturer: "Example Computers",
  os_version: os,
  facts: { os_name: "Windows 11 Pro", arch: "amd64", cpu: "Example Core 7", cpu_cores: 12, memory_bytes: 32 * GB, disk_total_bytes: 952 * GB, disk_free_bytes: 601 * GB, disk_encrypted: true, firewall_enabled: true, passcode_set: true, screen_lock: true, secure_boot: true, auto_updates: true, updates_pending: 2, last_user: "staff02", uptime_seconds: 91_000, ip_addresses: [`10.20.1.${n}`], ...extra },
  software: [
    { name: "Firefox", version: "140.0.4", source: "msi", vendor: "Mozilla" },
    { name: "7-Zip", version: "25.00", source: "msi", vendor: "Igor Pavlov" },
    { name: "LibreOffice", version: "25.2.4", source: "msi", vendor: "The Document Foundation" },
  ],
});

const linux = (hostname: string, n: number, model: string, os: string, extra: Record<string, unknown> = {}): FakeSpec => ({
  platform: "linux",
  hostname,
  serial: `SER-${String(n).padStart(4, "0")}`,
  model,
  manufacturer: "Example Computers",
  os_version: os,
  facts: { os_name: "Ubuntu", kernel: "6.14.0-24-generic", arch: "amd64", cpu: "Example Ryzen 7", cpu_cores: 16, memory_bytes: 32 * GB, disk_total_bytes: 1000 * GB, disk_free_bytes: 720 * GB, disk_encrypted: true, firewall_enabled: true, passcode_set: true, screen_lock: true, auto_updates: true, updates_pending: 5, last_user: "staff03", uptime_seconds: 1_904_000, ip_addresses: [`10.20.2.${n}`], ...extra },
  software: [
    { name: "firefox", version: "141.0", source: "snap" },
    { name: "openssh-server", version: "1:9.9p1", source: "deb" },
    { name: "git", version: "2.48.1", source: "deb" },
    { name: "docker-ce", version: "28.3.2", source: "deb" },
  ],
});

const FLEET: { spec: FakeSpec; owner?: string; failing?: boolean }[] = [
  { spec: mac("fern", 1, "MacBook Air (13-inch, M3)", "15.5"), owner: "sam@example.test" },
  { spec: mac("cedar", 2, "MacBook Pro (14-inch, M3)", "15.5"), owner: "robin@example.test" },
  { spec: mac("juniper", 3, "MacBook Air (13-inch, M2)", "14.7.6", { disk_encrypted: false, updates_pending: 3 }), owner: "jo@example.test", failing: true },
  { spec: mac("studio-display-room", 4, "Mac mini (2024)", "15.5", { battery_percent: undefined, last_user: "frontdesk" }) },
  { spec: win("birch", 5, "Example Book 14", "10.0.26100"), owner: "kim@example.test" },
  { spec: win("alder", 6, "Example Book 14", "10.0.26100", { firewall_enabled: false }), owner: "pat@example.test", failing: true },
  { spec: win("reception-pc", 7, "Example Tower 5", "10.0.22631", { updates_pending: 9 }) },
  { spec: win("hazel", 8, "Example Book 16", "10.0.26100"), owner: "lee@example.test" },
  { spec: linux("oak", 9, "Example Station 7", "24.04"), owner: "alex@example.test" },
  { spec: linux("build-runner-01", 10, "Example Rack 1U", "24.04", { disk_encrypted: false }), failing: true },
  { spec: linux("willow", 11, "Example Book 13", "25.04"), owner: "noor@example.test" },
  { spec: linux("kiosk-lobby", 12, "Example Mini", "22.04", { screen_lock: false }) },
];

async function main() {
  assertLocal(BASE);
  const status = await call<{ initialized: boolean }>("GET", "/setup/status");
  if (!status.initialized) {
    await call("POST", "/setup/admin", { setup_code: SETUP_CODE, email: EMAIL, name: "Ada Admin", password: PASSWORD });
    console.log(`created the first administrator ${EMAIL}`);
  }
  await call("POST", "/auth/login", { email: EMAIL, password: PASSWORD });

  const security = <T>(action: string, code?: string) => call<T>("POST", "/auth/security", { action, code });
  const factors = await security<{ totp: boolean; passkeys: number }>("status");
  const setup = !factors.totp && !factors.passkeys;
  if (!process.stdin.isTTY && (setup || !process.env.FOREST_OTP)) throw new Error("Run seed interactively to verify the development account.");
  const input = createInterface({ input: process.stdin, output: process.stdout });
  try {
    if (setup) {
      await security("verify", PASSWORD);
      const { uri } = await security<{uri: string}>("totp");
      process.stdout.write("Enter this development secret in your authenticator: " + new URL(uri).searchParams.get("secret") + "\n");
      const { codes } = await security<{codes:string[]}>("confirm", await input.question("Authenticator code: "));
      process.stdout.write("Save these development recovery codes privately:\n" + codes.join("\n") + "\n");
    } else {
      await security("verify", process.env.FOREST_OTP || await input.question("Authenticator or recovery code: "));
    }
  } finally {
    input.close();
  }

  const settings = await call<{ public_url: string; public_url_locked: boolean }>("GET", "/settings");
  if (!settings.public_url && !settings.public_url_locked) {
    const u = new URL(BASE);
    await call("PATCH", "/settings", { org_name: "Example Workshop", public_url: `${u.protocol}//localhost:${u.port}` });
  }

  const existing = await call<{ total: number }>("GET", "/devices?limit=1");
  if (existing.total > 0 && !process.argv.includes("--more")) {
    console.log(`the server already has ${existing.total} devices; run with --more to add another set`);
    return;
  }

  const laptops = await call<{ id: string }>("POST", "/groups", { name: `Laptops${existing.total ? " " + Date.now() : ""}`, description: "Every Mac and Windows laptop", rule: { platforms: ["macos", "windows"], model_contains: "Book" } });
  const office = await call<{ id: string }>("POST", "/groups", { name: `Front office${existing.total ? " " + Date.now() : ""}`, description: "Shared machines at the entrance" });
  const link = await call<{ secret: string }>("POST", "/enrollment-tokens", { name: "Seeded devices", expires_in_days: 1 });

  const devices: (FakeDevice & { failing?: boolean })[] = [];
  for (const f of FLEET) {
    const dev = await enroll(BASE, link.secret, f.spec);
    await report(dev);
    if (f.owner) await call("PATCH", `/devices/${dev.deviceId}`, { assigned_user: f.owner });
    devices.push({ ...dev, failing: f.failing });
  }
  await call("POST", `/groups/${office.id}/devices`, { device_ids: devices.filter((d) => /room|reception|kiosk/.test(d.spec.hostname)).map((d) => d.deviceId) });

  await call("POST", "/policies", {
    name: "Baseline security",
    description: "What every device must have",
    priority: 10,
    group_ids: ["all"],
    spec: {
      passcode: { required: true, min_length: 8 },
      disk_encryption: { required: true },
      firewall: { enabled: true },
      screen_lock: { max_idle_minutes: 10 },
      os_updates: { auto_install: true },
    },
  });
  await call("POST", "/policies", {
    name: "Office Wi-Fi",
    priority: 5,
    group_ids: [laptops.id],
    spec: { wifi: [{ ssid: "Example Office", security: "wpa2", password: "not-a-real-password", auto_join: true }], restrictions: { camera: true, usb_storage: false } },
  });
  const script = await call<{ id: string }>("POST", "/scripts", { name: "Show uptime", description: "How long the machine has been running and its load.", content: "uptime", platforms: ["macos", "linux"] });

  // Every device picks its policies up; the ones marked failing say why.
  for (const d of devices) {
    await work(d, (p) => (d.failing && p.name === "Baseline security" ? { ok: false, detail: d.spec.facts?.disk_encrypted === false ? "disk encryption is off and could not be turned on without the user" : "the firewall could not be turned on" } : { ok: true }));
  }

  // A few commands with answers, and a couple left waiting.
  await call("POST", `/scripts/${script.id}/run`, { device_ids: [devices[0].deviceId, devices[8].deviceId] });
  await call("POST", `/devices/${devices[1].deviceId}/commands`, { type: "run_script", payload: { script: "softwareupdate --list\nexit 1" } });
  await call("POST", `/devices/${devices[4].deviceId}/commands`, { type: "message", payload: { text: "Please restart before you leave today." } });
  for (const d of [devices[0], devices[8], devices[1], devices[4]]) await work(d);
  await call("POST", `/devices/${devices[10].deviceId}/commands`, { type: "refresh" });
  await call("POST", `/devices/${devices[6].deviceId}/commands`, { type: "lock" });
  await checkin(devices[0]);

  console.log(`seeded ${devices.length} devices, 2 groups, 2 policies and 1 script on ${BASE}`);
  console.log(`sign in as ${EMAIL} with the password ${PASSWORD}`);
}

main().catch((e: unknown) => {
  console.error(e instanceof Error ? e.message : e);
  process.exit(1);
});
