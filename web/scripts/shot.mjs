// Ad-hoc screenshot helper for development: node scripts/shot.mjs <path> <name> [width] [theme]
import { chromium } from "@playwright/test";
import fs from "node:fs";
const [path = "/", name = "shot", width = "1280", theme = "light", state = ""] = process.argv.slice(2);
const base = process.env.BASE ?? "http://127.0.0.1:5173";
const browser = await chromium.launch();
const ctx = await browser.newContext({
  viewport: { width: Number(width), height: Number(width) < 600 ? 800 : 860 },
  colorScheme: theme,
  storageState: state && fs.existsSync(state) ? state : undefined,
  deviceScaleFactor: 1,
});
const page = await ctx.newPage();
page.on("console", (m) => m.type() === "error" && console.log("console error:", m.text()));
page.on("pageerror", (e) => console.log("page error:", e.message));
await page.goto(base + path, { waitUntil: "networkidle" });
await page.waitForTimeout(400);
fs.mkdirSync("screenshots/dev", { recursive: true });
await page.screenshot({ path: `screenshots/dev/${name}.png`, fullPage: true });
await browser.close();
