import { expect, test } from "@playwright/test";
import { work } from "../scripts/fake-agent.ts";
import type { FakeDevice } from "../scripts/fake-agent.ts";
import { ADMIN, OPERATOR, VIEWER, adminApi, enrollFake, laptop, signIn } from "./support";

let alder: FakeDevice;

test.beforeAll(async ({ request }) => {
  const call = await adminApi(request);
  await call("POST", "/users", { email: OPERATOR.email, name: "Operator Example", role: "operator", password: OPERATOR.password });
  await call("POST", "/users", { email: VIEWER.email, name: "Viewer Example", role: "viewer", password: VIEWER.password });
  await call("POST", "/scripts", { name: "Show uptime", description: "How long the computer has been running.", content: "uptime" });
  alder = await enrollFake(request, laptop("alder", 4));
  // A second agent install that claims the same serial number and hardware id.
  await enrollFake(request, laptop("alder-reinstalled", 4));
});

test("two records for the same hardware get a banner, and a merge the server refuses says why", async ({ page }) => {
  await signIn(page, ADMIN, `/devices/${alder.deviceId}`);
  const main = page.getByRole("main");
  await expect(main.getByText("Another record reports the same hardware")).toBeVisible();
  await expect(main.getByRole("link", { name: "alder-reinstalled" })).toBeVisible();

  await main.getByRole("button", { name: "Merge into this device" }).click();
  const dialog = page.getByRole("dialog", { name: "Merge alder-reinstalled into alder?" });
  await expect(dialog).toContainText("the record for alder-reinstalled is removed. This cannot be undone.");

  // Two agent installs are two enrollments, so the server says no; the console shows its words and changes nothing.
  await dialog.getByRole("button", { name: "Merge records" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("both devices are connected through the agent channel, so they are two different enrollments");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(main.getByRole("link", { name: "alder-reinstalled" })).toBeVisible();
});

test("an operator acts on devices but is never offered administrator-only commands", async ({ page }) => {
  await signIn(page, OPERATOR, `/devices/${alder.deviceId}`);
  const main = page.getByRole("main");
  await expect(main.getByRole("button", { name: "Lock" })).toBeEnabled();
  await expect(main.getByRole("button", { name: "Merge into this device" })).toBeDisabled();

  await main.getByRole("button", { name: "More actions" }).click();
  const menu = page.getByRole("menu", { name: "More actions" });
  await expect(menu.getByRole("menuitem")).toHaveText(["Restart", "Shut down", "Run a script", "Edit details"]);
  for (const adminOnly of ["Unenroll", "Erase", "Install an app", "Delete this record"]) {
    await expect(menu.getByRole("menuitem", { name: new RegExp(adminOnly) })).toHaveCount(0);
  }

  // Scripts: only ones an administrator saved, never free text.
  await menu.getByRole("menuitem", { name: "Run a script" }).click();
  const dialog = page.getByRole("dialog", { name: "Run a script: alder" });
  await expect(dialog).toContainText("Operators run scripts an administrator has saved.");
  await expect(dialog.getByRole("radio", { name: "Write one now" })).toHaveCount(0);
  await expect(dialog.getByRole("textbox", { name: "Script" })).toHaveCount(0);
  await dialog.getByLabel("Saved script").selectOption({ label: "Show uptime" });
  await dialog.getByRole("button", { name: "Run script" }).click();
  await page.getByLabel("Current password").fill(OPERATOR.password);
  await page.getByRole("button",{name:"Verify"}).click();
  await expect(dialog).toBeHidden();

  await work(alder);
  await page.getByRole("tab", { name: "Commands" }).click();
  await expect(page.getByRole("tabpanel").getByRole("listitem").first()).toContainText("Succeeded", { timeout: 15_000 });

  // Elsewhere, what needs an administrator is visibly off.
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Enrollment" }).click();
  await expect(page.getByRole("button", { name: "New link" })).toBeDisabled();
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Scripts" }).click();
  await expect(page.getByRole("button", { name: "New script" })).toBeDisabled();
  await expect(page.getByRole("button", { name: "Run", exact: true })).toBeEnabled();
  await expect(page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Audit log" })).toHaveCount(0);
});

test("a viewer sees everything and can change nothing, with the reason given", async ({ page }) => {
  // Signing in from a deep link returns to it.
  await signIn(page, VIEWER, `/devices/${alder.deviceId}`);
  const main = page.getByRole("main");
  await expect(main.getByRole("heading", { name: "alder", level: 1 })).toBeVisible();

  const nav = page.getByRole("navigation", { name: "Main" });
  await expect(nav.getByRole("link", { name: "Devices" })).toBeVisible();
  await expect(nav.getByRole("link", { name: "Scripts" })).toHaveCount(0);
  await expect(nav.getByRole("link", { name: "Audit log" })).toHaveCount(0);

  for (const name of ["Refresh inventory", "Lock", "Send a message", "Merge into this device"]) {
    await expect(main.getByRole("button", { name })).toBeDisabled();
  }
  // A click does nothing, and the reason is there for pointer and keyboard alike.
  await main.getByRole("button", { name: "Lock" }).click({ force: true });
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await main.getByRole("button", { name: "Lock" }).focus();
  await expect(page.getByRole("tooltip").filter({ hasText: "Needs the operator role. You are signed in as a viewer." }).first()).toBeVisible();

  await main.getByRole("button", { name: "More actions" }).click();
  for (const item of await page.getByRole("menu", { name: "More actions" }).getByRole("menuitem").all()) {
    await expect(item).toBeDisabled();
    await expect(item).toContainText("Needs the operator role.");
  }
  await page.keyboard.press("Escape");

  await nav.getByRole("link", { name: "Policies" }).click();
  await expect(page.getByRole("switch", { name: "Office basics is turned on" })).toBeDisabled();
  await expect(page.getByRole("link", { name: "New policy" })).toHaveCount(0);
  await page.getByRole("link", { name: "Office basics" }).click();
  await expect(page.getByLabel("Name", { exact: true })).not.toBeEditable();
  await expect(page.getByRole("button", { name: "Save changes" }).and(page.locator(":enabled:not([aria-disabled='true'])"))).toHaveCount(0);

  await nav.getByRole("link", { name: "Enrollment" }).click();
  await expect(page.getByRole("heading", { name: "Enrollment", level: 1 })).toBeVisible();
  await expect(page.getByRole("button", { name: "New link" }).and(page.locator(":enabled:not([aria-disabled='true'])"))).toHaveCount(0);

  // The console only hides and explains; the server is what refuses.
  const res = await page.request.post(`/api/v1/devices/${alder.deviceId}/commands`, { headers: { "X-Forest-Request": "1" }, data: { type: "lock" } });
  expect(res.status()).toBe(403);
});
