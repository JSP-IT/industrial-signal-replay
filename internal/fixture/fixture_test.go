package fixture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const head = "# signal-replay-csv/1\ntime,signal,type,unit,value\n"

func TestCSV(t *testing.T) {
	f, err := Parse("line.csv", []byte("\xef\xbb\xbf"+strings.ReplaceAll(head+
		"# a comment\n"+
		"2026-01-15T06:00:00Z,a/run,boolean,,true\n"+
		"2026-01-15T08:00:00+02:00,a/temp,number,Cel,-1.50e1\n"+
		"2026-01-15T06:00:00.25Z,a/count,counter,,9007199254740991\n"+
		"2026-01-15T06:00:00.25Z,a/count,counter,,0\n", "\n", "\r\n")))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Signals) != 3 || len(f.Samples) != 4 || f.Span() != 250*time.Millisecond {
		t.Fatalf("got %+v", f)
	}
	if f.Samples[1].Value != "-1.50e1" {
		t.Errorf("the value was rewritten: %s", f.Samples[1].Value)
	}
	if s := f.Stats(); s.DuplicateTimestamps != 1 || s.CounterResets != 1 {
		t.Errorf("stats %+v", s)
	}
}

func TestJSON(t *testing.T) {
	f, err := Parse("x.json", []byte(`{"format":"signal-replay-json/1","name":"Test","signals":[{"id":"a","type":"number"},{"id":"b","type":"boolean"}],
		"samples":[{"time":"2026-01-15T06:00:00Z","signal":"a","value":1.0},{"time":"2026-01-15T06:00:00Z","signal":"b","value":false}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "Test" || f.Samples[0].Value != "1.0" || f.Samples[1].Value != "false" {
		t.Fatalf("got %+v", f)
	}
}

func TestInvalid(t *testing.T) {
	js := func(signals, samples string) string {
		return `{"format":"signal-replay-json/1","signals":[` + signals + `],"samples":[` + samples + `]}`
	}
	const at = "2026-01-15T06:00:00Z"
	for name, c := range map[string]struct{ file, data, want string }{
		"no version":         {"a.csv", "time,signal,type,value\n", "first line"},
		"newer version":      {"a.csv", "# signal-replay-csv/2\n", "first line"},
		"unknown column":     {"a.csv", "# signal-replay-csv/1\ntime,signal,type,value,plc\n", "unknown column"},
		"repeated column":    {"a.csv", "# signal-replay-csv/1\ntime,signal,type,value,time\n", "twice"},
		"missing column":     {"a.csv", "# signal-replay-csv/1\ntime,signal,value\n", "column type is missing"},
		"no samples":         {"a.csv", head, "no samples"},
		"short row":          {"a.csv", head + at + ",a\n", "wrong number of fields"},
		"local time":         {"a.csv", head + "2026-01-15 06:00:00,a,number,,1\n", "line 3: time"},
		"decimal comma":      {"a.csv", head + at + ",a,number,,\"1,5\"\n", "decimal point"},
		"not a number":       {"a.csv", head + at + ",a,number,,NaN\n", "decimal point"},
		"too large":          {"a.csv", head + at + ",a,number,,1e999\n", "out of range"},
		"empty value":        {"a.csv", head + at + ",a,number,,\n", "not a number"},
		"numeric boolean":    {"a.csv", head + at + ",a,boolean,,1\n", "not true or false"},
		"negative counter":   {"a.csv", head + at + ",a,counter,,-1\n", "whole number"},
		"counter too large":  {"a.csv", head + at + ",a,counter,,9007199254740992\n", "largest counter"},
		"wildcard":           {"a.csv", head + at + ",a/#,number,,1\n", "signal id"},
		"system topic":       {"a.csv", head + at + ",$SYS/a,number,,1\n", "signal id"},
		"control characters": {"a.csv", head + at + ",a,number,\"C\x1b[2J\",1\n", "printable"},
		"two types":          {"a.csv", head + at + ",a,number,,1\n" + at + ",a,counter,,1\n", "more than one type"},
		"backwards":          {"a.csv", head + at + ",a,number,,1\n2026-01-15T05:59:59Z,a,number,,1\n", "line 4: time"},
		"too long":           {"a.csv", head + at + ",a,number,,1\n2028-01-15T05:59:59Z,a,number,,1\n", "366 days"},
		"extension":          {"a.xml", "", ".csv or .json"},
		"wrong format":       {"a.json", `{"format":"x"}`, "expected"},
		"unknown field":      {"a.json", `{"format":"signal-replay-json/1","plc":1}`, "unknown field"},
		"broken":             {"a.json", `{"format":"signal-replay-json/1"`, "not valid JSON"},
		"trailing":           {"a.json", js(`{"id":"a","type":"number"}`, `{"time":"`+at+`","signal":"a","value":1}`) + "{}", "not valid JSON"},
		"undefined signal":   {"a.json", js("", `{"time":"`+at+`","signal":"a","value":1}`), "not defined"},
		"defined twice":      {"a.json", js(`{"id":"a","type":"number"},{"id":"a","type":"number"}`, ""), "defined twice"},
		"null":               {"a.json", js(`{"id":"a","type":"number"}`, `{"time":"`+at+`","signal":"a","value":null}`), "not a number"},
		"text":               {"a.json", js(`{"id":"a","type":"number"}`, `{"time":"`+at+`","signal":"a","value":"1"}`), "not a number"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(c.file, []byte(c.data))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			if strings.ContainsRune(err.Error(), 0x1b) {
				t.Error("the message has a control character from the file")
			}
		})
	}
}

func TestLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.csv")
	if err := os.WriteFile(path, []byte(head), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, MaxFileBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("got %v", err)
	}
	if _, err := Load(t.TempDir()); err == nil {
		t.Error("a folder was read")
	}
	var b strings.Builder
	b.WriteString(head)
	for range MaxSamples + 1 {
		b.WriteString("2026-01-15T06:00:00Z,a,counter,,1\n")
	}
	if _, err := Parse("a.csv", []byte(b.String())); err == nil || !strings.Contains(err.Error(), "samples") {
		t.Errorf("got %v", err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add("a.csv", []byte(head+"2026-01-15T06:00:00Z,a,number,,1\n"))
	f.Add("a.json", []byte(`{"format":"signal-replay-json/1","signals":[{"id":"a","type":"number"}],"samples":[{"time":"2026-01-15T06:00:00Z","signal":"a","value":1}]}`))
	f.Fuzz(func(t *testing.T, name string, data []byte) {
		fx, err := Parse(name, data)
		if err != nil {
			return
		}
		fx.Stats()
		for _, s := range fx.Samples {
			if CheckValue(fx.Signals[s.Signal].Type, s.Value) != nil {
				t.Fatal("an invalid value was accepted")
			}
		}
	})
}
