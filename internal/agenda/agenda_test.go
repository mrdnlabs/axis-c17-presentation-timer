package agenda

import (
	"strings"
	"testing"
	"time"
)

var chicago, _ = time.LoadLocation("America/Chicago")

func at(hhmm string) time.Time {
	t, err := ParseLocalTime(hhmm, "2027-01-19", chicago)
	if err != nil {
		panic(err)
	}
	return t
}

func slot(id, title, start, end string) Slot {
	s, e := at(start), at(end)
	return Slot{ID: id, Title: title, Type: TypeTalk, Start: s, End: e, BaselineStart: &s, BaselineEnd: &e}
}

func morning() []Slot {
	return []Slot{
		slot("a", "Welcome", "08:30", "08:45"),
		slot("b", "Review", "08:45", "09:15"),
		slot("c", "Outlook", "09:15", "09:45"),
		slot("d", "Pricing", "09:45", "12:00"),
		slot("lunch", "Lunch", "12:00", "13:00"),
		slot("e", "Afternoon", "13:00", "13:45"),
	}
}

// The SRS worked example: both ends of every morning slot and only the start
// of lunch, +5 minutes.
func TestWorkedExampleShift(t *testing.T) {
	slots := morning()
	eps, err := NormalizeSelection(slots, []Endpoint{{SlotID: "lunch", Edge: EdgeStart}}, []string{"a", "b", "c", "d"})
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 9 {
		t.Fatalf("want 9 unique endpoints, got %d", len(eps))
	}
	out := Shift(slots, eps, 5*time.Minute)
	if c := Validate(out, chicago); len(c) != 0 {
		t.Fatalf("unexpected conflicts: %v", c)
	}
	want := map[string][2]string{"a": {"08:35", "08:50"}, "b": {"08:50", "09:20"}, "c": {"09:20", "09:50"}, "d": {"09:50", "12:05"}, "lunch": {"12:05", "13:00"}, "e": {"13:00", "13:45"}}
	for id, w := range want {
		s := out[Find(out, id)]
		if Clock(s.Start, chicago) != w[0] || Clock(s.End, chicago) != w[1] {
			t.Errorf("%s: got %s, want %s–%s", id, Span(s, chicago), w[0], w[1])
		}
		if *s.BaselineStart != slots[Find(slots, id)].Start {
			t.Errorf("%s: baseline changed", id)
		}
	}
}

func TestShiftCollisionIsReportedNotRippled(t *testing.T) {
	slots := morning()
	eps, _ := NormalizeSelection(slots, nil, []string{"c"})
	out := Shift(slots, eps, 5*time.Minute)
	c := Validate(out, chicago)
	if len(c) != 1 || c[0].Code != CodeOverlap || !strings.Contains(c[0].Message, "Outlook") {
		t.Fatalf("want one overlap naming Outlook, got %+v", c)
	}
	if !out[Find(out, "d")].Start.Equal(at("09:45")) {
		t.Fatal("an unselected slot moved")
	}
}

func TestZeroAndNegativeDurationRejected(t *testing.T) {
	slots := morning()
	end := at("08:30")
	out, _ := SetTimes(slots, "a", nil, &end)
	if c := Validate(out, chicago); len(c) == 0 || c[0].Code != CodeNonPositive {
		t.Fatalf("want non_positive_duration, got %+v", c)
	}
}

func TestDuplicateEndpointMovesOnce(t *testing.T) {
	slots := morning()
	eps, _ := NormalizeSelection(slots, []Endpoint{{SlotID: "a", Edge: EdgeEnd}, {SlotID: "a", Edge: EdgeEnd}}, []string{"a"})
	if len(eps) != 2 {
		t.Fatalf("want 2 endpoints, got %v", eps)
	}
}

func TestExpandFollowing(t *testing.T) {
	slots := morning()
	added := ExpandFollowing(slots, []Endpoint{{SlotID: "b", Edge: EdgeEnd}})
	var got []string
	for _, ep := range added {
		got = append(got, ep.String())
	}
	want := "c:start,c:end,d:start,d:end,lunch:start,lunch:end,e:start,e:end"
	if strings.Join(got, ",") != want {
		t.Fatalf("got %s want %s", strings.Join(got, ","), want)
	}
}

func TestRestoreRefusesWhenChangedAgain(t *testing.T) {
	slots := morning()
	eps, _ := NormalizeSelection(slots, nil, []string{"a"})
	moved := Shift(slots, eps, -5*time.Minute)
	before := map[string]*Slot{"a": &slots[0]}
	a2 := moved[Find(moved, "a")]
	after := map[string]*Slot{"a": &a2}
	back, c := Restore(moved, before, after)
	if len(c) != 0 || !back[Find(back, "a")].Start.Equal(at("08:30")) {
		t.Fatalf("restore failed: %v", c)
	}
	moved2 := Shift(moved, eps, -1*time.Minute)
	if _, c := Restore(moved2, before, after); len(c) != 1 || c[0].Code != CodeSuperseded {
		t.Fatalf("want superseded conflict, got %v", c)
	}
}

func TestParseLocalTimeDST(t *testing.T) {
	if _, err := ParseLocalTime("02:30", "2027-03-14", chicago); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("spring-forward gap not rejected: %v", err)
	}
	if _, err := ParseLocalTime("01:30", "2027-11-07", chicago); err == nil || !strings.Contains(err.Error(), "occurs twice") {
		t.Fatalf("fall-back overlap not rejected: %v", err)
	}
	if _, err := ParseLocalTime("2027-11-07T01:30:00-05:00", "", chicago); err != nil {
		t.Fatalf("explicit offset should disambiguate: %v", err)
	}
	if _, err := ParseLocalTime("2027-01-19T08:30:00+01:00", "", chicago); err == nil {
		t.Fatal("offset from another zone was accepted")
	}
	for in, want := range map[string]string{"8:30 AM": "08:30", "12:15 pm": "12:15", "12:05 AM": "00:05", "14:05": "14:05", "2027-01-19 09:00": "09:00"} {
		got, err := ParseLocalTime(in, "2027-01-19", chicago)
		if err != nil || Clock(got, chicago) != want {
			t.Errorf("%q: got %v %v want %s", in, got, err, want)
		}
	}
	if _, err := ParseLocalTime("08:30", "", chicago); err == nil {
		t.Fatal("time without a date was accepted")
	}
}

func TestDiffKinds(t *testing.T) {
	slots := morning()
	eps, _ := NormalizeSelection(slots, []Endpoint{{SlotID: "lunch", Edge: EdgeStart}}, []string{"d"})
	out := Shift(slots, eps, 5*time.Minute)
	moves, changes := Diff(slots, out)
	if len(moves) != 3 || len(changes) != 2 {
		t.Fatalf("got %d endpoint moves, %d slot changes", len(moves), len(changes))
	}
	kinds := map[string]string{}
	for _, c := range changes {
		kinds[c.SlotID] = c.Kind
	}
	if kinds["d"] != "moved" || kinds["lunch"] != "resized" {
		t.Fatalf("unexpected kinds %v", kinds)
	}
}
