/// <reference types="vitest/config" />
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// The console talks to a Forest server on the same origin. In development Vite
// proxies the server's paths to FOREST_URL so cookies stay first-party.
const target = process.env.FOREST_URL ?? "http://127.0.0.1:18105";
const proxy = Object.fromEntries(["/api", "/agent", "/mcp"].map((p) => [p, { target, changeOrigin: false }]));

export default defineConfig({
  plugins: [react()],
  server: { host: "127.0.0.1", port: Number(process.env.FOREST_WEB_PORT ?? 5173), strictPort: true, proxy },
  preview: { proxy },
  build: { outDir: "dist", assetsDir: "assets", sourcemap: false, target: "es2022", chunkSizeWarningLimit: 700 },
  test: {
    environment: "jsdom",
    setupFiles: ["src/test/setup.ts"],
    include: ["src/**/*.test.{ts,tsx}"],
    css: false,
  },
});
