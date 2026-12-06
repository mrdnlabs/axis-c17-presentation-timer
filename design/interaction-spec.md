# C17 Presenter Timer: interaction spec (UX design pass, SRS §7.1)

**Status:** draft for review. Not the implementation reference until reviewed.
**Prototype:** `prototype.html` in this folder. Synthetic agenda, America/Chicago, Tue 19 Jan 2027. A "Reviewer script" menu in the prototype bar lists every workflow; keep it closed when testing first-time moderators.
**Files:** `prototype.html` (self-contained, no network), `tokens.css` (custom properties only; production imports it verbatim), this spec.
**Terms** follow the backend: slot status pending / active / completed / advanced / missed; commit origins ui / mcp / voice; preview → apply with a revision check.

## 1. Layout decisions to carry into production

| Surface | Structure (top to bottom) |
|---|---|
| Desktop moderator | App bar (product, agenda, date, IANA zone, connection + revision) → **show band** (LIVE tally or DISARMED hatch, health chips, Setup menu) → **live deck**: a hero band with the C17 mirror "What the presenter sees" centre stage (600 px, status beside the heading, level and light below) between the On now card (title, presenter, range, MM:SS countdown) and the Up next card (time, title, presenter, range, schedule offset); below it one row of live buttons (Hold, Next, Undo, Mute, Voice). Under 1100 px the mirror stays on top, centred, with On now and Up next side by side below it → **work area**: vertical timeline (left, scrolls) beside a 384 px side panel: Selection, Move selection, Preview (only while previewing), Exact times, Room view (projector thumbnail), Activity (collapsed). |
| Phone moderator | Readout (status, Now, countdown, Next, offset, chips) → slot list with Start / Whole / End / Times chips → selection tray with −5 −1 +1 +5 → **thumb zone**: Hold/Release and Next (72 px), Undo, Mute, Voice (56 px). Sheets (preview, exact times, voice) open over the list only; the thumb zone never moves. |
| Projector | 1920 × 1080 canvas, black ground: meeting title and wall clock; Now (120 px title) beside Up next; "Later today" list of 4 with "10:20 · was 10:15". Nothing interactive. |
| C17 strip | 1920 × 480: digits only, 380 px, centred; signal light under the display. |

Live controls dominate: in a live show Import, agenda details and Disarm move into the **Setup** menu; when disarmed, **Arm show…** is the primary button and the live buttons are replaced by a preflight checklist.

## 2. Selection (desktop timeline)

Time runs top to bottom at 4 px/min (zoom 3/4/6/8), 1-minute snap, red now-line with HH:MM:SS, past area shaded. Each block has three distinct targets: a **Start handle** at its top-left corner, an **End handle** at its bottom-right corner (each shows a three-line grip, its word and its time), and the **body**. The grip is the resize-an-edge convention: it says "drag me", and the cursor is up-down. At a shared boundary the upper block's End handle and the lower block's Start handle sit on opposite sides, so they never compete for the same pixels.

| Input | Result |
|---|---|
| Click Start or End tab | Selects only that endpoint (replaces selection; sets the anchor) |
| Click body | Selects both endpoints of the slot |
| Shift-click | Selects every endpoint between the anchor and the target **in visible order** (finished slots skipped) |
| Ctrl/⌘-click | Toggles the target (a body toggles both ends) |
| Ctrl/⌘+Shift-click | Adds the range |
| Multi-select switch on | Plain taps toggle (touch, no modifiers) |
| Click empty lane / Esc (no preview) | Clears the selection |

Selected endpoints are marked **on the handle itself** (blue fill, `aria-pressed`) and on the block: the edge the handle moves lights up as a 3 px blue bar. A whole slot also gets a blue outline. The side panel lists the selection in time order ("Lunch · start only", "Mark Reyes · whole slot") with a remove button per row and a count ("19 endpoints in 10 slots"). A selection may mix whole slots and lone endpoints; finished slots are pruned automatically.

**Shift following** is an explicit button. It previews every endpoint after the latest selected endpoint (visible order) with dashed handles, a dashed edge and the tag "+ added by Shift following", and lists them separately in the panel. Nothing joins the selection until **Add to selection**; Cancel or Esc drops it.

## 3. Drag, preview, commit

1. Pressing on a selected element keeps the selection; pressing on an unselected one replaces the selection with it. Movement over 5 px starts a drag; modifier clicks never drag.
2. During the drag one signed delta (rounded to whole minutes) applies to every unique selected endpoint. Moving both ends preserves duration; nothing unselected moves.
3. The preview is drawn as **violet hatched ghosts**, inset 36 px so the live blocks stay readable. Each ghost shows per-endpoint old → new tabs ("Start 10:45 → 10:50"). A badge follows the pointer ("+5 min", red with "conflict" when invalid). The violet bar **"PREVIEW — not live"** spans the timeline; the side panel shows a Was / Preview / Change table, warnings, and the countdown effect ("ends 08:45 → 08:50, elapsed time is kept").
4. Collisions and shortened slots are shown in red with the reason, on the ghost and in the panel ("Mark Tanaka (10:50–11:20) would overlap Lena Dubois (11:15–11:30)"; "Lunch shortened by 5 min (60 → 55 min)").
5. **Drop** a valid move → one transaction, new revision, toast "Applied: shift +5 min (19 endpoints) · rev 13" with Undo. **Drop** an invalid move → nothing applied, toast names the conflicting slots, ghosts disappear.
6. Accessible equivalents produce the same preview: **Move by** field (+5 / −2, previews as you type), −5 −1 +1 +5 buttons, ↑/↓ keys (accumulate), and **Exact times** (typed HH:MM start/end for the last-clicked slot). These never commit until Apply or Enter.

Preview never touches live output: the C17 mirror, the projector thumbnail and the countdown stay on the live schedule, and the Room view caption says so.

## 4. Validation and invalid edits

Applied to the whole resulting schedule on every preview and again at commit: no overlaps; no zero or negative length; finished (completed / advanced / missed) slots are locked during a live show (lock icon in place of the grip, disabled handles, explanatory toast on click); a pending slot may not end before now. Invalid previews keep Apply disabled and say "Nothing is applied while there is a conflict."

**Changes what is on now** (for example pulling the Welcome/2026 boundary to before now) is valid but needs a dialog: "On now: Welcome & goals → The moment you apply: 2026 in review", with Cancel focused and a red **Apply and switch now**. On the phone the Confirm button itself turns red and reads "Switch now and apply", with the warning in the sheet.

## 5. Live versus preview versus disarmed versus stale

| State | Signal (always icon + word) |
|---|---|
| LIVE (armed) | Red tally pill "LIVE", solid blocks, red now-line, solid C17 mirror |
| PREVIEW | Violet hatch, dashed violet borders, "PREVIEW — not live" bar and panel; never solid, never red unless in conflict |
| DISARMED | Grey diagonal hatch band, dashed "DISARMED" pill, dashed cards, "Rehearsal · nothing is sent to the C17 or the projector", C17 mirror labelled "Rehearsal preview, not sent" |
| STALE (this client) | Amber notice "This laptop is reconnecting…"; Apply, drag and live buttons pause |
| STALE (projector) | Health chip "Projector reconnecting"; projector dims the agenda and shows the amber banner |

## 6. Stale previews (two moderators)

Every preview carries the revision it was built on. If another client commits first, the preview (or the drag in progress) is discarded immediately and an amber banner reads **"Schedule changed by Priya at 10:42 — your preview was discarded"** with **Re-preview** (rebuilds the same intent, same selection and delta, against the new revision; the moderator must apply again) and Dismiss. Nothing is ever re-applied silently. The phone shows the same banner in its own frame; a pending voice read-back is re-checked and read back again.

## 7. Undo

- Undo reverses the whole last edit as **one new revision** (rev 13 → undo is rev 14). It restores the "before" values of exactly the endpoints that edit changed.
- The button always says what it will undo: "shift +5 min (19 endpoints) · Alex · 08:39", including another moderator's or the voice agent's edits.
- Button: applies at once (its label is the confirmation). **Ctrl/⌘+Z**: shows a toast "Undo: … ? Press Enter or Ctrl/⌘+Z again to undo, Esc to keep it."
- Undo is validated like any edit: it is refused with a reason if a slot it touches has finished, and it raises the "changes what is on now" dialog when relevant.
- Undo never rewinds time, never replays a cue, never reverses Hold, Release, Next, Arm or Mute.

## 8. Live controls

| Control | Label shows the consequence | Behaviour |
|---|---|---|
| Hold | "Keep Mark Reyes on past 09:45" | Inhibits the automatic handoff. Countdown keeps running; at the deadline the presenter sees TIME (white on red, steady red light). Not a pause. |
| Release (amber, replaces Hold) | "Back to schedule · ends 09:45" or "Back to schedule → Outlook Q&A (on now)" | Recomputes the scheduled state now; may jump; skipped slots become missed. |
| Next | "→ Mark Reyes · ends 09:45 (+4 min)" | Activates the next uncompleted slot now and keeps its scheduled end, so an early Next gives more time; late shows "−3 min". The ended slot is marked "Ended by Next" and can never come back. |
| Undo | "shift +5 min (19 endpoints) · Alex · 08:39" | Section 7. |
| Mute cues | "Chimes at 10, 5 and 1 min" / "Chimes are off" | Global; health chip "Audio muted". |
| Arm show… | Preflight list (clock, display, light, chimes, voice optional, agenda) | Imported agendas start disarmed. Disarm is in Setup with its own confirmation. |

Readouts: countdown MM:SS (H:MM:SS at one hour or more), amber at 5 min or less, TIME when held past the deadline; Next with "was" time when edited; "Running +5 min vs original" (active slot's end against the import, or the next start when idle); health chips Display / Light / Audio / Voice / Projector and the connection chip with revision.

## 9. Phone controls

One-handed: everything that runs the meeting is in the bottom 200 px. No drag, no shortcuts, no voice needed. Each upcoming slot row has **Start / Whole / End** toggles (48 px, `aria-pressed`) and **Times** (precise HH:MM sheet). With a selection, the tray offers **−5 −1 +1 +5**; each tap updates one accumulated preview in a hatched sheet ("PREVIEW — not live · +5 min", Was / Now per slot, warnings) with **Cancel** and **Confirm**. Finished slots collapse into "4 finished slots locked". Toasts appear at the top on the phone so they never cover the thumb zone.

## 10. Voice states (phone)

| State | Mic button | Sheet |
|---|---|---|
| Off | "Voice · Tap to talk" | none |
| Connecting | "Connecting… · One moment" | "Connecting…" |
| Listening | blue with a ring (static under reduced motion) | transcript, tap-able answers for clarifying questions |
| Thinking | "Thinking…" | dots |
| Needs confirmation | violet "Confirm?" | the read-back only, the hatched diff, **Cancel / Confirm** (spoken "confirm" also works) |
| Error / disconnected | dashed amber "Voice offline · Tap to retry" | banner "Voice offline — use the controls below"; any pending preview is discarded and the banner says nothing was applied |

Scripted example in the prototype: "Move Mark five minutes later and shorten lunch by five" → "Mark Reyes at 9:15 or Mark Tanaka at 10:45?" → "Tanaka" → "Moving only Mark Tanaka's talk would overlap Lena Dubois at 11:15. Should the rest of the morning move too?" → "Yes, the rest of the morning" → read-back "Mark Tanaka, Lena Dubois and Sam Whitfield move 5 minutes later; lunch starts 12:05 and still ends 13:00; nothing else changes. Confirm?" → Confirm → one commit, Activity tag **Voice**, toast on every client.

## 11. Projector and C17 states

| Projector state | Shows |
|---|---|
| Live | Now (title, presenter, range, "was" when edited) · Up next · Later today (4) |
| Break | "Break · back at 10:15", slot title and range · Up next · list |
| Gap / pre-show | "Next at 14:30" (or "Starting at 08:30") with the next title · After that |
| End of day | "That is the end of today's agenda" |
| Disarmed | Agenda list without Now |
| Stale | Amber bar "Reconnecting… last updated 10:41. Times shown may be out of date.", agenda at 34 % opacity in greyscale, labels "Now · as of 10:41" |

No countdown, controls, notes or credentials on the room view.

| C17 state | Display | Light |
|---|---|---|
| Normal (> 5 min) | white MM:SS on black | dim green, steady |
| 5 min or less | black MM:SS on amber | amber, steady |
| Held past deadline | white "TIME" on red | red, steady (never fast flashing, never the strobe) |
| Idle, gap, end, disarmed | cleared | off |
| Fallback (if per-second updates flicker) | "5 MIN", "1 MIN", "TIME" | as above |

## 12. Keyboard map (desktop)

| Keys | Action |
|---|---|
| Tab / Shift+Tab | Move focus; per slot the order is Start tab, body, End tab, in time order |
| Space on a tab or body | Select it (Shift / Ctrl/⌘ modifiers as for clicks) |
| ↑ / ↓ | Preview the selection 1 min earlier / later (accumulates) |
| Shift+↑ / Shift+↓ | 5 min |
| Enter | Apply the preview (opens the "changes what is on now" dialog when needed); in Move by: preview, then apply |
| Esc | Cancels, in order: drag, Shift following, preview, selection; also closes dialogs and keeps the undo prompt's edit |
| Ctrl/⌘+Z | Undo prompt; Enter or Ctrl/⌘+Z again confirms |

Single-key shortcuts for Hold or Next are deliberately absent.

## 13. Accessibility notes

- WCAG 2.2 AA contrast for every text pair (ratios are documented in `tokens.css`); text never below 13 px, inputs 16 px.
- Status never by colour alone: every state pairs an icon with a word, and preview is hatched as well as violet.
- Targets 48 px minimum (72 px for phone Hold/Next). **Exception:** desktop timeline handles are 26 px tall; equivalents are the Exact times fields, Move by, the selection list and the phone chips.
- Visible 3 px yellow focus ring with offset, visible on blue selected tabs.
- Native buttons with `aria-pressed` for tabs, chips and toggles; `role="switch"` for Multi-select; native `<dialog>` with the safe choice focused; announcements via a live region (selection count, preview validity, applied, undone, preview discarded).
- `prefers-reduced-motion` zeroes every duration token; the listening ring becomes static. No flashing anywhere.

## 14. Open questions

1. **Red for shortened slots.** The brief asks for red; in the worked example Lunch's shortening is intended. Keep red, or amber for valid shortenings and red only for conflicts?
2. **Drop commits immediately** (SRS TL-03). Under pressure, would you rather a drop stops at the preview and waits for Enter or Apply, like typed, phone and voice edits?
3. **Undo scope.** The prototype undoes the last edit by anyone, labelled with who made it. Per-moderator undo instead? Is "no redo" acceptable?
4. **Undo asymmetry.** The button undoes immediately; Ctrl/⌘+Z asks first. Keep both behaviours?
5. **Touch on the desktop timeline.** Handles are 26 px at the default scale. Is the phone surface enough for touch users, or should the desktop get a touch scale with taller tabs?
6. **C17 during breaks and gaps.** Currently: break countdown in normal colours; gaps clear the display. Prefer "BREAK", "NEXT 14:30", or blank?
7. **Projector extras.** Keep the wall clock? Show "Back in 6 min" during breaks? Do we need a light projector theme for a bright room?
8. **Projector while disarmed.** Agenda without Now (current), or a holding screen?
9. **Selection after Apply.** It stays selected so a second nudge is quick. Clear it instead?
10. **Late Next wording.** After a hold, Next reads "(−3 min)". Clear enough, or "3 min short"?
11. **Import during a live show.** The prototype allows it with "Replace live agenda" and disarms; the backend requires admin while armed. Should operators see it at all when live?
12. **Voice confirmation.** Accept a spoken "confirm" while the diff is on screen, or require the tap?
13. **Names in the test agenda.** The second moderator "Priya" shares a first name with presenter Priya Natarajan; rename one for the moderator test?
