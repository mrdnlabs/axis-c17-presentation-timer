// Package csvimport parses and validates an agenda CSV. It never modifies any
// running state: the caller receives a complete report and an agenda only when
// every row is valid.
//
// Contract (v1): required columns start,end,title; optional
// presenter,type,date,notes. UTF-8 (BOM allowed), RFC 4180 quoting, comma,
// semicolon or tab delimiter. Times use agenda.TimeFormatHelp.
package csvimport

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"c17timer/internal/agenda"
)

// Limits.
const (
	MaxBytes = 256 * 1024
	MaxRows  = agenda.MaxSlots
)

// Options control interpretation. TimeZone is required; it is never inferred
// from the client device.
type Options struct {
	TimeZone string `json:"time_zone"`
	Date     string `json:"date,omitempty"`  // default date when rows carry only times
	Label    string `json:"label,omitempty"` // agenda label
	Source   string `json:"source,omitempty"`
}

// Issue is a problem tied to a spreadsheet row (header = row 1; 0 = whole file).
type Issue struct {
	Row     int    `json:"row"`
	Column  string `json:"column,omitempty"`
	Message string `json:"message"`
}

// Row is one interpreted data row.
type Row struct {
	Row       int       `json:"row"`
	Title     string    `json:"title"`
	Presenter string    `json:"presenter,omitempty"`
	Type      string    `json:"type"`
	Notes     string    `json:"notes,omitempty"`
	Start     time.Time `json:"start,omitempty"`
	End       time.Time `json:"end,omitempty"`
	Valid     bool      `json:"valid"`
}

// Report is the full preview.
type Report struct {
	Valid      bool           `json:"valid"`
	TimeZone   string         `json:"time_zone"`
	Date       string         `json:"date,omitempty"`
	Label      string         `json:"label"`
	Delimiter  string         `json:"delimiter"`
	Columns    map[string]int `json:"columns"`
	Ignored    []string       `json:"ignored_columns,omitempty"`
	Rows       []Row          `json:"rows"`
	Errors     []Issue        `json:"errors"`
	Warnings   []Issue        `json:"warnings"`
	Agenda     *agenda.Agenda `json:"-"`
	SlotCount  int            `json:"slot_count"`
	FirstStart *time.Time     `json:"first_start,omitempty"`
	LastEnd    *time.Time     `json:"last_end,omitempty"`
}

var aliases = map[string]string{
	"start": "start", "start time": "start", "starts": "start", "begin": "start", "from": "start",
	"end": "end", "end time": "end", "ends": "end", "finish": "end", "to": "end", "stop": "end",
	"title": "title", "session": "title", "topic": "title", "name": "title", "item": "title",
	"presenter": "presenter", "speaker": "presenter", "presenters": "presenter", "speakers": "presenter", "owner": "presenter",
	"type": "type", "kind": "type", "category": "type",
	"date": "date", "day": "date",
	"notes": "notes", "note": "notes", "comments": "notes", "comment": "notes",
}

// Template is a downloadable example matching the contract.
const Template = "start,end,title,presenter,type,notes\r\n" +
	"08:30,08:45,Welcome & goals,Avery Lindqvist,talk,\r\n" +
	"08:45,09:15,2026 in review,Jordan Okafor,talk,\r\n" +
	"10:00,10:15,Coffee break,,break,\r\n" +
	"12:00,13:00,Lunch,,break,\"Private note: not shown on the projector\"\r\n"

// Parse reads and validates data.
func Parse(data []byte, opt Options) *Report {
	rep := &Report{TimeZone: opt.TimeZone, Date: strings.TrimSpace(opt.Date), Columns: map[string]int{}, Rows: []Row{}, Errors: []Issue{}, Warnings: []Issue{}}
	fail := func(msg string) *Report {
		rep.Errors = append(rep.Errors, Issue{Message: msg})
		return rep
	}
	if len(data) > MaxBytes {
		return fail(fmt.Sprintf("File is larger than %d KB.", MaxBytes/1024))
	}
	if strings.TrimSpace(opt.TimeZone) == "" {
		return fail("Choose the event time zone (IANA name such as America/Chicago). It is never guessed from your device.")
	}
	loc, err := time.LoadLocation(opt.TimeZone)
	if err != nil || opt.TimeZone == "Local" {
		return fail(fmt.Sprintf("Unknown time zone %q; use an IANA name such as America/Chicago or Europe/Stockholm.", opt.TimeZone))
	}
	if rep.Date != "" {
		if _, _, _, err := agenda.ParseDate(rep.Date); err != nil {
			return fail("Agenda date: " + err.Error())
		}
	}
	data = bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))
	if !utf8.Valid(data) {
		return fail("The file is not UTF-8. In Excel use File › Save As › \"CSV UTF-8\".")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return fail("The file is empty.")
	}
	delim := detectDelimiter(data)
	rep.Delimiter = string(delim)
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	header, err := r.Read()
	if err != nil {
		return fail("Could not read the header row: " + csvErr(err))
	}
	for i, h := range header {
		key := strings.ToLower(strings.TrimSpace(h))
		if canon, ok := aliases[key]; ok {
			if _, dup := rep.Columns[canon]; dup {
				rep.Warnings = append(rep.Warnings, Issue{Row: 1, Column: h, Message: fmt.Sprintf("Column %q duplicates %q; only the first is used.", h, canon)})
				continue
			}
			rep.Columns[canon] = i
		} else if key != "" {
			rep.Ignored = append(rep.Ignored, h)
		}
	}
	for _, req := range []string{"start", "end", "title"} {
		if _, ok := rep.Columns[req]; !ok {
			rep.Errors = append(rep.Errors, Issue{Row: 1, Column: req, Message: fmt.Sprintf("Required column %q is missing (header row must include start,end,title).", req)})
		}
	}
	if len(rep.Errors) > 0 {
		return rep
	}
	if len(rep.Ignored) > 0 {
		rep.Warnings = append(rep.Warnings, Issue{Row: 1, Message: "Ignored columns: " + strings.Join(rep.Ignored, ", ") + "."})
	}
	get := func(rec []string, col string) string {
		i, ok := rep.Columns[col]
		if !ok || i >= len(rec) {
			return ""
		}
		return strings.TrimSpace(rec[i])
	}

	rowNum := 1
	var slots []agenda.Slot
	slotRow := map[string]int{}
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		rowNum++
		if err != nil {
			rep.Errors = append(rep.Errors, Issue{Row: rowNum, Message: "Malformed CSV: " + csvErr(err)})
			break
		}
		if blank(rec) {
			continue
		}
		if len(rep.Rows) >= MaxRows {
			rep.Errors = append(rep.Errors, Issue{Row: rowNum, Message: fmt.Sprintf("More than %d rows.", MaxRows)})
			break
		}
		row := Row{Row: rowNum, Title: get(rec, "title"), Presenter: get(rec, "presenter"), Notes: get(rec, "notes")}
		bad := func(col, msg string) {
			rep.Errors = append(rep.Errors, Issue{Row: rowNum, Column: col, Message: msg})
		}
		errCount := len(rep.Errors)
		typ, ok := agenda.ParseType(get(rec, "type"))
		if !ok {
			rep.Warnings = append(rep.Warnings, Issue{Row: rowNum, Column: "type", Message: fmt.Sprintf("Type %q is not talk, break, qa or other; using other.", get(rec, "type"))})
		}
		row.Type = string(typ)
		if row.Title == "" {
			bad("title", "Title is empty.")
		}
		date := rep.Date
		if d := get(rec, "date"); d != "" {
			if _, _, _, err := agenda.ParseDate(d); err != nil {
				bad("date", err.Error())
			}
			date = d
		}
		startText, endText := get(rec, "start"), get(rec, "end")
		if startText == "" {
			bad("start", "Start time is empty.")
		} else if t, err := agenda.ParseLocalTime(startText, date, loc); err != nil {
			bad("start", err.Error())
		} else {
			row.Start = t
		}
		if endText == "" {
			bad("end", "End time is empty.")
		} else if t, err := agenda.ParseLocalTime(endText, date, loc); err != nil {
			bad("end", err.Error())
		} else {
			row.End = t
		}
		if !row.Start.IsZero() && !row.End.IsZero() && !row.End.After(row.Start) {
			if row.End.Equal(row.Start) {
				bad("end", fmt.Sprintf("Zero duration (%s to %s); v1 requires the end to be after the start.", startText, endText))
			} else {
				bad("end", fmt.Sprintf("End %s is before start %s. Slots past midnight need a date column.", endText, startText))
			}
		}
		s := agenda.Slot{ID: agenda.NewID("s"), Title: row.Title, Presenter: row.Presenter, Type: typ, Notes: row.Notes, Start: row.Start, End: row.End}
		if row.Title != "" { // an empty title is already reported above
			for _, c := range agenda.ValidateSlotFields(s) {
				bad("", c.Message)
			}
		}
		row.Valid = len(rep.Errors) == errCount
		rep.Rows = append(rep.Rows, row)
		if row.Valid {
			bs, be := s.Start, s.End
			s.BaselineStart, s.BaselineEnd = &bs, &be
			slots = append(slots, s)
			slotRow[s.ID] = rowNum
		}
	}
	if len(rep.Rows) == 0 && len(rep.Errors) == 0 {
		rep.Errors = append(rep.Errors, Issue{Message: "No data rows found below the header."})
	}

	// Ordering and overlaps (only among rows that parsed).
	for i := 1; i < len(slots); i++ {
		if slots[i].Start.Before(slots[i-1].Start) {
			rep.Warnings = append(rep.Warnings, Issue{Row: slotRow[slots[i].ID], Message: fmt.Sprintf("Starts before row %d; rows are sorted by start time.", slotRow[slots[i-1].ID])})
			break
		}
	}
	sorted := agenda.CloneSlots(slots)
	agenda.SortSlots(sorted)
	for i := range sorted {
		for j := i + 1; j < len(sorted) && sorted[j].Start.Before(sorted[i].End); j++ {
			a, b := sorted[i], sorted[j]
			rep.Errors = append(rep.Errors, Issue{Row: slotRow[b.ID], Message: fmt.Sprintf("Overlaps row %d: %q (%s) and %q (%s).",
				slotRow[a.ID], a.Title, agenda.Span(a, loc), b.Title, agenda.Span(b, loc))})
		}
	}
	sort.SliceStable(rep.Errors, func(i, j int) bool { return rep.Errors[i].Row < rep.Errors[j].Row })

	rep.Valid = len(rep.Errors) == 0 && len(sorted) > 0
	if len(sorted) > 0 {
		fs, le := sorted[0].Start, sorted[len(sorted)-1].End
		rep.FirstStart, rep.LastEnd = &fs, &le
		if rep.Date == "" {
			rep.Date = fs.In(loc).Format("2006-01-02")
		}
	}
	rep.Label = strings.TrimSpace(opt.Label)
	if rep.Label == "" {
		rep.Label = "Agenda " + rep.Date
	}
	rep.SlotCount = len(sorted)
	if rep.Valid {
		rep.Agenda = &agenda.Agenda{ID: agenda.NewID("a"), Label: rep.Label, Date: rep.Date, TimeZone: opt.TimeZone, Slots: sorted, Source: opt.Source}
	}
	return rep
}

func detectDelimiter(data []byte) rune {
	line := data
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		line = data[:i]
	}
	best, bestN := ',', bytes.Count(line, []byte(","))
	for _, d := range []rune{';', '\t'} {
		if n := bytes.Count(line, []byte(string(d))); n > bestN {
			best, bestN = d, n
		}
	}
	return best
}

func blank(rec []string) bool {
	for _, f := range rec {
		if strings.TrimSpace(f) != "" {
			return false
		}
	}
	return true
}

func csvErr(err error) string {
	var pe *csv.ParseError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// Export renders slots as CSV using the import contract. Cells that a
// spreadsheet would treat as formulas are prefixed with an apostrophe.
func Export(a *agenda.Agenda) []byte {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	loc := a.Location()
	_ = w.Write([]string{"date", "start", "end", "title", "presenter", "type", "notes", "baseline_start", "baseline_end"})
	for _, s := range a.Slots {
		bs, be := "", ""
		if s.BaselineStart != nil {
			bs = s.BaselineStart.In(loc).Format("15:04")
		}
		if s.BaselineEnd != nil {
			be = s.BaselineEnd.In(loc).Format("15:04")
		}
		_ = w.Write([]string{
			s.Start.In(loc).Format("2006-01-02"), s.Start.In(loc).Format("15:04"), s.End.In(loc).Format("15:04"),
			safeCell(s.Title), safeCell(s.Presenter), string(s.Type), safeCell(s.Notes), bs, be,
		})
	}
	w.Flush()
	return append([]byte("\xEF\xBB\xBF"), buf.Bytes()...)
}

func safeCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}
