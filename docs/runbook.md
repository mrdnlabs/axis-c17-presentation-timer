# Event runbook

For the person running the meeting with C17 Presenter Timer. URLs are relative to `https://<device>/local/c17timer/`.

## 1. Accounts (device web UI → System → Users)

| Account | Role | Used by |
|---|---|---|
| `moderator` (one per person if you want named audit entries) | Operator | Moderator laptop and phone, MCP clients that may change the schedule |
| `room` | Viewer | Projector PC (`view/`), read-only MCP |
| your admin account | Administrator | Setup (`admin/`), importing over a running show |

Do not use `root` for the show. The audit log (Setup → Audit) records the account name for every change.

## 2. One week before

- [ ] Dedicated speaker, AXIS OS ≥ 12.11. Check **Apps**, **Events → Rules** and AXIS Audio Manager Pro schedules: nothing else may drive the display, strobe or speaker during the meeting (the display API has no coexistence).
- [ ] Time: NTP configured and synchronised (System → Date and time). The app refuses to arm on an implausible clock and warns when the device and your browser disagree by more than a minute.
- [ ] HTTPS: install a certificate the phones and laptops trust (or add the device's certificate to them). Phones need HTTPS for the microphone.
- [ ] Display settings: power save **Always on** (otherwise the display can blank mid-show). Brightness: Setup → Presenter display → **Display brightness**. The C17 pauses adaptive brightness while the timer is on screen, so pick a fixed level for the show if the room light changes.
- [ ] Chimes (optional): upload short, soft clips (Audio → Audio clips; wav/mp3/opus, ≤ 10 MB), then map them per threshold in Setup → Cues. Test volume from the back of the room with **Test audio**.
- [ ] Voice (optional): Setup → Voice → enable, paste the Gemini API key (stored on the device only), confirm the device can reach `generativelanguage.googleapis.com:443`. Use a synthetic agenda until you approve sending real titles and presenter names to the provider.
- [ ] Agents (optional): connect the MCP client (see [mcp.md](mcp.md)).

## 3. Import and rehearse

1. In Excel: **File › Save As › CSV UTF-8**. Columns: `start,end,title` plus optional `presenter,type,date,notes` (template: `op/api/template.csv`). Times `HH:MM` (24 h), `h:mm AM/PM` or `YYYY-MM-DD HH:MM`.
2. Moderator → **Import** → choose the file, **the event time zone** and the date if the file has none → review the interpreted times and any row errors → **Apply**. A bad file never touches the running show.
3. Rehearse with the real agenda at any time of day: Setup → **Rehearsal clock** → "08:25" → Arm. Every view shows "REHEARSAL". Clear it and **Reset show history** before the real show.
4. Hardware checks on the actual unit (results go into `learnings/`):
   - countdown readable from the back row; no visible flicker as the seconds change (else Setup → Display → mode `minutes` or `cues`);
   - LED brightness and colours acceptable (Setup → Signal light: brightness slider and **Test** per level);
   - chime volume audible to the presenter, not alarming to the room;
   - after **Disarm** the display returns to its idle clock and the LED turns off.

## 4. Show day (T−60 min)

- [ ] Moderator page: health chips Display / Light / Audio / Voice green, connection **Live**, clock OK.
- [ ] Projector PC: open `view/`, log in as `room`, press **F** for full screen. (Anonymous `public/` only if Setup → Room → anonymous view was deliberately enabled.)
- [ ] Phones: open `op/` on each moderator phone, add to home screen; tap **Voice** once to grant the microphone.
- [ ] **Arm show** (confirms clock and history). From now on the schedule drives the C17 unattended.

## 5. During the show

| Situation | Do |
|---|---|
| Speaker needs a little longer | **Hold**. The countdown keeps running, then shows TIME in red; nothing hands off until **Release** or **Next**. |
| Speaker finished early | **Next** — the next slot starts now and keeps its scheduled end, so it gains the time. |
| "We are 5 minutes behind for the rest of the morning" | Select both ends of the remaining morning slots and only the **start** of lunch → +5 → Apply. Lunch gets 5 min shorter, its end stays, the afternoon is untouched. Or say it to Voice. |
| Wrong edit | **Undo** (reverses the whole last edit; never rewinds time or replays chimes). |
| Chimes distracting | **Mute** (display and light continue). |
| Another moderator changed the schedule first | Your preview is discarded with a banner naming them; **Re-preview** and apply again. |

Voice examples (phone): "Hold the timer", "Release", "Next speaker" (it confirms first), "Move Mark five minutes later and shorten lunch by five" (asks which Mark, reads back the exact change, waits for "yes" or a tap).

## 6. When something fails

| Symptom | Effect | Response |
|---|---|---|
| Display / Light chip amber or red | Retries automatically with back-off; the moderator view shows the last frame sent | Check Events → Rules / Audio Manager Pro for a competing controller; switch display mode to `minutes`; keep going with the projector and phone countdown |
| Laptop or phone shows "Reconnecting…" | That client only; the C17 keeps running from the device | Wait or reload; it resyncs the full state on reconnect |
| Projector shows the amber stale banner | Times may be outdated on that screen | Reload the projector page / check its network |
| Voice offline | Nothing pending is applied | Use the buttons; tap Voice to retry |
| App restarted or device rebooted | The digits clear within ~2 s and come back; the schedule is recomputed for the current time; a held slot stays held (flagged "recovered"); missed chimes are not replayed | Check the moderator banner, then continue |
| Device clock wrong after reboot | The app disarms itself and says why | Fix NTP, then **Arm** again |
| Internet / WAN down | Timer, projector and LAN controls continue; only voice stops | Use the buttons |

## 7. After the event

- **Disarm** (releases display and LED). Export the edited schedule if useful (`op/api/export.csv`).
- Remove or rotate the moderator/room accounts and any development credentials; delete the Gemini key in Setup if it is no longer needed.
- On a development unit where unsigned apps were allowed, turn it back off: `POST /axis-cgi/applications/config.cgi?action=set&name=AllowUnsigned&value=false` (admin).
