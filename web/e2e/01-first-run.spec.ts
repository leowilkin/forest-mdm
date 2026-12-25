import { expect, test } from "@playwright/test";
import { ADMIN, SERVER, SETUP_CODE, enrollAdmin, signIn } from "./support";

test("a new server asks for the setup code and creates the first administrator", async ({ page }) => {
  // Any address lands on the welcome page while the server has no administrator.
  await page.goto("/devices");
  await expect(page.getByRole("heading", { name: "Welcome to Forest" })).toBeVisible();

  await page.getByLabel("Setup code").fill("00000-00000-00000-00000");
  await page.getByLabel("Email").fill(ADMIN.email);
  await page.getByLabel("Password").fill(ADMIN.password);
  await page.getByRole("button", { name: "Create administrator" }).click();
  await expect(page.getByRole("alert")).toHaveText("that is not the setup code from the server log");
  await expect(page.getByLabel("Setup code")).toHaveAttribute("aria-invalid", "true");

  // Pasted carelessly: lowercase, spaces instead of dashes.
  await page.getByLabel("Setup code").fill(SETUP_CODE.toLowerCase().replaceAll("-", " "));
  await page.getByRole("button", { name: "Create administrator" }).click();

  await enrollAdmin(page);
  // Creating the administrator signs them in and starts the guide.
  await expect(page).toHaveURL(/\/setup$/);
  await expect(page.getByRole("heading", { name: "Setup", level: 1 })).toBeVisible();
  await expect(page.getByRole("main").getByText("1 of 6 steps done")).toBeVisible();
  await expect(page.getByRole("button", { name: "Create the first administrator Done" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Name your organization Next" })).toHaveAttribute("aria-expanded", "true");
});

test("the setup guide's steps are completed through the forms it renders", async ({ page }) => {
  await signIn(page, ADMIN, "/setup");
  const steps = page.getByRole("list", { name: "Steps: Set up Forest" });

  await steps.getByLabel("Organization name").fill("Example Workshop");
  await steps.getByRole("button", { name: "Save" }).click();
  await expect(steps.getByRole("button", { name: "Name your organization Done" })).toBeVisible();

  // The guide moves on by itself to the next step.
  await expect(steps.getByRole("button", { name: "Set the server address Next" })).toHaveAttribute("aria-expanded", "true");
  await steps.getByLabel("Public address").fill("not an address");
  await steps.getByRole("button", { name: "Save address" }).click();
  await expect(steps.getByRole("alert")).toBeVisible();
  await expect(steps.getByRole("button", { name: "Set the server address Next" })).toBeVisible();

  await steps.getByLabel("Public address").fill(SERVER.replace("127.0.0.1", "localhost"));
  await steps.getByRole("button", { name: "Save address" }).click();
  await expect(steps.getByRole("button", { name: "Set the server address Done" })).toBeVisible();
  // With an address, the agent channel needs nothing else, so that step is done too.
  await expect(steps.getByRole("button", { name: "Connect the platforms you manage Done" })).toBeVisible();
  await expect(page.getByRole("main").getByText("4 of 6 steps done")).toBeVisible();

  // A form with a default value: the link is created with the name the guide suggests.
  await expect(steps.getByRole("button", { name: "Create an enrollment link Next" })).toHaveAttribute("aria-expanded", "true");
  await expect(steps.getByLabel("Name")).toHaveValue("First devices");
  await steps.getByRole("button", { name: "Create link" }).click();
  await expect(steps.getByRole("button", { name: "Create an enrollment link Done" })).toBeVisible();

  // The last step waits for a device and shows the link as text and as a QR code drawn in the page.
  await expect(steps.getByRole("status")).toContainText("Waiting for the first device");
  await expect(steps.getByRole("code")).toHaveText(/^http:\/\/localhost:18206\/enroll\/[0-9a-f]{32}$/);
  await expect(steps.getByRole("img", { name: "QR code for the enrollment link First devices" })).toBeVisible();
});
