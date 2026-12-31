# ADR-20261231200000 · Sandbox browsers: files in runs

- **Status:** proposed (owner decisions, 2026-12-31: a run uploads only to
  the start page's site and sites the caller names; 25/100/250 MB a run on
  Hobby/Pro/Scale; saving a page as a PDF is included)
- **Date:** 2026-12-31
- **Builds on:** ADR-20261223230500 (browser runs), ADR-20261226090000
  (recipes), ADR-20261226110000 (batches and schedules),
  ADR-20261215080439 amendments 8 and 9 (files of desktop runs),
  ADR-20261201180101 §2 (downloads), ADR-20261202083459 amendment 2 (typed
  credentials and their sites).

## Context

"Download the March invoice" and "upload this list" are common browser tasks,
and a browser run can do neither. Its browser saves downloads to
`/workspace/downloads`, which is deleted with the session when the run ends,
and its model has no tool that attaches a file. Desktop runs already store,
serve and expire the files a run leaves, and start from uploaded ones.

## Decision

### 1. Files a run leaves

- A one-call browser run (`POST /v1/browser-runs`, and a batch's or
  schedule's run) ends with the files in `/workspace/downloads`, on desktop
  runs' path: `ending`, one collect in vmmd, `files`, `files_left_out`,
  `files_error`, `files_expire_at`, and the same download route.
- vmmd picks the folder from the session's kind, never from the guest. The
  browser's unfinished downloads (`downloads/.incoming`) are not files of the
  run and are not counted as left out.
- The system prompt says that downloads reach the user, and to wait for one to
  finish before answering. Every completed download is kept: the model has no
  tool to move or delete files.
- A run on a session the caller opened keeps nothing: its files stay on the
  session, as with desktops.

### 2. Saving a page

A tool `save_page` prints the active tab to a PDF in `/workspace/downloads`,
named after the page's title. Many receipts are only a page. It counts toward
the session's `SandboxBrowserPDFsPerSessionMax`, has the `pdf` action's size
cap, and covers card details as that action does.

### 3. Files a run starts with

- The request takes `snapshot_id` and `files`, as amendment 9 has them, with
  the same checks, retention and message to the model. A name in `downloads/`
  is refused, and a snapshot's own `downloads/` is emptied before the first
  action, so an earlier run's files are not returned as this one's.
- A tool `upload` attaches files to a file input. Its `files` field is an enum
  of the run's named files, so the tool exists only when the caller named
  some. `ref` names the input; 0 means the page's only file input, which
  sites often hide behind a styled button and which then has no ref.
- What the run downloaded cannot be uploaded. That would let a page move one
  site's data to another.

### 4. Where files may go

A page can try to steer the model, so where a file goes is not the model's
choice.

- `upload_sites` lists hosts in a typed credential's syntax (`shop.example`,
  `*.shop.example`). The start page's registrable domain and its subdomains
  are always allowed, by the public suffix list, so a neighbour on a shared
  host such as `github.io` is not.
- The guest checks the site when it attaches the files, in the same command:
  both the document that holds the input and the tab's top page must be https
  and on an allowed site. A check on the control plane would act on a page
  that may have changed since.
- A refusal names the site and `upload_sites`, for the model and the trace.
- This bounds which page gets a file. What an allowed site does with it
  afterwards is up to that site, and the docs say so.

### 5. Recipes, batches and schedules

- A saved `upload` step keeps the files' names, and `files` joins the inputs a
  recipe may fill, so `invoices/{{file}}` works. A repeat that lacks a file
  its steps attach is refused before it starts, as for a missing credential.
  `upload_sites` is not saved: each run states its own.
- Every run of a batch starts with the same files. A schedule keeps its files
  until its next run (amendment 9).

### 6. Limits

| | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| `SandboxBrowserRunFilesMaxMB`, a run's kept files together | 0 | 25 | 100 | 250 |

50 files a run, 7 days, 50 named input files: desktop runs' limits. `upload`
takes at most `SandboxBrowserUploadPathsMax` files a call and
`upload_sites` at most as many hosts as a typed credential.

### 7. Views

Files a run leaves, and `save_page`, work in both views. `upload` is in both
as well: the screenshots view has no refs, so there it takes the page's only
file input, and is refused when there are several.

### 8. Rollout

`FAAS_SANDBOX_BROWSER_RUN_FILES` on apid, off by default, needs
`FAAS_SANDBOX_BROWSER_RUNS`. It goes on once agentd, outboundd, every vmmd and
the agent-base image carry this release. An older image does not know the site
check: vmmd passes the sites as a required flag, so it refuses the upload
instead of attaching the files unchecked. Off, a request with `snapshot_id`,
`files` or `upload_sites` is refused, never run without them.

## Slices

1. Files a run leaves, and `save_page`.
2. Files a run starts with, `upload` and its sites.
3. Recipes, CLI, MCP, SDK, docs and the production journey.

## Rejected alternatives

- **An output folder the model fills, as on a desktop.** A browser run has no
  terminal or save dialog, so the model could not move a file there.
- **Warning the model in the prompt about where to upload.** A prompt is
  guidance; a hostile page writes guidance too.
- **Any site the run visits.** One injected link would be enough to take the
  caller's files.
- **Returning only files the model picks.** It costs a tool and a turn, and a
  forgotten call loses the invoice.
