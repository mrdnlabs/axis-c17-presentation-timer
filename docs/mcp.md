# MCP interface

The app is an MCP server over Streamable HTTP (protocol revision 2025-11-25; 2025-06-18 and 2025-03-26 also accepted). It is stateless: JSON responses, no server-initiated stream (`GET` → 405). Every tool runs the same command, validation and audit path as the moderator buttons.

| Endpoint | Device account | Tools |
|---|---|---|
| `https://<device>/local/c17timer/view/mcp` | viewer | read-only: `get_runtime`, `list_schedule`, `find_slots`, `preview_change` |
| `https://<device>/local/c17timer/op/mcp` | operator | + edits, live controls, import, cue settings, output tests |
| `https://<device>/local/c17timer/admin/mcp` | admin | + `set_config`, `set_secret`, `clear_secret`, `set_rehearsal_clock`, `load_demo_agenda` |

Authentication is the device account via HTTP Basic **over HTTPS** (the AXIS OS default policy offers Basic on HTTPS and Digest on HTTP; MCP clients do not do Digest). Apache rejects requests without valid credentials (401) before they reach the app; the app also rejects cross-origin browser requests (403).

## Connect Claude Code

```powershell
$b64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes("moderator:<password>"))
claude mcp add --transport http c17timer https://<device>/local/c17timer/op/mcp --header "Authorization: Basic $b64"
```

The client must trust the device's HTTPS certificate, and the certificate must name the address in the URL: the IP address or DNS name as a subject alternative name. The certificate a device serves by default, the Axis device ID certificate (as on the test C1710), names neither. Node-based clients such as Claude Code therefore refuse it even when they trust its issuer. Install a server certificate for that address on the device and use it for HTTPS, then make the client trust its issuer (Node-based clients: set `NODE_EXTRA_CA_CERTS` to the issuer's PEM file). Do not turn verification off.

Other clients: configure an HTTP (Streamable HTTP) MCP server with the URL above and an `Authorization: Basic …` header.

## Tools

| Tool | What it does |
|---|---|
| `get_runtime` | What is live, time left, next, hold/mute/armed, and what **Next** / **Release** would do now (plain-language summary included) |
| `list_schedule` | Slots with stable ids, local and original times, type, presenter, status (`pending/active/completed/advanced/missed`), lock flag |
| `find_slots` | Match by title or presenter; several matches = ambiguous → ask the user |
| `preview_change` | Diff, plain-language `readback`, conflicts, warnings and a 2-minute `preview_token`. Kinds: `shift` (whole `slots` and/or single `endpoints`, signed `delta_minutes`, optional `include_following`), `set_times`, `insert_slot`, `remove_slot`, `update_slot`, `undo` |
| `apply_change` | Commits a preview atomically if the schedule revision is unchanged (else `stale_preview`); warnings marked `requires_ack` need `acknowledge:[codes]` after the user confirms |
| `create_slot`, `delete_slot`, `update_slot`, `set_slot_times` | Dedicated create/delete/edit tools: preview by default; `apply:true` + `expected_revision` commits in one call |
| `undo_change` | Reverts the latest (or a named) edit as a new revision |
| `set_hold`, `advance`, `set_muted`, `set_armed` | Live controls with explicit set semantics; `advance` takes `expected_current_slot_id` so a retried Next cannot skip two slots |
| `validate_import`, `apply_import` | CSV import (explicit IANA time zone); replacing a running show's schedule needs admin + `replace_live` |
| `get_config`, `set_cue_config`, `test_output`, `probe_device` | Settings and output checks (operator) |

Repeating a mutating call with the same `request_id` returns the original result instead of applying twice. Distinct error codes: `conflict`, `stale_preview`, `expired_preview`, `invalid_range`, `ambiguous_target`, `ack_required`, `not_found`, `forbidden`, `bad_request`. Tool failures come back as results with `isError: true` and a `structuredContent.error` object; protocol errors (unknown tool for your role, malformed JSON-RPC) are JSON-RPC errors.

## Example: the SRS worked example

1. `list_schedule` → ids of the morning slots and of Lunch.
2. `preview_change {"kind":"shift","slots":[…morning ids…],"endpoints":[{"slot":"<lunch id>","edge":"start"}],"delta_minutes":5}` → readback: "… move 5 minutes later; Lunch starts 12:05 and still ends 13:00. Nothing else changes."
3. Show the readback to the user; after confirmation `apply_change {"preview_token":"pv_…","request_id":"<uuid>"}`.
