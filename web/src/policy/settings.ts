// What each policy setting key means, in words, and which platforms enforce it.
import type { Capabilities } from "../api/types";
import { arr } from "../api/types";
import { PLATFORMS } from "../lib/platform";

export const RESTRICTIONS = [
  { key: "camera", label: "Camera", help: "Taking photos and video." },
  { key: "screenshots", label: "Screenshots", help: "Capturing or recording the screen." },
  { key: "app_store", label: "App store", help: "Installing apps from the public app store." },
  { key: "unknown_sources", label: "Apps from outside the store", help: "Sideloading apps the store did not deliver." },
  { key: "usb_storage", label: "USB storage", help: "Using USB drives and other removable storage." },
  { key: "bluetooth", label: "Bluetooth", help: "Turning Bluetooth on and pairing devices." },
  { key: "airdrop", label: "AirDrop", help: "Sharing files with nearby Apple devices." },
  { key: "cloud_backup", label: "Cloud backup", help: "Backing the device up to the vendor's cloud." },
  { key: "factory_reset", label: "Factory reset", help: "Erasing the device from its own settings." },
  { key: "add_accounts", label: "Adding accounts", help: "Signing in to more accounts on the device." },
  { key: "developer_options", label: "Developer options", help: "Debugging and developer settings." },
  { key: "tethering", label: "Tethering", help: "Sharing the device's connection as a hotspot." },
  { key: "voice_assistant", label: "Voice assistant", help: "Siri, Google Assistant and similar." },
  { key: "remove_management", label: "Removing management", help: "Whether the person may remove management. Only enforceable on supervised or company-owned devices." },
] as const;

export type RestrictionKey = (typeof RESTRICTIONS)[number]["key"];

const LABELS: Record<string, string> = {
  passcode: "Passcode",
  disk_encryption: "Disk encryption",
  firewall: "Firewall",
  screen_lock: "Screen lock",
  os_updates: "OS updates",
  wifi: "Wi-Fi networks",
  apps: "Apps",
  kiosk: "Kiosk mode",
  scripts: "Scripts",
  "custom.apple_mobileconfig": "Apple configuration profiles",
  "custom.apple_declarations": "Apple declarations",
  "custom.windows_csp": "Windows CSP settings",
  "custom.android_policy": "Android policy JSON",
  ...Object.fromEntries(RESTRICTIONS.map((r) => ["restrictions." + r.key, r.label])),
};

export function settingLabel(key: string): string {
  return LABELS[key] ?? key.replace(/^restrictions\./, "").replace(/[._]/g, " ");
}

export interface Support {
  platform: string;
  /** Names of the channels that are set up and enforce the setting on this platform. Empty means nobody does today. */
  channels: string[];
  /** Names of channels that could enforce it here but are not set up yet. */
  pending: string[];
}

/** For one setting key: every platform, and which channels enforce the setting there. */
export function supportFor(caps: Capabilities | undefined, key: string, ready?: ReadonlySet<string>): Support[] {
  const channels = arr(caps?.channels);
  // Without readiness data every channel counts as set up, which is what the capability list alone says.
  const isReady = (id: string) => !ready || ready.has(id);
  return PLATFORMS.map((platform) => {
    const able = channels.filter((c) => arr(c.settings?.[platform]).includes(key));
    return {
      platform,
      channels: able.filter((c) => isReady(c.id)).map((c) => c.name),
      pending: able.filter((c) => !isReady(c.id)).map((c) => c.name),
    };
  });
}

/** The setting keys a spec uses, mirroring the server's UsedSettings. */
export function usedSettings(spec: Record<string, unknown> | null | undefined): string[] {
  if (!spec) return [];
  const out: string[] = [];
  for (const k of ["passcode", "disk_encryption", "firewall", "screen_lock", "os_updates", "apps", "kiosk"]) {
    if (spec[k]) out.push(k);
  }
  if (Array.isArray(spec.wifi) && spec.wifi.length) out.push("wifi");
  if (Array.isArray(spec.scripts) && spec.scripts.length) out.push("scripts");
  const r = spec.restrictions as Record<string, unknown> | null | undefined;
  if (r) for (const { key } of RESTRICTIONS) if (typeof r[key] === "boolean") out.push("restrictions." + key);
  const c = spec.custom as Record<string, unknown> | null | undefined;
  if (c) {
    for (const k of ["apple_mobileconfig", "apple_declarations", "windows_csp"]) if (Array.isArray(c[k]) && (c[k] as unknown[]).length) out.push("custom." + k);
    if (c.android_policy !== undefined && c.android_policy !== null) out.push("custom.android_policy");
  }
  return out;
}
