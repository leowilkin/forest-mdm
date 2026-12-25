import { expect, test } from "@playwright/test";
import type { FakeDevice } from "../scripts/fake-agent.ts";
import { ADMIN, adminApi, enrollFake, laptop, signIn } from "./support";

let spruce: FakeDevice;
let larch: FakeDevice;
let rowan: FakeDevice;

test.beforeAll(async ({ request }) => {
  spruce = await enrollFake(request, laptop("spruce", 6));
  larch = await enrollFake(request, laptop("larch", 7));
  rowan = await enrollFake(request, laptop("rowan", 8));
  // A device labelled the old way, before people existed.
  const call = await adminApi(request);
  await call("PATCH", `/devices/${larch.deviceId}`, { assigned_user: "front desk" });
});

test("a person without a Forest account gets a device, and a team's group follows them", async ({ page }) => {
  await signIn(page, ADMIN, "/people/teams");
  const main = page.getByRole("main");

  await main.getByRole("button", { name: "New team" }).click();
  let dialog = page.getByRole("dialog", { name: "New team" });
  await dialog.getByLabel("Name").fill("Design");
  await dialog.getByRole("button", { name: "Create team" }).click();
  await expect(page.getByRole("heading", { name: "Design", level: 1 })).toBeVisible();

  await page.goto("/people");
  await expect(main).toContainText("They do not need a Forest account and never sign in here");
  await main.getByRole("button", { name: "Add a person" }).click();
  dialog = page.getByRole("dialog", { name: "Add a person" });
  await expect(dialog).toContainText("They do not get a Forest account and cannot sign in here.");
  await dialog.getByLabel("Name").fill("Ada Example");
  await dialog.getByLabel("Email").fill("Ada@Example.test");
  await dialog.getByRole("checkbox", { name: "Design" }).check();
  await dialog.getByRole("button", { name: "Add person" }).click();
  await expect(page.getByRole("heading", { name: "Ada Example", level: 1 })).toBeVisible();
  await expect(main).toContainText("ada@example.test");

  await main.getByRole("button", { name: "Assign devices" }).click();
  dialog = page.getByRole("dialog", { name: "Assign devices to Ada Example" });
  await dialog.getByRole("searchbox", { name: "Search devices" }).fill("spruce");
  await dialog.getByRole("checkbox", { name: /spruce/ }).check();
  await dialog.getByRole("button", { name: "Assign" }).click();
  await expect(main.getByRole("heading", { name: "Devices (1)" })).toBeVisible();
  await expect(main.getByRole("link", { name: "spruce" })).toBeVisible();

  // The device page names its person and links back.
  await page.goto(`/devices/${spruce.deviceId}`);
  await expect(main.getByRole("link", { name: "Ada Example (ada@example.test)" })).toBeVisible();

  // A group whose rule is the team picks the device up.
  await page.goto("/groups");
  await main.getByRole("button", { name: "New group" }).click();
  dialog = page.getByRole("dialog", { name: "New group" });
  await dialog.getByLabel("Name").fill("Design laptops");
  await dialog.getByRole("radio", { name: "A rule chooses them" }).check();
  await dialog.getByRole("checkbox", { name: "Design" }).check();
  await expect(dialog).toContainText("is on the team Design");
  await dialog.getByRole("button", { name: "Create group" }).click();
  await expect(main.getByRole("heading", { name: "Members (1)" })).toBeVisible();
  await expect(main.getByRole("link", { name: "spruce" })).toBeVisible();

  // Taking Ada off the team takes her device out of the group.
  await page.goto("/people/teams");
  await main.getByRole("link", { name: "Design" }).click();
  await expect(main.getByRole("link", { name: "Design laptops" })).toBeVisible();
  await expect(main.getByRole("button", { name: "Delete" })).toBeDisabled();
  await main.getByRole("checkbox", { name: "Select Ada Example" }).check();
  await main.getByRole("button", { name: "Take 1 off team" }).click();
  await expect(main.getByRole("heading", { name: "People (0)" })).toBeVisible();
  await page.goto("/groups");
  await main.getByRole("link", { name: "Design laptops" }).click();
  await expect(main.getByRole("heading", { name: "Members (0)" })).toBeVisible();
});

test("an old label for a shared device goes to a team, and a shared device is assigned from the team page", async ({ page }) => {
  await signIn(page, ADMIN, "/people");
  const main = page.getByRole("main");
  const labels = main.getByRole("table", { name: "Owner labels not linked to a person or team" });
  await expect(labels).toContainText("front desk");
  await labels.getByRole("combobox", { name: "Assign front desk to" }).selectOption({ label: "Design" });
  await labels.getByRole("button", { name: "Assign" }).click();
  await expect(page.getByText("Assigned 1 device to the team Design")).toBeVisible();
  await expect(labels).toHaveCount(0);

  await page.goto(`/devices/${larch.deviceId}`);
  await expect(main.getByRole("link", { name: "Design" })).toBeVisible();

  // On the team page the device is on the team directly, and the team's group picked it up.
  await page.goto("/people/teams");
  await main.getByRole("link", { name: "Design", exact: true }).click();
  const devices = main.getByRole("table", { name: "Devices of Design" });
  await expect(devices.getByRole("row", { name: /larch/ })).toContainText("Directly, shared");
  await expect(main.getByRole("listitem").filter({ hasText: "Design laptops" })).toContainText("1 device");

  await main.getByRole("button", { name: "Assign shared devices" }).click();
  const dialog = page.getByRole("dialog", { name: "Assign shared devices to Design" });
  await dialog.getByRole("searchbox", { name: "Search devices" }).fill("rowan");
  await dialog.getByRole("checkbox", { name: /rowan/ }).check();
  await dialog.getByRole("button", { name: "Assign to team" }).click();
  await expect(devices.getByRole("row", { name: /rowan/ })).toContainText("Directly, shared");
  await expect(main.getByRole("heading", { name: "Devices (2)" })).toBeVisible();

  await devices.getByRole("row", { name: /rowan/ }).getByRole("button", { name: "Take off team" }).click();
  await expect(main.getByRole("heading", { name: "Devices (1)" })).toBeVisible();
  await page.goto(`/devices/${rowan.deviceId}`);
  await expect(main.getByRole("link", { name: "Design" })).toHaveCount(0);
});

test("console accounts live apart from people", async ({ page }) => {
  await signIn(page, ADMIN, "/settings/people");
  await expect(page).toHaveURL(/\/settings\/access$/);
  await expect(page.getByRole("tab", { name: "Console access" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("main")).toContainText("Someone who only uses a managed device does not need one");
});
