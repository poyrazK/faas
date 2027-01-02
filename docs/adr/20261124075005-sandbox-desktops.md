# ADR-20261124075005 · Sandbox desktops: a computer-use API and a live view

- **Status:** proposed (owner decisions, 2026-12-11: help requests and typed secrets bound to sites, with TOTP, amendment 27; 2026-11-24: scope "Agent API + live view", desktop "Xfce", stream "noVNC over x11vnc", plans "Pro and Scale"; then RAM minimum 1536 MB, a platform desktop drive shared by every account, and warm desktop snapshots captured prewarmed and stopped; 2026-11-29: the desktop is a shared base like the Ubuntu computer, replacing the image drive, amendment 2; 2026-12-01: warm desktops drop the guest's page cache and turn on, amendment 5; 2026-12-03: desktops record like browser sessions, amendment 7; clipboard sync and file drop in the live view, amendment 8; the accessibility tree with full element actions, amendment 9; desktop profiles keep home between sessions, amendment 10; 2026-12-04: the MCP desktop tools answer with the tree by default, and triple_click, amendment 11; 2026-12-05: desktop actions go out at once and launch waits for its window, amendment 12; the tree on request again after the repeated eval, amendment 13; act settles when the screen is quiet, amendment 14; the MCP act tool in one guest command and no wait for a screenshot alone, amendment 15; 2026-12-06: pointer actions end early, a faster act and scaled MCP screenshots, amendment 16)
- **Date:** 2026-11-24
- **Amends:** ADR-20261027090013 §1 (a fourth platform preset, `desktop`), §7 (new limits), §12 (an E2B Desktop shim).
- **Builds on:** ADR-20261027090013 step 14 (preset `code-interpreter` boots a platform image), ADR-20261027090013 templates (start and ready commands), ADR-20261116182615 (browser sessions, private DevTools port), ADR-20261122132055 (persistent sessions, pause, fork), ADR-003 (untrusted code runs only in microVMs).

## Context

Computer-use agents (Claude computer use, OpenAI CUA, browser-use and others) drive a whole desktop: they take a screenshot, decide, and click, type or scroll at pixel coordinates. E2B Desktop, Daytona and Scrapybara sell this as a sandbox with a desktop, an API for those actions, and a stream a person can watch and take over. Gregale sessions today have a headless browser (CDP, ADR-20261116182615) but no screen.

A desktop is just more programs in the guest: an X server, a window manager, a VNC server and the apps. The VM boundary, the jail, egress policy, freeze, pause, fork and billing work unchanged. The cost is memory: Xvfb, Xfce and x11vnc idle near 300 MB, and with Chromium open a desktop sits near 1 GB. That is why the preset needs at least 1.5 GB and is on Pro and Scale only.

## Decision

### 1. Preset `desktop`

- `POST /v1/sandboxes` with `preset: "desktop"` creates an image session that boots the platform desktop drive (§3a), not a per-account copy of the image. `FAAS_SANDBOX_DESKTOP_IMAGE` is the image's digest-pinned reference, which the operator sets for apid and for the agent pool's imaged. Unset, the preset is `sandbox_unsupported`; a reference without a digest keeps apid from starting.
  - The preset takes no `image`, `template`, `pull`, `registry_auth` or `browser`. The desktop image has Chromium; the `browser` flag is for the headless agent-base browser.
  - It works with `kind: "persistent"` (pause, resume, fork keep the open windows) and with every network mode. A desktop without `web` network can still be driven; its browser just cannot reach the internet.
- `resolution: "WIDTHxHEIGHT"` sets the screen. The default is `SandboxDesktopDefaultResolution` (1024x768: computer-use models are trained on and scale screenshots to about this size). Width is 640–`SandboxDesktopWidthMax` (1920), height 480–`SandboxDesktopHeightMax` (1080). It is refused on any other preset.
- RAM defaults to `SandboxDesktopDefaultRAMMB` (2048) and may not go below `SandboxDesktopRAMMBMin` (1536). An ephemeral session gets the plan's `AgentRunVCPUMax` vCPUs (2 on Pro and Scale); a persistent one may ask for more.
- **Plans:** `SandboxDesktopEnabled` is false on Free and Hobby. A create there is a limit error.

### 2. The session row and who starts the desktop

- `sandbox_sessions.desktop_resolution` (text, `NULL` for any other session, `CHECK` on the `WxH` form) records a desktop session and its screen. `sandbox_sessions.desktop_image_key` (text, `NULL` for any other session, `CHECK` on the platform key's form) records the drive it boots, and `image_ref` the image's reference, for the session's view. A desktop session has no image-run job: it is claimable at once, it never fails as `image_unavailable`, and the claim's image key is the platform key. A fork copies both columns. The migration is expand-only.
- agentd turns it into the session's start and ready commands, as a template's are: `gregale-desktop start --resolution WxH` and `gregale-desktop wait`, ready within `SandboxDesktopReadyTimeoutSec` (45 s). The commands are agentd's constants; the only caller input is the resolution, which apid validated and the column's `CHECK` holds to digits. They travel as the existing `start_cmd` and `ready_cmd` fields, so schedd and vmmd do not change and an older schedd or vmmd starts a desktop correctly.
- A cold boot runs them from the staged manifest. A restore from a warm snapshot runs them by `template_start`. A resume of a pause capture runs none of them: the desktop was running when it was captured.

### 3. The desktop image

- `images/sandbox-desktop.Dockerfile`, Debian slim, published by digest like the code-interpreter image. It carries:
  - Xvfb (the screen, 24-bit), Xfce (panel, window manager, file manager, terminal), D-Bus.
  - x11vnc and noVNC with websockify.
  - xdotool (input), wmctrl (windows), xclip, ImageMagick (JPEG screenshots). PNG screenshots are read from the X server by `gregale-desktop` itself (§4).
  - Chromium, fonts (DejaVu, Liberation, Noto, emoji).
  - `gregale-desktop`, the one command the platform and agents use (§4).
- Everything runs as the session's user, uid 1000. Nothing in the image is setuid. The X display is `:0`. guest-init gives commands its own environment, not the image's, so `gregale-desktop` always targets `:0`, `/etc/profile.d` sets `DISPLAY=:0` for login shells and terminals, and the SDKs pass `DISPLAY=:0` with the commands they run. A customer's own command passes it the same way.

### 3a. One platform drive for every account

Image sessions boot a per-account copy of their image: the account's image-run job pulls it and imaged materializes it under `jobs/<job>`. For the desktop that cost each account's first desktop a 1.67 GB pull, took one of the account's `ImageRunCachedImages`, and failed on Pro, whose full-rootfs cap (`MaxFullRootfsLayerBytes`, 1 GB) is below the desktop's 1.2 GB root. And since a warm snapshot restores only onto the exact drive it was captured with, no snapshot could serve two accounts.

- The agent pool's imaged stages the desktop image once per release of the image, as it stages the agent base: when `FAAS_SANDBOX_DESKTOP_IMAGE` is set, it pulls the image by digest and publishes it as a full-rootfs drive at `base/sandbox-desktop-<manifest digest>.ext4` (`storagekey.SandboxDesktopImage`), unless that key is already in the shared store. It builds the drive with Scale's full-rootfs cap: the image is the platform's, not a customer's. The key names the image's content, so a new image gets a new key and the old one is never overwritten.
- apid derives the same key from the same reference and records it on the session (§2). vmmd boots a session's image drive only if it is a job image, a template build or a platform desktop drive.
- Every account's desktop boots the same read-only drive, as every preset session boots the agent base. It holds only the platform's image.
- Rollout order: the image reference goes on the agent pool's imaged first, then on apid once the drive is staged. A desktop that starts before its drive is in the shared store fails to wake and is retried as any failed wake is.

### 3b. Warm desktop snapshots

A desktop restores from a warm snapshot captured as the browser shape's is (ADR-20261116182615 §2): prewarmed, then stopped.

- schedd keeps one desktop slot per node and machine shape (vCPUs, RAM, network mode), shared by every account. Its keys are in the `sandbox-desktop` namespace, which vmmd restores only into a session that boots a platform desktop drive. As for every warm snapshot, the capture follows a shape's first clean cold boot on the node, and the restore needs the exact drive the capture holds.
- The capture boots the session machine with no session data, waits for guest-init, and runs `gregale-desktop prewarm` as the session's user. Prewarm starts the desktop at the default resolution, waits until it is ready, starts and closes Chromium once, then stops every desktop process and removes the X server's socket, lock and logs. The VM is captured after that. It holds no running desktop process, only the kernel's page cache of the files those processes read, so every process of a restored desktop starts after the restore reseeds the kernel's RNG and steps the clock (ADR-171, invariant 5), exactly as on a cold boot.
- A restored desktop runs its start and ready commands by `template_start`, so one capture serves every resolution.
- Rejected: capturing the running desktop at the default resolution. It would restore ready in well under a second, but Xvfb, x11vnc, websockify and Xfce would share pre-capture memory and userspace random state across every account's sessions, which ADR-171 does not allow (owner decision, 2026-11-24).

### 4. The agent API: `gregale-desktop`

- Agents act with the ordinary exec operation and an argv array, never shell text:

  | command | does |
  |---|---|
  | `screenshot [--format png\|jpeg] [--quality N]` | writes the screen to stdout (PNG by default) |
  | `click X Y [--button left\|right\|middle] [--double]` | moves to (X, Y) and clicks |
  | `move X Y` | moves the pointer |
  | `down` / `up [--button B]` | presses or releases a button |
  | `drag X1 Y1 X2 Y2` | presses at the first point, moves, releases at the second |
  | `scroll up\|down\|left\|right [AMOUNT]` | scrolls AMOUNT notches (default 1) at the pointer |
  | `type -- TEXT` | types TEXT into the focused window |
  | `key KEYS...` | presses a key or a chord (`ctrl+c`, `Return`) |
  | `cursor` | prints the pointer position as `X Y` |
  | `size` | prints the screen size as `WIDTHxHEIGHT` |
  | `launch APP [-- ARGS...]` | starts an application in the background (`chromium`, `xfce4-terminal`, `mousepad`, or any program) |
  | `open TARGET` | opens a file or URL with its default application |
  | `windows [--app APP]` | lists windows: id, title |
  | `window` | prints the focused window's id and title |
  | `start --resolution WxH` / `wait` | the session's start and ready commands (§2) |

- Coordinates must be inside the screen, keys must be xdotool key names, and `type` text is at most `SandboxDesktopTypeMaxChars` (8192); anything else exits 2 with a message. `type` text goes to xdotool as one argv entry after `--`.
- There is no new route and no new wire message. The SDKs (§6) wrap these commands.
- `screenshot` reads the root window with one X11 `GetImage` over the X server's unix socket and encodes the PNG with zlib level 1, in the standard library. It falls back to ImageMagick's `import` when the screen's pixels are not 32-bit xRGB. A click is a press and a release 20 ms apart; xdotool's `click` holds the button for 100 ms. `move` and `click` do not use xdotool's `mousemove --sync`, which never returns when the pointer is already where it is sent.

### 5. The live view

- The session exposes two private preview ports when previews are on, as a browser session exposes 9222:
  - **6080, interactive:** noVNC against an x11vnc that takes input. A person can watch and take over.
  - **6081, view only:** noVNC against a second x11vnc started with `-viewonly`. The server drops input, so the link is safe to share with someone who should only watch.
- Access is the private preview token (`?gregale_preview_token=` once in a browser, then the cookie). x11vnc has no password: the token is the gate, and the VNC servers listen only inside the guest. A token is per port, so a viewer given the 6081 token cannot use 6080.
- The two ports count against `SandboxExposedPortsMax`; with fewer than two free, the create is a limit error naming it.
- The stream is VNC: it sends only changed tiles, so an idle desktop costs almost nothing, and the session still freezes when no call and no viewer is active. An open view is an open preview connection, which keeps the session from freezing as any open preview connection does; closing the tab lets it freeze.

### 6. SDKs

- `@gregale/sandbox-e2b` and `gregale-sandbox-e2b` gain a `Desktop` class shaped like E2B Desktop's `Sandbox`: `create({resolution})`, `screenshot()`, `leftClick`, `rightClick`, `middleClick`, `doubleClick`, `moveMouse`, `press`/`release`, `drag`, `scroll`, `write`, `press(keys)`, `getCursorPosition`, `getScreenSize`, `launch`, `open`, `getApplicationWindows`, `getCurrentWindowId`, `getWindowTitle`, `wait`, and `stream.start()`, `stream.getUrl({viewOnly})`, `stream.stop()`. `stream.start` exposes nothing new: the ports already exist. `getUrl` returns the noVNC page on 6080 or 6081 with the port's preview token.
- Everything goes through `commands.run` with an argv, so the shim adds no transport.

### 7. Billing and capacity

- A desktop is billed as any sandbox session: RAM + 8 MB per running second (§4.7). Frozen and paused desktops cost what any frozen or paused session costs.
- Invariant 2 is unchanged: the session admits at its RAM like any other.
- A desktop's snapshots are larger than a headless session's (its touched memory is 0.6–1.2 GB). Warm snapshots of the desktop image and pause captures are sandbox snapshots, kept apart from the apps' `snapshot_fleet_avg_mb`.

### Measured (2026-11-24, `TestMetalSandboxDesktop`)

On the m7i-flex test host (nested KVM, Firecracker 1.10, 2 vCPU, 2048 MB, 1280x800, network `none`):

| What | Result |
|---|---|
| Cold boot to ready (start and ready commands) | 5.3 s (8.1–9.2 s through `xfce4-session`) |
| VM resident memory, idle desktop | 497 MB (689 MB through `xfce4-session`) |
| VM resident memory, Chromium and Mousepad open | 923 MB (1,400 MB through `xfce4-session`) |
| `move` + `cursor` round trip through exec | 95–182 ms |
| Capture of the running desktop | 7.3–8.7 s; memory file 2,048 MB (the guest's size, sparse) |
| Restore of the capture to a working desktop (windows kept) | 2.3–2.6 s |
| VM resident memory after the restore | 465 MB |

Capture and restore are from runs with the work directory on the host's second EBS volume (`/srv/fc`, XFS with reflink, 165 MB/s measured writes); on its EBS root disk they took 31 s and 6 s. Neither is local NVMe, so disk-bound phases run several times faster on a production node.

The warm desktop snapshot (§3b), with the work directory on the EBS root disk (`/srv/fc` was full) and a 4 GB test drive holding the 1.2 GB root:

| What | Result |
|---|---|
| Prewarm in Docker (desktop up, Chromium opened and closed, all stopped) | 2.3 s; a start after it is ready in 0.5 s |
| Warm capture: cold boot, prewarm, snapshot | 42–50 s, of which staging the writable drive copy 9.6 s and publishing the drive with the snapshot 19 s |
| Warm restore to a ready desktop at a new resolution | 10.4–10.7 s, of which the host's restore 9.2 s and the guest's resume hook 0.1 s |
| First Chromium window after the warm restore | 1.2–1.3 s |
| VM resident memory after the warm restore | 412–421 MB |

On that disk the warm restore is slower than the 5.1 s cold boot: the host copies the drive the capture couples (a capture keeps the drive it was taken with, since the guest's page cache describes it). Rerun with the work directory on `/srv/fc`:

| What | EBS root | `/srv/fc` |
|---|---|---|
| Cold boot to ready | 5.1 s | 4.1 s |
| Warm capture | 42–50 s | 33 s (publishing the drive 19 s) |
| Host restore of the warm snapshot | 9.2 s | 0.4 s |
| Warm restore to a ready desktop | 10.4–10.7 s | 4.5 s |
| VM resident memory after the warm restore | 412–421 MB | 1,183 MB |

On `/srv/fc` the warm desktop is no faster than a cold boot. The host restore is fast; the remaining 4 s is the guest starting the desktop after it (0.5 s in Docker after a prewarm). The page cache the prewarm leaves in the snapshot does not save the reads, because a restored guest faults those pages in from the memory file at about the cost of reading them from the drive, and it then holds them, hence the higher resident memory. So warm desktop snapshots stay off (`FAAS_SCHEDD_SANDBOX_SNAPSHOTS` is not set where desktops run) until something changes this (amendment 5 does). Prefetching the snapshot's memory or a read-only drive (see Not yet) are candidates; capturing the running desktop is not (§3b).

The image is 1.75 GB (1.2 GB unpacked root). In Docker on the same host the desktop is ready in 0.9–1.6 s.

`gregale-desktop start` runs Xfce's parts (xfsettingsd, xfwm4, xfdesktop, xfce4-panel) at once under one D-Bus session instead of through `xfce4-session`. A boot breakdown in the metal test showed `xfce4-session` starting them one by one, with the panel appearing 5.5 s after Xvfb on a cold guest. It also started the session's autostart extras, which cost about 190 MB idle. With the direct start the guest is ready about 2 s after boot, and the rest of the cold boot is Firecracker bringing the VM up and reading the image drive. `wait` requires xfdesktop's and the panel's windows to be mapped, since with everything starting at once a window can exist before it is on screen. A desktop should still resume from a pause capture or warm snapshot where it can. 2048 MB stays the default: it leaves room for a second browser or a heavier page. The minimum is 1536 MB (2048 MB until these measurements): Chromium's 923 MB leaves about 600 MB of headroom, and since a session is billed on its RAM, a desktop at the minimum costs a quarter less.

### Limits (`pkg/api/limits.go`)

| Limit | Free | Hobby | Pro | Scale |
|---|---:|---:|---:|---:|
| `SandboxDesktopEnabled` | no | no | yes | yes |
| `SandboxDesktopRAMMBMin` | 1536 | 1536 | 1536 | 1536 |
| `SandboxDesktopDefaultRAMMB` | 2048 | 2048 | 2048 | 2048 |
| `SandboxDesktopDefaultResolution` | 1024x768 | | | |
| `SandboxDesktopWidthMax` × `SandboxDesktopHeightMax` | 1920 × 1080 | | | |
| `SandboxDesktopReadyTimeoutSec` | 45 | | | |
| `SandboxDesktopTypeMaxChars` | 8192 | | | |

## Rollout

1. This ADR, the limits, the migration, apid's preset and agentd's commands. Dark until `FAAS_SANDBOX_DESKTOP_IMAGE` is set.
2. The image and `gregale-desktop`, with unit tests of the argument checks and an image smoke test in CI that starts the desktop under Xvfb and takes a screenshot.
3. The SDK `Desktop` classes, docs (`docs/sandbox-migration.md`, a desktop guide).
4. A metal check on a native KVM host: cold boot to ready, warm restore to ready, a click and a type round trip, a screenshot, pause and resume with a window open, and the RSS and snapshot sizes. The numbers go into this ADR before the operator sets the image on prod.
5. The platform drive (§3a) and warm desktop snapshots (§3b): imaged's staging, the session column, vmmd's allow-list and namespace, schedd's shared slot and the prewarm. Warm snapshots stay behind `FAAS_SCHEDD_SANDBOX_SNAPSHOTS`, as for every session.

## Rejected alternatives

- **KasmVNC, Selkies or WebRTC streaming.** Lower latency and better video, but each is a larger server in the guest, and WebRTC needs TURN through the egress gateway. noVNC is enough to watch and take over; computer-use agents read screenshots, not the stream.
- **A desktop flag on any image.** Customers' images would need X, a window manager and VNC at fixed paths. A platform image is one tested thing; customers who need their own packages install them in the session or build a template from the desktop image later.
- **New action routes and wire frames, like `gregale_browser`.** SDK users already hold a session and run commands; an argv command adds no surface and works through every existing path (exec, pause, fork). A stateless-agent tool on top can come later and reuse `gregale-desktop`.
- **A VNC password.** The preview token already authenticates every request and is per port; a second secret adds nothing.
- **GNOME or KDE.** Each idles at 600 MB or more and starts slower; Xfce does what an agent needs.

### Capture size (2026-11-25, Firecracker 1.17, kernel 6.18, free page reporting, `/srv/fc`)

A fork or pause capture of a running desktop with Chromium open takes 6.6–7.4 s. Of that, 5.7–6.4 s is writing out the 864 MB of non-zero memory out of the guest's 2,048 MB (anonymous 326 MB, page cache 480 MB); the private drive changes by 2–5 MB and publishes in milliseconds. The write runs at the volume's 165 MB/s, so on a production node's NVMe it should take well under 2 s. Two ways to shrink it were measured and dropped:

- Dropping the guest's page cache before the capture removed 15 MB (2%): the guest's free page reporting hands back only large contiguous free blocks, so most freed pages stay in the memory file. The restored desktop then had to read its files again (2.8 s to a working screen, against 2.2 s).
- Drive deltas (`FAAS_STORAGE_DRIVE_DELTA`, ADR-20261115213230) do not change a fork capture, whose drive is tiny; they halve a warm capture's drive publish (18.9 s to 9.4 s). The test found a defect with a local parent store: the cache handed the parent's delta file out as the drive, and the restored desktop never became ready. Fixed in `pkg/storage` (the parent's file is never used when it holds a delta); production's remote store was not affected.

## Not yet

- A warm desktop restore that does not copy the drive: boot the platform drive read-only with the session's writes in an overlay on a per-session layer, so a capture couples only that small layer. That changes the image session's drive layout and needs its own decision. Until warm restores beat the cold boot on the reference node, `FAAS_SCHEDD_SANDBOX_SNAPSHOTS` stays off where desktops run; on the test host's `/srv/fc` they tie it (4.5 s against 4.1 s).

- Audio.
- Several displays per session, GPU rendering.

(Clipboard sync and file drop came in amendment 8, `gregale_desktop` in amendment 4, and session recording in amendment 7.)

## Amendment 1 (2026-11-29): landing on main beside the shared Ubuntu base

The desktop was built on a branch that predates ADR-20261128180407 amendment 2. Landing it on main:

1. **Placement.** The platform desktop drive is a `base/` key, which is node-local (the default local storage prefixes), so it exists only on the agent-pool nodes whose imaged has `FAAS_SANDBOX_DESKTOP_IMAGE`. schedd places a desktop session, its resume and its warm capture only on `FAAS_SCHEDD_SANDBOX_BASE_NODES`, the nodes that stage the platform sandbox drives; with none listed it refuses a desktop as invalid, as it does a base session.
2. **Staging retries.** imaged stages the desktop drive in the background; a failed stage is now retried with backoff (30 s doubling to 10 min) until it succeeds, instead of waiting for an imaged restart.
3. **Migration.** `sandbox_sessions.desktop_resolution` and `desktop_image_key` land as `20261202085353100_sandbox_sessions_desktop.sql`, re-versioned after main's migrations.
4. **Not yet:** schedd's operator prewarm (`FAAS_SCHEDD_SANDBOX_PREWARM`) does not list the desktop: its drive key names the image digest, which schedd does not know. The first desktop on each node still cold-boots (5.3 s measured) and fills the shared slot. A later step can name the desktop drive to schedd and prewarm it.

Rollout adds one step: list the desktop-staging nodes in `FAAS_SCHEDD_SANDBOX_BASE_NODES` before setting `FAAS_SANDBOX_DESKTOP_IMAGE` on apid.

## Amendment 2 (2026-11-29): the desktop is a shared base

Owner decisions, 2026-11-29: replace the image drive, and stage the desktop like the Ubuntu computer (ADR-20261128180407 amendment 2). Everything is still dark, so nothing migrates. This supersedes §3a, the image-session parts of §1, §2 and §3b, and amendment 1's items 1, 3 and 4.

1. **A preset session on a platform base.** Preset `desktop` is a preset session with base `desktop`: drive0 is the desktop image staged as a base (guest-init as PID 1), drive1 the platform sandbox layer, joined by guest-init's overlay as for every preset session. apid admits it when `FAAS_SANDBOX_DESKTOP_BASE=1`; otherwise it is `sandbox_unsupported`. The session records preset `desktop`, no `image_ref` and no image key. `FAAS_SANDBOX_DESKTOP_IMAGE`, `sandbox_sessions.desktop_image_key`, `storagekey.SandboxDesktopImage`, the `sandbox-desktop` snapshot namespace and vmmd's allow-list entry for the drive are gone.
2. **Staging.** An agent-pool imaged stages `FAAS_SANDBOX_DESKTOP_BASE_REF` (digest-pinned) through the base path at `base/runner-sandbox-desktop-amd64.ext4`, with the scan sidecar vmmd's admission gate reads, beside the agent and Ubuntu bases. Staging is optional and retried with backoff (30 s doubling to 10 min), as for the Ubuntu base. A new image is staged as every runtime base's is, and a warm capture of the previous one falls back to a cold boot (ADR-005).
3. **Placement and slots.** schedd enables the base with `FAAS_SCHEDD_SANDBOX_BASES=desktop` and places desktops only on `FAAS_SCHEDD_SANDBOX_BASE_NODES`, like any base session. The warm snapshot is the base's preset slot (shared `sandbox-preset` namespace, keyed by base and machine shape), and the operator prewarm can name it: `desktop:2048:2:web`.
4. **Commands.** The platform sandbox layer carries no manifest, so the desktop's start and ready commands (§2) cannot ride in `sandbox.json`. The desktop base is the one base whose sessions carry `start_cmd` and `ready_cmd` without an image: schedd and vmmd refuse them on any other base, and vmmd runs them by `template_start` after the cold boot or a warm restore, as it runs the browser's. A resumed pause capture runs none, as before. A capture of the desktop base runs `gregale-desktop prewarm` (§3b), keyed on the base instead of the drive.
5. **Why.** A shared read-only base is the two-drive layout the platform depends on: one copy of the 1.2 GB desktop on each node, and a session layer that holds only the session's writes. A warm capture then couples only that small layer, which is amendment 1's "Not yet" (a restore that does not copy the drive). It also lets schedd prewarm the desktop, since its key no longer names a digest.

Rollout: set `FAAS_SANDBOX_DESKTOP_BASE_REF` on the agent pool's imaged, add `desktop` to `FAAS_SCHEDD_SANDBOX_BASES` (the staging nodes are already in `FAAS_SCHEDD_SANDBOX_BASE_NODES`), then set `FAAS_SANDBOX_DESKTOP_BASE=1` on apid once imaged, schedd, agentd and vmmd run the release. The metal check (rollout step 4) runs on the base layout with `FAAS_TEST_SANDBOX_DESKTOP_BASE`, a staged drive0.

Measured 2026-11-30 on the EC2 nested-KVM test host (Firecracker 1.10, 2 vCPU, 2048 MB, gp3 volume at 125 MB/s): cold boot to a ready desktop 6–7.7 s; screenshot, click and cursor round trips 60–120 ms; VM resident about 700 MB idle and 1.1 GB with Chromium open. Fork capture 16.5 s (almost all the 2 GB memory write at the volume's rate), restore to a working desktop 3.1 s. Warm capture (boot, prewarm, snapshot) 21.4 s, warm restore to a ready desktop 1.8 s at another resolution, Chromium window 1.5 s later, 364 MB resident. These captures first exposed a vmmd defect: every Firecracker API call had a 10 s client timeout and every failure was retried up to 100 times, so a `/snapshot/create` that took longer was sent again and Firecracker rewrote the memory file until the 17-minute budget ran out. Only a failed dial is retried now, the client opens a new connection for every request (so a pooled connection Firecracker closed cannot fail a call past the dial), and the snapshot calls wait up to 10 minutes.

## Amendment 3 (2026-11-30): desktop tools over MCP

Computer-use agents that connect over MCP can drive a desktop without the SDK. Two tools join the opt-in `sandbox` toolset of the management MCP server (ADR-20261128213000), with its account-wide consent, `agents` capability gate and server-held session token:

1. **`gregale_screenshot_sandbox_desktop`** (read-only) answers with the screen as MCP image content (JPEG at quality 75 by default, or PNG) after a JSON result that gives its size, and on request the open windows and the focused one. It runs only gregale-desktop's screenshot and window list, which change nothing in the session, so read-only connections get it as they get `gregale_read_sandbox_file`; like every data-plane call, including those reads, it counts as session activity and keeps the session from closing idle.
2. **`gregale_act_sandbox_desktop`** runs one mouse or keyboard action (click kinds, move, drag, button down and up, scroll at a point, type, key chords, launch, open), waits `settle_ms` (500 by default) and answers with the screen after it, so a computer-use step is one call. `screenshot: false` skips the image.
3. **No new path.** Both run `gregale-desktop` through the session's foreground exec with an argv and `DISPLAY=:0`, as the SDKs do (§4), so they need no new data-plane operation, store or limit. The tool checks arguments first (coordinates within the largest screen, at most 4,096 characters typed per call so a call fits gregale-desktop's 8 ms a key inside a 50 s exec, key names as chords, program names); gregale-desktop checks the session's own screen. Its usage refusals answer `invalid_argument` with its message, a session without gregale-desktop answers `sandbox_not_desktop`, and other failures answer `desktop_failed`.
4. **Untrusted screen.** Screen content is data, as command output is: the tool descriptions say so.

Stateless agents (ADR-20261117065818) get the same through `gregale_desktop`, amendment 4: their tools run as agentd actions over the session's stream rather than data-plane calls.

## Amendment 4 (2026-11-30): gregale_desktop for stateless agents

Stateless agents (ADR-20261030125501) get the computer-use loop as a platform tool, `gregale_desktop`, next to `gregale_browser` (ADR-20261117065818). Amendment 3 gives MCP clients the same through data-plane exec; an agent thread holds no session token, so this tool rides the browser's action path instead.

1. **The tool.** `open` (optional `resolution`) admits a desktop session for the calling thread: preset `desktop`, network `web`, the browser sessions' idle close (`SandboxBrowserIdleCloseSec`) and the plan's sandbox lifetime (`SandboxMaxLifetimeSec`, as for browser sessions since ADR-20261201180101), no preview ports, on Pro and Scale (`SandboxDesktopEnabled`). Its first action is a screenshot once the desktop is ready. The other actions name the session, which must be the thread's own and live: `screenshot`, `click`, `double_click`, `right_click`, `middle_click`, `move`, `drag`, `mouse_down`, `mouse_up`, `scroll` (optionally at a point), `type`, `key`, `launch`, `open_target` and `windows`; `close` ends it. A session runs at most `SandboxBrowserActionsMax` actions. apid lists the tool only while desktops are on (`FAAS_SANDBOX_DESKTOP_BASE=1`).
2. **Rows.** Each action is a `sandbox_actions` row of a `desktop_` kind (`desktop_screenshot`, `desktop_click`, `desktop_move`, `desktop_drag`, `desktop_mouse_down`, `desktop_mouse_up`, `desktop_scroll`, `desktop_type`, `desktop_key`, `desktop_launch`, `desktop_open`, `desktop_windows`); the click kinds share `desktop_click` with a button and a double flag. Its fields are new keys of the args JSON. The kind CHECK grows by expand (`kind_v3` added NOT VALID, validated, `kind_v2` dropped). The HTTP actions API (ADR-20261128180713 §3) still takes only browser sessions, so it refuses a desktop.
3. **Path.** agentd sends a desktop session's actions like a browser's once vmmd announces actions; the action frame carries a nested `desktop` message (point, drag end, button, double, amount, keys, app and args, target, settle wait), relayed by schedd. vmmd takes desktop kinds only on the desktop base and browser kinds only on a browser, and builds one `gregale-desktop act --settle-ms N --screenshot <path> -- <command>` from the validated fields, every value a single argv entry. `act` runs the command, waits, and writes the screen as a quality-70 JPEG to the path vmmd keeps a browser screenshot at, which vmmd stores as it does a browser's (§5 of ADR-20261117065818: same key, size cap, 24 h retention after the session ends). `scroll` takes `--at X Y` so a scroll at a point is still one command.
4. **Results.** The tool result is `{session_id, action, seq, output?, screenshot_url?, screenshot_error?, error?, result_url}`; `output` is the command's text (the window list). The model needs the image itself, and a tool result is text, so the harness fetches `screenshot_url` with the app's credential, as for `gregale_browser`, and shows it to the model. A refused or failed action keeps no screenshot.
5. **Limits** (`pkg/api/limits.go`): `SandboxDesktopActionTypeMaxChars` 1,000 a call (gregale-desktop's 8 ms a key fits the 30 s action timeout, and the row's args stay within their 8 KB CHECK), `SandboxDesktopSettleMaxMS` 5,000 with `SandboxDesktopSettleDefaultMS` 500, `SandboxDesktopActionKeysMax` 16, `SandboxDesktopScrollMax` 50 wheel clicks, `SandboxDesktopAppArgsMax` 16 launch arguments of `SandboxDesktopArgMaxBytes` 1,024, an open target of `SandboxDesktopTargetMaxBytes` 2,048. Amendment 3's MCP act tool takes the same limits, except that its 50 s exec types up to `SandboxDesktopMCPTypeMaxChars` (4,096) a call.

Rollout: the migrations first, then the desktop image with `gregale-desktop act`, then vmmd, schedd and agentd, then apid, which lists the tool behind the same `FAAS_SANDBOX_DESKTOP_BASE` switch. An older vmmd answers a desktop kind with its "kind must be" refusal, and an older image's gregale-desktop refuses `act` with a usage error, so a partial rollout fails each action rather than misrunning it.

Measured 2026-12-01 on the EC2 nested-KVM test host (Firecracker 1.10, `TestMetalSandboxDesktop`, which now runs actions as vmmd builds them): one `act` task, command plus 200 ms settle plus the JPEG, takes 280–470 ms; a 1280x800 desktop screenshot is 23–25 KB, written mode 0600 in the workspace; leakcheck clean.


## Amendment 5 (2026-12-01): warm desktops drop the guest's page cache, and turn on

§3b's measurements kept warm desktop snapshots off: a warm restore was no faster than a cold boot. `TestMetalSandboxDesktopWarmRestoreBench` found why, and what changes it. On the EC2 nested-KVM test host (Firecracker 1.10, 2 vCPU, 2048 MB, gp3 at 125 MB/s), restore to a ready desktop at 1280x800:

| Warm capture | Snapshot in the host's page cache | Snapshot evicted, base drive cached | VM resident (evicted) |
|---|---:|---:|---:|
| As in §3b (the prewarm's page cache kept) | 1.55–1.7 s | 4.3–5.8 s | 760–835 MB |
| The guest's page cache dropped after the prewarm | 2.3–2.45 s | 3.1 s | 640–650 MB |
| Cold boot | | 6–7.7 s | |

The host's restore is 150–670 ms in every row. The rest is the guest starting the desktop. With §3b's capture the files the desktop reads are in the guest's page cache, about 470 MB of it, so the start faults those pages in from the snapshot's memory file: fast while the file is in the host's page cache, slower than a cold boot once it is not. ADR-225's prefetch does not cover it, since it records the working set at the resume, before the start command runs (about 50 MB here). Recording up to readiness would mean reading about 700 MB on every restore.

1. **The capture drops the guest's page cache.** After `gregale-desktop prewarm`, vmmd runs `sync && echo 1 > /proc/sys/vm/drop_caches` as root in the capture's VM, before the snapshot. A restored desktop then reads its files from the desktop base drive, which every desktop on the node shares and so stays in the host's page cache, instead of from the snapshot. The worst case falls from 4.3–5.8 s to 3.1 s, the best case rises from 1.6 s to 2.4 s, and a desktop holds about 150–200 MB less. Nothing about the restored guest's processes changes: the prewarm still leaves none running, so §3b's argument for invariant 5 stands.
2. **Warm desktops turn on.** Where desktops run, the operator sets `FAAS_SCHEDD_SANDBOX_SNAPSHOTS=1` and adds the desktop's common shape to `FAAS_SCHEDD_SANDBOX_PREWARM`: `desktop:2048:2:web` (the default RAM, Pro and Scale's two vCPUs, and the network `gregale_desktop` asks for). A session restores a warm snapshot only of its exact shape, so another RAM, vCPU count or network mode cold-boots until its own first clean cold boot on the node is captured. A warm desktop capture holds 2 GB of reservation for about 25 s, within `SandboxPrewarmMaxResidencyPct` like every prewarm. schedd gives a desktop capture 6 minutes rather than the 3 other captures get, since its prewarm alone may take 120 s and the cache drop 30 s.

Nested virtualization inflates both numbers, so they belong to this host. The comparison is what the decision rests on: on a native NVMe host the evicted case should shrink for both captures, and the amendment's capture still avoids holding the desktop's files twice. The numbers on a native host go into this ADR when the desktop's metal check runs there.

Rollout: vmmd with the capture change, then the two schedd settings on the agent-run schedd that prewarms. Warm snapshots captured by an older vmmd still restore correctly; they are replaced as their slots are recaptured.

### Desktop captures with diff captures (2026-12-01)

`TestMetalSandboxDesktopCaptureBench` on the EC2 nested-KVM test host with production's Firecracker 1.17, kernel 6.18.54 and free page reporting: a cold-booted 2048 MB desktop with Chromium open is forked, the fork is restored, used (a click, typing, a scroll) and forked again, twice, then paused. ADR-20261122132055's diff captures (`FAAS_SANDBOX_DIFF_SNAPSHOTS`, built dark) off and on:

| Capture | Diff captures off | Diff captures on (pages written) |
|---|---:|---:|
| Fork of the cold-booted desktop (always Full) | 16.2 s | 16.4 s |
| Fork of the restored fork | 27.9 s | 4.5 s (79 MB) |
| Fork of that fork's restore | 29.0 s | 2.7 s (47 MB) |
| Pause of the third fork | 30.5 s | 3.6 s (34 MB) |

A Full capture of a restored desktop takes longer than the first one; a Diff capture writes only what the session changed since its restore, so a desktop that is paused, resumed and forked again pays the first capture once. Firecracker's part of a Diff capture is 0.5–1.5 s; the other 2–3 s are vmmd publishing the merged image. Restores to a working desktop took 2.0–4.4 s either way. The first capture of a desktop that was cold-booted or restored from a warm snapshot stays Full: only a session restored from its own capture loads with dirty tracking.


## Amendment 6 (2026-12-01): warm-started sessions track dirty pages

ADR-20261122132055's diff captures load only a session restored from its own capture with dirty page tracking, so a desktop's first capture after a cold boot or a warm start is Full: 16 s for a 2 GB desktop on the test host, against 2.7–4.5 s for the Diff captures after it. With warm desktops on (amendment 5), most desktops start from a warm snapshot.

1. **Every sandbox session restored from a snapshot tracks dirty pages:** its own capture, a fork's, or a warm snapshot (the shared preset slot, a browser's, a desktop's). vmmd loads it with `track_dirty_pages` when `FAAS_SANDBOX_DIFF_SNAPSHOTS` is on, and its first capture is a Diff merged over the image it was restored from, the warm snapshot staged in its jail. The merged image holds the warm image's pages and the session's writes, exactly what a Full capture of the same guest holds, so nothing of another session can reach it: the warm image was captured with no session data (§3b).
2. **Unchanged:** a cold-booted session still takes a Full first capture (there is no image to merge over); native recovery and sealed restores never track; any failure after a Diff falls back to a Full capture of the paused guest. ADR-20261122132055 measured the cost of tracking within run-to-run noise, so a warm-started session that is never captured pays nothing measurable for it.

Rollout: with diff captures, behind the same `FAAS_SANDBOX_DIFF_SNAPSHOTS`, on vmmd.

Measured 2026-12-01 (`TestMetalSandboxDesktopCaptureBench`, same host and Firecracker as above, diff captures on): a desktop started from the warm snapshot (ready in 1.9 s), with Chromium opened and a little work done, was forked with a Diff capture of 783 MB in 11.2 s (Firecracker 5.2 s, merge 0.3 s), against 16.3 s for the Full capture of the cold-booted desktop in the same run; the fork restored to a working desktop in 1.7 s. The warm-started desktop dirties more than a restored fork does (783 MB against 29–74 MB) because amendment 5 leaves its page cache empty: the files the desktop and Chromium read are new pages. Its later captures are small Diffs, as above. The run without diff captures stopped at the warm capture on a test-harness fault (the base drive's scan sidecar was not found that time); the comparison above is within the diff run.

## Amendment 7 (2026-12-03): desktop session recording

Owner decisions, 2026-12-03: desktops record like browser sessions, format "frames + timeline" (not video); clipboard sync with the viewer, when it is built, goes both ways while a person holds control.

1. **Turning it on.** `POST /v1/sandboxes` takes `record: true` with preset `desktop` as it does with `browser: true` (ADR-20261201081510 §2): the same operator switch, the same plan limits (`SandboxBrowserRecordingMaxMB`, `…RetentionDays`, `…GBPerAccount`, `…FPS`, `…SegmentSec`), the same storage meter and the same read routes and player. A recording is a session's, whichever screen it shows; the limits keep their names.
2. **The recorder.** `gregale-desktop` implements the recorder's guest contract: `record-on` (same flags), `recording-take [--final]` and `recording-ack N…`, writing the same area (`/run/faas/browser-recording`) in the same layout (`config.json`, `state.json`, `events.jsonl`, `current/`, `segments/NNNNNN/` with frames, `events.jsonl` and `meta.json`). vmmd sends those commands to `gregale-desktop` on a desktop base and to `gregale-browser` on a browser session; agentd, the artifact store, apid and the player do not change.
3. **Frames.** `start` supervises one more process, `gregale-desktop record-loop`, which does nothing until `record-on` writes `config.json`. It then reads the screen from the X server at most `SandboxBrowserRecordingFPS` times a second and keeps a frame only when the pixels changed since the last kept one (a hash of the raw image, so an idle desktop records nothing); a kept frame is a JPEG, quality 50, scaled to fit 1280×800, as for the browser.
4. **Timeline.** `started`; `window` (class and title, at most 512 characters) when the focused window changes, the desktop's counterpart of `navigate`; `action` and `action_end` around every `gregale-desktop act` that vmmd runs with `--action-id`, which apid joins to `sandbox_actions` as for the browser; `paused`/`resumed` and `truncated` as in ADR-20261201081510.
5. **Privacy.** The desktop has no control lease: whoever is connected to the live view's input port (6080, through x11vnc on 5900) can type. While any client is connected to 5900, the recorder writes no frames and the timeline says `paused` (reason `human_control`); it resumes when the last one leaves. The view-only port (6081) does not pause it.
6. **Rollout.** The desktop base image with the recorder, then vmmd, then agentd and apid. A desktop whose image predates the recorder refuses `record-on`, and its recorded session fails to start with the existing "image may be too old" problem, so the operator publishes the base before apid admits `record` on desktops.

## Amendment 8 (2026-12-03): clipboard sync and file drop in the live view

Owner decisions, 2026-12-03: clipboard sync both ways while a person holds control; dropped files land in `~/Desktop`; one dropped file is bounded by the workspace upload limit (`sandboxproto.MaxWriteBytes`, 1 GiB).

1. **One server per view port.** `gregale-desktop view` replaces the `websockify` command on both ports. It is the websockify library's proxy (installed with noVNC), serving the noVNC files and bridging the VNC socket as before, plus a few routes under `/gregale/` on the input port (6080) only: `GET /gregale/caps`, `POST /gregale/upload?name=NAME`, `GET /gregale/files` and `GET /gregale/files/NAME`. The view-only port (6081) answers `caps` with no input and refuses the rest.
2. **The page.** The port's root is a small page on noVNC's own client module (`core/rfb.js`), not noVNC's full UI. On 6080 it syncs the clipboard and takes drops; on 6081 it is a view-only viewer and does neither.
3. **Clipboard.** x11vnc already carries the X clipboard over RFB cut text. The input port's x11vnc syncs CLIPBOARD only (`-noprimary`, so selecting text does not overwrite the viewer's clipboard); the view-only port's x11vnc exchanges none (`-nosel`): a person who can only watch never receives the desktop's clipboard. In the page, text copied on the desktop is written to the browser's clipboard, and the browser's clipboard is offered to the desktop when the page gains focus (`navigator.clipboard.readText`, which the browser asks permission for once) and on a paste into the page. Agents use `gregale-desktop clipboard get` and `clipboard set -- TEXT` (xclip, CLIPBOARD, at most `SandboxDesktopTypeMaxChars` characters, as for `type`).
4. **File drop.** A file dropped on the page is uploaded to `~/Desktop` under its own name (a name with `/`, a control character, a leading dot or over 255 bytes is refused; a taken name gets ` (2)`, ` (3)`…), written to a temporary file and renamed when complete. The upload needs `Content-Length` and at most 1 GiB; preview hosts behind Cloudflare also cap a request at 100 MB on its standard plans. `GET /gregale/files` lists `~/Desktop`'s regular files and `GET /gregale/files/NAME` downloads one, so a person takes back what the desktop made.
5. **Cross-site requests.** The upload and file routes need the header `X-Desktop-View: 1`, which a page on another site cannot send without a CORS preflight that the server never allows, and refuse a request whose `Origin` names another host. The header is not an `X-Gregale-` one because the preview gateway strips those before the guest. The preview token still guards the port, and its cookie is `SameSite=Lax`, so another site's POST carries no token anyway.
6. **Rollout.** The desktop base image only; nothing else changes. A desktop on an older image keeps noVNC's own page.

## Amendment 9 (2026-12-03): the accessibility tree and element actions

Owner decisions, 2026-12-03: agents read the desktop as an accessibility tree, and act on its elements with full actions (click, focus, set text and the element's own accessibility actions), not only by pixels.

1. **Accessibility on.** The image adds `at-spi2-core`, `gir1.2-atspi-2.0` and `python3-gi`. `start` runs `at-spi-bus-launcher` in the desktop's D-Bus session; it publishes the accessibility bus on the X root window (`AT_SPI_BUS`), where every `gregale-desktop` command finds it through `DISPLAY` alone. GTK programs (Xfce, Thunar, Mousepad, the terminal) expose their widgets through the bridge GTK already loads; Chromium joins the bus only with `ACCESSIBILITY_ENABLED=1` in its environment and runs with `--force-renderer-accessibility` so a page's content is in the tree too, and Qt programs get `QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1`; `start` gives every program it starts these. The smoke test prints the desktop's memory with it on.
2. **`gregale-desktop tree [--scope window|all] [--app APP]`.** `window` (the default) is the focused program's active window; `all` is every program's showing windows, the panel included; `--app` keeps only programs whose name matches. It prints one line per showing element, depth first and indented: `[REF] role "name" @X,Y WxH`, then `value="…"` for text and values, the states that matter to an agent (`focused`, `checked`, `selected`, `expanded`, `collapsed`, `disabled`, `editable`) and `actions=…`. A password field's value is never printed. Nameless containers with no actions and no focus collapse into their children. At most `SandboxDesktopTreeMaxElements` (400) elements, names and values cut to 200 characters, and a walk of at most 10 s; past either it says `(truncated)`.
3. **Refs.** A ref is a small integer. `tree` saves its refs to `/tmp/gregale-desktop/tree.json`: each is the program's pid, the element's child-index path from the program's root, its role and name. A ref holds until the next `tree`. Using one walks the path again and checks role and name; an element that changed or went away is an error naming the ref ("take a new tree"), never an action on something else. This is the browser's rule (ADR-20261117065818 §1) with a desktop's lifetime: a desktop's windows do not reload on every action.
4. **`gregale-desktop element REF ACTION [-- TEXT]`.** `click` invokes the element's own click (the first of its `click`, `press`, `activate`, `jump` or `open` actions) through accessibility, and is a left click at its centre when it has none; `mouse_click` is always that left click, refused when the centre is off the screen; `focus` is the element's grab-focus; `set_text` replaces an editable element's text (at most `SandboxDesktopTypeMaxChars`), through accessibility where the program allows it, and otherwise, as for Chromium's fields, by focusing the element, selecting its text and typing over it; any other ACTION names one of the element's `actions=` (`press`, `activate`, `toggle`, `expand or contract`…, case ignored) and invokes it through accessibility, without the mouse. Bad input exits 2; a stale ref or an element that refuses exits 1 with why.
5. **Surfaces.** `desktop_tree` and `desktop_element` are new `desktop_` kinds (the `sandbox_actions` kind CHECK grows by expand, `kind_v4`). gregale_desktop's `tree` takes `scope` and `app`; its `element` takes `ref`, `element_action` and, for `set_text`, `text` (at most `SandboxDesktopActionTypeMaxChars`). `RunSandboxDesktopAction` and schedd's `SandboxRunDesktopAction` gain `ref`, `element_action` and `scope`. Both run under `act`, so a recorded session's timeline names them and a screenshot follows as for any action. The MCP act tool and the E2B shim's `Desktop` (`tree()`, `element()`) run the same commands.
6. **Not here.** Text recognition for programs without accessibility, waiting for an element to appear, and per-element screenshots.
7. **Rollout.** The desktop base image first: on an older image `tree` is an unknown command and the action fails naming it. Then vmmd, schedd and agentd, then apid, which admits the kinds after the expand migration.

## Amendment 10 (2026-12-03): desktop profiles

Owner decisions, 2026-12-03: a desktop keeps its home between sessions as a named profile; a profile is all of home except caches; desktop profiles are their own kind beside browser profiles (ADR-20261128180713 §2) on the same storage, sealing and sweeps; 0/250/500/1000 MB by plan; saved when browser profiles are.

1. **What a desktop profile is.** A named, account-scoped copy of the desktop user's home (`/home/app`): browser and app logins, settings, `~/Desktop`, `~/Documents` and the rest. Left out: `~/.cache`, `~/.local/share/Trash`, X and D-Bus session files (`.Xauthority`, `.xsession-errors*`, `.dbus`), Chromium's caches and locks (the browser profile's skip list, anywhere in home), and anything that is not a regular file or directory (links, sockets, pipes). Session cookies are not kept: Chromium writes only persistent cookies to disk.
2. **API.**
   - `POST /v1/sandboxes` takes `desktop_profile: {name, mode?}` (`read_write`, the default, or `read_only`) with `preset: "desktop"`, and refuses it with `browser_profile`.
   - `GET /v1/desktop-profiles` and `DELETE /v1/desktop-profiles/{name}` list and delete them as for browser profiles; the data plane's `POST /v1/sandboxes/{id}/desktop-profile:save` saves now.
   - Names are one namespace per account with browser profiles (the existing unique key): a desktop session naming a browser profile, or a browser session naming a desktop profile, is refused `409` naming the other kind, so neither kind ever loads into the other.
   - New codes `desktop_profile_in_use`, `desktop_profile_not_found` and `desktop_profile_unavailable`.
   - The agents SDK (`desktopProfile: {name}` with `preset: 'desktop'`, `session.saveDesktopProfile()`, `client.listDesktopProfiles()` and `deleteDesktopProfile()`), the Go client and the CLI (`gregale sandbox desktop profiles list|rm`) follow.
3. **Rows.** `sandbox_browser_profiles` gains `kind` (`browser`, the default, or `desktop`; a CHECK added NOT VALID and validated after). A session holds a desktop profile in the same `browser_profile_id` and `browser_profile_mode` columns, under the same one-writer rule. The profile counts and lists are per kind; saves, sealing, generations, sweeps, idle days and the hourly stored-bytes meter are shared (`browser_profile_bytes` counts both kinds, and both count toward `SandboxSnapshotBytesPerAccount`).
4. **Load.** A desktop is up before a profile could load (vmmd starts it in the wake, warm or cold), so loading restarts the desktop's session on the profile: vmmd unpacks the archive into the guest's profile area as for a browser, then `gregale-desktop profile-load` asks `start` to stop the session's programs (Xfce and everything started in it; the X server, the live view, the VNC servers and the recorder keep running), replace home with the profile, and start Xfce again. The session is reported booted once the desktop answers again. As for browsers, every new VM loads, a cold resume too; a session restored from a capture or reattached already has its home.
5. **Save.** `gregale-desktop profile-save` copies home without the skips into the area (refused over the plan's `SandboxDesktopProfileMaxMB` or `SandboxArchiveEntriesMax` entries before the reservation), and vmmd seals and stores it as a browser profile save, kind `browser_profile` on the session stream. Saves happen at close, on `desktop-profile:save`, and on hand-back: `start` records a hand-back when the live view's input VNC port loses its last client (the desktop's counterpart of the browser's control lease), and vmmd's 15 s hand-back check reads it. Programs keep running during a save; SQLite files a program is writing are copied as they are on disk.
6. **Limits** (`pkg/api/limits.go`). `SandboxDesktopProfilesMax` 0/5/50/200 and `SandboxDesktopProfileMaxMB` 0/250/500/1000 (Free/Hobby/Pro/Scale); idle deletion uses `SandboxBrowserProfileIdleDays`. A load is bounded by the largest plan's size of its kind, so a downgrade never makes a saved profile unloadable.
7. **Rollout.** The kind migration (expand), then the desktop base image (an older image answers `profile-load` as an unknown command and the start fails `desktop_profile_unavailable`), vmmd and gatewayd, schedd, agentd, then apid with `FAAS_SANDBOX_DESKTOP_PROFILES`. vmmd refuses a profile whose kind does not match the session (a desktop profile on a non-desktop session, or the reverse), and an older vmmd refuses any profile on a desktop session, so the switch goes on only after vmmd. Metal check before the switch: a login cookie and a file in `~/Desktop` survive from one desktop session to the next.

## Amendment 11 (2026-12-04): the tree by default, and triple click

Owner decisions, 2026-12-04, after the desktop agent eval (`scripts/agent-eval/desktop_eval.py`, Claude, 7 tasks: an editor, a web form, a terminal, a CSV fix, 60 small checkboxes in a scrolled list, a file manager and nested menus): every variant passed all 7, but with amendment 9's opt-in tree the agent read the tree once in 7 runs and never acted on an element, and it asked for a triple click that did not exist. With the tree in every answer it took 17 element actions and 11.6 turns on average against 13.9 for pixels alone and 14.9 for the opt-in tree, at about the same cost (the tree's text outweighs the turns saved by little); the CSV fix took 7 turns against 20 because `set_text` replaced the file's text in one action.

1. **The tree by default (MCP).** `gregale_screenshot_sandbox_desktop` answers with the focused window's tree unless the call says `tree: false`; `tree_scope` and `tree_app` work as before. `gregale_act_sandbox_desktop` answers its screenshot with the focused window's new tree (`tree --scope window`) unless the call says `tree: false`; `tree` without the screenshot is refused. A tree read that fails by default (a program without accessibility, a walk past its limits) is the answer's `tree_error` beside the screen, never the call's failure; a screenshot call that names `tree: true` still fails with it as before. Each answer's tree replaces the last, so refs hold until the next answer. The act tool's budget grows by one run for the tree.
2. **`triple_click`.** `gregale-desktop click --triple` clicks three times 80 ms apart (`--double` and `--triple` exclude each other); a triple click selects a line in a terminal or editor and a whole field in a form. The MCP act tool, gregale_desktop (`triple_click`), and the E2B shims (`tripleClick`, `triple_click`) run it. `RunSandboxDesktopAction` and schedd's `SandboxRunDesktopAction` gain `triple`; apid sets `double` with it, so a vmmd older than the field double clicks rather than clicking once.
3. **Not here.** gregale_desktop's answers keep their screenshot alone: it has its own `tree` action, and answering with the tree there means vmmd runs a second command per action. Its eval comes first.
4. **Fix found by the live run.** The first `gregale_desktop` session on a full stack (apid, agentd, schedd and vmmd with quiet pause on, its default) never became ready: schedd asks every session for a 2 s quiet pause, and the desktop's start and ready commands run inside the wake over fcvm's own dial, which vmmd's activity tracker does not see, so the guest was paused 2 s into `gregale-desktop start` and the 45 s ready wait timed out. The wake now counts as in flight, as a `SandboxCall` does; a browser session's start commands take the same path. The same run showed every action answering in 5.0 s: apid delivered action results on its 5 s run-callback tick; browser and desktop actions now have their own 250 ms delivery loop over the existing partial index of undelivered actions. And only the node's first session ever booted: vmmd hard-linked or bound the cached sandbox layer as a networked session's writable drive1 (the builder-scratch shortcut, chosen for any networked guest that skips the readiness probe), so the guest wrote its overlay upper into the shared layer and the layer was handed to that session's jail uid. #8402 fixed that independently (a networked execution guest stages a private copy, as an app task does, SB-13); the metal test now opens a second session after the first.
5. **Rollout.** Units go in the usual order. An apid ahead of vmmd, schedd or agentd gets a double click for `triple_click`, because `double` rides with `triple`. A desktop image older than this refuses `--triple` as an unknown option, and the action fails naming it. The tree default needs only the MCP server: a desktop on any image since amendment 9 has `tree`, and one before it answers `tree_error`.

## Amendment 12 (2026-12-05): actions go out at once, and launch waits for its window

The live run's per-action timings (`TestMetalAgentDesktopTool` now logs each action's phases from `sandbox_actions`) put a typical action at 1.2–1.7 s: about 540 ms waiting for agentd to send it to the VM, 600–830 ms running in schedd, vmmd and the guest, and about 130 ms waiting for apid to post the result.

1. **agentd's action pump.** Pending browser and desktop actions were sent on the session timer's 1 s tick, so each waited up to a second, and a session's next action waited for the tick after the last one ended. The pump now has its own `SandboxConfig.ActionTick` (100 ms by default), used for 30 s after a session is held or an action starts or ends; outside that window it polls on the session `Tick` as before. An action's end wakes it at once. Each poll reads only the idle held sessions' open rows. Measured on the metal test: pickup 4–96 ms (was 4–941 ms), actions 0.9–1.1 s end to end.
2. **`launch` and `open` wait for the window.** They returned as soon as the program started, so the screenshot in their answer showed the screen before the window and an action sent straight after (a `type`) could land on the window behind it; the 1 s pickup had hidden this. They now wait up to 8 s for a new window to take focus and print its `windows` line. After 1.5 s a window that was already there counts too if it has focus and either belongs to the launched program or changed its title since the launch: a program that keeps one instance (Chromium) opens a tab in it. When none comes up the answer says so and the action still succeeds.
3. **Rollout.** agentd alone for item 1; the desktop base image for item 2. An older image answers `launch` at once, as before.

## Amendment 13 (2026-12-05): the tree on request again

Owner decision, 2026-12-05, after the desktop agent eval with repeats (`scripts/agent-eval/desktop_eval.py --repeat 3`, Claude, the same 7 tasks, tools as of amendment 12; 45 runs: two full repeats and part of a third, every run passed). With the tree in every answer the agent took 11.5 turns on average against 11.3 for pixels alone and 11.7 for the opt-in tree; across tasks tree against pixels was +0.2 turns (sign-flip permutation p = 0.88) and the tree cost about 7% more, its text adding tokens. Repeats of a task were nearly identical, so the result is not noise. Amendment 11's gain was mostly the CSV fix: 7 turns against 20 then, because `type` dropped line breaks and pixels agents typed the file a line at a time; with that fixed (#8438) pixels take 8.5. By task the tree helped the file manager (17 turns against 20) and cost the web form 4 turns every run (it read the tree 4–5 times and still clicked by pixel).

1. **The tree on request (MCP).** `gregale_screenshot_sandbox_desktop` answers with the focused window's tree when the call says `tree: true` or gives `tree_scope` or `tree_app`; `gregale_act_sandbox_desktop` answers its screenshot with the new tree when the call says `tree: true`. Unset means no tree; `tree: false` stays accepted, so callers written for amendment 11 keep working. A tree asked for on a screenshot that cannot be read fails the call, as in amendment 9; after an action it is `tree_error` beside the screen. The descriptions say the tree is worth it for forms and dense windows. gregale_desktop is unchanged: its tree was always its own action.
2. **The eval keeps amendment 11 as a variant.** The management server has a tree default switch, off in the product; the eval server's `tree-always` variant (`desktop-eval-mcp -tree-always`) turns it on with amendment 11's descriptions, so the comparison can be run again. Its `tree` variant is now the product (on request); `tree-opt-in` is gone, as it is the product.
3. **Rollout.** The MCP server alone. A desktop on any image answers as before when asked for a tree.

## Amendment 14 (2026-12-05): act settles when the screen is quiet

After amendment 12 a desktop action spent 600–830 ms in schedd, vmmd and the guest, and the metal test put about 500 ms of it in one place: `gregale-desktop act` slept its whole settle wait (`settle_ms`, 500 by default) before every screenshot, a screenshot-only action included. A probe in the desktop image (1280×800, 2 CPUs) sampled the screen every 2 ms after 41 real actions in an editor, a terminal and Chromium. Most actions stopped drawing within 5–220 ms and all but the launches within 450 ms (a new Chromium tab took longest). With "unchanged for 150 ms" as the test, the frame taken matched the one a 500 ms wait takes except for a blinking caret (18 pixels); 100 ms was too short once (a new Chromium tab). Reading the root window with one X GetImage request and a CRC32 costs 1.9 ms.

1. **The settle wait is a bound.** act reads the screen once before its command and then samples it every 20 ms over the X connection gregale-desktop already uses. Once the screen has changed (from the frame before the command, or between two samples), act takes its screenshot when it has then not changed for 150 ms, or after N ms (`--settle-ms N`), whichever comes first. A screen the command has not changed waits the whole N, as before, so an app that draws late is not caught before its first frame; a screenshot alone, and a screen that keeps changing (a page loading, an animation), also get the whole N. `settle_ms: 0` still means no wait. When the X server cannot be read, or stops answering, act sleeps what is left of N; the frame before may take 200 ms at most and the reads after are bounded by N, so a stuck X server holds the action at most 200 ms past N.
2. **Measured.** The same action sequence through the old and the new act, whole sequences alternating in one container on a loaded host: an action that changes the screen went from a median of about 665 ms to about 345 ms with its screenshot (type 666 → 356, Return 661 → 335, menu open 679 → 364, menu close 661 → 345; slowest new run 428 ms). A screenshot alone (648 → 645), and a click and a scroll that changed nothing on that screen, still wait the whole bound.
3. **Not here.** The MCP act tool (`gregale_act_sandbox_desktop`) sleeps its settle wait in the management server between two guest commands, so it keeps the fixed wait; moving it into one guest command is a separate change. Python's start (about 60 ms per action) and ImageMagick's JPEG encode (about 30 ms) stay.
4. **Rollout.** The desktop base image alone; an older image waits the whole settle time, as before. gregale_desktop's `settle_ms` description says it is an upper bound.

## Amendment 15 (2026-12-05): the MCP act tool in one guest command; no wait for a screenshot alone

Owner decision, 2026-12-05, after amendment 14. Two places still waited a fixed time. The MCP act tool (`gregale_act_sandbox_desktop`) ran the action, slept `settle_ms` in the management server and took the screen with a second guest command, so it kept the whole 500 ms and paid a second exec round trip. And a hosted `gregale_desktop` screenshot, windows list or tree changes nothing on the screen, so since amendment 14 it waited the whole default bound for a change that never comes.

1. **One guest command for the MCP act tool.** `gregale-desktop act` gains `--print-screenshot jpeg|png` with `--quality Q`: it runs the command, waits as amendment 14 says and answers one JSON line, the command's `output` and the screen as base64 `screenshot`. The act tool runs its action this way, a move before a scroll as the scroll's `--at`; the answer is the same as before (the screen in the format and quality asked for, the action's output, the tree after it when asked). Its exec gets the action's own 50 s, the settle bound and 10 s for the screenshot, so a long `type` is not cut off by the wait after it, and the action's output keeps its 64 KB cap.
2. **Older images.** An image from before this amendment refuses `--print-screenshot` as an unrecognized argument (exit 2) before it runs anything; the tool knows the refusal by the flag's name, as argparse translates the rest of its message, so the tool then runs the action's steps, sleeps `settle_ms` and takes the screen as before. Nothing is cached: each call tries the single command first, and the refusal costs one exec on an old desktop.
3. **No wait for an action that changes nothing.** agentd's default `settle_ms` for `desktop_screenshot`, `desktop_windows` and `desktop_tree` is 0; a call that gives `settle_ms` still gets it. Other actions keep the 500 ms bound. An agent that acts with `screenshot: false` and then asks for a screenshot used to get the redraw's wait for free; it now passes `settle_ms` on the screenshot for it, as the tool's description says.
4. **Measured.** The act tool's guest work as an exec sees it, in one desktop container (type, Return, a menu opened and shut, 6 rounds each, `settle_ms` 500, JPEG quality 75): the action, a 500 ms sleep and a screenshot as two execs took a median of 906 ms (slowest 986); the one command took 435 ms (slowest 504).
5. **Rollout.** The management server and agentd release with no dependency on the image; the act tool's one command needs the new desktop base image. The descriptions of `settle_ms` (MCP act tool, gregale_desktop) and docs/mcp.md say it is an upper bound.

## Amendment 16 (2026-12-06): pointer actions end early, a faster act, scaled MCP screenshots

Owner decisions, 2026-12-06: a 250 ms bound for pointer actions that change nothing; the cheap fixes to act's fixed cost first, measured; and MCP screenshots of large screens scaled down by default.

1. **Pointer actions that change nothing.** A move, scroll or mouse up/down whose screen has not changed 250 ms after it takes its screenshot then, instead of waiting the whole bound (a scroll at a page's end); a click or drag waits 450 ms, as it can start something slower (a menu, a dialog, a page). A change seen in that time still gets amendment 14's quiet time. type, key, launch and open keep the bound: a key can start something slow. The probe behind amendment 14 saw pointer redraws start within 220 ms and every action but a launch draw within 450 ms.
2. **act's fixed cost.** Measured in the desktop container (1024x768, 2 CPUs), act spent 57 ms before doing anything: Python compiled the 97 KB script on every run (17 ms) and imported modules only start, view and record use. It also took the screenshot with ImageMagick's `import`, a second read of the screen and a process start (29 ms).
   - The image installs gregale-desktop as a module compiled at build time, behind a launcher at `/usr/local/bin/gregale-desktop`; the modules only those commands use (hashlib, shutil, tempfile, urllib.parse, warnings) load when first used.
   - The screenshot is made from the frame the settle wait read last. For a JPEG, ImageMagick's `convert` starts when the wait begins and takes that frame on stdin, so its start overlaps the wait; a PNG is encoded from the frame directly. Without a frame (no wait, a screen in another pixel layout, a failed read) act reads the screen as before.
   - PIL was measured and not taken: importing it alone costs 31 ms, as much as ImageMagick's whole run.
3. **Scaled MCP screenshots.** Computer-use models work at about 1280x800, and the model API shrinks a larger image itself, which leaves the model's points off the screen's. The MCP screenshot and act tools now answer a screen larger than 1280x800 scaled down to fit it (1920x1080 becomes 1280x720, about 1,230 image tokens instead of 2,760), with `screen_width` and `screen_height` in the answer and the tree's positions scaled to match. act takes x, y, to_x and to_y in the screenshot's pixels and maps them to the screen's, learning the screen's size from the last screenshot or, on a server that has not seen one, from `gregale-desktop size`. `scale: false` answers the full screen and takes screen pixels; an act call that leaves `scale` out follows the desktop's last screenshot, so an agent that asked for full-size screenshots is not moved. The tree's boxes are rewritten only where a tree line has one, after its quoted name, including boxes that start off the screen's left or top. A screen that fits is answered without decoding it. The default 1024x768 desktop is unchanged. The hosted `gregale_desktop` tool is not changed here.
4. **Measured** in the desktop container, the image before against this one, medians, settle_ms 500, JPEG quality 75:

| | before | after |
|---|---|---|
| act with nothing to do (start-up) | 59 ms | 34 ms |
| an action that draws (type, Return), with its screenshot | 269 ms | 241 ms |
| a pointer action that changes nothing (move, scroll), with its screenshot | 518 ms | 304 ms |
| a screenshot with no wait | 87 ms | 62 ms |

5. **Rollout.** Items 1 and 2 are in the desktop base image; an older image behaves as before. Item 3 is the management server alone and works with every image. The limits are `SandboxDesktopMCPScaleWidth` and `SandboxDesktopMCPScaleHeight` in pkg/api/limits.go.

## Amendment 17 (2026-12-06): scaled screenshots in the hosted gregale_desktop tool

Owner decision, 2026-12-06: the hosted tool scales per call, as the MCP tools do; the screenshot endpoint is unchanged unless asked.

1. **Points.** A `gregale_desktop` call on a session whose screen is larger than 1280x800 takes x, y, to_x and to_y on the scaled screenshot (1920x1080 is answered at 1280x720) and apid maps them to the screen's pixels before recording the action, with amendment 16's mapping (the centre of the screenshot pixel, clamped to the screen). A point off the scaled screenshot is refused as a tool result. The screen is the session's `desktop_resolution`, read with the session's thread; a program in the guest that changes the screen with RANDR is not followed. `scale: false` on a call takes screen pixels and answers it full size. A call without `scale` follows the session's last screenshot, as the MCP act tool does: the last action that kept one is read with the thread, and if it was answered full size the call's points are screen pixels; before any screenshot a call is scaled.
2. **Result.** The action's args record the screen it was scaled from (`scale_from`, WIDTHxHEIGHT). Its result's `screenshot_url` then carries `?fit=1280x720`, the result gives `screen_width` and `screen_height`, a tree's positions are rewritten to the screenshot's pixels as the MCP tools rewrite them (for the screen of the tree's own `screen WxH` line), and an element action's `clicked at X,Y` or off-screen centre is given in the screenshot's pixels too. A screen that fits, the default 1024x768 included, is unchanged.
3. **The screenshot endpoint.** `GET /v1/sandboxes/{id}/actions/{seq}/screenshot?fit=WIDTHxHEIGHT` serves a kept screenshot larger than that box scaled down to fit it (a box average, JPEG quality 75), and one that fits as it was kept, without decoding it. The guest wrote the JPEG, so its header's size is read first and one over four 1920x1080 screens is refused (422) before it is decoded. Without `fit` it is unchanged, so browser actions, SDKs and dashboards see what they saw. The stored screenshot stays full size: the session's recording and anyone fetching it without `fit` keep the screen's detail.
4. **Shared code.** The fit, the point mapping, the downscale and the tree rewrite move to `pkg/desktopscale`, used by apid and the management server, so a point means the same pixel through either. The limits are renamed `SandboxDesktopScaleWidth` and `SandboxDesktopScaleHeight`.
5. **Rollout.** apid alone. An older agentd or vmmd ignores `scale_from` (the points it carries are already the screen's). While apid instances are mixed, an older one that delivers a newer action's result serves its screenshot full size, and the agent's next point is still read as a scaled one; the window is one apid release.
6. **Measured** with the desktop agent eval (scripts/agent-eval/desktop_eval.py, the MCP tools, Claude) on a 1920x1080 desktop: the seven tasks twice each, scaled screenshots (the default) against full-size ones (`--variants tree,full-size`, the `full-size` variant added here).

| | scaled | full size |
|---|---|---|
| tasks done | 14/14 | 14/14 |
| mean turns | 13.4 | 12.7 |
| new input tokens per turn (cache writes, mostly screenshots) | 2,612 | 3,298 |
| cost per turn | $0.030 | $0.035 |
| cost per task | $0.40 | $0.44 |

   Scaling cost no accuracy: every task passed both ways, and pixel clicks on the scaled screenshot landed (up to 16 pixel actions in a task). It cut the new tokens of a turn by about a fifth and the cost per turn by 15%. The saving is less than the images' token counts suggest (about 1,230 against 2,760) because the model API already shrinks a 1920x1080 image to fit 1568 pixels on its long side. The turn counts differ within the runs' noise (the file-manager task alone took 21 to 38 turns).

## Amendment 18 (2026-12-06): an action server in the guest

Owner decision, 2026-12-06: a long-running Python server with a small client, measured before it is kept. After amendment 16 an action's fixed cost was Python's start and gregale-desktop's imports, about 34 ms of every action.

1. **The server.** `gregale-desktop start` runs one more supervised process, `gregale-desktop serve`, as the session's user. It listens on a Unix socket, `gregale-desktop.sock` in the user's runtime directory (`/tmp/runtime-1000`, mode 0700; the socket 0600), and serves a connection only from its own uid (SO_PEERCRED). For each request it forks a child that takes the launcher's stdin, stdout and stderr (passed as descriptors with SCM_RIGHTS), working directory and environment, runs the command as the launcher would, and exits; the server sends the child's exit code back. The server itself never runs a command, so each child starts from the same state, with gregale-desktop already imported.
2. **The launcher.** `/usr/local/bin/gregale-desktop` imports only os, socket and sys. It sends the action commands (act, screenshot, the input commands, cursor, size, launch, open, windows, window, tree, element, clipboard) to the server and exits with the code it answers. Any other command (start, wait, prewarm, view, the recording and profile commands), a socket that is missing or another user's, or a connection that fails before the request is sent runs in the launcher's own process, as before; nothing runs twice. If the server ends while a command runs, the launcher fails with a message and exit 1.
3. **Timeouts.** An exec's timeout kills the launcher; its connection closes, and the server kills the command's process group. A killed command leaves no process behind (checked in the container).
4. **Pause, snapshot and fork.** The server is an ordinary process with a listening socket: a paused or snapshotted desktop resumes with it, and a fork's copy serves its own VM. It keeps no state between requests and no connection outside the guest. If it exits, start starts it again within 2 s, and the launcher runs commands itself meanwhile.
5. **Measured** in the desktop container (1024x768, 2 CPUs), medians, the amendment 16 image against this one, and this image with the server bypassed:

| | am. 16 | served | this image, in-process |
|---|---|---|---|
| `size` | 34 ms | 23 ms | 33 ms |
| act with nothing to do | 33 ms | 23 ms | 34 ms |
| a screenshot with no wait | 61 ms | 51 ms | 63 ms |
| an action that draws, with its screenshot | 249 ms | 230 ms | 241 ms |
| a pointer action that changes nothing, with its screenshot | 303 ms | 295 ms | 302 ms |

   About 11 ms of every action is saved; what is left is Python's own start (about 20 ms). Starting Python without `site` would save about 2 more, not worth a launcher that must add it back for the fallback.
6. **Rollout.** The desktop base image alone. An older image has no server and its launcher runs every command itself.

## Amendment 19 (2026-12-06): zoom

Owner decision, 2026-12-06: a zoom action, its region given as x, y, width and height in the pixels of the screenshot the agent is looking at, answered at the screen's own pixels, scaled down only to fit 1280x800, in the MCP tools and the hosted tool. A scaled screenshot (amendments 16 and 17) of a 1920x1080 screen loses a third of its pixels, which small text needs.

1. **The region.** x, y, width and height are on the last screenshot: scaled pixels when it was scaled, screen pixels when it was full size, as the act tool's points are. They are mapped to the screen's pixels the region covers, rounded outward and clipped to the screen (`desktopscale.ScreenRegion`). A region not wholly on the screenshot, or empty, is refused with the screenshot's size; the check compares without adding to the region's fields, so huge values cannot wrap past it. A zoom's own `scale` overrides the last screenshot's, in both tools.
2. **The image.** The region at the screen's pixels; one larger than `SandboxDesktopScaleWidth` x `SandboxDesktopScaleHeight` (1280x800) is scaled down to fit it, never enlarged. The answer gives the region in screen pixels.
3. **MCP.** `gregale_screenshot_sandbox_desktop` takes `zoom: {x, y, width, height}`. It takes a fresh screenshot (JPEG at quality 95, so a busy large screen stays within the screenshot cap), crops it on the server and answers in the call's format, JPEG at quality 90 unless asked otherwise. The answer's `zoom` gives the region in screen pixels and the image's size; it has no `screenshot`, as a zoom does not replace the screenshot the act tool's points are on, nor change their scale. It takes no tree or window list.
4. **Hosted.** `gregale_desktop` takes action `zoom` with x, y, width and height. It records no action and runs nothing in the guest: it answers at once with the `screenshot_url` of the region of the session's last kept screenshot, `GET /v1/sandboxes/{id}/actions/{seq}/screenshot?crop=X,Y,W,H`. That screenshot's own `scale_from` says whether the region is in scaled pixels. A session without a kept screenshot is refused, and so is one whose last screenshot asked for was not kept or is not taken yet, rather than cropping an older screen than the agent saw.
5. **The endpoint.** `?crop=X,Y,WIDTH,HEIGHT`, in the screenshot's own pixels, serves that region, scaled down to fit `?fit` or, without it, 1280x800, as a JPEG at quality 90. The header's size is checked against the region (422 when it is not wholly on the screenshot) and the decode bound of amendment 17 before decoding.
6. **Rollout.** apid and the MCP server alone; every desktop image works, as the crop is made on the host.

## Amendment 20 (2026-12-06): actions go out and come back on notifications

Owner decision, 2026-12-06: wake the action path with Postgres notifications instead of polls. Measured on metal at main b3bd9f0ab1 (two runs), an action waited 8–99 ms for agentd to send it (its 100 ms ActionTick) and 7–242 ms for apid to deliver its result (its 250 ms loop): about 175 ms of a 0.3–0.9 s action.

1. **Created.** apid sends `sandbox_action_created` with the session id after it records an action, from the agent tools and the HTTP API. The agentd replica holding that session wakes its pump, which sends the action at once.
2. **Ended.** agentd sends `sandbox_action_ended` with the session id after it records the end of an action apid delivers into a thread, or ends a session's open ones. An HTTP API action is settled as it ends and sends nothing. apid wakes its delivery loop, which first drains the notifications already queued, so a burst of ends costs one delivery query rather than one each, and posts the results at once.
3. **Nudges, not delivery.** The sandbox_actions rows stay the truth. A lost notification is caught by the polls, which stay as they are: agentd's ActionTick and apid's 250 ms loop. agentd listens for `sandbox_action_created` on the same subscription as `sandbox_session_request`, so it parks one LISTEN connection for both even with the notify hub off (`FAAS_DB_NOTIFY_HUB=0`). With the hub on, every subscription shares the daemon's one connection.
4. **Rollout.** Either side can go first: an apid without the notifications leaves agentd on its tick, and an agentd without them leaves apid on its loop.
5. **Measured** on metal, two runs each, before and after: pickup 8–99 ms → 1–2 ms, deliver 7–242 ms → 4–8 ms. Wall time per action: type 0.46–0.92 s → 0.31–0.46 s, triple click 0.76 → 0.61 s, tree 0.31–0.61 → 0.31 s, screenshot 0.16–0.31 → 0.16 s. The run phase (schedd, vmmd and the guest) is unchanged.

## Amendment 21 (2026-12-07): a queued session is claimed on a notification

Owner decision, 2026-12-07: make opening a desktop faster, starting with agentd's claim. agentd looks for sessions to claim every `PollInterval` (1 s by default), so a new or resumed session waited about half a second, up to a whole one, before any replica picked it up.

1. **The notification.** A trigger on `sandbox_sessions` sends `sandbox_session_claimable` (no payload) when a row is inserted or its `state` or `resume_requested_at` changes and it is then claimable: `queued`, or `paused` with a resume asked for and no retry delay (`resume_not_before`) still to run. pg_notify folds identical notifications within a transaction, so a batch open sends one. A session a claim hands back sends nothing: `starting` back to `queued` when schedd has no room, `resuming` back to `paused`. Woken at once, the replicas would claim and requeue it as fast as the round trips allow while the nodes are full; the poll paces those retries, as before.
2. **The wake.** agentd listens on the same subscription as `sandbox_session_request` and `sandbox_action_created` (amendment 20), so it parks no extra connection. A notification ends the claim loop's wait at once; several during one pass leave one wake behind them. Every replica wakes and races for the row with `FOR UPDATE SKIP LOCKED`, as the poll already does.
3. **Nudges, not delivery.** The poll stays as the fallback for a lost notification and for a session that becomes claimable another way: a handed-back session, a retry delay ending, a fork's capture reaching the shared store, an image or template becoming ready, a slot under the account's cap freeing.
4. **Rollout.** The migration is expand-only and first; an agentd without the listener ignores the notification and keeps polling.
5. **Measured** on metal, after the change: the first open 7.1–8.2 s (8.2–8.5 s before), a second open on the same node 3.0–3.3 s (3.4–3.8 s before). gregale-desktop now writes its start steps to `/tmp/gregale-desktop/timeline` (the guest's monotonic clock), and `TestMetalAgentDesktopTool` logs them; `FAAS_E2E_DESKTOP_WARM=1` turns warm snapshots on and makes its second open restore the first one's capture.

   | open | boot_ms | desktop start (Xvfb → ports → Xfce mapped) |
   |---|---|---|
   | cold boot, cold page cache | 6.8–7.8 s | 0.15 → 2.8 → 5.6–6.6 s |
   | cold boot, warm page cache | 2.7–2.9 s | 0.06 → 1.1 → 2.0 s |
   | warm snapshot restore | 3.1–3.6 s | 0.1 → 1.8–1.9 → 2.4–2.8 s |

   A warm snapshot holds the desktop stopped (§3b), so a restore still starts Xvfb, the VNC ports and Xfce, more slowly than a cold boot on a node whose page cache holds the desktop's files: the restored guest faults its memory in. On such a node it saves nothing (3.5–4.1 s end to end against 3.0–3.3 s); it helps only a node whose cache has lost the desktop.
6. **A lighter desktop start.** The timeline and each process's CPU time showed the start bound by the guest's 2 vCPUs: about 3.3 s of CPU in its first 1.5 s on a warm page cache. Owner decision, 2026-12-07: trim the start rather than capture a running desktop.
   - gregale-desktop starts its own processes (the two view servers, the recorder, the action server, prewarm's start) through the launcher, which imports the module compiled at build (amendment 16), instead of running the 90 KB file as a script that each of them compiled again.
   - The view servers keep websockify from importing numpy, which it uses only to unmask what the viewer sends, input events of a few bytes; the import cost each more than the rest of its start.
   - The D-Bus session starts xfconfd with Xfce's parts instead of on activation, which came 0.65 s after them while they waited on it.
   - `xfce4-desktop.xml`: a plain backdrop and no desktop icons, so xfdesktop renders no SVG wallpaper and starts no Thunar for the icons. `xfce4-panel.xml`: one panel with the applications menu, the window list, the tray and the clock; Debian's default also ran a dock of launchers, a pager for the one workspace, a logout menu and a directory menu.

   Measured on metal: the view servers' CPU 0.6 → 0.35 s, the panel's 0.68 → 0.35 s, the ports up at 0.67–0.72 s instead of 1.1–1.2 s. On a cold page cache the desktop is ready at 5.3 s instead of 5.7–6.6 s and the first open takes 7.3–7.4 s; on a warm one it is ready at 1.7–1.9 s instead of 2.0 s, the open 2.9–3.0 s. A warm snapshot restore is unchanged at 3.5–4.0 s, its start slowed by memory faults rather than CPU. What remains is Xfce's own start, about 1.2 s of its four processes on two vCPUs.

## Amendment 22 (2026-12-07): drags that pages take, and fixes from the hard task eval

An eval of nine harder desktop tasks (multi-app workflows, awkward UI, small web apps, recovery; `scripts/agent-eval/desktop_tasks_hard.json`) passed 26 of 27 container runs and 8 of 9 through the hosted tool. The failure, a board whose cards move by HTML5 drag and drop, and the turns agents spent elsewhere, came from four faults in the desktop's input, now fixed.

1. **`drag` moves in steps.** It jumped the pointer from start to end in one motion, and Chromium starts a page's HTML5 drag only after motion past its threshold and sends `dragover` only for motion after that: the drop never came. The pointer now goes in 12 moves 20 ms apart, nudges a pixel and back at the end and pauses before the release.
2. **`mouse_down` and `mouse_up` take an optional point.** apid's tool accepted x and y and vmmd dropped them, so a press landed wherever the pointer was; the management server's act tool refused them. With x and y the pointer moves there first. vmmd runs `gregale-desktop move X Y` as a command of its own before the act, so a desktop on any image takes it, including one restored from an older snapshot or template. The management server folds the point into its one act command as `down|up --at X Y`; an image older than this amendment refuses `--at` before running anything, and the tool runs a `move` and the press instead, as for `--print-screenshot` (amendment 15). A left-button `up` nudges a pixel aside and back before the release, at the point given or the pointer's own, for the same reason as 1: a drag made of separate `move` calls otherwise ended without a drop. Other buttons release where they are.
3. **A tree with nothing focused shows every program.** `tree` with the default window scope failed when no window had focus (a fresh desktop, or the last window closed); it now falls back to `--scope all` and says so on its last line; cut short, it then suggests only `--app`. A focused window that names no program (no `_NET_WM_PID`, such as an `xmessage` popup) is not a fallback: the others' trees would hide a modal popup, so `tree` says to take a screenshot. vmmd's move and the press share the action's timeout.
4. **`launch` expands a leading `~`.** No shell runs the program, so `launch thunar ~/Projects` opened a folder named `~`.

Checked on the test node against the board app: two cards dragged to Done and saved with `drag` (before: nothing moved), and with `down --at`, three `move`s and `up`.

Rollout: any order. vmmd's separate move works on every image, the management server falls back on an older one, and the guest's new `--at`, steps and nudge reach a session with the desktop base image.

## Amendment 23 (2026-12-08): several actions in one call

Owner decision, 2026-12-08: fewer turns per task, by letting one call carry several actions, on both the MCP act tool and the stateless agents' `gregale_desktop`; a call stops at the first step that fails.

In the hard-task eval (amendment 22) agents made 14.4 desktop calls a task. 42% were actions sent with `screenshot: false`, chained between two looks at the screen, because the agent had planned them from one screenshot: click a field, type, press tab, type, press enter. Each was a model turn. Folding each chain into one call would have left 8.4 calls a task; the board task 29 → 9, the wizard 17 → 8 (`scripts/agent-eval/desktop_turns.py` classifies a run's calls).

1. **`action: "steps"` on the MCP act tool.** `steps` holds up to `SandboxDesktopActionStepsMax` (10) actions, each with its own action and fields as a call takes them; the screenshot, settle, format, quality, tree and scale fields are the call's. The steps type at most `SandboxDesktopMCPTypeMaxChars` together. Every step is checked, and its points scaled, before any runs.
2. **The screen settles between steps.** Each step but the last runs as `gregale-desktop act --settle-ms 500 --wait`: `--wait` waits for the screen to go quiet, as the settle before a screenshot does (amendment 14), without taking one, so a menu a click opens is drawn before the next step clicks into it. The pacing that the round trip between two calls used to give is now the screen's own. The last step runs as one action does, and the call answers with the screen after it.
3. **Stop at the first failure.** A step that fails ends the call: the answer says `done: false`, `failed_step` (from 1), `steps_done`, `error`, and carries the screen at that moment (with `screenshot: false`, where to look). The steps after it never run. A failure that is not the step's own (the session is gone, the exec failed) is the call's error, as for one action. A last step that ran but whose screen or tree could not be read is not a failed step (the agent would run it again): the call answers `done: true` with `screenshot_error`. The steps run within the act tool's time less a reserve for the answer; a step cut off by it is the failed step, with `desktop_timeout`, and the answer still carries the screen.
4. **`settle_ms` with `screenshot: false`** waits for the screen after the action (`act --wait`) instead of being refused; agents asked for it.
5. **Older images.** An image before this amendment refuses `--wait` before running anything; the tool then runs the step alone and pauses 300 ms (`SandboxDesktopStepPauseMS`).
6. **Eval.** Variant `one-step` serves the act tool without steps, to compare with `tree`; `tool_use` counts each step as an action and `step_calls` the calls that carried steps.

The eval (2026-12-08, the hard tasks twice each) took 125 calls with steps against 203 without, 7.9 turns a task against 12.3, every run passing both ways.

**Slice 2: the hosted `gregale_desktop`.** `sandbox_actions` keeps one row per tool call (`UNIQUE (endpoint_id, thread_id, tool_call_id)`), so a steps call is one action of a new kind:

7. **`desktop_steps`.** `gregale_desktop` takes `action: "steps"` with `steps`, each one of the actions that change the screen (the clicks, move, drag, mouse_down/up, scroll, type, key, launch, open_target, element) and its fields; screenshot, settle_ms and scale are the call's, and every step's points are scaled as the call's are. The row is kind `desktop_steps` (kind CHECK v8) with the steps in its `args`; apid checks them as each kind's action is checked, and their typed text together within `SandboxDesktopActionTypeMaxChars`.
8. **vmmd runs the steps.** The steps travel to vmmd as `RunSandboxDesktopAction.steps` (schedd's `SandboxRunDesktopAction.steps`), each a kind, its text and direction and its fields. vmmd runs each step but the last as `act --wait`, a mouse press at a point after its move, and the last as the action's own command with its screenshot. An image without `--wait` refuses it with a usage error before running anything; vmmd discards the guest's standard error, and a step's own usage error (a point off the screen, a program not installed, a stale ref) also exits 2, so on an exit 2 vmmd runs a bare `act --settle-ms 0 --wait`, which runs nothing on an image that has `--wait`. Only when that exits 2 too does it take the image for an older one and run the step alone with a `SandboxDesktopStepPauseMS` pause, and the later steps without `--wait`; otherwise the step failed.
9. **Its own time.** The steps run as one action of at most `SandboxDesktopStepsTimeoutSec` (90 s), not the plan's 30 s action time: ten steps with a launch's wait for its window and a settle each. A step cut off by it is the failed step.
10. **The answer.** vmmd answers JSON: `steps_done`, and on a failure `failed_step`, `error` and exit code 1, with a screenshot taken then; step outputs and the last step's output. The tool result carries `steps_done`, `failed_step`, `error` ("step N failed: ...") and `step_outputs` beside the screenshot URL. An answer that is not that JSON (a vmmd before this slice refuses the kind) stays the error it is. Each step output and the error are kept to `SandboxDesktopStepOutputMaxBytes`, and the answer to the action's `max_output_bytes` (vmmd drops the last step outputs first, then the last step's output, then shortens the error), so it always fits the row's output; `truncated` in the answer, `output_truncated` in the tool result, says when anything was cut, as does an output the guest cut. The screenshot after a failed step takes at most `SandboxDesktopStepsShotTimeoutSec`.
11. **Size.** Ten steps can pass every step's check and still not fit the row's `args` (`SandboxActionArgsMaxBytes`; the stored JSON escapes what the call need not), so apid refuses such a call in the tool result ("send fewer or shorter steps") rather than failing the insert.

**Rollout.** Units release in the usual order, so apid would offer steps before schedd, agentd and vmmd carry them: an older agentd or schedd drops the steps, and an older vmmd refuses the kind. apid therefore offers `steps` only with `FAAS_AGENT_DESKTOP_STEPS=1`; unset, the tool neither lists nor takes it. The switch goes on once schedd, agentd and vmmd run this release. Desktop images without `--wait` keep working (item 8).

**Hosted eval (2026-12-08).** The seven tasks of `scripts/agent-eval/desktop_tasks.json` through `gregale_desktop` on the real path (`desktop_eval.py --variants hosted`, TestMetalAgentDesktopTool's bridge: apid, agentd, schedd and vmmd with a desktop VM, nested KVM test host), the same build with the switch on and off:

| `FAAS_AGENT_DESKTOP_STEPS` | Success | Mean turns | Mean cost | Mean agent time |
|---|---|---|---|---|
| 1 | 6/7 | 8.4 | $0.34 | 32 s |
| unset | 7/7 | 13.9 | $0.40 | 40 s |

Steps cut the turns by 40%, the cost by 15% and the agent's time by 20%, as the MCP act tool's steps did (item 6). The longest task, sorting files in Thunar, went from 31 turns to 16. The one miss (terminal-scrollback) set the spin button's text and tabbed away, then answered from the screenshot before the setting was saved; two reruns passed. On the same run four steps (launch, type, key, type) took 1.5 s as one action, and a step that failed with a usage error ended the call at that step without being taken for an older image.

## Amendment 24 (2026-12-08): a failed action says why

The hosted eval's failing step answered `step 2 failed: it exited 2`: vmmd kept only a guest command's standard output, and gregale-desktop and gregale-browser print why a command failed (a point off the screen, a program not installed, a stale ref) on standard error.

1. `fcvm.RunSandboxTask` keeps the last `SandboxTaskStderrMaxBytes` (2048) of a command's standard error, from a rune's first byte, apart from its output and outside its output cap. The last, not the first: gregale-browser prints its own error after whatever Chromium logged.
2. A browser or desktop action, or a step, that fails with nothing on standard output answers why from that standard error instead (vmmd `actionOutput`): the last line gregale-desktop or gregale-browser printed as its own (`gregale-desktop: …`), or else all of it. The tool result then reads `step 2 failed: no program named …`. It is cut to the action's `max_output_bytes` on a rune boundary, and the end is marked truncated when it was cut or earlier standard error was dropped. Output on standard output still wins, and a sandbox task's own result (`RunSandboxTaskDone`) is unchanged.
3. **The API's `output`.** A failed action's `output` already carried why it failed when it could not run or timed out (exit code -1, agentd). It now also carries this error when the command printed nothing on standard output; `SandboxActionResult.Output` says so. There is no separate field: a client that reads `output` only after exit code 0 sees no change, and one that shows a failure's `output` now shows a reason instead of nothing.
4. **Rollout.** vmmd alone; an older vmmd answers the exit code as before.

## Amendment 25 (2026-12-08): find text on the screen

An agent that knows the label it wants ("Save", "Report.pdf", "Allow") still has to read it off the screenshot and guess its pixel, and the accessibility tree (amendment 9) does not reach every program: a canvas, a terminal, an Electron app without accessibility, a remote desktop in a browser. Owner decisions (2026-12-08): OCR with Tesseract in the guest; a find action plus clicks by text; English only; the hosted tool and the MCP tools in one change.

1. **The image.** The desktop image installs `tesseract-ocr` (with its English data). `gregale-desktop find-text TEXT` captures the screen, scales it up twice in grey (`convert`), and reads it with `tesseract --psm 11` (sparse text, at most two threads; the two steps within `OCR_TIMEOUT_S`, 20 s, past which the command fails with one line, "reading the screen's text took over 20 s"); words under 30 confidence are dropped (items 7-9 below refine this: they are searched as a last resort, and borders and look-alike letters are handled). The screen comes from the X server, or from `import` when that cannot be read. Words are grouped into lines and phrases (a gap wider than 1.2 line heights splits them), and a match is the shortest run of words whose text contains TEXT, compared without case or extra spaces. It prints one JSON line: `query`, `screen` (`WxH`), and `matches`, best first: each `text`, `x`, `y`, `width`, `height`, `center_x`, `center_y` in screen pixels, `confidence` (0-100) and `exact` (the run is the whole phrase, a label rather than a word inside a sentence); at most `SandboxDesktopFindTextMaxMatches` (20), with `more` counting the rest. TEXT is one line of 1 to `SandboxDesktopFindTextMaxChars` (200) characters.
2. **Click by text.** `gregale-desktop click-text [--button B] [--double|--triple] TEXT` finds TEXT as find-text does and clicks the middle of the one place it is: the only exact match, else the only match of TEXT as whole words (case, spacing and punctuation at either end aside: "Save:" is Save). A match only inside longer words ("OK" in "Token", "Save" in "Unsaved") is never clicked, as a guess could press the wrong control: it fails naming those places. None, or more than one, fails (exit 1) naming up to five places (`'OK' is on the screen 2 times: 'OK' at (300, 150); ...; click one by its x and y`), so the agent picks one by its point instead of a guess clicking the wrong one. It prints `{"query", "screen", "clicked": match}`. Both commands run under `act` like the others, so a click by text settles and answers its screenshot as a click does.
3. **Hosted `gregale_desktop`.** A new action `find_text` (`text`), recorded as kind `desktop_find_text` (kind CHECK v9), read-only as `desktop_tree` is. The click actions (click, double, triple, right, middle) take `text` in place of `x` and `y`, recorded as `desktop_click` with `Text` and no point; both together are refused. Steps (amendment 23) take clicks by text too; their text does not count toward the steps' typed total, and a steps call clicks by text at most `SandboxDesktopStepsTextClicksMax` (2) times. A find_text or a click by text runs within `SandboxDesktopTextTimeoutSec` (60 s: the screen, OCR, the settle wait and the screenshot) rather than the plan's action time; agentd and vmmd both take it for those actions only. vmmd runs `find-text -- TEXT` and `click-text ... -- TEXT`; the text travels as the action's existing `text`, so no proto field is added. On a scaled screen (amendment 17) the matches, the clicked place, the `screen` and a refusal's places are rewritten in the scaled screenshot's pixels (`desktopscale.TextOutput`, `TextError`), including a steps call's step outputs, last output and error, each rewritten by its own step's kind (a click by text's places, an element's points), never both.
4. **MCP tools.** The screenshot tool takes `find_text` and answers `text_matches` beside the screenshot, in its pixels (read-only servers can use it); the text is read after the screenshot, so the matches are of that screen or later. The act tool's click kinds, and its steps (at most two clicks by text), take `text` in place of `x` and `y` and answer the clicked place in the output; a refusal is `desktop_failed` with its places scaled, the server asking the screen's size first when no screenshot has told it. The eval server's `-no-text` (`DesktopEvalOptions.NoText`) leaves both out, for comparing runs with and without them.
5. **Rollout.** apid offers `find_text` and clicks by text only with `FAAS_AGENT_DESKTOP_TEXT=1`: an older vmmd refuses the kind and runs a click with text and no point as a click without a point (refused), and an image without Tesseract cannot read the screen. The switch goes on once schedd, agentd and vmmd run this release and the desktop image with Tesseract is staged. The MCP tools need no switch: an older image refuses `find-text` and `click-text` with a usage error before doing anything.
6. **Not decided here.** Other languages (more `tesseract-ocr-*` packs, a `lang` field), reading a region or a window only, and OCR text in the tree's place for programs without accessibility. Accuracy and speed on a 2-vCPU desktop are measured on the metal test host before the switch goes on.

**Measured (2026-12-09).** The desktop image built from b463edae8b, run as a container limited to 2 CPUs and 2 GB on the EC2 test host (m7i-flex, no VM around it), with known text in Thunar, Mousepad and a Chromium page, at two screen sizes:

| Screen | One find-text (median of 22) | A click by text, with its settle |
|---|---|---|
| 1280x800 | 0.56 s | 0.59 s |
| 1920x1080 | 0.82 s | 0.83 s |

A read is about 25 times inside `OCR_TIMEOUT_S` and the 60 s text action time, so those bounds and two text clicks a steps call stand; a guest VM's own overhead is still to be seen on the hosted path. Three changes followed from what Tesseract read:

7. **Punctuation splits phrases.** Button borders are read as `|` or `||` "words" (and a panel separator as `=`), which joined side-by-side buttons into one phrase, so "Cancel" between "Save draft" and "Submit order" was never exact. A "word" of border characters only (`|[](){}=_¦‖`) now ends a phrase and is dropped, and those characters at a word's ends (`|Save`) are not part of it; other symbols stay, so "Save & close" and "Save as ..." still match whole. The three buttons are each exact.
8. **Confusable letters.** Thunar's `invoice-2026-11.xlsx` was read as `invoice-2026-11.xIsx`. Matching folds `i`, `l`, `1` and `|` together, and `0` with `o`, on the query and the screen alike; the answer keeps the text as read. Of several matches, the one read as asked wins over folded look-alikes (a `1` page button over an `i` icon), and the tool descriptions say that matching folds these letters.
9. **Low-confidence words as a last resort.** That file name was read at confidence 0, under `OCR_MIN_CONFIDENCE` (30). Words under it are still left out, so noise does not join phrases, unless nothing matches without them; then they are searched too and the match carries its low confidence for the agent to weigh. "Nothing" means no exact or whole-word match: "OK" found only inside a confident "Tokens" still looks for a faint "OK" button. A click by text never clicks a match under `OCR_MIN_CONFIDENCE`: it fails naming the place, for the agent to check on a screenshot and click by x and y.

**Agent eval (2026-12-09).** `desktop_eval.py` on the nine hard tasks, `tree` (text on) against `no-text` (`-no-text`, amendment 25's tools left out), one run each, same image and host: both 9/9, mean 8.0 vs 7.8 turns, $0.33 vs $0.32, 33 vs 34 s. The agent never called `find_text` and clicked by text twice in nine runs; screenshot reading already finds these tasks' labels. The tools cost nothing when unused and do not help on this set, so they stay as shipped; a task set where the target is hard to see (small text, long lists, scrolled pages) is what would show a gain.

So `desktop_tasks_text.json` was built for it: 80 grey 10px labels drawn on a canvas (no tree names them), one row's Approve far down 300 rows of 11px type with a decoy name near the top, and two checkboxes among 60 small ones. `tree` against `no-text`: at 1280x800 twice each, both 6/6, 6.2 vs 6.3 turns, $0.28 each; at 1920x1080 once each, both 3/3, 6.3 turns, $0.28 each. The agent again never called `find_text` or clicked by text: it read the canvas labels from the screenshot and hit the right tile first time, and used the browser's own find (Ctrl+F) on the long pages. (The canvas and roster checks were later tightened to exactly one submission, so a wrong pick before the right one fails; a rerun of both, each variant once, still passed 4/4.) **Finding:** with a current model, OCR adds nothing the screenshot does not already give on these tasks. The tools stay (unused they cost nothing; they serve agents that cannot see images, and a client that wants coordinates without a screenshot), but they are not worth extending (OCR as a tree fallback, region reads, more languages) until a task shows a gain.

## Amendment 26 (2026-12-10): choose a file in a file dialog

The longer eval tasks (`scripts/agent-eval/desktop_tasks_long.json`) all passed, but attaching a receipt through Chromium's file dialog took 40 turns and $1.38, against about 15 turns for the other tasks: the agent clicked through the dialog's folders without looking, then typed a path under a home folder it guessed (`/app`), and Chromium failed the submit with `ERR_FILE_NOT_FOUND` before the agent retried with `~`. Owner decision (2026-12-10): both a `choose_file` action and the home folder in answers.

1. **The image.** `gregale-desktop choose-file -- PATH` makes PATH absolute (`~` and `~/` are the home folder, a relative path is under it) and refuses one that is not there, naming the home folder and what the nearest existing folder holds (at most 20 names). It finds the open file dialog among the windows by title (GTK's "Open File" and "Save File", Firefox's "File Upload", Qt's "Open" and "Select Folder", and titles like "Choose an image to upload"), the focused one first, and fails with "no file dialog is open; click the button that opens one first" when there is none. A folder's path is refused without touching the dialog, naming what the folder holds, unless the dialog picks a folder (its title names a folder or directory). It focuses the dialog, opens its location field and selects what it holds (ctrl+l, ctrl+a), types the absolute path, presses Delete (dropping a completion the field selected after it), waits 0.5 s, presses Tab, waits 0.3 s and presses the accept button by its mnemonic (alt+o, or alt+s in a dialog titled Save...), then waits up to 3 s for the dialog to close. It prints one JSON line: `chose` (the path), `dialog` (its title), `closed`, and a `note` when the dialog stayed open. It runs under `act` and the action server like the other commands.
   Measured on Chromium's GTK dialog (2026-12-10), each the way to make Chromium take the file: Return in the location field closes the dialog without handing Chromium the file, while the Open button does (by click or alt+o). When another file's name starts with the path's (`receipt-1123.pdf` and `receipt-1123.pdf.bak`) the field's completion list opens a moment after the typing and takes alt+o, so the dialog stayed open or closed empty; Tab after a short wait closes the list (5 of 5 attached), and Escape would cancel the dialog when no list is open. Open on a folder's path closed the dialog with nothing chosen, hence the refusal; an agent that asked for folders to look around gets their names instead.
2. **The home folder.** `launch` and `open` print a second line, `home: /home/...`, after the window line, so the agent learns the folder from its first launch instead of guessing it. `choose-file`'s refusals name it too.
3. **Hosted `gregale_desktop`.** A new action `choose_file` (`target`), recorded as kind `desktop_choose_file` (kind CHECK v11); vmmd runs `choose-file -- TARGET`. Steps (amendment 23) take it too, so a call can click the page's "Choose file" button and choose the file. The target is one line of at most `SandboxDesktopTargetMaxBytes`; it travels in the action's existing `target`, so no proto field is added. It runs within the plan's action time like `open`.
4. **MCP tools.** The act tool takes `action: choose_file` with `target`, alone or as a step. The eval server's `-no-choose-file` (`DesktopEvalOptions.NoChooseFile`, variant `no-choose-file`) leaves it out, for comparing runs.
5. **Rollout.** apid offers `choose_file` only with `FAAS_AGENT_DESKTOP_CHOOSE_FILE=1`: the kind needs the CHECK migration, an older vmmd refuses the kind, and an older image has no `choose-file`. The switch goes on once schedd, agentd and vmmd run this release and the new desktop image is staged. The MCP tools need no switch: an older image refuses `choose-file` with a usage error before doing anything.
6. **Not decided here.** Choosing several files at once, and dialogs the title test misses (a portal dialog, another language); those still work by mouse and keyboard.

**Agent eval (2026-12-10).** `upload-receipt` (an expense form whose receipt sits five folders deep beside look-alike names), `tree` against `no-choose-file`, three runs each on the desktop image with this change: both 3/3; mean 7.7 vs 24.3 turns, $0.33 vs $0.82, 30 vs 106 s. Every `tree` run chose the file with one `choose_file` call on its first try. The first build, which confirmed with Return, made no difference (25 vs 22.5 turns): it reported the dialog closed while Chromium had no file, which is how the confirm steps above were found.

## Amendment 27 (2026-12-11): ask a person for help, and type a secret the model never sees

The eval sets no longer find where agents fail: Haiku 5.5 passes all 25 desktop tasks at about $0.01 each (`scripts/agent-eval/README.md`). Real desktop work stops at what those tasks leave out: a sign-in, a two-factor code, a CAPTCHA, a confirmation a person must give. Browser sessions already send CAPTCHAs to a person (ADR-20261202083459 §3) and keep API keys out of the guest (ADR-20261208174206); desktops had neither. Owner decisions (2026-12-11): typed secrets are bound to the sites they may be typed into; a credential may hold a TOTP seed; a help request notifies like a browser CAPTCHA; and the request returns at once.

### 1. `request_help`

1. **The action.** `gregale_desktop` takes `request_help` with a `reason`: `sign_in`, `verification_code`, `captcha`, `confirmation` or `other`. It is recorded as kind `desktop_request_help`, with the reason in the action's `text`. The reason is one of these words, never the model's own text: the notification goes to a person's email and channels, and a prompt-injected agent must not write into them.
2. **The guest.** vmmd runs `gregale-desktop act -- request-help`. It writes `/tmp/gregale-desktop/help.json` (`since`), and prints one JSON line: `asked: true`, `origin` (the scheme, host and port of the focused Chromium page, or empty) and `controlled` (whether a person is already connected to the interactive view).
3. **The notification.** When agentd records the end of a successful `desktop_request_help`, it inserts a row in `sandbox_browser_challenges` with `kind = 'desktop_help'`, the reason and the origin, at most once per session per `SandboxBrowserChallengeNotifyIntervalSec` (900 s), as for a CAPTCHA. meterd's notifier sends it to the account holder's email and to the channels bound for CAPTCHA alerts (`gregale sandbox browser captcha-channels`, which now covers both). The message names the session, the reason, the site and how to open the interactive view: `gregale sandbox session watch <id>` (new: it prints the view's URL with its preview token, `--view-only` for 6081), `desktop.stream.getUrl()` in an SDK, or `GET /v1/sandboxes/<id>/ports/6080`. It never carries a token. Sandbox lifecycle webhooks, when they ship, carry it as `sandbox.desktop.help`.
4. **The answer.** The tool answers at once: "A person has been asked to help (sign_in) in the desktop's live view. While they are connected, actions that use the mouse or keyboard are refused; take a screenshot later to see whether they are done." The agent gets no live link (ADR-20261128180713 §1).
5. **A person holds control.** While `help.json` exists and a client is connected to the interactive view's VNC port (5900), `gregale-desktop act` refuses every action that uses the mouse or keyboard (everything but `screenshot`, `windows`, `window`, `cursor`, `size`, `tree`, `find-text` and `request-help`) with exit code 75 and `a person is using this desktop in its live view; take a screenshot after they hand back`. Without a help request nothing changes, so a person who watches on 6080 while an agent works, as today, does not stop it. `start`'s hand-back watch (amendment 10) removes `help.json` when the last client leaves, and so does a request older than `SandboxDesktopHelpHoldSec` (1800 s), so a session is never held by a request nobody answered.

### 2. `type_secret`

1. **The credential.** A session's `credentials` (ADR-20261208174206 §1) take `use: "type"`, beside the default `"broker"`:
   ```json
   {"use": "type", "name": "acme", "hosts": ["login.acme.com"], "secret": {"group": "acme", "key": "PASSWORD"}}
   {"use": "type", "name": "acme-2fa", "hosts": ["login.acme.com"], "totp": true, "secret": {"group": "acme", "key": "TOTP_SEED"}}
   ```
   - `name` (`^[a-z0-9][a-z0-9_-]{0,63}$`, unique among the session's typed credentials) is what the agent asks for. It takes no `env`, `headers` or `query`, and no placeholder is drawn: the value is typed, never swapped.
   - `hosts` are the sites it may be typed into, with the broker's rules (a name matches itself, `*.name` every name below it). They join the session's allow list as a broker credential's hosts do (§7), and an agent's own credentials need explicit account allow rules (§8).
   - The value comes from a secret group or inline, as for a broker credential, but is 1 to 4,096 bytes of printable ASCII (a password can be shorter than the broker's 8-byte floor; secretd keeps its own floor for group values).
   - With `totp: true` the value is a TOTP seed: base32 (spaces and `=` ignored, either case) of 10 to 64 bytes. vmmd types the current code instead (RFC 6238: SHA-1, 6 digits, 30 s steps).
   - Only a `desktop` session takes typed credentials; any other preset is refused.
2. **Sealing and transport.** Typed credentials ride in the session's existing sealed blob, as `typed` beside `credentials` (`api.SandboxCredentialsSealed`), so no column, claim or frame changes. The broker CA is made only when the session has a broker credential, and vmmd registers a broker and installs egress trust only then. A network update that replaces the credentials of a session with typed credentials is refused for now (it would have to carry them over).
3. **The action.** `type_secret` with `name`, recorded as kind `desktop_type_secret` with the name in `text`. The value never enters the action row, its result, a log or the guest's argv. vmmd opens the session's sealed blob for the action, finds the credential (or the code for a TOTP seed), and runs `gregale-desktop act -- type-secret --name NAME --site HOST...` with the value on standard input. It is refused inside `steps` (amendment 23) for now.
4. **The guest's checks.** `type-secret` reads the value from standard input and types it only when:
   - the focused element is an editable text field or password field of Chromium's active window, read through the accessibility tree (amendment 9). Chromium is one program for all its windows and an inactive window keeps its own focused element, so only the active window is read;
   - every page from that field's frame up to the tab is `https` and its host matches one of the sites. An `https` login frame inside another site's page is refused unless that site is listed too;
   - no person holds control (§1.5).
   Otherwise it fails naming what it found (the page's host, the focused element's role), never the value. It types with `xdotool type --file -`, so the value stays out of argv. While it types it marks `/tmp/gregale-desktop/typing`, and the session recording (amendment 7) skips frames while the mark exists. It prints `typed`, `name`, `site` and `field` (`password` or `text`).
   - The guest is the customer's own and untrusted. The checks keep a misled agent from typing a credential into the wrong page; they do not hide the value from code running in the session, which could read the screen, the keyboard or Chromium's memory. A page that shows a password field's text (a "show password" toggle) shows it to the next screenshot too. The docs say so.
5. **Answers.** The tool answers `typed credential acme into the password field on login.acme.com` and the screen. The model sees the names of the session's typed credentials, their sites and whether each is a TOTP seed (`gregale_desktop`'s session view and the actions API), never a value.

### 3. Surfaces

- **`gregale_desktop`:** `open` takes `credentials` (group-sourced typed credentials only, ADR-20261208174206 §8), and the tool takes `request_help` and `type_secret`.
- **The actions API** (`POST /v1/sandboxes/{id}/actions`) takes `desktop_request_help` (`reason`) and `desktop_type_secret` (`name`) on a desktop session, so SDK and MCP users get both. Other desktop actions stay `gregale-desktop` commands run through exec.
- **MCP:** `gregale_act_sandbox_desktop` takes `request_help` and `type_secret` through the actions API. `gregale_create_sandbox` passes `use: "type"` credentials, group-sourced only.
- **CLI:** `gregale sandbox session create --type-credential NAME=GROUP/KEY@SITE[,SITE][:totp]` and `--type-credential-value NAME=ENV@SITE[,SITE][:totp]` (the value from the local environment variable ENV, never argv); `gregale sandbox session watch ID [--view-only]`.
- **SDKs:** the E2B shims' `Desktop` gains `requestHelp(reason)` and `typeSecret(name)` on the actions API (a later slice).

### 4. Limits (`pkg/api/limits.go`)

| Limit | Value |
|---|---:|
| `SandboxDesktopHelpHoldSec` | 1800 |
| `SandboxTypedCredentialValueMaxBytes` | 4,096 |
| `SandboxTypedCredentialTOTPSeedMinBytes` / `MaxBytes` | 10 / 64 |

Typed credentials count against `SandboxCredentialsMax` (20 per session).

### 5. Rollout

- Migrations: the action kind CHECK v12 (`desktop_request_help`, `desktop_type_secret`, NOT VALID, then validated), and `sandbox_browser_challenges.kind` and `.reason`, expand-only.
- apid offers `request_help` with `FAAS_AGENT_DESKTOP_HELP=1`, and typed credentials and `type_secret` with `FAAS_AGENT_DESKTOP_TYPE_SECRET=1` (which needs `FAAS_SANDBOX_CREDENTIALS` too). Both go on once meterd, agentd and vmmd run this release and the new desktop image is staged: an older meterd would send a help request as a CAPTCHA email, an older vmmd refuses the kinds, and an older image has neither command.
- A metal check before the type switch goes on: a desktop with a typed credential for a local `https` test host types it into a password field, refuses another host's page and a non-field, and the value appears in no action row, log or recording frame.

**Rejected:** a separate credential store for desktops (the broker's credentials, secret groups and sealing already do it); typing through the broker's placeholder swap (the broker never rewrites bodies, ADR-20261208174206 rejected alternatives, and a placeholder cannot be a TOTP code); a free-text help message from the model (it would reach a person's inbox from Gregale's address); holding every action while anyone watches on 6080 (people watch an agent work there today).

## Amendment 28 (2027-01-02): LibreOffice in the desktop image

Owner decision, 2027-01-02. Runs take files in and hand files back (ADR-20261215080439 amendments 8 and 9), but the desktop had no program for spreadsheets, documents or slides.

1. **The image.** It gains LibreOffice Calc, Writer and Impress with the GTK interface, fonts with the metrics of Calibri and Cambria (Carlito, Caladea), and Noto's Chinese, Japanese and Korean fonts. It grows from 456 to 681 MB compressed and from 1.71 to 2.43 GB on disk (arm64 Docker host, linux/amd64 image). It is one read-only base per node (amendment 2), so sessions store none of it, and a desktop reads the files only when a program opens them. There is no PDF viewer: Chromium opens PDFs, and `mimeapps.list` makes it the default, because LibreOffice registers for PDF and plain text too.
2. **Settings for an agent** (`libreoffice.xcd`, system-wide; a user's own settings win). Every desktop is new, so what LibreOffice shows once is shown every time: the welcome wizard, tips, release notes and the slide template chooser are off. So is the question about keeping the Excel or Word format at each save.
3. **What is typed is what is saved.** Completion and automatic correction are off. By default typing `App` under `Apple` saved `Apple`, `TWo` became `Two`, `1/2` became `½` and straight quotes became curly ones, with nothing to tell the agent. A spreadsheet still reads `00123` as a number, as Excel does.
4. **No lock files.** One person uses a desktop, and a run hands everything in `/workspace/outputs` to the customer, `.~lock.orders.xlsx#` included.
5. **No recovery window.** Runs end and profiles are saved (amendment 10) with programs open, after which LibreOffice opens its recovery window instead of the file. `/usr/local/bin` has its commands with `--norestore --nologo`.
6. **The tree of a spreadsheet.** A sheet has 16,384 cells in each row, so the first 500 children were all in row 1 and the tree showed one row. `tree` now asks for the cells at the corners of what shows and lists the cells between them that hold something or have focus. Past row 131,072 a cell's index does not fit the accessibility bus's integers, so a cell's step in a ref's path is its row and column.
7. **Places.** Until the first mouse event in a new window, LibreOffice reports everything in its root pane a menu bar's height (27 pixels) too high, more than a row, so a click on a cell acted on another one. The pane fills the panel around it, whose place is right; the difference corrects everything inside.
8. **`set_text` on a cell** clicks it and types over it, then presses Return, or Delete for no text. The path for editable text without its own set operation presses ctrl+a, which in a sheet selects every cell.
9. **`open` and `launch`** wait for LibreOffice to load the file, not only for its window.

Rollout: the tool descriptions name LibreOffice from this release, so the release pins the image built from it (`release.sandbox_desktop_digest`). On an older image, launching one answers that there is no program of that name.

**Rejected:** a second desktop image with office programs (a choice every caller would have to make, and a second base to stage, scan and warm, to save disk that is shared already); LibreOffice Base and Math (no use in the runs seen); a PDF viewer (Atril adds 380 MB).
