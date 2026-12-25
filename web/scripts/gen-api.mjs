// Regenerates src/api/schema.d.ts from a running Forest server's OpenAPI document.
// Usage: FOREST_URL=http://127.0.0.1:18105 pnpm gen:api
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import path from "node:path";

const base = (process.env.FOREST_URL ?? "http://127.0.0.1:18105").replace(/\/$/, "");
const out = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "src", "api", "schema.d.ts");
const bin = path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "node_modules", ".bin", "openapi-typescript");
execFileSync(bin, [`${base}/api/v1/openapi.json`, "-o", out], { stdio: "inherit" });
