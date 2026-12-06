# Gate 0 — suitability assessment

Per [acap-project-suitability.md](https://github.com/mrdnlabs/axis-acap-guidance/blob/main/standards/acap-project-suitability.md).

| Question | Outcome | Notes |
|---|---|---|
| 1. Human safety | **CAUTION (resolved)** | A meeting timer has no safety function, but the C17 is also a mass-notification device. Mitigation: dedicated demo/meeting unit; runbook forbids installing on a live safety speaker; the app only drives the display while armed and releases it on disarm/stop. |
| 2. Privacy | **CAUTION (resolved)** | Agenda titles and presenter names; voice audio goes from the moderator's phone to Google via the device relay. Nothing is recorded or retained by the app; private notes never leave the device; voice is off by default, presenter-name sharing can be disabled, rehearsals use the synthetic agenda. |
| 3. Mission criticality | **GO** | If the app stops, the projector/phone timers and a manual moderator take over; the meeting continues. |
| 4. Regulatory | **GO** | Internal operational utility. |
| 5. Scope | **CAUTION (resolved)** | "This ACAP runs a live meeting agenda on a C17 display speaker." The SRS adds editing, MCP and voice; these are adapters over one command layer, one room and one speaker, no multi-device orchestration. |
| 6. Axis technology fit | **GO** | Device-hosted logic using VAPIX display/LED/clip APIs, D-Bus credentials and the AXIS OS reverse proxy; the only external service (voice) is optional. |

Overall: proceed, with the mitigations above documented in the runbook and security audit.
