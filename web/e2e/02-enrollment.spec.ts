import { expect, test } from "@playwright/test";
import { ADMIN, enrollFake, laptop, signIn } from "./support";

test("an administrator creates an enrollment link and its public page opens without signing in", async ({ page, browser }) => {
  await signIn(page, ADMIN, "/enrollment");
  await page.getByRole("button", { name: "New link" }).click();
  const dialog = page.getByRole("dialog", { name: "New enrollment link" });
  await dialog.getByLabel("Name").fill("Laptop rollout");
  await dialog.getByLabel(/Number of devices/).fill("5");
  await dialog.getByRole("button", { name: "Create link" }).click();

  // The new link is shown once, ready to share, with a QR code drawn in the page.
  const share = page.getByRole("dialog", { name: "Laptop rollout" });
  await expect(share.getByRole("img", { name: "QR code for the enrollment link Laptop rollout" })).toBeVisible();
  const url = await share.getByRole("code").innerText();
  expect(url).toMatch(/^http:\/\/localhost:18206\/enroll\/[0-9a-f]{32}$/);
  await share.getByRole("button", { name: "Done" }).click();

  const row = page.getByRole("listitem").filter({ hasText: "Laptop rollout" });
  await expect(row).toContainText("Working");
  await expect(row).toContainText("0 of 5 uses");

  // Someone who is not signed in opens the link on the device they want to enroll.
  const secret = url.split("/enroll/")[1];
  const visitor = await browser.newContext();
  const pub = await visitor.newPage();
  await pub.goto(`/enroll/${secret}`);
  await expect(pub.getByRole("heading", { name: "Set up this device for Example Workshop" })).toBeVisible();
  await expect(pub.getByRole("navigation", { name: "Main" })).toHaveCount(0);
  await expect(pub.getByRole("region", { name: "Install the Forest agent" }).getByRole("code")).toContainText(secret);

  // A link that is wrong or switched off says so kindly and gives nothing away.
  await pub.goto("/enroll/00000000000000000000000000000000");
  await expect(pub.getByRole("heading", { name: "This link does not work any more" })).toBeVisible();
  await visitor.close();
});

test("a device that enrolls finishes the guide and appears in the device list", async ({ page, request }) => {
  await signIn(page, ADMIN, "/setup");
  const steps = page.getByRole("list", { name: "Steps: Set up Forest" });
  await expect(steps.getByRole("status")).toContainText("Waiting for the first device");

  await enrollFake(request, laptop("cedar", 1));

  // The guide is watching: nobody presses anything.
  await expect(steps.getByRole("button", { name: "Enroll your first device Done" })).toBeVisible({ timeout: 20_000 });
  await expect(page.getByRole("main").getByText("6 of 6 steps done")).toBeVisible();

  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Devices" }).click();
  const table = page.getByRole("table", { name: "Devices" });
  const row = table.getByRole("row").filter({ hasText: "cedar" });
  await expect(row).toContainText("SER-0001");
  await expect(row).toContainText("Linux");
  await expect(row).toContainText("Online");

  await page.getByRole("searchbox", { name: "Search devices" }).fill("no-such-device");
  await expect(table.getByRole("row").filter({ hasText: "cedar" })).toHaveCount(0);
  await page.getByRole("searchbox", { name: "Search devices" }).fill("SER-0001");
  await table.getByRole("link", { name: "cedar" }).click();
  await expect(page.getByRole("heading", { name: "cedar", level: 1 })).toBeVisible();
  await expect(page.getByRole("tabpanel", { name: "Overview" })).toContainText("Forest agent");
});
