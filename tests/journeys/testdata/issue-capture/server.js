// The journey checks automatic issue capture (ADR-20261223211542): this app
// has no error reporting of its own, and its errors must still become issues.
const express = require("express");

const app = express();
app.get("/", (req, res) => res.json({ capture: process.env.GREGALE_ISSUE_CAPTURE || "" }));
app.get("/orders/:id", () => {
  throw new TypeError("order lookup failed");
});
app.get("/teapot", () => {
  throw Object.assign(new SyntaxError("not a server error"), { status: 418 });
});
app.get("/crash", (req, res) => {
  res.json({ crashing: true });
  setTimeout(() => {
    throw new RangeError("worker table exhausted");
  }, 200);
});
app.listen(Number(process.env.PORT) || 3000, "0.0.0.0");
