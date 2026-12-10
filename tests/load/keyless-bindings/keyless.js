// ADR-20261210085843: keyless bucket binding load run. Drives the keyless
// journey app (tests/journeys/testdata/keyless-bucket): every /roundtrip
// builds a fresh AWS SDK client, which asks the guest's loopback endpoint
// for credentials and signs a PUT and a GET. guest-init serves its cached
// workload credential (it asks apid at most every ~25 minutes per instance),
// so the load lands on the loopback endpoint and on the S3 gateway, which
// re-checks the workload credential on every request; run.sh restarts the
// app first so each instance's first fetch reaches apid.
//
// Env: APP_URL (https://<app host>), RATE (requests/s), DURATION (e.g. 5m),
// VUS (pre-allocated virtual users).
import http from "k6/http";
import { check } from "k6";
import { Counter } from "k6/metrics";

const rate = Number(__ENV.RATE || 20);
const notKeyless = new Counter("keyless_wrong_credential");

export const options = {
  scenarios: {
    roundtrip: {
      executor: "constant-arrival-rate",
      rate,
      timeUnit: "1s",
      duration: __ENV.DURATION || "5m",
      preAllocatedVUs: Number(__ENV.VUS || 50),
      maxVUs: Number(__ENV.VUS || 50) * 4,
    },
  },
  thresholds: {
    // The gate: no failed round trip and no credential that is not a
    // workload credential.
    http_req_failed: ["rate==0"],
    keyless_wrong_credential: ["count==0"],
    "http_req_duration{name:roundtrip}": ["p(95)<1500"],
  },
};

export default function () {
  const key = `load/keyless/${__VU}-${__ITER}.txt`;
  const res = http.get(`${__ENV.APP_URL}/roundtrip?key=${encodeURIComponent(key)}&body=${__ITER}`, {
    tags: { name: "roundtrip" },
    timeout: "30s",
  });
  const ok = check(res, {
    "status 200": (r) => r.status === 200,
    "body read back": (r) => r.status === 200 && r.json("body") === String(__ITER),
  });
  if (ok && res.json("access_key_prefix") !== "GRGW") notKeyless.add(1);
}
