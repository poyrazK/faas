# ADR-20261208072512 · Sandbox browser sessions: PDFs and full-page screenshots

- **Status:** proposed (owner decisions, 2026-12-08: PDF output "workspace + kept URL", full page "flag on screenshot", PDF options "full Playwright set")
- **Date:** 2026-12-08
- **Amends (when accepted):**
  - ADR-20261117065818 §5 (screenshots): `full_page` captures the whole
    page, not only the viewport.
  - ADR-20261128180713 §3 (browser actions): one action kind, `pdf`.
- **Builds on:** ADR-20261117065818 §5 (an action's screenshot is kept in
  the artifact store and served for a day after its session ends),
  ADR-20261206194509 (a browser action that writes a `/workspace` file),
  ADR-20261205144118 (the session's viewport and device scale).

## Context

A browser action can keep a JPEG of the viewport (ADR-20261117065818 §5),
but not of the whole page, and there is no way to print a page to PDF.
Both are common asks of a headless browser: receipts, invoices and
reports saved as PDFs, and visual checks of a long page in one image.
Playwright has `page.pdf()` and `page.screenshot({fullPage: true})`, and
callers moving from Playwright expect both, with Playwright's options.

## Decision

### 1. Full-page screenshots

A page action that takes `screenshot: true` also takes `full_page: true`.
The screenshot is then the page's whole scrollable area, not the viewport:
the guest reads the page's content size (`Page.getLayoutMetrics`) and
captures it beyond the viewport, at one image pixel per CSS pixel as
today's screenshots are (§5 of ADR-20261117065818, ADR-20261205144118).
On a device session `start` takes the capture, on the DevTools session that
set the device's metrics: a clip captured on any other shrinks the image and
drops the metrics until the next navigation (2026-12-22).

- Each side is at most `SandboxScreenshotFullPageMaxPx` (16,384) device
  pixels, Chromium's largest capture: Chromium renders the page at the
  session's device scale before scaling the image down, so on a DPR 3
  phone preset a side is at most 5,461 CSS px. A larger page is captured
  from its top-left corner and the result says `screenshot_clipped: true`.
- The image is a JPEG within the same `SandboxScreenshotMaxBytes` as any
  screenshot. A full page that is over it at quality 70 is captured again
  at lower quality (55, then 40). One still over it is not kept, as any
  oversized screenshot is not, and the result says `screenshot_too_large:
  true`.
- It is kept, served (`screenshot_url`, `?fit`, `?crop`) and deleted
  exactly as a viewport screenshot is.
- `full_page` without `screenshot`, or on a kind that takes no screenshot
  (`mcp`, whose Playwright MCP tool has its own `fullPage` (§4), the
  capture reads, the storage state kinds, `pdf` and the desktop kinds), is
  refused.

### 2. The `pdf` action

`pdf` prints the active tab with Chromium's print-to-PDF
(`Page.printToPDF`, which is what `page.pdf()` calls) and writes the file
into the session's `/workspace`.

```json
{"kind": "pdf", "pdf": {"path": "/workspace/invoice.pdf", "format": "A4", "print_background": true,
                        "margin": {"top": "1cm", "bottom": "1cm"}}}
```

The options are Playwright's `page.pdf()` set, in snake case:

| field | meaning |
|---|---|
| `path` | where in `/workspace` to write it; `/workspace/page.pdf` when omitted |
| `format` | `Letter`, `Legal`, `Tabloid`, `Ledger`, `A0`–`A6`; `Letter` when neither it nor `width`/`height` is set |
| `width`, `height` | paper size as a CSS length (`8.5in`, `210mm`, `21cm`, `800px`, a bare number is px); win over `format` |
| `landscape` | paper orientation |
| `scale` | 0.1–2, rendering scale; 1 when omitted |
| `print_background` | print background graphics |
| `page_ranges` | such as `1-5, 8, 11-13`; every page when omitted |
| `margin` | `{top, right, bottom, left}`, each a CSS length; 0 when omitted |
| `display_header_footer` | print the header and footer templates |
| `header_template`, `footer_template` | HTML, at most `SandboxBrowserPDFTemplateMaxChars` each; Chromium fills `date`, `title`, `url`, `pageNumber` and `totalPages` classes |
| `prefer_css_page_size` | the page's CSS `@page` size wins over `format`/`width`/`height` |
| `outline` | add a document outline (bookmarks) from the headings |
| `tagged` | write a tagged (accessible) PDF |

The guest streams Chromium's output to the file (mode 0600, replacing a
file there) and refuses a PDF over `SandboxBrowserPDFMaxBytes` (25 MiB)
without leaving a partial file. The result is `{path, bytes}`.

`pdf` is a page action for counting (the session's action cap) and acts on
the active tab of the default context. It takes no `dialog` and no
screenshot. The page is printed as it is now: `pdf` does not wait for
anything; a `wait` action before it does.

### 3. A kept copy, served for a day

As with a screenshot, vmmd copies the written PDF into the artifact store
(`sandbox-pdfs/<account>/<session>/<action>.pdf`) after the action
exits 0, and the action keeps its key and size (`sandbox_actions.pdf_key`,
`pdf_bytes`). The result carries `pdf_url`,
`/v1/sandboxes/{id}/actions/{seq}/pdf`, which serves it as
`application/pdf` to the account until `SandboxBrowserPDFRetentionSec`
(a day) after the session ends, when agentd's sweep deletes it, as it
deletes screenshots. A session's workspace file is the session's to keep;
the kept copy is how an action's result can be handed on when the
workspace is gone (or, for `gregale_browser`'s sessions, never reachable).

A session runs at most `SandboxBrowserPDFsPerSessionMax` (20) `pdf`
actions, so it keeps at most 20 PDFs (500 MiB) at a time; one more is
refused as an agent limit (`code: agent_limit`, the API's 403 problem, or
the agent tool's text), before anything is printed.

A copy that could not be kept (the artifact store failing) does not fail
the action: the file is in `/workspace` and the result has no `pdf_url`.

### 4. Surfaces

- **API:** `full_page` and `pdf` on `POST /v1/sandboxes/{id}/actions`;
  `pdf_url` on the action; `GET …/actions/{seq}/pdf`.
- **CLI:** `gregale sandbox browser pdf generate ID [--output FILE]
  [--path P] [options]` prints the page and downloads the kept copy;
  `gregale sandbox browser screenshot capture ID [--full-page] [--output
  FILE]` takes a snapshot with its screenshot and downloads the JPEG.
- **SDKs:** TypeScript `session.pdf(options)` (answers the kept copy's
  bytes) and `fullPage` on `browserAction`; Python `browser_pdf(...)` and
  `browser_screenshot(full_page=True)`.
- **`gregale_browser` agent tool:** a `pdf` action and `full_page`; the
  result's `pdf_url` serves the PDF to the app's credential.
- **Hosted MCP:** `gregale_sandbox_browser_pdf`, and `full_page` on
  `gregale_sandbox_browser_screenshot`, which sets Playwright MCP's own
  `fullPage` on `browser_take_screenshot` (the one argument that tool
  takes); the image is kept within the same 1 MiB cap.

## Consequences

- A full-page screenshot is larger than a viewport one, still within the
  1 MiB cap; very long pages are clipped or not kept and the result says
  which.
- A PDF can take seconds to print; it runs within the action's timeout.
- The artifact store holds PDFs for a day after their session, at most
  25 MiB each and `SandboxBrowserPDFsPerSessionMax` (20) per session.
- One migration pair: the kind CHECK v9 with `pdf`, the `pdf_key` and
  `pdf_bytes` columns with their CHECKs, and the sweep's index.

## Alternatives

- **Return the PDF inline in the action's result.** Results are JSON and
  capped (`SandboxTaskOutputMaxBytes`); a PDF does not fit them.
- **Workspace only.** The `gregale_browser` agent tool's sessions have no
  reachable workspace, and an MCP client would need a second call to read
  the file. The owner chose a kept copy as well.
- **A separate `screenshot` action kind for full pages.** Every page
  action already takes a screenshot; a flag keeps one way to ask for one.
