// Fixture for TestTenantPlanFeatures: every path answers the plan features
// Gregale says the calling customer has. It checks nothing itself, so a
// refusal can only come from the gateway.
import http from "node:http";

http
  .createServer((req, res) => {
    res.setHeader("content-type", "application/json");
    res.end(
      JSON.stringify({
        path: new URL(req.url, "http://app").pathname,
        tenant: req.headers["x-faas-platform-tenant-id"] ?? null,
        features: req.headers["x-faas-platform-tenant-features"] ?? null,
      }),
    );
  })
  .listen(Number(process.env.PORT || 8080), "0.0.0.0");
