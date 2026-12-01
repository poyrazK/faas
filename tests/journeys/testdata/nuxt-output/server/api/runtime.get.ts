import { existsSync } from "node:fs";

// Where the server runs from: the runner base's Node, and whether the app
// layer still holds /app/node_modules (it does not when only .output ships).
export default defineEventHandler(() => ({
  exec: process.execPath,
  cwd: process.cwd(),
  nodeModules: existsSync("/app/node_modules"),
}));
