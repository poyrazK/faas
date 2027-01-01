// A web app whose script name changes with every release, as a bundler's
// hashed names do (TestOldTabProtection). version.txt is written per deploy.
const fs = require("node:fs");
const http = require("node:http");

const version = fs.readFileSync(`${__dirname}/version.txt`, "utf8").trim();

http
  .createServer((req, res) => {
    const path = req.url.split("?")[0];
    if (path === "/healthz") return res.end("ok");
    if (path === "/" || path === "/api/version") {
      res.setHeader("content-type", "application/json");
      return res.end(JSON.stringify({ version }));
    }
    if (path === `/assets/app-${version}.js`) {
      res.setHeader("content-type", "text/javascript");
      return res.end(`console.log(${JSON.stringify(version)})`);
    }
    res.statusCode = 404;
    res.end(`${version}: not found`);
  })
  .listen(process.env.PORT || 8080, "0.0.0.0");
