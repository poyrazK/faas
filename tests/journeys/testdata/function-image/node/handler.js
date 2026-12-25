// A function whose image is declared in code (ADR-20261225170000): jq from
// the runtime's distribution, and a file a build command wrote.
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";

export const config = {
  runtime: "node24",
  image: { packages: ["jq"], run: ["printf 'built %s' \"it's here\" > /opt/journey-marker"] },
};

export default {
  async fetch() {
    const jq = execFileSync("jq", ["-rn", "1 + 2"], { encoding: "utf8" }).trim();
    return Response.json({ probe: "gregale-e2e-image", jq, marker: readFileSync("/opt/journey-marker", "utf8") });
  },
};
