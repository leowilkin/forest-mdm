import { expect, test } from "@playwright/test";
import { work } from "../scripts/fake-agent.ts";
import type { FakeDevice } from "../scripts/fake-agent.ts";
import { ADMIN, adminApi, enrollFake, laptop, signIn } from "./support";

let birch: FakeDevice;

test.beforeAll(async ({ request }) => {
  birch = await enrollFake(request, laptop("birch", 3));
});

test("a policy is built from a form, and every setting says which platforms can enforce it", async ({ page }) => {
  await signIn(page, ADMIN, "/policies");
  await page.getByRole("link", { name: "New policy" }).click();
  await page.getByLabel("Name", { exact: true }).fill("Office basics");
  await page.getByRole("checkbox", { name: /All devices/ }).check();

  // Capability comes from the server. Only the agent is set up here, so what Apple
  // and Android could do is listed apart from what is enforced today.
  const passcode = page.getByRole("region", { name: "Passcode" });
  // The agent checks password rules on Windows and Linux only; macOS takes them from Apple management.
  await expect(passcode.getByRole("listitem")).toHaveText(["Windows through Forest agent", "Linux through Forest agent"]);
  await expect(passcode).toContainText("Also on macOS, iOS, iPadOS and Android once Apple devices and Android devices are set up");
  await expect(passcode).toContainText("Not on tvOS");
  const wifi = page.getByRole("region", { name: "Wi-Fi" });
  await expect(wifi).toContainText("Not enforced yet. It will work on macOS, iOS, iPadOS, tvOS, Android and Windows once");
  await expect(wifi.getByRole("listitem")).toHaveCount(0);

  await passcode.getByRole("switch", { name: "Not managed" }).click();
  await expect(passcode.getByRole("switch", { name: "Managed" })).toBeChecked();
  await passcode.getByLabel(/Shortest length/).fill("8");

  await wifi.getByRole("button", { name: "Add a network" }).click();
  await wifi.getByLabel("Network name (SSID)").fill("Example Office");
  await wifi.getByLabel("Password").fill("example-wifi-password");

  await page.getByRole("button", { name: "Create policy" }).click();
  await expect(page.getByText("Created Office basics")).toBeVisible();
  await expect(page.getByRole("heading", { name: "Office basics", level: 1 })).toBeVisible();
  await expect(page.getByText("2 settings managed, for 1 group.")).toBeVisible();

  // The device picks the policy up and reports back; the policy shows who has it.
  await work(birch);
  await page.getByRole("tab", { name: "Devices" }).click();
  const applied = page.getByRole("table", { name: "How Office basics applied on each device" }).getByRole("row").filter({ hasText: "birch" });
  await expect(applied).toContainText("Applied");
  await expect(applied).toContainText("Forest agent");

  await page.getByRole("link", { name: "Policies" }).first().click();
  const row = page.getByRole("table", { name: "Policies" }).getByRole("row").filter({ hasText: "Office basics" });
  await expect(row).toContainText("Passcode, Wi-Fi networks");
  await expect(row).toContainText("All devices");
});

test("a policy with a saved Wi-Fi password is edited without typing the password again", async ({ page, request }) => {
  await signIn(page, ADMIN, "/policies");
  await page.getByRole("link", { name: "Office basics" }).click();

  // The password never comes back from the server, so the form only says one is saved.
  const wifi = page.getByRole("region", { name: "Wi-Fi" });
  await expect(wifi).toContainText("Password saved");
  await expect(wifi.getByLabel("Password")).toHaveCount(0);
  await expect(page.getByText("example-wifi-password")).toHaveCount(0);

  await page.getByLabel(/^Description/).fill("Passcode and the office network.");
  const patch = page.waitForRequest((r) => r.method() === "PATCH" && r.url().includes("/api/v1/policies/"));
  await page.getByRole("button", { name: "Save changes" }).click();
  const sent = (await patch).postDataJSON() as { spec: { wifi: Record<string, unknown>[] } };
  await expect(page.getByText("Policy saved")).toBeVisible();
  // Leaving the password out is how the console tells the server to keep the stored one.
  expect(sent.spec.wifi).toEqual([{ ssid: "Example Office", security: "wpa2", auto_join: true }]);

  const call = await adminApi(request);
  const policies = await call<{ items: { name: string; description: string; spec: { wifi: Record<string, unknown>[] } }[] }>("GET", "/policies");
  const saved = policies.items.find((p) => p.name === "Office basics");
  expect(saved?.description).toBe("Passcode and the office network.");
  expect(saved?.spec.wifi[0].password_set).toBe(true);

  await page.reload();
  await expect(page.getByRole("region", { name: "Wi-Fi" })).toContainText("Password saved");
});
