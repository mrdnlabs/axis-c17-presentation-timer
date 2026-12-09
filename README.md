# C17 Presenter Timer

This ACAP runs a live meeting agenda on an AXIS C17 display speaker and keeps the presenter countdown, the room projector and the moderator controls in step from one authoritative schedule.

- **Presenter** — the C17 shows a large `MM:SS` countdown, turns amber near the end and shows `TIME` in red when held past the deadline; the signalling LED follows (green → yellow → red); optional quiet chimes at 10/5/1 min.
- **Moderator** — phone or laptop: Hold / Release, Next, Undo, Mute, a timeline editor (move single boundaries, whole slots or mixed selections with preview → apply), CSV import, and live voice control with Gemini 4 Live.
- **Room** — a read-only projector page with Now, Up next and revised times.
- **Agents** — an MCP server exposing the same commands (Claude Code, Claude Desktop, other MCP clients).

Watch the [one-minute explainer video](https://github.com/mrdnlabs/axis-c17-presentation-timer/releases/download/v1.0.0/c17-presenter-timer.mp4).

Requirements: `axis-c17-presenter-timer.md` (SRS). Design decisions: [docs/architecture.md](docs/architecture.md). UX prototype and interaction spec: [design/](design/).

## How it works

A single static Go binary runs on the device behind the AXIS OS Apache reverse proxy, which provides TLS and device-account authentication; the app derives the caller's role from the proxy path (`admin`, `op`, `view`, optional anonymous `public`). The engine owns the agenda, runtime state machine, revisions, undo and cue rules, and recomputes everything from the clock (no decrementing counters). Every write — buttons, MCP, voice — goes through one command layer with preview → compare-and-set apply. An output worker turns the state into display text (`speaker-display-notification` API), LED patterns (`siren-and-light` API) and media clips, using local VAPIX credentials from D-Bus. Browsers get authoritative snapshots over Server-Sent Events and animate countdowns locally. Voice is relayed through the device to Gemini Live because AXIS OS adds a Content-Security-Policy that stops pages from talking to Google directly.

## Prerequisites

| | |
|---|---|
| Devices | AXIS C1710 or C1720 Network Display Speaker (NXP i.MX 8M Mini, **aarch64**). Tested: C1710, AXIS OS **12.11.147**. |
| AXIS OS | 12.11 or later with the `.eap` built on SDK 12.11.1; AXIS OS 13 needs a build on SDK 13.0.0 (`-SdkVersion 13.0.0 -UbuntuVersion 26.04`) and a signed package. |
| Device APIs | `speaker-display-notification` v1 (display), `siren-and-light` v2 (LED), `mediaclip.cgi` (audio). Discovered at runtime; missing ones degrade to the remaining outputs. |
| Signing | AXIS OS 12: signed package, or `AllowUnsigned=true` on a dedicated dev unit. AXIS OS 13: signed package (or Developer Mode). |
| Build host | Docker (Desktop) — builds use `golang:1.27` and `axisecp/acap-native-sdk` images. PowerShell for the scripts. |
| Voice (optional) | A Gemini API key stored on the device, outbound HTTPS from the device to `generativelanguage.googleapis.com`, a phone that trusts the device's HTTPS certificate (microphone access requires HTTPS). |

Use a **dedicated** speaker: the display API supports only one controller, so do not install this on a speaker that carries live safety notifications, and check that device rules or AXIS Audio Manager Pro schedules do not drive the same display during the show.

## Build

```powershell
./scripts/build-acap.ps1
```

Produces `dist/C17_Presenter_Timer_<version>_aarch64.eap` (≈3.5 MB). Options: `-Arch armv7hf`, `-SdkVersion 13.0.0 -UbuntuVersion 26.04`, `-Version 1.2.0`, `-Vendor "Your Org" -VendorId 0a1b2c3d4e -AppId 123456` (for signing, see below). The Docker build runs the Go test suite first and fails if it fails. Equivalent raw command:

```powershell
docker build --no-cache --target export --output type=local,dest=dist --build-arg ARCH=aarch64 --build-arg SDK_VERSION=12.11.1 --build-arg VERSION=1.0.0 .
```

## Sign

AXIS OS 12 installs only signed apps unless `AllowUnsigned` is on, and AXIS OS 13 requires them.

1. Register the app in the [ACAP Service Portal](https://www.axis.com/partner_pages/compatible_applications/#/applications), which is for Axis Technology Integration Partner members. Others can use the [ACAP Signing Service](https://www.axis.com/support/acap-signing). The app's page lists its application ID and vendor ID. The vendor name must match the one Axis has on record.
2. Build with those values: `./scripts/build-acap.ps1 -Vendor "Your Org" -VendorId <vendor ID> -AppId <application ID>`.
3. Upload the `.eap` under **Sign package**. The signed copy downloads as `signed_<name>.eap`: the same package with the signature appended.

A device running an unsigned build refuses the signed package as an upgrade, because the vendor ID differs (`upload.cgi` "Error: 27"). Remove the app first, then install the signed package. Removing the app deletes its data, so save it first:
- settings: `get_config`, restored with `set_config`;
- agenda: `export.csv`;
- audit log: `audit`.

After reinstalling, store the voice key again with `set_secret`.

## Install

1. Put a dev-only device account in `.env.devices` (git-ignored; see `.env.devices.example`).
2. Deploy and check health:

```powershell
./scripts/deploy.ps1
```

The script uploads with `upload.cgi`, starts the app and reads `/local/c17timer/view/api/health`. Or upload the `.eap` in the device web UI under **Apps**. Signed packages are attached to each [GitHub release](https://github.com/mrdnlabs/axis-c17-presentation-timer/releases); install one with `./scripts/deploy.ps1 -Eap <file>` or under **Apps**.

For hands-on testing, load a demo agenda that starts now (one talk already running about seven minutes from its end, then talks, a break, a gap, lightning talks, Q&A and a close; two presenters named Mark). It replaces the schedule and show history, and keeps the armed state. Near midnight the agenda is cut to fit the day, because a slot cannot run past midnight:

```powershell
./scripts/demo-agenda.ps1            # local dev server (simulator)
./scripts/demo-agenda.ps1 -Device    # the device in .env.devices
```

## Use

| URL (on the device) | Account | Purpose |
|---|---|---|
| `https://<device>/local/c17timer/op/` | operator or admin | Moderator (desktop and phone) |
| `https://<device>/local/c17timer/view/` | viewer or higher | Room projector |
| `https://<device>/local/c17timer/admin/` | admin | Setup: outputs, cue clips, voice key, rehearsal tools, audit log |
| `https://<device>/local/c17timer/public/` | none | Anonymous projector, **off** unless enabled in Setup |
| `https://<device>/local/c17timer/op/mcp` | operator (Basic over HTTPS) | MCP endpoint (`view/mcp` read-only, `admin/mcp` admin tools) |

Typical flow: import the CSV (template at `op/api/template.csv`; contract: `start,end,title[,presenter,type,date,notes]`, explicit IANA time zone) → check the preview → **Arm show** → the schedule drives the C17 unattended; moderators intervene with Hold, Next, Undo and edits. See [docs/runbook.md](docs/runbook.md) for the event-day procedure.

## Configuration

All settings are in **Setup** (`admin/`) and stored in the app's `localdata/config.json`; provider keys are write-only and stored separately (`localdata/secrets.json`, mode 0600).

| Section | Settings (defaults) |
|---|---|
| Event | default import time zone (`America/Chicago`) |
| Cues | thresholds 600/300/60 s with levels normal/warning/final and a media clip each (−1 = silent, the default), zero cue (off), slot types with a countdown (talk, qa, other), TIME linger after a slot runs out into a gap (30 s; not after Next or an edit that ends it) |
| Display | enabled, mode `seconds` (`MM:SS`) / `minutes` / `cues`, text size `large`, expiry 3000 ms (stale digits clear ~2 s after the app stops), colours per level, text-only fallback, break and "NEXT 14:30" frames ("NEXT" only when the next slot is today; an agenda armed ahead of its day leaves the device's idle screen), display brightness (`device` = left as set on the device, the default; `adaptive`; or `fixed` level 1–7, applied to the device as soon as it is saved) |
| Light | enabled, function (auto = `SignalingLED`, never a strobe), priority 5, pattern/colour/brightness (intensity) per level (steady green 1 → yellow 2/3 → red 3; a saved change shows at once, also during a show) |
| Audio | enabled, clip volume (device default) |
| Voice | off by default; provider `gemini`, model `gemini-4-live`, voice `Kore`, language `en-US`, idle close 45 s, share presenter names |
| Room | anonymous view (off), countdown on projector (off), presenter names (on), upcoming rows (6) |

## Development

```powershell
docker run --rm -v "${PWD}:/src" -w /src golang:1.27-bookworm go test -race ./...
docker run --rm -v "${PWD}:/src" -w /src -e GOOS=windows golang:1.27-bookworm go build -o bin/c17timer.exe ./cmd/c17timer
./bin/c17timer.exe -dev                       # http://127.0.0.1:8017/local/c17timer/  (simulated C17)
./bin/c17timer.exe -dev -device http://<c17>  # drive a real C17 from the laptop (credentials from .env.devices)
./bin/c17timer.exe -dev -secrets-env .env     # voice with a local Gemini key (gemini_api_key=…)
node scripts/voice-smoke.mjs                  # typed voice round-trip through the relay
node scripts/voice-e2e.mjs                    # real model + real phone bridge: edit held until confirmed, then committed
node --test scripts/test-voice-bridge.mjs     # voice bridge safety rules (no browser, no network)
./bin/c17spike.exe -env .env.devices          # hardware capability spike → spike-reports/
```

`-dev` uses a simulator, `./dev-data`, and loopback only; `-dev-users users.json` emulates Apache's per-role Basic auth. Layout: `cmd/` (app, spike), `internal/` (agenda, engine, csvimport, clock, store, config, presenter, device, vapix, server, mcp, voice), `web/static/` (UI, no build step), `acap/` (manifest, settings page), `scripts/`, `docs/`, `learnings/`, `video/` (the explainer video, drawn in JavaScript: `node video/capture.mjs` takes screenshots from the dev server, `node video/render.mjs` renders the MP4; needs Chrome and ffmpeg).

## Known limitations

- The display API is single-controller ("no coexistence"); device rules, AXIS Audio Manager Pro or another app can overwrite the display. The moderator UI shows output health and the last frame sent, not what another controller drew.
- The C1720's second face is not individually addressable through the documented API; one notification is assumed to drive both faces (verify on a C1720).
- Flicker at 1 Hz and readability at distance need a visual check on the real unit; `display.mode = minutes` or `cues` are the fallbacks.
- Voice needs outbound internet from the device and a phone that trusts the device certificate; Gemini 4 Live is a new model (released 2026-12-02) with a reported issue of occasionally speaking a tool call instead of calling it — the app detects this, retries once and the manual controls always remain.
- One room, one speaker per installation; overnight slots, recurring agendas and XLSX import are out of scope.
- Unsigned builds need `AllowUnsigned` (AXIS OS 12) or Developer Mode (AXIS OS 13); production use needs a signed package.

## License

MIT — see [LICENSE](LICENSE) (includes third-party notices).
