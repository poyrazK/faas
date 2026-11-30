// The journey checks the dependency trace (ADR-20261130205742): the app
// ships the dependency its server loads (ms) and not the one it never loads
// (typescript, about 23 MB), unless gregale.yaml sets
// `trace_dependencies: false`.
const fs = require("node:fs");
const http = require("node:http");
const ms = require("ms");

http
  .createServer((req, res) => {
    res.setHeader("content-type", "application/json");
    if (req.url === "/healthz") return res.end(JSON.stringify({ ok: true }));
    res.end(
      JSON.stringify({
        exec: process.execPath,
        dep: ms("2 days"),
        typescript: fs.existsSync("/app/node_modules/typescript/package.json"),
        app: fs.existsSync("/app/notes/kept.txt"),
      }),
    );
  })
  .listen(Number(process.env.PORT) || 3000, "0.0.0.0");
