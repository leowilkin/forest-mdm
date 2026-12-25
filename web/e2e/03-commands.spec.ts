import { expect, test } from "@playwright/test";
import { work } from "../scripts/fake-agent.ts";
import type { FakeDevice } from "../scripts/fake-agent.ts";
import { ADMIN, enrollFake, laptop, signIn } from "./support";

let juniper: FakeDevice;

test.beforeAll(async ({ request }) => {
  juniper = await enrollFake(request, laptop("juniper", 2));
});

test("a command is confirmed by device name, queued, then answered by the device", async ({ page }) => {
  await signIn(page, ADMIN, `/devices/${juniper.deviceId}`);

  // A plain command asks first and says what will happen to which device.
  await page.getByRole("button", { name: "Lock" }).click();
  const lock = page.getByRole("dialog", { name: "Lock juniper?" });
  await expect(lock).toContainText("Locks the screen.");
  await expect(lock).toContainText("delivered the next time the device checks in");
  await lock.getByRole("button", { name: "Cancel" }).click();
  await expect(lock).toBeHidden();

  // A command with details gets a form, never a JSON box.
  await page.getByRole("button", { name: "Send a message" }).click();
  const dialog = page.getByRole("dialog", { name: "Send a message: juniper" });
  await dialog.getByRole("button", { name: "Send message" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("Write the message to show.");
  await dialog.getByLabel("Message").fill("Please restart before Friday.");
  await dialog.getByRole("button", { name: "Send message" }).click();
  await expect(page.getByText("Send a message: sent to juniper")).toBeVisible();

  await page.getByRole("tab", { name: "Commands" }).click();
  const item = page.getByRole("tabpanel").getByRole("listitem").filter({ hasText: "Send a message" });
  await expect(item).toContainText("Queued");
  await expect(item).toContainText("Waiting for the device to check in.");
  await expect(item).toContainText("Please restart before Friday.");
  await expect(item.getByRole("button", { name: "Cancel" })).toBeVisible();

  // The device checks in and answers; the page notices without a reload.
  await work(juniper);
  await expect(item).toContainText("Succeeded", { timeout: 15_000 });
  await expect(item.getByRole("button", { name: "Cancel" })).toHaveCount(0);
});

test("an administrator runs a script typed on the spot and reads its output", async ({ page }) => {
  await signIn(page, ADMIN, `/devices/${juniper.deviceId}`);
  await page.getByRole("button", { name: "More actions" }).click();
  await page.getByRole("menuitem", { name: "Run a script" }).click();
  const dialog = page.getByRole("dialog", { name: "Run a script: juniper" });
  await expect(dialog).toContainText("The script runs with administrator rights on juniper.");
  await dialog.getByRole("radio", { name: "Write one now" }).check();
  await dialog.getByRole("textbox", { name: "Script" }).fill("uptime");
  await dialog.getByRole("button", { name: "Run script" }).click();
  await expect(dialog).toBeHidden();

  await work(juniper);
  await page.getByRole("tab", { name: "Commands" }).click();
  const item = page.getByRole("tabpanel").getByRole("listitem").filter({ hasText: "Run a script" });
  await expect(item).toContainText("Succeeded", { timeout: 15_000 });
  if ((await item.getByRole("button", { name: "Run a script" }).getAttribute("aria-expanded")) !== "true") {
    await item.getByRole("button", { name: "Run a script" }).click();
  }
  await expect(item).toContainText("load averages");
});
