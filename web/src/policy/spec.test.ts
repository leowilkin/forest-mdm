import { describe, expect, it } from "vitest";
import type { Capabilities, PolicySpec } from "../api/types";
import { settingLabel, supportFor, usedSettings } from "./settings";
import { countManaged, emptyForm, emptyWifi, formToSpec, specToForm, withheld } from "./spec";

const FULL: PolicySpec = {
  passcode: { required: true, min_length: 8, require_alphanumeric: true, require_complex: true, max_age_days: 90, max_failed_attempts: 10, history: 5 },
  disk_encryption: { required: true },
  firewall: { enabled: true, block_incoming: true, stealth_mode: true },
  screen_lock: { max_idle_minutes: 10, grace_seconds: 5 },
  os_updates: { auto_install: true, min_version: { macos: "15.0", windows: "10.0.26100" }, deadline_days: 7, defer_days: 3 },
  restrictions: { camera: false, app_store: true, usb_storage: false },
  wifi: [
    { ssid: "Example Office", security: "wpa2", password_set: true, auto_join: true },
    { ssid: "Example Guests", security: "none", hidden: true },
  ],
  apps: {
    required: [{ platform: "macos", id: "org.example.editor", name: "Editor", url: "https://downloads.example.test/editor.pkg" }],
    blocked: [{ platform: "android", id: "com.example.game" }],
  },
  kiosk: { enabled: true, apps: [{ platform: "android", id: "com.example.signage" }] },
  scripts: [{ name: "Set the time zone", platforms: ["linux"], interpreter: "bash", run: "timedatectl set-timezone UTC", interval_minutes: 60 }],
  custom: {
    apple_mobileconfig: ["<plist><dict/></plist>"],
    apple_declarations: [{ Type: "com.apple.configuration.example", Identifier: "example-1" }],
    windows_csp: [{ loc_uri: "./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera", format: "int", data: "0" }],
    android_policy: { cameraDisabled: true },
  },
} as PolicySpec;

describe("spec to form and back", () => {
  it("an empty spec is a form with every section off, and saves as an empty spec", () => {
    const form = specToForm({});
    expect(form.passcode.on).toBe(false);
    expect(form.firewall.on).toBe(false);
    expect(Object.values(form.restrictions).every((v) => v === "unmanaged")).toBe(true);
    expect(countManaged(form)).toBe(0);
    expect(formToSpec(form)).toEqual({ spec: {}, errors: {} });
    expect(formToSpec(emptyForm()).spec).toEqual({});
  });

  it("keeps every setting through a round trip", () => {
    const { spec, errors } = formToSpec(specToForm(FULL));
    expect(errors).toEqual({});
    // The stored Wi-Fi password is never read back, so it is the one thing not sent again.
    const expected = structuredClone(FULL) as Record<string, unknown> & { wifi: Record<string, unknown>[] };
    delete expected.wifi[0].password_set;
    expect(spec).toEqual(expected);
  });

  it("drops the recovery key request, which no channel can honor, when a policy is saved", () => {
    const stored = { disk_encryption: { required: true, escrow_key: true } } as PolicySpec;
    const form = specToForm(stored);
    expect(form.disk_encryption).toEqual({ on: true, required: true });
    expect(formToSpec(form)).toEqual({ spec: { disk_encryption: { required: true } }, errors: {} });
  });

  it("turns restrictions into three states and back", () => {
    const form = specToForm({ restrictions: { camera: false, app_store: true } } as PolicySpec);
    expect(form.restrictions.camera).toBe("blocked");
    expect(form.restrictions.app_store).toBe("allowed");
    expect(form.restrictions.bluetooth).toBe("unmanaged");
    form.restrictions.bluetooth = "blocked";
    form.restrictions.camera = "unmanaged";
    expect(formToSpec(form).spec.restrictions).toEqual({ app_store: true, bluetooth: false });
  });

  it("a section that is switched off is left out, even when its fields are filled", () => {
    const form = specToForm(FULL);
    form.passcode.on = false;
    form.kiosk.on = false;
    const { spec } = formToSpec(form);
    expect(spec.passcode).toBeUndefined();
    expect(spec.kiosk).toBeUndefined();
    expect(spec.firewall).toBeDefined();
  });

  it("leaves out blank numbers and unticked options instead of sending zeros", () => {
    const form = emptyForm();
    form.passcode = { ...form.passcode, on: true, required: true, min_length: "", max_age_days: " ", history: "abc" };
    form.screen_lock = { on: true, max_idle_minutes: "5", grace_seconds: "" };
    expect(formToSpec(form).spec).toEqual({ passcode: { required: true }, screen_lock: { max_idle_minutes: 5 } });
  });
});

describe("library apps", () => {
  it("keeps a library app and its pinned version through a round trip", () => {
    const spec = {
      apps: { required: [{ platform: "ios", id: "test.example.kiosk", name: "Test Kiosk", app_id: "app-1", version_id: "ver-1" }] },
      kiosk: { enabled: true, apps: [{ platform: "ios", id: "test.example.kiosk", app_id: "app-1" }] },
    } as PolicySpec;
    const out = formToSpec(specToForm(spec)).spec;
    expect(out.apps?.required).toEqual([{ platform: "ios", id: "test.example.kiosk", app_id: "app-1", version_id: "ver-1" }]);
    expect(out.kiosk?.apps).toEqual([{ platform: "ios", id: "test.example.kiosk", app_id: "app-1" }]);
  });

  it("drops a library row where no app was picked yet", () => {
    const form = emptyForm();
    form.apps.required = [{ platform: "library", id: "", name: "", url: "", app_id: "", version_id: "" }];
    expect(formToSpec(form).spec.apps).toBeUndefined();
  });
});

describe("Wi-Fi passwords", () => {
  it("never fills the password from the server, and remembers that one is stored", () => {
    const form = specToForm(FULL);
    expect(form.wifi[0]).toMatchObject({ ssid: "Example Office", password: "", stored: true });
    expect(form.wifi[1]).toMatchObject({ ssid: "Example Guests", password: "", stored: false });
  });

  it("sends no password when it was not retyped, so the server keeps the stored one", () => {
    const form = specToForm(FULL);
    form.wifi[0].auto_join = false;
    const sent = formToSpec(form).spec.wifi?.[0] as Record<string, unknown>;
    expect(sent).toEqual({ ssid: "Example Office", security: "wpa2" });
    expect("password" in sent).toBe(false);
    expect("password_set" in sent).toBe(false);
  });

  it("sends a new password only when one was typed", () => {
    const form = specToForm(FULL);
    form.wifi[0].password = "a-new-passphrase";
    form.wifi.push({ ...emptyWifi(), ssid: "Example Lab", password: "lab-passphrase" });
    const wifi = formToSpec(form).spec.wifi as Record<string, unknown>[];
    expect(wifi[0].password).toBe("a-new-passphrase");
    expect(wifi[2]).toEqual({ ssid: "Example Lab", security: "wpa2", password: "lab-passphrase", auto_join: true });
  });

  it("drops a typed password when the network is open, and networks without a name", () => {
    const form = emptyForm();
    form.wifi = [
      { ...emptyWifi(), ssid: "Example Open", security: "none", password: "ignored" },
      { ...emptyWifi(), ssid: "  " },
    ];
    expect(formToSpec(form).spec.wifi).toEqual([{ ssid: "Example Open", security: "none", auto_join: true }]);
  });
});

describe("parts the server keeps from this role", () => {
  it("redacted custom payloads are shown as hidden and never sent back", () => {
    const form = specToForm({ firewall: { enabled: true }, custom: { redacted: true } } as PolicySpec);
    expect(form.custom.redacted).toBe(true);
    expect(withheld(form)).toBe(true);
    expect(countManaged(form)).toBe(2);
    const { spec } = formToSpec(form);
    expect(spec.custom).toBeUndefined();
    expect(JSON.stringify(spec)).not.toContain("redacted");
  });

  it("hidden script text marks the form as not saveable and 'hidden' is never sent", () => {
    const form = specToForm({ scripts: [{ name: "Rotate logs", run: "", hidden: true }] } as PolicySpec);
    expect(form.scripts[0]).toMatchObject({ name: "Rotate logs", run: "", hidden: true });
    expect(withheld(form)).toBe(true);
    expect(countManaged(form)).toBe(1);
    expect(JSON.stringify(formToSpec(form).spec)).not.toContain("hidden");
  });

  it("a normal policy is not withheld", () => {
    expect(withheld(specToForm(FULL))).toBe(false);
  });
});

describe("custom payloads", () => {
  it("reports JSON that does not parse next to the field, and sends nothing for it", () => {
    const form = emptyForm();
    form.custom.apple_declarations = ['{"Type": "ok"}', "{not json"];
    form.custom.android_policy = "{also not json";
    const { spec, errors } = formToSpec(form);
    expect(Object.keys(errors).sort()).toEqual(["custom.android_policy", "custom.apple_declarations.1"]);
    expect(spec.custom).toEqual({ apple_declarations: [{ Type: "ok" }] });
  });
});

describe("capabilities", () => {
  const caps = {
    settings: ["passcode", "firewall", "restrictions.camera"],
    commands: [],
    channels: [
      { id: "agent", name: "Forest agent", description: "", platforms: ["macos", "windows", "linux"], commands: {}, settings: { macos: ["passcode", "firewall"], windows: ["passcode", "firewall"], linux: ["firewall"] }, ready: true },
      { id: "android", name: "Android management", description: "", platforms: ["android"], commands: {}, settings: { android: ["passcode", "restrictions.camera"] }, ready: false },
    ],
  } as unknown as Capabilities;

  it("says per platform which channels enforce a setting", () => {
    const passcode = Object.fromEntries(supportFor(caps, "passcode").map((s) => [s.platform, s.channels]));
    expect(passcode.macos).toEqual(["Forest agent"]);
    expect(passcode.linux).toEqual([]);
    expect(passcode.android).toEqual(["Android management"]);
    expect(passcode.ios).toEqual([]);
    expect(supportFor(caps, "restrictions.airdrop").every((s) => s.channels.length === 0)).toBe(true);
    expect(supportFor(undefined, "passcode").every((s) => s.channels.length === 0)).toBe(true);
  });

  it("keeps channels that are not set up apart from the ones that enforce today", () => {
    const by = Object.fromEntries(supportFor(caps, "passcode", new Set(["agent"])).map((s) => [s.platform, s]));
    expect(by.macos).toMatchObject({ channels: ["Forest agent"], pending: [] });
    expect(by.android).toMatchObject({ channels: [], pending: ["Android management"] });
    expect(by.ios).toMatchObject({ channels: [], pending: [] });
  });

  it("lists the setting keys a spec uses, like the server does", () => {
    expect(usedSettings(FULL as Record<string, unknown>).sort()).toEqual(
      [
        "apps",
        "custom.android_policy",
        "custom.apple_declarations",
        "custom.apple_mobileconfig",
        "custom.windows_csp",
        "disk_encryption",
        "firewall",
        "kiosk",
        "os_updates",
        "passcode",
        "restrictions.app_store",
        "restrictions.camera",
        "restrictions.usb_storage",
        "scripts",
        "screen_lock",
        "wifi",
      ].sort(),
    );
    expect(usedSettings({})).toEqual([]);
    expect(settingLabel("restrictions.usb_storage")).toBe("USB storage");
    expect(settingLabel("disk_encryption")).toBe("Disk encryption");
  });
});
