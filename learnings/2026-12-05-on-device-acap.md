# On-device ACAP findings — C1710, AXIS OS 12.11.147 (2026-12-05)

Package: `C17_Presenter_Timer_1_0_0_aarch64.eap` (3.5 MB), built with `axisecp/acap-native-sdk:12.11.1-aarch64-ubuntu24.04`, static Go binary (`CGO_ENABLED=0`, `GOARCH=arm64`), `acap-build --build no-build`.

## Packaging
- `acap-build` normalised `schemaVersion` 2.0.0 → **2.2.0**, added `architecture: aarch64`, and injected `compatibleOsVersions.min = 12.11.147` (the SDK's OS) — the floor equals the device's firmware, so SDK 12.11.1 is the right image for this unit; SDK 13.0.0 would refuse it.
- SDK 12.11 still writes `package.conf`/`param.conf` into the `.eap`; `manifest.json` inside the package is mode 0600 (acap-build's choice; install works).
- `AllowUnsigned` had to be set to true on this dev unit (approved by the owner on 2026-12-05). **Revert it** (`config.cgi?action=set&name=AllowUnsigned&value=false`) or sign the package before production.
- `control.cgi?action=start` right after `upload.cgi` answers `Error: 6`: the upload already (re)started the app. Not a failure.

## Runtime
- Reverse proxy: four `http` entries (admin/op/view/public) and one **`ws://localhost:2017`** entry (`voice`) to the same loopback port all work. Apache forwards the full URI. SSE streams through without buffering.
- **Apache forwards the `Authorization` header** to the app, so the audit log can name the device account (e.g. `root`) for Basic and Digest logins.
- **Apache adds its own Content-Security-Policy to every proxied response** (`default-src 'self'; connect-src 'self' https://*.google-analytics.com … https://*.axis.com mediastream: blob:; style-src 'self' 'unsafe-inline'; …`). Browsers enforce every CSP they receive, so a page served by the device can never open a WebSocket to `generativelanguage.googleapis.com`. → Voice is relayed through the app (`/local/c17timer/voice/ws`), which also keeps the provider key on the device. Same-origin `wss:` is allowed by `'self'`.
- Local VAPIX: D-Bus `GetCredentials` (dynamic user, method declared in `resources.dbus.requiredMethods`) + `http://127.0.0.12` with Basic auth works from a pure-Go client (godbus); display, siren-and-light and media clips all answer.
- The device reached Gemini Live (`wss://generativelanguage.googleapis.com/...BidiGenerateContent`, header `x-goog-api-key`) from the ACAP; TLS trust worked.
- Restart recovery verified live: reinstalling while armed brought the app back armed, mid-slot, and the display was refreshed within 3 s.
- Unattended handoff verified: "Welcome & goals" completed at its end and "2026 in review" started automatically; 400+ display updates at 1 Hz without a failure.

## MCP
- `POST https://<device>/local/c17timer/op/mcp` with HTTP Basic (device operator account) works for initialize/tools/list/tools/call; no credentials → 401 from Apache.
