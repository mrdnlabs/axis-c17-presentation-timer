# Hardware spike — AXIS C1710, AXIS OS 12.11.147 (2026-12-05)

Run with `bin/c17spike.exe -env .env.devices` from a laptop on the same LAN (HTTP + Digest under the default "recommended" auth policy). Full report: `spike-reports/` (git-ignored).

## Device facts (observed)
- AXIS C1710 Network Display Speaker, AXIS OS **12.11.147**, aarch64, SoC i.MX8MM.
- `Network.HTTP.AuthenticationPolicy=recommended` (Digest on HTTP, Basic on HTTPS); HTTPS enabled on 443.
- `AllowUnsigned=false` → an unsigned `.eap` is refused (`Error:2`). Options: Axis signing service (schema 2.x manifest, SDK ≥ 12.10) or enable unsigned apps on a dedicated dev unit.
- **AXIS Audio Manager Pro 5.2.50 is installed and running.** It can drive the display/strobe/speaker, so it can compete with this app for the display ("no coexistence"). Check its schedules before a show.
- Clock: NTP-correct, local zone Central (UTC−6, DST on).
- SDK choice: SDK 13.0.0 needs AXIS OS ≥ 13.0.114 → build with **SDK 12.11.1** for this unit.

## Display — `speaker-display-notification` v1 **1.1.0, state "released"** on this firmware
- Public docs still say beta; the device-hosted doc says released and adds a GET-able `active` property (admin).
- Device serves its own docs/OpenAPI: `/config/discover/apis/<api>/<ver>/doc.md` and `openapi.json` — prefer these over web docs.
- Static `large` text, 1 Hz replacement: p50 23 ms, p95 27 ms, 0 errors over 20 s.
- 3 s `duration.time` expiry refreshed at 1 Hz: `active` never went false (no gap). After refreshes stop, the notification cleared after ~2.0 s → default `display.expiry_ms = 3000`.
- `stop` → `active=false` within 10 ms; the device returns to its idle clock.
- Still to confirm **by eye**: flicker on each replacement; whether `MM:SS` large fits and reads at distance; C1720 second face.

## Display settings — `speaker-display-settings` v1
- `appearance` (idle clock colours, 24 h, seconds), `brightness` (adaptive 1–6), `powerSave.mode` (`alwaysOn` here). A power-save mode other than alwaysOn could blank the display mid-show → the app surfaces it.
- Brightness (checked later on 2026-12-05): `GET`/`PATCH /config/rest/speaker-display-settings/v1/brightness` with `{"data":{"adaptiveBrightness":false,"manualLevel":n}}`. Levels are 1–7 (`BrightnessRange`); this unit shipped adaptive 1–6 with manual 6. The ACAP's own VAPIX service account may read and patch it (admin-only properties). The device doc says adaptive brightness **pauses while a notification is shown**, i.e. for the whole countdown, so Setup offers a fixed level.

## Signalling LED — `siren-and-light` v2
- Functions: **`SignalingLED`** (powerMode **LIMITED**) and **`AudioLED`** (FULL; used by device profiles LiveStream/Recording/SIP — never drive it).
- Patterns on both: Off, Steady, Alternate, Blink, Pulse. Colours: red, green, blue, yellow, purple, turquoise, white — **no amber**.
- Under LIMITED power only `intensityLimited` [1–4] is valid (intensity 5 would be rejected).
- Start → `taskId`; `POST /functions/SignalingLED/tasks/{id}/stop` stops only our task (0 tasks left).
- Device has predefined profiles (Steady/Blink/Alternate on SignalingLED); the app does not modify profiles.

## Audio clips
- `MediaClip.MaxGroups=50`, `MaxUploadSize=10` (MB); formats au, mp3, opus, vorbis, wav.
- `PlayOptions=location,repeat,volume`; `StopClip=yes`.
- Built-in clips M36–M49 (e.g. M38 "Ding-dong"). `mediaclip.cgi?action=play&clip=38&volume=25` → `OK\nPlaying=/etc/audioclips/ding_dong.mp3` in 137 ms.
