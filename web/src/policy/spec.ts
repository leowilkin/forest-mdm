// The policy editor works on a form model: every section present, numbers as
// the text people typed, tri-state restrictions as words. These two functions
// are the only bridge between that model and the API's PolicySpec.
import type { PolicySpec } from "../api/types";
import { arr } from "../api/types";
import { PLATFORMS } from "../lib/platform";
import { RESTRICTIONS } from "./settings";
import type { RestrictionKey } from "./settings";

export type Tri = "unmanaged" | "allowed" | "blocked";

export interface AppForm {
  platform: string;
  id: string;
  name: string;
  url: string;
  /** An app from Forest's app library; the server fills platform, id and name from it. */
  app_id: string;
  /** Pins a library app to one version; empty follows the newest upload. */
  version_id: string;
}

export interface WifiForm {
  ssid: string;
  security: string;
  /** Empty means "keep what is stored" when stored is true. Never filled from the server. */
  password: string;
  /** A password is stored on the server for this network. */
  stored: boolean;
  hidden: boolean;
  auto_join: boolean;
}

export interface ScriptForm {
  name: string;
  platforms: string[];
  interpreter: string;
  run: string;
  interval_minutes: string;
  /** The server withheld the script text from this role. It exists and must not be overwritten. */
  hidden: boolean;
}

export interface CspForm {
  loc_uri: string;
  format: string;
  data: string;
}

export interface PolicyForm {
  passcode: { on: boolean; required: boolean; min_length: string; require_alphanumeric: boolean; require_complex: boolean; max_age_days: string; max_failed_attempts: string; history: string };
  disk_encryption: { on: boolean; required: boolean; escrow_key: boolean };
  firewall: { on: boolean; enabled: boolean; block_incoming: boolean; stealth_mode: boolean };
  screen_lock: { on: boolean; max_idle_minutes: string; grace_seconds: string };
  os_updates: { on: boolean; auto_install: boolean; deadline_days: string; defer_days: string; min_version: Record<string, string> };
  restrictions: Record<RestrictionKey, Tri>;
  wifi: WifiForm[];
  apps: { required: AppForm[]; blocked: AppForm[] };
  kiosk: { on: boolean; enabled: boolean; apps: AppForm[] };
  scripts: ScriptForm[];
  custom: {
    /** The server withheld custom payloads from this role: they exist but must not be overwritten. */
    redacted: boolean;
    apple_mobileconfig: string[];
    /** Each declaration as JSON text. */
    apple_declarations: string[];
    windows_csp: CspForm[];
    /** JSON text; empty for none. */
    android_policy: string;
  };
}

const num = (n: number | undefined | null): string => (n ? String(n) : "");

function int(s: string): number {
  const n = Number.parseInt(s.trim(), 10);
  return Number.isFinite(n) && n > 0 ? n : 0;
}

/** Adds a positive whole number to an object under key; zero and blanks are left out. */
function put<T extends object>(o: T, key: string, s: string): void {
  const n = int(s);
  if (n > 0) (o as Record<string, unknown>)[key] = n;
}

function flag<T extends object>(o: T, key: string, v: boolean): void {
  if (v) (o as Record<string, unknown>)[key] = true;
}

export function emptyApp(platform = "macos"): AppForm {
  return { platform, id: "", name: "", url: "", app_id: "", version_id: "" };
}
export function emptyWifi(): WifiForm {
  return { ssid: "", security: "wpa2", password: "", stored: false, hidden: false, auto_join: true };
}
export function emptyScript(): ScriptForm {
  return { name: "", platforms: [], interpreter: "", run: "", interval_minutes: "", hidden: false };
}
export function emptyCsp(): CspForm {
  return { loc_uri: "", format: "", data: "" };
}

export function emptyForm(): PolicyForm {
  return specToForm({});
}

type Loose = Record<string, unknown> | null | undefined;

type AppRefWire = { platform: string; id: string; name?: string; url?: string; app_id?: string; version_id?: string };

function apps(list: unknown): AppForm[] {
  return arr(list as AppRefWire[] | null).map((a) => ({
    platform: a.platform,
    id: a.id,
    name: a.name ?? "",
    url: a.url ?? "",
    app_id: a.app_id ?? "",
    version_id: a.version_id ?? "",
  }));
}

function pretty(v: unknown): string {
  return v === undefined || v === null ? "" : JSON.stringify(v, null, 2);
}

export function specToForm(spec: PolicySpec): PolicyForm {
  const p = spec.passcode;
  const d = spec.disk_encryption;
  const f = spec.firewall;
  const s = spec.screen_lock;
  const o = spec.os_updates;
  const r = (spec.restrictions ?? {}) as Record<string, boolean | null | undefined>;
  const k = spec.kiosk;
  const c = (spec.custom ?? {}) as Loose & { redacted?: boolean };
  return {
    passcode: {
      on: Boolean(p),
      required: p ? p.required : true,
      min_length: num(p?.min_length),
      require_alphanumeric: Boolean(p?.require_alphanumeric),
      require_complex: Boolean(p?.require_complex),
      max_age_days: num(p?.max_age_days),
      max_failed_attempts: num(p?.max_failed_attempts),
      history: num(p?.history),
    },
    disk_encryption: { on: Boolean(d), required: d ? d.required : true, escrow_key: Boolean(d?.escrow_key) },
    firewall: { on: Boolean(f), enabled: f ? f.enabled : true, block_incoming: Boolean(f?.block_incoming), stealth_mode: Boolean(f?.stealth_mode) },
    screen_lock: { on: Boolean(s), max_idle_minutes: s ? String(s.max_idle_minutes) : "5", grace_seconds: num(s?.grace_seconds) },
    os_updates: {
      on: Boolean(o),
      auto_install: o ? o.auto_install : true,
      deadline_days: num(o?.deadline_days),
      defer_days: num(o?.defer_days),
      min_version: Object.fromEntries(PLATFORMS.map((pl) => [pl, o?.min_version?.[pl] ?? ""])),
    },
    restrictions: Object.fromEntries(
      RESTRICTIONS.map(({ key }) => [key, r[key] === true ? "allowed" : r[key] === false ? "blocked" : "unmanaged"]),
    ) as Record<RestrictionKey, Tri>,
    wifi: arr(spec.wifi).map((w) => ({
      ssid: w.ssid,
      security: w.security,
      password: "",
      stored: Boolean(w.password_set),
      hidden: Boolean(w.hidden),
      auto_join: Boolean(w.auto_join),
    })),
    apps: { required: apps(spec.apps?.required), blocked: apps(spec.apps?.blocked) },
    kiosk: { on: Boolean(k), enabled: k ? k.enabled : true, apps: apps(k?.apps) },
    scripts: arr(spec.scripts).map((x) => ({
      name: x.name,
      platforms: arr(x.platforms),
      interpreter: x.interpreter ?? "",
      run: x.run ?? "",
      interval_minutes: num(x.interval_minutes),
      hidden: Boolean(x.hidden),
    })),
    custom: {
      redacted: Boolean(c?.redacted),
      apple_mobileconfig: arr(c?.apple_mobileconfig as string[] | null),
      apple_declarations: arr(c?.apple_declarations as unknown[] | null).map(pretty),
      windows_csp: arr(c?.windows_csp as CspForm[] | null).map((x) => ({ loc_uri: x.loc_uri, format: x.format ?? "", data: x.data })),
      android_policy: pretty(c?.android_policy),
    },
  };
}

function appRefs(list: AppForm[]): AppRefWire[] {
  return list
    // A library row with no app picked yet ("library" placeholder platform) is dropped.
    .filter((a) => a.app_id !== "" || (a.platform !== "library" && a.id.trim() !== ""))
    .map((a) => {
      if (a.app_id) {
        const lib: AppRefWire = { platform: a.platform, id: a.id.trim(), app_id: a.app_id };
        if (a.version_id) lib.version_id = a.version_id;
        return lib;
      }
      const out: AppRefWire = { platform: a.platform, id: a.id.trim() };
      if (a.name.trim()) out.name = a.name.trim();
      if (a.url.trim()) out.url = a.url.trim();
      return out;
    });
}

export interface SpecResult {
  spec: PolicySpec;
  /** Problems only the editor can catch (unparseable JSON), keyed like the server's field names. */
  errors: Record<string, string>;
}

/**
 * Builds the spec to send. Sections that are off are absent ("leave the
 * device alone"). Wi-Fi passwords are sent only when typed: an empty password
 * tells the server to keep the stored one. Redacted custom payloads are never
 * sent back; the caller must not save a form whose custom section is redacted.
 */
export function formToSpec(form: PolicyForm): SpecResult {
  const spec: PolicySpec = {};
  const errors: Record<string, string> = {};

  if (form.passcode.on) {
    const p = { required: form.passcode.required };
    put(p, "min_length", form.passcode.min_length);
    flag(p, "require_alphanumeric", form.passcode.require_alphanumeric);
    flag(p, "require_complex", form.passcode.require_complex);
    put(p, "max_age_days", form.passcode.max_age_days);
    put(p, "max_failed_attempts", form.passcode.max_failed_attempts);
    put(p, "history", form.passcode.history);
    spec.passcode = p;
  }
  if (form.disk_encryption.on) {
    const d = { required: form.disk_encryption.required };
    flag(d, "escrow_key", form.disk_encryption.escrow_key);
    spec.disk_encryption = d;
  }
  if (form.firewall.on) {
    const f = { enabled: form.firewall.enabled };
    flag(f, "block_incoming", form.firewall.block_incoming);
    flag(f, "stealth_mode", form.firewall.stealth_mode);
    spec.firewall = f;
  }
  if (form.screen_lock.on) {
    const s = { max_idle_minutes: int(form.screen_lock.max_idle_minutes) };
    put(s, "grace_seconds", form.screen_lock.grace_seconds);
    spec.screen_lock = s;
  }
  if (form.os_updates.on) {
    const o: NonNullable<PolicySpec["os_updates"]> = { auto_install: form.os_updates.auto_install };
    const mv = Object.fromEntries(Object.entries(form.os_updates.min_version).filter(([, v]) => v.trim() !== "").map(([k, v]) => [k, v.trim()]));
    if (Object.keys(mv).length) o.min_version = mv;
    put(o, "deadline_days", form.os_updates.deadline_days);
    put(o, "defer_days", form.os_updates.defer_days);
    spec.os_updates = o;
  }

  const restrictions: Record<string, boolean> = {};
  for (const { key } of RESTRICTIONS) {
    const v = form.restrictions[key];
    if (v === "allowed") restrictions[key] = true;
    else if (v === "blocked") restrictions[key] = false;
  }
  if (Object.keys(restrictions).length) spec.restrictions = restrictions;

  const wifi = form.wifi
    .filter((w) => w.ssid.trim() !== "")
    .map((w) => {
      const n: NonNullable<PolicySpec["wifi"]>[number] = { ssid: w.ssid.trim(), security: w.security };
      if (w.password !== "" && w.security !== "none") n.password = w.password;
      flag(n, "hidden", w.hidden);
      flag(n, "auto_join", w.auto_join);
      return n;
    });
  if (wifi.length) spec.wifi = wifi;

  const required = appRefs(form.apps.required);
  const blocked = appRefs(form.apps.blocked);
  if (required.length || blocked.length) {
    spec.apps = {};
    if (required.length) spec.apps.required = required;
    if (blocked.length) spec.apps.blocked = blocked;
  }

  if (form.kiosk.on) spec.kiosk = { enabled: form.kiosk.enabled, apps: appRefs(form.kiosk.apps) };

  const scripts = form.scripts
    .filter((s) => s.name.trim() !== "" || s.run.trim() !== "")
    .map((s) => {
      // "hidden" is read-only and never sent; a form with hidden scripts is not saved at all (see withheld).
      const out: NonNullable<PolicySpec["scripts"]>[number] = { name: s.name.trim(), run: s.run };
      if (s.platforms.length) out.platforms = s.platforms;
      if (s.interpreter) out.interpreter = s.interpreter;
      put(out, "interval_minutes", s.interval_minutes);
      return out;
    });
  if (scripts.length) spec.scripts = scripts;

  if (!form.custom.redacted) {
    const custom: Record<string, unknown> = {};
    const profiles = form.custom.apple_mobileconfig.filter((x) => x.trim() !== "");
    if (profiles.length) custom.apple_mobileconfig = profiles;
    const decls: unknown[] = [];
    form.custom.apple_declarations.forEach((text, i) => {
      if (text.trim() === "") return;
      try {
        decls.push(JSON.parse(text));
      } catch {
        errors[`custom.apple_declarations.${i}`] = "This is not valid JSON. Check for a missing comma, quote or bracket.";
      }
    });
    if (decls.length) custom.apple_declarations = decls;
    const csp = form.custom.windows_csp
      .filter((x) => x.loc_uri.trim() !== "")
      .map((x) => {
        const out: Record<string, string> = { loc_uri: x.loc_uri.trim(), data: x.data };
        if (x.format) out.format = x.format;
        return out;
      });
    if (csp.length) custom.windows_csp = csp;
    if (form.custom.android_policy.trim() !== "") {
      try {
        custom.android_policy = JSON.parse(form.custom.android_policy);
      } catch {
        errors["custom.android_policy"] = "This is not valid JSON. Check for a missing comma, quote or bracket.";
      }
    }
    if (Object.keys(custom).length) spec.custom = custom as PolicySpec["custom"];
  }

  return { spec, errors };
}

/**
 * True when the server kept part of the policy from this role (custom payloads
 * or script text). Such a form shows what it can and must never be saved:
 * sending it back would erase the parts that were withheld.
 */
export function withheld(form: PolicyForm): boolean {
  return form.custom.redacted || form.scripts.some((s) => s.hidden);
}

/** How many settings a form manages, for the summary next to the save button. */
export function countManaged(form: PolicyForm): number {
  let n = 0;
  for (const k of ["passcode", "disk_encryption", "firewall", "screen_lock", "os_updates", "kiosk"] as const) if (form[k].on) n++;
  n += Object.values(form.restrictions).filter((v) => v !== "unmanaged").length;
  if (form.wifi.some((w) => w.ssid.trim())) n++;
  if (form.apps.required.some((a) => a.id.trim()) || form.apps.blocked.some((a) => a.id.trim())) n++;
  if (form.scripts.some((s) => s.run.trim() || s.hidden)) n++;
  const c = form.custom;
  if (c.redacted || c.apple_mobileconfig.some((x) => x.trim()) || c.apple_declarations.some((x) => x.trim()) || c.windows_csp.some((x) => x.loc_uri.trim()) || c.android_policy.trim()) n++;
  return n;
}
