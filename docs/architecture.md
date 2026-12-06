# Architecture and decisions

> **One sentence:** This ACAP runs a live meeting agenda on an AXIS C17 display speaker and keeps the presenter countdown, the room projector and the moderator controls in step from one authoritative schedule.

Status: v1 implementation. Requirements: `axis-c17-presenter-timer.md` (the SRS). ACAP conventions: [mrdnlabs/axis-acap-guidance](https://github.com/mrdnlabs/axis-acap-guidance).

## 1. Hardware facts that shaped the design

| Fact | Source | Consequence |
|---|---|---|
| C1710 and C1720 both use an NXP i.MX 8M Mini (aarch64), 1 GB RAM, 1 GB flash, and support ACAP | Axis datasheets (2026) | One `aarch64` build serves both models; an `armv7hf` build is produced only for completeness |
| Display: 8.8" LCD, 1920×480, full colour; C1720 has two displays | Datasheets | Large static digits fit; per-side addressing is undocumented, so the spike verifies whether one call drives both faces |
| Display API `speaker-display-notification.v1` is **beta**, admin-only, and "doesn't support coexistence" | VAPIX docs, C17 integration guide | Only this app may drive the display while armed; the app stops its notification on disarm/shutdown and the docs warn against installing on a live safety speaker |
| Text sizes are only `small`/`medium`/`large`; colours are `#RRGGBB`; `duration` can be indefinite, N repetitions or N ms | VAPIX docs | Presenter frame = static `MM:SS`, `textSize: large`, optional short expiry so a crashed app cannot leave frozen digits |
| Signalling LED: `siren-and-light.v2` REST API, capabilities discovered from `GET /functions` (patterns, colours, intensity 0–5, speed 1–5, priority) | VAPIX docs | LED colours/patterns are discovered at runtime per firmware, never assumed; a missing capability degrades to text-only |
| Audio clips: `mediaclip.cgi?action=play&clip=N`, options discovered from `Properties.AudioClip.PlayOptions` | VAPIX docs | Cues play pre-uploaded clips; volume/output options are used only when the device advertises them |
| AXIS OS 13 requires signed ACAPs and manifest schema 2.x; SDK 13.0.0 requires AXIS OS ≥ 13.0.114 | ACAP 13.0 release notes | Build is parameterised by SDK version; schema 2.x manifest; signing via the Axis signing service, Developer Mode for unsigned testing |

## 2. Components

```
 phone / laptop / projector browsers          MCP clients (Claude etc.)
        │ HTTPS + device auth (Basic/Digest)          │ HTTPS + Basic (device account)
        ▼                                             ▼
 ┌──────────── AXIS OS Apache (TLS, auth, access level per path) ─────────────┐
 │ /local/c17timer/admin/*  admin    /local/c17timer/op/*   operator          │
 │ /local/c17timer/view/*   viewer   /local/c17timer/public/* anonymous (off) │
 └───────────────────────────────┬────────────────────────────────────────────┘
                                 │ reverse proxy → http://localhost:2017
 ┌───────────────────────────────▼────────────────────────────────────────────┐
 │ c17timer (single static Go binary)                                         │
 │  server ─ role-by-path, CSRF/Origin, JSON commands, SSE, static UI         │
 │  mcp    ─ Streamable HTTP JSON-RPC, tools filtered by role                 │
 │  voice  ─ relays Gemini Live for the phone (key never leaves the device)  │
 │         │                                                                  │
 │  engine ─ ONE command layer: schedule edits, preview/apply, undo,          │
 │           runtime state machine, cue tracker, revisions, request dedupe    │
 │  agenda ─ pure model + validation     csvimport ─ pure parser/validator    │
 │  clock  ─ agenda clock: wall time anchored to a monotonic source           │
 │  store  ─ atomic JSON in localdata/, data version, audit ring              │
 │  presenter ─ pure render: snapshot → display text/colours, LED level        │
 │  device ─ output worker: latest-wins, bounded retries, health per channel  │
 │           adapters: VAPIX (display, light, audio) | simulator              │
 │  vapix  ─ local client: D-Bus GetCredentials → http://127.0.0.12           │
 └────────────────────────────────────────────────────────────────────────────┘
```

Manual UI, MCP and voice all call the same `engine` command functions. Voice and MCP are adapters; neither holds agenda state.

## 3. Decisions

### ADR-1 Language: Go, pure static binary
The Axis SDK officially lists C/C++, but this app is dominated by HTTP, JSON, SSE, time-zone arithmetic and a non-trivial state machine. A memory-safe language with a strong standard library (net/http, encoding/json, `time` with embedded tzdata, monotonic clock) removes most of the risk the security audit checks for in C. `CGO_ENABLED=0` makes the binary independent of the SDK sysroot; the official `axisecp/acap-native-sdk` image is still used for `acap-build` packaging and manifest validation. Dependencies are limited to `godbus/dbus` (pure Go D-Bus client) and `x/crypto/x509roots/fallback` (CA roots if the device store is unavailable).

Trade-off: AXParameter (a C library) is not used. Settings live in the app's own `localdata/` JSON, edited through the app's admin page; provider API keys live in a separate `0600` file and are write-only through the API (`configured: true/false`), which is option (b) in the guidance's credential-storage section.

### ADR-2 Web exposure: Apache reverse proxy, role by path
The server binds to loopback only. The manifest declares four `reverseProxy` entries pointing at the same port with different `access` levels. Apache authenticates (device accounts, TLS) and forwards the full URI unchanged; the app derives the caller's role from which prefix the request arrived on (`admin` ⊇ `op` ⊇ `view`; `public` is read-only and disabled unless an admin enables the anonymous room view). The app never implements password checks on the device. The username, when Apache forwards an `Authorization` header, is used only as the audit-log actor (password never parsed beyond the username).

Writes additionally require: `POST`, `Content-Type: application/json`, an `X-CSRF-Token` obtained from an authenticated `GET …/api/session`, and an `Origin` (when present) matching the forwarded host. MCP requests are exempt from the CSRF token (non-browser clients) but not from the Origin check.

A development mode (`--dev`) serves the same paths on `127.0.0.1` without Apache; it can optionally enforce Basic auth per prefix from a local users file to exercise role separation. It refuses to bind a non-loopback address without TLS and a users file.

### ADR-3 Local VAPIX
`com.axis.HTTPConf1.VAPIXServiceAccounts1.GetCredentials` over the system D-Bus (dynamic ACAP user, method declared in `resources.dbus.requiredMethods`), credentials held in memory only and re-fetched on start or on a 401, requests sent to `http://127.0.0.12` with Basic auth (Digest if challenged), no redirects followed.

### ADR-4 Time model
All agenda times are absolute instants; the agenda carries an explicit IANA time zone used only for parsing and display. The engine never decrements counters. Each evaluation computes state from `now`, where `now` is the **agenda clock**: wall time anchored to Go's monotonic reading. Small NTP slews are absorbed; a disagreement above 2 s between wall and anchored time is treated as a clock correction: the anchor is reset, the event is logged and published, and cue thresholds crossed by the jump are marked as fired silently. A clock earlier than 2026-01-01 is "invalid": the app refuses to arm and, if it boots armed with an invalid clock, it disarms itself and surfaces the reason. Optional rehearsal offset (admin, only while disarmed) shifts the agenda clock for full-show rehearsals and is shown on every view.

### ADR-5 Runtime state machine (armed)
- **Completed is final.** A slot that has been completed, advanced past or bypassed never becomes active again; this is what stops a manually advanced show from switching back at an original boundary.
- **Scheduled activation:** with no current slot and no hold, the first uncompleted slot whose window contains `now` becomes active. Uncompleted slots whose windows ended before it are marked *missed*.
- **Deadline:** the active slot's edited end. At the deadline the slot completes and evaluation continues (adjacent slot → automatic handoff; gap → idle "Next at HH:MM"; none → end of day).
- **Hold** inhibits the automatic handoff for the current slot (or, in a gap, inhibits the next automatic start). The countdown keeps running; at the deadline the presenter sees `TIME` until Release or Next. Hold is not a pause.
- **Release** clears the hold and re-evaluates against the schedule now (it may jump to the slot scheduled now; skipped slots are marked missed).
- **Next** completes the current slot (`advanced`) and activates the next uncompleted slot *now*, keeping its scheduled end (early Next gives it more time). If that slot's scheduled end has already passed, it is activated with an automatic hold (it shows `TIME`) and a warning, rather than flashing past; the automatic hold clears as soon as an edit gives the slot a future end. `advance` takes `expected_current_slot_id` so a double press cannot skip two slots.
- **Disarmed:** nothing drives the C17 and no history is recorded; views show what *would* be active.

### ADR-6 Cues
Per-activation tracker, persisted. Thresholds (default 10/5/1 min, optional zero) are evaluated on each tick:
- A threshold already at or below the remaining time when a slot is activated is marked fired silently (a 3-minute slot never plays the 5- or 10-minute cue).
- Each threshold fires at most once per activation; extending a slot never re-arms it.
- If one evaluation step crosses several thresholds because of an edit, only the lowest crossed threshold sounds; if the step crossed them because of a clock correction or reboot recovery, none sound.
- Zero cue: only when the slot is still active at its deadline (held, or no immediate successor). At a deadline/handoff collision the new slot wins and the previous slot's `TIME` is never drawn over it.
- Audio is globally mutable; visual state is recomputed immediately after any edit.

### ADR-7 Presenter output
A pure renderer turns the snapshot into a frame `{text, textColor, backgroundColor, size, level, ledLevel}`; the output worker diff-sends frames: display text at most once per second (coalesced, latest wins, single request in flight), LED only on level change, audio only for fresh cue events (dropped if older than 2 s, so no stale backlog). Bounded retries with backoff, health per channel (display, light, audio) published to the moderator UI. Display modes: `seconds` (MM:SS), `minutes` ("12 MIN"), `cues` (only "5 MIN LEFT" / "1 MIN LEFT" / "TIME") as fallbacks if the hardware spike finds per-second updates unreadable. A simulator adapter renders the same frames for development and is always shown in the moderator UI as "what the presenter sees".

### ADR-8 Browser updates
Server-Sent Events plus HTTP commands. Every change publishes a full snapshot with a monotonically increasing `seq`; clients ignore lower `seq`. Heartbeat every 5 s carries server time (clock-offset estimation and liveness). On connect or reconnect the client fetches `…/api/snapshot`. Clients animate countdowns locally from the authoritative deadline and server-time offset; they never decide transitions. After 12 s without data a view shows a visible stale indicator; after repeated SSE failures it falls back to polling the snapshot every 2 s.

### ADR-9 Edits: preview → apply, compare-and-set
Every schedule mutation (shift, set times, insert, remove, update details, undo) is computed as a pure function over the current schedule, producing a normalized operation, a diff, conflicts and warnings. `preview_change` stores the result under a short-lived token (120 s) bound to the schedule revision. `apply_change` succeeds only if the revision is unchanged (else `stale_preview`), all warnings requiring acknowledgement were acknowledged, and the request id was not already used (a repeated request id returns the original result). Undo restores the "before" values of the last change if no later change touched the same slots, as a new revision; it never touches runtime history.

### ADR-10 MCP
Streamable HTTP per the 2025-11-25 revision (also accepts 2025-06-18 and 2025-03-26): `initialize` → `notifications/initialized` (202) → `tools/list` / `tools/call`; JSON responses (no server-initiated stream, `GET`/`DELETE` → 405), stateless (no session id). Tool list depends on the path's role. A request declaring the 2026-07-28 protocol receives `UnsupportedProtocolVersion` (-32022) naming the supported versions, so dual-era clients fall back. Authentication is the device account (HTTP Basic over HTTPS through Apache), which MCP permits ("Authorization is OPTIONAL"; custom schemes allowed).

### ADR-10b Voice: Gemini 4 Live (primary), provider interface kept
Direction from the project owner (2026-12-05): use Google's **Gemini 4 Live** (`gemini-4-live`, released 2026-12-02, Live API `v1beta`) instead of the SRS's first candidate (OpenAI Realtime). The SRS already lists Gemini Live as an allowed alternative; the provider sits behind one small interface so OpenAI Realtime can be added without touching the command layer.

- **Relay, not direct.** Verified on the C1710: AXIS OS Apache adds its own Content-Security-Policy (no Google hosts in `connect-src`) to every proxied page, so a page served by the device cannot open the provider WebSocket. The phone therefore opens a same-origin WebSocket (`/local/c17timer/voice/ws`, a `ws://` reverse-proxy entry with operator access), and the app connects to Gemini Live (`wss://generativelanguage.googleapis.com/ws/…v1beta.GenerativeService.BidiGenerateContent`, header `x-goog-api-key`). The key never leaves the device and no ephemeral tokens are needed.
- The device sends the session setup itself (model, system instruction, tool declarations, voice, VAD, transcription); the relay forwards only `realtimeInput`, `toolResponse` and `clientContent` from the phone, so a tampered page cannot change the prompt or tool list. Nothing is recorded or retained.
- The phone page owns the allowlisted tool bridge that calls the same command API with `X-Origin: voice`; it owns request ids and acknowledgements (the model never sees those fields) and forces previews for edits.
- Audio: 16 kHz 16-bit PCM up (AudioWorklet, resampling with carry-over), 24 kHz PCM down (scheduled `AudioBufferSourceNode`s, flushed on `interrupted`).
- Tools are declared `BLOCKING` with the default (`MINIMAL`) thinking level so the model waits for the committed result before speaking; Gemini 4 Live only allows `BLOCKING` in that mode.
- Known model issue (forum, 2026-12-04, unresolved): Gemini 4 Live sometimes *speaks* a function call instead of emitting `toolCall`. The bridge watches the output transcript for tool-call-shaped text, never executes it, nudges the model once, and otherwise shows "Voice glitch — use the controls"; manual controls are always on screen.
- Multi-slot or live-slot edits are previewed, read back and confirmed (spoken "yes" while the diff is on screen, or a tap) before `apply_change`; a disconnect discards any pending preview. Hold and mute apply immediately.
- No continuous listening: the microphone runs only while the moderator has the mic on, and the session closes after 45 s without speech. Tools return minimal fields (IDs, titles, presenters, times); private notes never leave the device. Audio goes from the phone to Google, never through the C17.

### ADR-11 Persistence
`localdata/state.json` (agenda with baseline and edited times, revision, recent change log for undo, runtime incl. history, cue markers, hold, mute, armed), `localdata/config.json`, `localdata/secrets.json` (0600), `localdata/audit.jsonl` (bounded ring). Atomic write: temp file → fsync → rename → fsync dir, previous version kept as `.bak`. Writes happen only on commits and transitions (flash wear). Each file carries `dataVersion`.

## 4. HTTP surface

Base path on the device: `/local/c17timer`; `{scope}` is `admin`, `op`, `view` or `public`.

| Path | Min role | Purpose |
|---|---|---|
| `GET {scope}/` | scope | UI: `op` moderator (desktop + phone), `view`/`public` projector, `admin` setup |
| `GET {scope}/api/session` | viewer | role, user, CSRF token, server time, version, capabilities |
| `GET {scope}/api/snapshot` | viewer | full state, projected for the role (no notes/health for `view`/`public`) |
| `GET {scope}/api/events` | viewer | SSE: `snapshot`, `heartbeat` |
| `POST {scope}/api/cmd/{name}` | per command | shared command layer (table below) |
| `GET /voice/ws` (WebSocket) | operator | Gemini Live relay for the phone (reverse-proxy `ws://` entry) |
| `GET {scope}/api/export.csv` | operator | current schedule as CSV (formula-injection guarded) |
| `GET {scope}/api/audit` | admin | recent audit records |
| `POST {scope}/mcp` | viewer | MCP endpoint (tools filtered by role) |

Commands (`POST …/api/cmd/{name}`), JSON in and out:

| Command | Role | Notes |
|---|---|---|
| `get_runtime`, `list_schedule`, `find_slots` | viewer | read-only |
| `preview_change` | viewer | no write; returns token |
| `validate_import` | operator | parse + validate CSV; returns token |
| `apply_change`, `undo_change` | operator | CAS + request id |
| `set_hold`, `advance`, `set_muted`, `set_armed` | operator | explicit set semantics, idempotent |
| `apply_import` | operator (admin if armed) | replaces the schedule |
| `get_config`, `set_cue_config`, `test_output` | operator | test outputs are labelled and never automatic |
| `set_config`, `set_secret`, `clear_secret`, `set_rehearsal_clock`, `load_demo_agenda`, `reset_runtime` | admin | |

Response envelope: `{"ok":true,"result":…,"revision":N,"seq":N}` or `{"ok":false,"error":{"code":…,"message":…,"details":…}}`.

Error codes: `bad_request` 400, `unauthorized` 401, `forbidden` 403, `not_found` 404, `conflict` 409, `stale_preview` 409, `expired_preview` 410, `invalid_range` 422, `ambiguous_target` 422, `ack_required` 428, `rate_limited` 429, `unavailable` 503, `internal` 500.

## 5. Concurrency (security-audit item 7)

Execution contexts: HTTP handler goroutines; one engine tick goroutine (250 ms); one output worker goroutine per device; one SSE writer goroutine per client; two pump goroutines per voice session (phone → provider, provider → phone). Shared state:
- `engine.Engine.mu` owns agenda, runtime, previews, request-id cache and cue tracker. Commands and ticks take it; snapshots are immutable copies published after unlock. Persistence (small local file writes) happens under this lock so commits are durable before they are acknowledged and ordered; no network I/O is done under it.
- `device.Worker` owns its in-flight request; frames arrive through a single-slot mailbox (latest wins), cue events through a bounded queue (drop oldest, discard if stale).
- `server.Hub.mu` owns the SSE subscriber set; slow clients are dropped rather than buffered without bound.
Shutdown: stop accepting HTTP → stop ticks → stop the display notification and LED (best effort, 2 s) → flush state.
