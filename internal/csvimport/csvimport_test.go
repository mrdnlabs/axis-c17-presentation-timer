package csvimport

import (
	"strings"
	"testing"
)

func parse(t *testing.T, csv string, opt Options) *Report {
	t.Helper()
	if opt.TimeZone == "" {
		opt.TimeZone = "America/Chicago"
	}
	return Parse([]byte(csv), opt)
}

func TestValidWithBOMQuotesGapsAndTypes(t *testing.T) {
	csv := "\xEF\xBB\xBFstart,end,title,presenter,type,notes\r\n" +
		"08:30,08:45,\"Welcome, goals\",Avery,talk,\r\n" +
		"08:45,09:15,Review,\"Okafor, Jordan\",talk,\"multi\nline\"\r\n" +
		"09:30,10:00,Coffee,,break,\r\n" + // gap 09:15-09:30 is valid
		"10:00,10:02,Lightning,Sam,Q&A,\r\n"
	r := parse(t, csv, Options{Date: "2027-01-19"})
	if !r.Valid {
		t.Fatalf("expected valid, errors: %+v", r.Errors)
	}
	if r.SlotCount != 4 || r.Agenda.Slots[0].Title != "Welcome, goals" || r.Agenda.Slots[1].Presenter != "Okafor, Jordan" {
		t.Fatalf("bad parse: %+v", r.Agenda.Slots)
	}
	if r.Agenda.Slots[3].Type != "qa" {
		t.Fatalf("Q&A type not mapped: %s", r.Agenda.Slots[3].Type)
	}
	if r.Agenda.Slots[0].BaselineStart == nil {
		t.Fatal("baseline not recorded")
	}
}

func TestErrorsCarryRowNumbers(t *testing.T) {
	csv := "start,end,title\n" +
		"08:30,08:45,Ok\n" + // row 2
		"08:45,08:45,Zero\n" + // row 3: zero duration
		"09:00,08:50,Backwards\n" + // row 4
		"9.30,10:00,Bad time\n" + // row 5
		"10:00,10:30,\n" + // row 6: no title
		"08:40,09:00,Overlap\n" // row 7: overlaps row 2
	r := parse(t, csv, Options{Date: "2027-01-19"})
	if r.Valid {
		t.Fatal("expected invalid")
	}
	rows := map[int]string{}
	for _, e := range r.Errors {
		rows[e.Row] += e.Message + " | "
	}
	for row, frag := range map[int]string{3: "Zero duration", 4: "before start", 5: "not recognised", 6: "Title is empty", 7: "Overlaps row 2"} {
		if !strings.Contains(rows[row], frag) {
			t.Errorf("row %d: want %q in %q", row, frag, rows[row])
		}
	}
	if r.Agenda != nil {
		t.Fatal("no agenda may be produced from an invalid file")
	}
}

func TestTimezoneRequiredAndValidated(t *testing.T) {
	if r := Parse([]byte("start,end,title\n08:30,09:00,A\n"), Options{Date: "2027-01-19"}); r.Valid || !strings.Contains(r.Errors[0].Message, "time zone") {
		t.Fatalf("missing zone accepted: %+v", r.Errors)
	}
	if r := parse(t, "start,end,title\n08:30,09:00,A\n", Options{TimeZone: "Mars/Olympus", Date: "2027-01-19"}); r.Valid {
		t.Fatal("bogus zone accepted")
	}
}

func TestMissingColumnsAndDate(t *testing.T) {
	r := parse(t, "begin,title\n08:30,A\n", Options{Date: "2027-01-19"})
	if r.Valid || !strings.Contains(r.Errors[0].Message, `"end"`) {
		t.Fatalf("missing end column not reported: %+v", r.Errors)
	}
	r = parse(t, "start,end,title\n08:30,09:00,A\n", Options{})
	if r.Valid || !strings.Contains(r.Errors[0].Message, "no date") {
		t.Fatalf("missing date not reported: %+v", r.Errors)
	}
	r = parse(t, "date,start,end,title\n2027-01-19,08:30,09:00,A\n", Options{})
	if !r.Valid || r.Date != "2027-01-19" {
		t.Fatalf("date column not used: %+v", r.Errors)
	}
}

func TestSemicolonDelimiterAndAliases(t *testing.T) {
	r := parse(t, "Start Time;End Time;Session;Speaker\n08:30;09:00;A;B\n", Options{Date: "2027-01-19"})
	if !r.Valid || r.Agenda.Slots[0].Presenter != "B" {
		t.Fatalf("semicolon/aliases failed: %+v", r.Errors)
	}
}

func TestNotUTF8(t *testing.T) {
	r := parse(t, "start,end,title\n08:30,09:00,Caf\xe9\n", Options{Date: "2027-01-19"})
	if r.Valid || !strings.Contains(r.Errors[0].Message, "UTF-8") {
		t.Fatalf("latin-1 accepted: %+v", r.Errors)
	}
}

func TestExportGuardsFormulas(t *testing.T) {
	r := parse(t, "start,end,title,presenter\n08:30,09:00,\"=HYPERLINK(\"\"x\"\")\",@evil\n", Options{Date: "2027-01-19"})
	if !r.Valid {
		t.Fatal(r.Errors)
	}
	out := string(Export(r.Agenda))
	if !strings.Contains(out, `"'=HYPERLINK(""x"")"`) || !strings.Contains(out, "'@evil") {
		t.Fatalf("formula not neutralised:\n%s", out)
	}
}
