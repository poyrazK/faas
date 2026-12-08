const fs = require("node:fs/promises");
const { createRequire } = require("node:module");
const path = require("node:path");
const requireFromRepo = createRequire(path.resolve("package.json"));
const { chromium } = requireFromRepo("@playwright/test");

async function openWorkload(context, accessURL, deploymentID, probePath = "/") {
  const access = new URL(accessURL);
  if (typeof probePath !== "string" || !probePath.startsWith("/") || probePath.startsWith("//") ||
      /[\\#\x00-\x1f\x7f]/.test(probePath)) {
    throw new Error("Invalid deployment probe path");
  }
  const probe = new URL(probePath, access);
  if (probe.origin !== access.origin) throw new Error("Unexpected deployment probe origin");
  const token = access.hash.slice(1);
  access.hash = "";
  const redeem = await context.request.post(access.href, {
    data: { token },
    maxRedirects: 0,
    timeout: 10000,
  });
  if (redeem.status() !== 204) throw new Error("Browser access refused");

  const page = await context.newPage();
  try {
    // Pause the original response at its headers. Closing the page then drops
    // the body without following a redirect or downloading an attachment.
    const session = await context.newCDPSession(page);
    await session.send("Fetch.enable", { patterns: [{ requestStage: "Response" }] });
    const intercepted = new Promise(resolve => session.once("Fetch.requestPaused", resolve));
    const response = await Promise.race([
      intercepted,
      page.goto(probe.href, { waitUntil: "commit", timeout: 15000 }).then(() => {
        throw new Error("Browser probe did not capture a response");
      }),
    ]);
    const identities = (response.responseHeaders ?? []).filter(header => header.name.toLowerCase() === "x-faas-deployment-id");
    if (response.request.url !== probe.href || identities.length !== 1 || identities[0].value !== deploymentID) {
      throw new Error("Unexpected deployment identity");
    }
    return access.origin;
  } finally {
    await page.close();
  }
}

async function main() {
  const { accessURL, deploymentID, directory, workloads, parent, probePath } = JSON.parse(await readStdin());
  const targets = workloads || [{ access_url: accessURL, deployment_id: deploymentID, parent_app: parent, probe_path: probePath }];
  const browser = await chromium.launch({ executablePath: process.env.GREGALE_BROWSER_EXECUTABLE });
  try {
    const context = await browser.newContext();
    let baseURL;
    const observed = [];
    for (const target of targets) {
      const origin = await openWorkload(context, target.access_url, target.deployment_id, target.probe_path);
      observed.push(target.deployment_id);
      if (target.parent_app === parent) baseURL = origin;
    }
    if (!baseURL) throw new Error("Missing root workload");

    const storageState = path.join(directory, "state.json");
    await context.storageState({ path: storageState });
    const config = {
      testDir: process.cwd(),
      use: {
        baseURL,
        storageState,
        launchOptions: { executablePath: process.env.GREGALE_BROWSER_EXECUTABLE },
      },
    };
    await fs.writeFile(path.join(directory, "playwright.config.cjs"),
      "module.exports = " + JSON.stringify(config) + ";\n");
    process.stdout.write(workloads ? JSON.stringify(observed) : deploymentID);
  } finally {
    await browser.close();
  }
}

async function readStdin() {
  const chunks = [];
  for await (const chunk of process.stdin) chunks.push(chunk);
  return Buffer.concat(chunks).toString("utf8");
}

main().catch(() => {
  process.stderr.write("Could not verify the deployment in Chromium.\n");
  process.exitCode = 1;
});
