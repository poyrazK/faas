// The dashboard session and preview link stay in this headless browser.
const assert = require('node:assert/strict')
const fs = require('node:fs')

let stage = 'read fixture settings'
async function main() {
  const cfg = JSON.parse(fs.readFileSync(0, 'utf8'))
  const { chromium } = require(cfg.playwright)
  stage = 'launch Chromium'
  const browser = await chromium.launch({
    headless: true,
    ...(process.env.GREGALE_E2E_CHROMIUM ? { executablePath: process.env.GREGALE_E2E_CHROMIUM } : {}),
  })
  try {
    const context = await browser.newContext()
    await context.addCookies([{ name: '__Host-faas_sid', value: cfg.session, url: cfg.dashboard + '/', secure: true, httpOnly: true }])
    const page = await context.newPage()
    page.setDefaultTimeout(15000)

    if (cfg.mode === 'preflight') {
      stage = 'check staging dashboard sign-in'
      const response = await page.goto(cfg.dashboard + '/dashboard')
      assert.ok(response?.ok())
      assert.match(new URL(page.url()).pathname, /^\/dashboard(?:\/|$)/)
      return
    }

    if (cfg.mode === 'preview') {
      const previewOrigin = 'https://' + cfg.preview + '.' + cfg.appsDomain
      const detail = cfg.dashboard + '/dashboard/apps/' + cfg.preview + '/deployments/' + cfg.deployment
      stage = 'confirm the candidate preview requires authentication'
      const denied = await context.request.get(previewOrigin + '/ready', { maxRedirects: 0 })
      assert.ok([401, 403].includes(denied.status()))

      stage = 'create temporary browser access for the exact preview deployment'
      const view = await page.goto(detail)
      assert.ok(view?.ok())
      await page.getByRole('button', { name: 'Create browser link', exact: true }).click()
      const linkField = page.locator('#preview-browser-url')
      await linkField.waitFor({ state: 'visible' })
      const link = new URL(await linkField.inputValue())
      try {
        assert.ok(link.protocol === 'https:' && link.hostname.endsWith('.' + cfg.deployDomain))
        stage = 'open the protected deployment'
        await page.goto(link.toString())
        await page.getByRole('button', { name: 'Open preview', exact: true }).click()
        await page.waitForURL(link.origin + '/')
        stage = 'verify the FastAPI browser response and deployment header'
        const ready = await context.request.get(link.origin + '/ready', { maxRedirects: 0 })
        assert.equal(ready.status(), 200)
        assert.equal(ready.headers()['x-faas-deployment-id'], cfg.deployment)
        assert.equal((await ready.json()).version, cfg.version)
      } finally {
        const checkedStage = stage
        stage = 'revoke temporary browser access'
        const view = await page.goto(detail)
        assert.ok(view?.ok())
        await page.getByRole('button', { name: 'Revoke browser access', exact: true }).click()
        await page.getByText('Browser access revoked.', { exact: true }).waitFor({ state: 'visible' })
        stage = checkedStage
      }
      return
    }

    assert.equal(cfg.mode, 'release')
    stage = 'open the exact release in the dashboard'
    const response = await page.goto(cfg.dashboard + '/dashboard/releases/' + cfg.deployment)
    assert.ok(response?.ok())
    assert.equal(await page.locator('#deployment').inputValue(), cfg.deployment)
    const row = label => page.locator('#release-evidence').getByText(label, { exact: true }).locator('xpath=following-sibling::dd[1]')
    stage = 'read the exact production proof'
    assert.match(await row('Candidate production check').innerText(), /verified · HTTP 200 from /)
    assert.ok((await row('Candidate production check').innerText()).includes(cfg.deployment))
    stage = 'compare failed and passing job links with CLI and MCP'
    for (const [attempt, status, url] of [[1, 'failed', cfg.failedJob], [2, 'passed', cfg.passedJob]]) {
      const result = row('Smoke attempt ' + attempt)
      assert.ok((await result.innerText()).startsWith(status + ' · '))
      assert.equal(await result.getByRole('link', { name: 'Open GitHub job' }).getAttribute('href'), url)
    }
  } finally {
    await browser.close()
  }
}

main().catch(error => {
  // Playwright diagnostics can contain URLs with a preview grant fragment.
  console.error('Browser step failed: ' + stage + ' (' + error.name + ')')
  process.exitCode = 1
})
