package engine

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"c17timer/internal/agenda"
	"c17timer/internal/clock"
	"c17timer/internal/config"
)

var chi, _ = time.LoadLocation("America/Chicago")

func local(s string) time.Time {
	t, err := agenda.ParseLocalTime(s, "2027-01-19", chi)
	if err != nil {
		panic(err)
	}
	return t
}

type harness struct {
	t         *testing.T
	e         *Engine
	fc        *clock.Fake
	cues      []CueEvent
	persisted *Persisted
	op        Actor
}

func newHarnessAt(t *testing.T, start time.Time) *harness {
	fc := clock.NewFake(start)
	ac := clock.NewAgendaClock(fc, 2*time.Second)
	cs := config.NewStore(config.Defaults(), nil)
	if _, err := cs.Update(func(c *config.Config) {
		c.Cues.Thresholds = []config.Threshold{{Seconds: 600, Level: config.LevelNormal, Clip: 1}, {Seconds: 300, Level: config.LevelWarning, Clip: 2}, {Seconds: 60, Level: config.LevelFinal, Clip: 3}}
		c.Cues.ZeroCue, c.Cues.ZeroClip = true, 9
	}); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, fc: fc, op: Actor{User: "alex", Role: RoleOperator, Origin: OriginUI}}
	h.e = New(Options{Clock: ac, Config: cs, Persist: func(p *Persisted) error { h.persisted = p; return nil }})
	h.e.SubscribeCues(func(c CueEvent) { h.cues = append(h.cues, c) })
	return h
}

func newHarness(t *testing.T) *harness {
	h := newHarnessAt(t, local("08:00"))
	h.e.mu.Lock()
	h.e.replaceAgendaLocked(Actor{Origin: OriginSystem}, DemoAgenda(local("08:30"), chi), local("08:00"), "test agenda")
	h.e.mu.Unlock()
	return h
}

func (h *harness) id(q string) string {
	h.t.Helper()
	m := h.e.FindSlots(q)
	if len(m) != 1 {
		h.t.Fatalf("slot %q: %d matches", q, len(m))
	}
	return m[0].SlotID
}

func (h *harness) runTo(hhmmss string) {
	target := local(hhmmss)
	for h.fc.Wall().Before(target) {
		h.fc.Advance(time.Second)
		h.e.Tick()
	}
}

func (h *harness) arm() {
	h.t.Helper()
	if _, err := h.e.SetArmed(h.op, ArmRequest{Armed: ptr(true)}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) current() string {
	s := h.e.Snapshot()
	if s.Runtime.Current == nil {
		return ""
	}
	return s.Runtime.Current.Title
}

func (h *harness) state() string { return h.e.Snapshot().Runtime.State }

func (h *harness) status(title string) string {
	for _, s := range h.e.Snapshot().Agenda.Slots {
		if s.Title == title {
			return s.Status
		}
	}
	return "?"
}

func (h *harness) cuesFor(title string) []int {
	id := h.id(title)
	var out []int
	for _, c := range h.cues {
		if c.SlotID == id {
			out = append(out, c.Seconds)
		}
	}
	return out
}

func (h *harness) expect(want, got any, what string) {
	h.t.Helper()
	if want != got {
		h.t.Fatalf("%s: want %v, got %v", what, want, got)
	}
}

func ptr[T any](v T) *T { return &v }

func (h *harness) preview(req ChangeRequest) *Preview {
	h.t.Helper()
	p, err := h.e.PreviewChange(h.op, req)
	if err != nil {
		h.t.Fatalf("preview: %v", err)
	}
	return p
}

func (h *harness) apply(p *Preview, acks ...string) *CommitResult {
	h.t.Helper()
	res, err := h.e.ApplyChange(h.op, ApplyRequest{PreviewToken: p.Token, Acknowledge: acks})
	if err != nil {
		h.t.Fatalf("apply: %v", err)
	}
	return res
}

func TestAutoHandoffGapAndEndOfDay(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.expect(StateBeforeStart, h.state(), "state before start")
	h.runTo("08:30:00")
	h.expect("Welcome & goals", h.current(), "first slot")
	h.runTo("08:45:01")
	h.expect("2026 in review", h.current(), "adjacent handoff")
	h.expect(StatusCompleted, h.status("Welcome & goals"), "welcome status")
	h.runTo("14:15:30")
	h.expect(StateGap, h.state(), "gap state")
	h.expect("Open Q&A", h.e.Snapshot().Runtime.Next.Title, "next in gap")
	h.runTo("15:10:05")
	h.expect(StateEndOfDay, h.state(), "end of day")
	for _, s := range h.e.Snapshot().Agenda.Slots {
		if s.Status != StatusCompleted {
			t.Fatalf("%s ended as %s", s.Title, s.Status)
		}
	}
}

func TestHoldShowsOvertimeThenReleaseFollowsSchedule(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("08:40:00")
	if _, err := h.e.SetHold(h.op, HoldRequest{Held: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	h.runTo("08:50:00")
	h.expect("Welcome & goals", h.current(), "held slot stays live")
	h.expect(StateOvertime, h.state(), "overtime while held")
	h.expect(StatusPending, h.status("2026 in review"), "next not started")
	res, err := h.e.SetHold(h.op, HoldRequest{Held: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	h.expect("released", res.Status, "release status")
	h.expect("2026 in review", h.current(), "release follows schedule")
	run := h.e.rt.History[h.id("Welcome & goals")]
	if !run.ActualEnd.Equal(local("08:50:00")) {
		t.Fatalf("actual end should be the release time, got %v", run.ActualEnd.In(chi))
	}
}

func TestReleaseAfterLongHoldSkipsToSchedule(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("08:40:00")
	h.e.SetHold(h.op, HoldRequest{Held: ptr(true)})
	h.runTo("09:20:00")
	snap := h.e.Snapshot()
	if snap.Runtime.ReleaseAction == nil || !strings.Contains(snap.Runtime.ReleaseAction.Message, "Mark Reyes") {
		t.Fatalf("release preview should name Mark Reyes: %+v", snap.Runtime.ReleaseAction)
	}
	h.e.SetHold(h.op, HoldRequest{Held: ptr(false)})
	h.expect("Market outlook 2027", h.current(), "jump to scheduled slot")
	h.expect(StatusMissed, h.status("2026 in review"), "skipped slot")
}

func TestNextWhileHeldPastNextWindowIsOverdueUntilEdited(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("08:40:00")
	h.e.SetHold(h.op, HoldRequest{Held: ptr(true)})
	h.runTo("09:20:00")
	res, err := h.e.Advance(h.op, AdvanceRequest{})
	if err != nil {
		t.Fatal(err)
	}
	h.expect("2026 in review", h.current(), "next goes to next uncompleted slot")
	if !strings.Contains(res.Message, "held") || h.e.rt.Hold == nil || !h.e.rt.Hold.Auto {
		t.Fatalf("overdue activation must be auto-held: %s", res.Message)
	}
	h.expect(StateOvertime, h.state(), "overdue shows TIME")
	// Give it 20 more minutes and move everything after it as well.
	p := h.preview(ChangeRequest{Kind: KindShift, Endpoints: []EndpointRef{{Slot: "2026 in review", Edge: "end"}}, DeltaMinutes: ptr(20.0), IncludeFollowing: true})
	if !p.Valid {
		t.Fatalf("preview invalid: %+v", p.Conflicts)
	}
	h.apply(p)
	if h.e.rt.Hold != nil {
		t.Fatal("auto hold should clear once the slot has a future end")
	}
	h.expect(StateActive, h.state(), "active after edit")
	h.runTo("09:35:01")
	h.expect("Market outlook 2027", h.current(), "handoff at the edited end")
}

func TestEarlyNextKeepsScheduledEndAndNeverSwitchesBack(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("08:40:00")
	snap := h.e.Snapshot()
	if !strings.Contains(snap.Runtime.NextAction.Message, "Jordan Okafor") || snap.Runtime.NextAction.GainedSeconds != 300 {
		t.Fatalf("next preview: %+v", snap.Runtime.NextAction)
	}
	welcome := h.id("Welcome & goals")
	if _, err := h.e.Advance(h.op, AdvanceRequest{ExpectedCurrentSlotID: &welcome}); err != nil {
		t.Fatal(err)
	}
	h.expect("2026 in review", h.current(), "early next")
	if !h.e.Snapshot().Runtime.Current.Deadline.Equal(local("09:15")) {
		t.Fatal("early next must keep the scheduled end")
	}
	// A second press with the stale expectation must not skip another slot.
	if _, err := h.e.Advance(h.op, AdvanceRequest{ExpectedCurrentSlotID: &welcome}); err == nil || err.Code != ErrConflict {
		t.Fatalf("double press should conflict, got %v", err)
	}
	h.runTo("08:45:30")
	h.expect("2026 in review", h.current(), "no switch back at the original boundary")
	h.expect(StatusAdvanced, h.status("Welcome & goals"), "welcome advanced")
	h.runTo("09:15:01")
	h.expect("Market outlook 2027", h.current(), "normal handoff afterwards")
}

func TestNextAcrossGapAndExplicitSkipNeedsAck(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("14:10:00")
	h.e.Advance(h.op, AdvanceRequest{})
	h.expect("Open Q&A", h.current(), "next across the gap")
	h.expect(true, h.e.Snapshot().Runtime.Current.Deadline.Equal(local("15:00")), "keeps scheduled end")

	h2 := newHarness(t)
	h2.arm()
	h2.runTo("08:31:00")
	if _, err := h2.e.Advance(h2.op, AdvanceRequest{ToSlot: "Mark Reyes"}); err == nil || err.Code != ErrAckRequired {
		t.Fatalf("skipping Jordan must need an ack, got %v", err)
	}
	if _, err := h2.e.Advance(h2.op, AdvanceRequest{ToSlot: "Mark Reyes", Acknowledge: []string{"skips_slots"}}); err != nil {
		t.Fatal(err)
	}
	h2.expect(StatusMissed, h2.status("2026 in review"), "skipped")
}

func TestCuesOncePerActivationShortSlotAndCollision(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("08:46:00")
	if got := h.cuesFor("Welcome & goals"); len(got) != 3 || got[0] != 600 || got[1] != 300 || got[2] != 60 {
		t.Fatalf("welcome cues: %v (zero cue must not sound at an adjacent handoff)", got)
	}
	h.runTo("15:10:05")
	// Close is 10 minutes long: the 10-minute cue is suppressed at activation,
	// and it ends into the end of the day, so the zero cue sounds.
	if got := h.cuesFor("Close"); len(got) != 3 || got[0] != 300 || got[1] != 60 || got[2] != 0 {
		t.Fatalf("close cues: %v", got)
	}
	// Enablement plan ends into a gap: zero cue sounds there too.
	if got := h.cuesFor("Enablement plan"); got[len(got)-1] != 0 {
		t.Fatalf("enablement cues: %v", got)
	}
}

func TestShorteningAcrossThresholdsPlaysOnlyLowestAndExtensionNeverRepeats(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("08:31:00")
	h.cues = nil
	p := h.preview(ChangeRequest{Kind: KindSetTimes, Slot: "Welcome & goals", End: "08:33:30"})
	if len(p.Warnings) == 0 || p.Warnings[0].Code != "current_deadline_changes" {
		t.Fatalf("expected a live countdown warning: %+v", p.Warnings)
	}
	h.apply(p)
	if got := h.cuesFor("Welcome & goals"); len(got) != 1 || got[0] != 300 {
		t.Fatalf("only the 5-minute cue should sound, got %v", got)
	}
	h.apply(h.preview(ChangeRequest{Kind: KindSetTimes, Slot: "Welcome & goals", End: "08:45"}))
	h.runTo("08:44:30")
	if got := h.cuesFor("Welcome & goals"); len(got) != 2 || got[1] != 60 {
		t.Fatalf("after extension only the 1-minute cue may follow, got %v", got)
	}
	if lvl := h.e.Snapshot().Runtime.Level; lvl != config.LevelFinal {
		t.Fatalf("visual level should be recomputed, got %s", lvl)
	}
}

func TestEditThatEndsTheLiveSlotIsNotADeadline(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("14:05:00") // Enablement plan 13:45–14:15, then a gap until Open Q&A at 14:30
	h.expect("Enablement plan", h.current(), "live slot")
	h.cues = nil
	// The preview says "This ends … right now; nothing will be live until the next slot."
	h.apply(h.preview(ChangeRequest{Kind: KindSetTimes, Slot: "Enablement plan", End: "14:00"}), "active_slot_changes")
	h.expect(StateGap, h.state(), "gap right after the edit")
	h.expect(StatusCompleted, h.status("Enablement plan"), "edited slot status")
	if le := h.e.Snapshot().Runtime.LastEnded; le == nil || le.Reason != "edited" {
		t.Fatalf("an edit that ends the live slot must not count as its deadline (no TIME linger): %+v", le)
	}
	if got := h.cuesFor("Enablement plan"); len(got) != 0 {
		t.Fatalf("no zero cue when an edit ends the slot, got %v", got)
	}
	h.runTo("15:00:01") // Open Q&A runs out on its own into Close
	if le := h.e.Snapshot().Runtime.LastEnded; le == nil || le.Reason != "deadline" || le.SlotID != h.id("Open Q&A") {
		t.Fatalf("a slot that runs out ends at its deadline: %+v", le)
	}
}

func TestClockStepNeverPlaysCues(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("08:31:00")
	h.cues = nil
	h.fc.StepWall(10 * time.Minute)
	h.e.Tick()
	if len(h.cues) != 0 {
		t.Fatalf("cues played after a clock step: %v", h.cues)
	}
	found := false
	for _, n := range h.e.Snapshot().Notices {
		found = found || n.Code == "clock_corrected"
	}
	if !found {
		t.Fatal("clock correction was not surfaced")
	}
}

func restart(t *testing.T, from *harness, at time.Time) *harness {
	h := newHarnessAt(t, at)
	raw, _ := json.Marshal(from.persisted)
	var p Persisted
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	h.e.Restore(&p)
	return h
}

func TestRestartRecoversWithoutCueBacklog(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("08:40:00")
	h2 := restart(t, h, local("09:20:00"))
	if len(h2.cues) != 0 {
		t.Fatalf("backlog cues after restart: %v", h2.cues)
	}
	h2.expect("Market outlook 2027", h2.current(), "recomputed after restart")
	h2.expect(StatusMissed, h2.status("2026 in review"), "missed during outage")

	h.e.SetHold(h.op, HoldRequest{Held: ptr(true)})
	h3 := restart(t, h, local("09:20:00"))
	h3.expect("Welcome & goals", h3.current(), "hold survives restart")
	if h3.e.rt.Hold == nil || !h3.e.rt.Hold.Recovered {
		t.Fatal("recovered hold not flagged")
	}
}

func TestInvalidClockAtBootDisarms(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("08:31:00")
	h2 := restart(t, h, time.Date(1970, 1, 1, 0, 0, 30, 0, time.UTC))
	if h2.e.rt.Armed || h2.e.rt.DisarmReason != "clock_invalid_at_boot" {
		t.Fatal("show must not stay armed with an invalid clock")
	}
}

func TestWorkedExampleStaleDedupeAndUndo(t *testing.T) {
	h := newHarness(t) // disarmed
	morning := []string{"Welcome & goals", "2026 in review", "Market outlook 2027", "Outlook Q&A", "Coffee break", "Partner channel plan", "Solutions roadmap", "Customer story", "Pricing & packaging"}
	p := h.preview(ChangeRequest{Kind: KindShift, Slots: morning, Endpoints: []EndpointRef{{Slot: "Lunch", Edge: "start"}}, DeltaMinutes: ptr(5.0)})
	if !p.Valid || len(p.EndpointChanges) != 19 {
		t.Fatalf("worked example preview: valid=%v moves=%d %+v", p.Valid, len(p.EndpointChanges), p.Conflicts)
	}
	// A second moderator commits first: the first preview becomes stale.
	other := Actor{User: "priya", Role: RoleOperator, Origin: OriginUI}
	p2, _ := h.e.PreviewChange(other, ChangeRequest{Kind: KindUpdate, Slot: "Close", Title: ptr("Close & thanks")})
	if _, err := h.e.ApplyChange(other, ApplyRequest{PreviewToken: p2.Token}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.e.ApplyChange(h.op, ApplyRequest{PreviewToken: p.Token}); err == nil || err.Code != ErrStalePreview || !strings.Contains(err.Message, "priya") {
		t.Fatalf("want stale_preview naming priya, got %v", err)
	}
	p = h.preview(ChangeRequest{Kind: KindShift, Slots: morning, Endpoints: []EndpointRef{{Slot: "Lunch", Edge: "start"}}, DeltaMinutes: ptr(5.0)})
	rev := h.e.revision
	first, err := h.e.Execute(h.op, "apply_change", mustJSON(map[string]any{"preview_token": p.Token, "request_id": "req-1"}))
	if err != nil {
		t.Fatal(err)
	}
	again, err := h.e.Execute(h.op, "apply_change", mustJSON(map[string]any{"preview_token": p.Token, "request_id": "req-1"}))
	if err != nil || again != first || h.e.revision != rev+1 {
		t.Fatalf("duplicate request applied twice (rev %d→%d): %v", rev, h.e.revision, err)
	}
	lunch, _ := h.e.Slot(h.id("Lunch"))
	if agenda.Span(lunch, chi) != "12:05–13:00" {
		t.Fatalf("lunch is %s", agenda.Span(lunch, chi))
	}
	regional, _ := h.e.Slot(h.id("Regional breakouts readout"))
	if agenda.Span(regional, chi) != "13:00–13:45" {
		t.Fatal("afternoon moved")
	}
	if _, err := h.e.UndoChange(h.op, UndoRequest{}); err != nil {
		t.Fatal(err)
	}
	lunch, _ = h.e.Slot(h.id("Lunch"))
	welcome, _ := h.e.Slot(h.id("Welcome & goals"))
	if agenda.Span(lunch, chi) != "12:00–13:00" || agenda.Span(welcome, chi) != "08:30–08:45" {
		t.Fatal("undo did not restore the schedule")
	}
	// Next undo target is priya's rename.
	if u := h.e.Snapshot().Undo; u == nil || !strings.Contains(u.Summary, "Close") {
		t.Fatalf("undo target: %+v", u)
	}
}

func TestUndoRefusesWhenSlotChangedAgain(t *testing.T) {
	h := newHarness(t)
	first := h.apply(h.preview(ChangeRequest{Kind: KindSetTimes, Slot: "Lunch", Start: "12:05"}))
	h.apply(h.preview(ChangeRequest{Kind: KindSetTimes, Slot: "Lunch", Start: "12:10"}))
	if _, err := h.e.UndoChange(h.op, UndoRequest{ChangeID: first.ChangeID}); err == nil || err.Code != ErrInvalidRange {
		t.Fatalf("want invalid_range (superseded), got %v", err)
	}
}

func TestLiveProtectionAndActiveChangeAck(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("08:50:00")
	p := h.preview(ChangeRequest{Kind: KindShift, Slots: []string{"Welcome & goals"}, DeltaMinutes: ptr(-5.0)})
	if p.Valid || p.Conflicts[0].Code != agenda.CodeLocked {
		t.Fatalf("completed slot must be locked: %+v", p.Conflicts)
	}
	p = h.preview(ChangeRequest{Kind: KindRemove, Slot: "2026 in review"})
	if !p.Valid || len(p.Warnings) == 0 || !p.Warnings[0].RequiresAck {
		t.Fatalf("removing the live slot needs an ack: %+v", p.Warnings)
	}
	if _, err := h.e.ApplyChange(h.op, ApplyRequest{PreviewToken: p.Token}); err == nil || err.Code != ErrAckRequired {
		t.Fatalf("want ack_required, got %v", err)
	}
	h.apply(p, "active_slot_changes")
	h.expect(StateGap, h.state(), "nothing live until the next slot")
}

func TestAmbiguousNameAndReadback(t *testing.T) {
	h := newHarness(t)
	if _, err := h.e.PreviewChange(h.op, ChangeRequest{Kind: KindShift, Slots: []string{"Mark"}, DeltaMinutes: ptr(5.0)}); err == nil || err.Code != ErrAmbiguousTarget {
		t.Fatalf("want ambiguous_target, got %v", err)
	}
	p := h.preview(ChangeRequest{Kind: KindShift, Slots: []string{"Tanaka"}, DeltaMinutes: ptr(5.0)})
	if p.Valid || p.Conflicts[0].Code != agenda.CodeOverlap || !strings.Contains(p.Conflicts[0].Message, "Customer story") {
		t.Fatalf("moving only Tanaka must collide with Customer story: %+v", p.Conflicts)
	}
	p = h.preview(ChangeRequest{Kind: KindShift, Slots: []string{"Tanaka", "Lena Dubois", "Sam Whitfield"}, Endpoints: []EndpointRef{{Slot: "Lunch", Edge: "start"}}, DeltaMinutes: ptr(5.0)})
	want := "Mark Tanaka, Lena Dubois and Sam Whitfield move 5 minutes later; Lunch starts 12:05 and still ends 13:00. Nothing else changes."
	if p.Readback != want {
		t.Fatalf("readback:\n got %q\nwant %q", p.Readback, want)
	}
}

func TestRolesAndProjection(t *testing.T) {
	h := newHarness(t)
	h.apply(h.preview(ChangeRequest{Kind: KindUpdate, Slot: "Lunch", Notes: ptr("caterer arrives 11:45")}))
	viewer := Actor{Role: RoleViewer, Origin: OriginMCP}
	if _, err := h.e.Execute(viewer, "set_hold", mustJSON(map[string]any{"held": true})); err == nil || err.Code != ErrForbidden {
		t.Fatalf("viewer must not mutate: %v", err)
	}
	room := h.e.Snapshot().ForRole(RolePublic)
	for _, s := range room.Agenda.Slots {
		if s.Notes != "" {
			t.Fatal("private notes leaked to the room view")
		}
	}
	if _, err := h.e.Execute(viewer, "apply_change", mustJSON(map[string]any{"preview_token": "x", "bogus": 1})); err == nil || err.Code != ErrForbidden {
		t.Fatalf("role check must come first: %v", err)
	}
	if _, err := h.e.Execute(h.op, "set_hold", mustJSON(map[string]any{"held": true, "bogus": 1})); err == nil || err.Code != ErrBadRequest {
		t.Fatalf("unknown fields must be rejected: %v", err)
	}
}

func TestArmChecks(t *testing.T) {
	h := newHarness(t)
	skewed := local("08:00").Add(-5 * time.Minute).Format(time.RFC3339)
	if _, err := h.e.SetArmed(h.op, ArmRequest{Armed: ptr(true), ClientTime: skewed}); err == nil || err.Code != ErrAckRequired {
		t.Fatalf("clock skew must need an ack: %v", err)
	}
	h.arm()
	h.runTo("08:31:00")
	h.e.SetArmed(h.op, ArmRequest{Armed: ptr(false)})
	if _, err := h.e.SetArmed(h.op, ArmRequest{Armed: ptr(true)}); err == nil || err.Code != ErrAckRequired {
		t.Fatalf("existing history must need an ack: %v", err)
	}
}

func TestCreateAndDeleteSlotTools(t *testing.T) {
	h := newHarness(t)
	rev := h.e.revision
	out, err := h.e.Execute(h.op, "create_slot", mustJSON(map[string]any{"title": "Fireside chat", "start": "14:15", "end": "14:30", "presenter": "Dana Ito"}))
	if err != nil || out.(*SlotWriteResult).Mode != "preview" || h.e.revision != rev {
		t.Fatalf("create_slot without apply must only preview: %v", err)
	}
	if _, err := h.e.Execute(h.op, "create_slot", mustJSON(map[string]any{"title": "X", "start": "14:15", "end": "14:30", "apply": true})); err == nil || err.Code != ErrBadRequest {
		t.Fatalf("apply without expected_revision must be refused: %v", err)
	}
	if _, err := h.e.Execute(h.op, "create_slot", mustJSON(map[string]any{"title": "Clash", "start": "14:00", "end": "14:20", "apply": true, "expected_revision": rev})); err == nil || err.Code != ErrInvalidRange {
		t.Fatalf("overlapping create must be rejected: %v", err)
	}
	args := mustJSON(map[string]any{"title": "Fireside chat", "start": "14:15", "end": "14:30", "presenter": "Dana Ito", "apply": true, "expected_revision": rev, "request_id": "mk-1"})
	out, err = h.e.Execute(h.op, "create_slot", args)
	if err != nil || out.(*SlotWriteResult).Mode != "applied" {
		t.Fatalf("create_slot apply: %v", err)
	}
	if _, err := h.e.Execute(h.op, "create_slot", args); err != nil || h.e.revision != rev+1 {
		t.Fatalf("repeated request id must not create twice (rev %d): %v", h.e.revision, err)
	}
	id := h.id("Fireside chat")
	if _, err := h.e.Execute(h.op, "delete_slot", mustJSON(map[string]any{"slot": id, "apply": true, "expected_revision": rev})); err == nil || err.Code != ErrStalePreview {
		t.Fatalf("stale expected_revision must be refused: %v", err)
	}
	if _, err := h.e.Execute(h.op, "delete_slot", mustJSON(map[string]any{"slot": "Fireside chat", "apply": true, "expected_revision": rev + 1})); err != nil {
		t.Fatal(err)
	}
	if len(h.e.FindSlots("Fireside")) != 0 {
		t.Fatal("slot not deleted")
	}
	viewer := Actor{Role: RoleViewer, Origin: OriginMCP}
	if _, err := h.e.Execute(viewer, "delete_slot", mustJSON(map[string]any{"slot": "Lunch"})); err == nil || err.Code != ErrForbidden {
		t.Fatalf("viewer must not use delete_slot: %v", err)
	}
}

func TestArmPreflightNeedsAckWhenNTPNotSynced(t *testing.T) {
	h := newHarness(t)
	h.e.opt.Preflight = func() []Warning {
		return []Warning{{Code: "clock_not_synced", Message: "NTP not synchronised", RequiresAck: true}}
	}
	if _, err := h.e.SetArmed(h.op, ArmRequest{Armed: ptr(true)}); err == nil || err.Code != ErrAckRequired {
		t.Fatalf("unsynced clock must need an ack: %v", err)
	}
	if _, err := h.e.SetArmed(h.op, ArmRequest{Armed: ptr(true), Acknowledge: []string{"clock_not_synced"}}); err != nil {
		t.Fatal(err)
	}
	if !h.e.Snapshot().Runtime.Armed {
		t.Fatal("not armed after acknowledgement")
	}
}

func TestImportIsCreditedAndUndoStopsThere(t *testing.T) {
	h := newHarness(t)
	admin := Actor{User: "alex", Role: RoleAdmin, Origin: OriginUI}
	zero := 0
	if _, err := h.e.LoadDemoAgenda(admin, DemoRequest{StartInMinutes: &zero}); err != nil {
		t.Fatal(err)
	}
	lc := h.e.Snapshot().LastChange
	if lc == nil || lc.Actor != "alex" || lc.Kind != KindReplace {
		t.Fatalf("agenda replacement not credited: %+v", lc)
	}
	if _, err := h.e.UndoChange(h.op, UndoRequest{}); err == nil || err.Code != ErrNotFound {
		t.Fatalf("undo must not cross an import: %v", err)
	}
}

func TestHeldDeadlinePublishesWithoutStateChange(t *testing.T) {
	h := newHarness(t)
	h.arm()
	h.runTo("08:44:00")
	h.e.SetHold(h.op, HoldRequest{Held: ptr(true)})
	var states []string
	h.e.Subscribe(func(s *Snapshot) { states = append(states, s.Runtime.State) })
	h.runTo("08:45:05")
	if len(states) == 0 || states[len(states)-1] != StateOvertime {
		t.Fatalf("clients must be told when a held slot reaches TIME: %v", states)
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
