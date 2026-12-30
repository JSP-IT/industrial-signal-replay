// Package fixture reads versioned time-series fixtures from CSV and JSON files.
package fixture

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Format identifiers. A file with any other identifier is refused.
const (
	CSVFormat  = "signal-replay-csv/1"
	JSONFormat = "signal-replay-json/1"
)

// Limits on what a fixture may contain.
const (
	MaxFileBytes  = 32 << 20
	MaxSamples    = 500_000
	MaxSignals    = 1_000
	MaxSpan       = 366 * 24 * time.Hour
	MaxCounter    = 1<<53 - 1 // the largest integer every JSON reader keeps exact
	maxIDLength   = 128
	maxTextLength = 500
	maxUnitLength = 32
	maxNumber     = 40
)

// Type is the kind of value a signal carries.
type Type string

// The supported signal types.
const (
	Boolean Type = "boolean"
	Number  Type = "number"
	Counter Type = "counter"
)

// Signal describes one time series.
type Signal struct {
	ID   string
	Type Type
	Unit string
}

// Sample is one recorded value. Value is a valid JSON literal, kept exactly as written in the fixture.
type Sample struct {
	Time   time.Time
	Signal int // index into Fixture.Signals
	Value  string
}

// Fixture is a validated time series. Samples are in file order, which is also time order.
type Fixture struct {
	Name        string
	Description string
	Signals     []Signal
	Samples     []Sample
	SHA256      string // of the file's bytes
}

// Span is the time between the first and the last sample.
func (f *Fixture) Span() time.Duration {
	return f.Samples[len(f.Samples)-1].Time.Sub(f.Samples[0].Time)
}

// Stats are facts about a fixture that are worth knowing before a replay.
type Stats struct {
	DuplicateTimestamps int // samples with the same signal and time as an earlier one
	CounterResets       int // counter samples lower than the one before
}

// Stats counts duplicate timestamps and counter resets. Both are allowed.
func (f *Fixture) Stats() Stats {
	var s Stats
	last := make([]*Sample, len(f.Signals))
	for i := range f.Samples {
		cur := &f.Samples[i]
		if prev := last[cur.Signal]; prev != nil {
			if prev.Time.Equal(cur.Time) {
				s.DuplicateTimestamps++
			}
			if f.Signals[cur.Signal].Type == Counter {
				a, _ := strconv.ParseUint(prev.Value, 10, 64)
				b, _ := strconv.ParseUint(cur.Value, 10, 64)
				if b < a {
					s.CounterResets++
				}
			}
		}
		last[cur.Signal] = cur
	}
	return s
}

// ReadFile reads at most limit bytes of a regular file.
func ReadFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("larger than the limit of %d bytes", limit)
	}
	return data, nil
}

// Load reads a .csv or .json fixture.
func Load(path string) (*Fixture, error) {
	data, err := ReadFile(path, MaxFileBytes)
	if err != nil {
		return nil, err
	}
	return Parse(filepath.Base(path), data)
}

// Parse reads a fixture from memory. The extension of name chooses the format.
func Parse(name string, data []byte) (*Fixture, error) {
	sum := sha256.Sum256(data)
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	b := &builder{fixture: &Fixture{Name: name, SHA256: hex.EncodeToString(sum[:])}, index: map[string]int{}}
	var err error
	switch strings.ToLower(filepath.Ext(name)) {
	case ".csv":
		err = b.csv(data)
	case ".json":
		err = b.json(data)
	default:
		err = errors.New("the file name must end in .csv or .json")
	}
	if err != nil {
		return nil, err
	}
	if len(b.fixture.Samples) == 0 {
		return nil, errors.New("the fixture has no samples")
	}
	if b.fixture.Span() > MaxSpan {
		return nil, fmt.Errorf("the samples cover more than %d days", int(MaxSpan/(24*time.Hour)))
	}
	return b.fixture, nil
}

type builder struct {
	fixture *Fixture
	index   map[string]int
}

var (
	idPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)*$`)
	numberPattern  = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)
	counterPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)
)

// CheckSignal validates the parts of a signal. IDs cannot contain MQTT wildcards or control characters.
func CheckSignal(s Signal) error {
	if len(s.ID) > maxIDLength || !idPattern.MatchString(s.ID) {
		return fmt.Errorf("signal id %s: use letters, digits, '.', '_' and '-', in parts separated by '/', at most %d characters", quote(s.ID), maxIDLength)
	}
	switch s.Type {
	case Boolean, Number, Counter:
	default:
		return fmt.Errorf("signal %s: type %s is not boolean, number or counter", s.ID, quote(string(s.Type)))
	}
	if !printable(s.Unit, maxUnitLength) {
		return fmt.Errorf("signal %s: the unit must be printable text of at most %d characters", s.ID, maxUnitLength)
	}
	return nil
}

// CheckValue validates a JSON literal against a signal type.
func CheckValue(t Type, v string) error {
	switch t {
	case Boolean:
		if v != "true" && v != "false" {
			return fmt.Errorf("%s is not true or false", quote(v))
		}
	case Number:
		if len(v) > maxNumber || !numberPattern.MatchString(v) {
			return fmt.Errorf("%s is not a number with a decimal point", quote(v))
		}
		if f, err := strconv.ParseFloat(v, 64); err != nil || math.IsInf(f, 0) {
			return fmt.Errorf("%s is out of range", quote(v))
		}
	case Counter:
		if len(v) > maxNumber || !counterPattern.MatchString(v) {
			return fmt.Errorf("%s is not a whole number from 0", quote(v))
		}
		if n, err := strconv.ParseUint(v, 10, 64); err != nil || n > MaxCounter {
			return fmt.Errorf("%s is over the largest counter value %d", quote(v), uint64(MaxCounter))
		}
	default:
		return errors.New("unknown type")
	}
	return nil
}

func (b *builder) signal(s Signal) (int, error) {
	if i, ok := b.index[s.ID]; ok {
		if b.fixture.Signals[i] != s {
			return 0, fmt.Errorf("signal %s has more than one type or unit", s.ID)
		}
		return i, nil
	}
	if err := CheckSignal(s); err != nil {
		return 0, err
	}
	if len(b.fixture.Signals) >= MaxSignals {
		return 0, fmt.Errorf("more than %d signals", MaxSignals)
	}
	i := len(b.fixture.Signals)
	b.fixture.Signals = append(b.fixture.Signals, s)
	b.index[s.ID] = i
	return i, nil
}

func (b *builder) sample(at string, signal int, value string) error {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return fmt.Errorf("time %s is not RFC 3339 with an offset, such as 2026-01-15T06:00:00Z", quote(at))
	}
	if err := CheckValue(b.fixture.Signals[signal].Type, value); err != nil {
		return fmt.Errorf("signal %s: %w", b.fixture.Signals[signal].ID, err)
	}
	n := len(b.fixture.Samples)
	if n >= MaxSamples {
		return fmt.Errorf("more than %d samples", MaxSamples)
	}
	if n > 0 && t.Before(b.fixture.Samples[n-1].Time) {
		return fmt.Errorf("time %s is earlier than the sample before it; samples must be in time order", at)
	}
	b.fixture.Samples = append(b.fixture.Samples, Sample{Time: t, Signal: signal, Value: value})
	return nil
}

func (b *builder) csv(data []byte) error {
	first, _, _ := bytes.Cut(data, []byte("\n"))
	if string(bytes.TrimRight(first, "\r")) != "# "+CSVFormat {
		return fmt.Errorf("the first line must be \"# %s\"", CSVFormat)
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.Comment = '#'
	r.ReuseRecord = true
	header, err := r.Read()
	if err != nil {
		return fmt.Errorf("no header row: %w", err)
	}
	col := map[string]int{}
	for i, name := range header {
		switch name {
		case "time", "signal", "type", "value", "unit":
		default:
			return fmt.Errorf("unknown column %s; the columns are time, signal, type, value and optionally unit", quote(name))
		}
		if _, dup := col[name]; dup {
			return fmt.Errorf("column %s appears twice", name)
		}
		col[name] = i
	}
	for _, name := range []string{"time", "signal", "type", "value"} {
		if _, ok := col[name]; !ok {
			return fmt.Errorf("column %s is missing", name)
		}
	}
	unit, hasUnit := col["unit"]
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err // csv.ParseError names the line
		}
		line, _ := r.FieldPos(0)
		s := Signal{ID: strings.Clone(rec[col["signal"]]), Type: Type(strings.Clone(rec[col["type"]]))}
		if hasUnit {
			s.Unit = strings.Clone(rec[unit])
		}
		i, err := b.signal(s)
		if err == nil {
			err = b.sample(rec[col["time"]], i, strings.Clone(rec[col["value"]]))
		}
		if err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
	}
}

func (b *builder) json(data []byte) error {
	var doc struct {
		Format      string `json:"format"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Signals     []struct {
			ID   string `json:"id"`
			Type Type   `json:"type"`
			Unit string `json:"unit"`
		} `json:"signals"`
		Samples []struct {
			Time   string          `json:"time"`
			Signal string          `json:"signal"`
			Value  json.RawMessage `json:"value"`
		} `json:"samples"`
	}
	if err := DecodeJSON(data, JSONFormat, &doc); err != nil {
		return err
	}
	if !printable(doc.Name, maxTextLength) || !printable(doc.Description, maxTextLength) {
		return fmt.Errorf("name and description must be printable text of at most %d characters", maxTextLength)
	}
	if doc.Name != "" {
		b.fixture.Name = doc.Name
	}
	b.fixture.Description = doc.Description
	for i, s := range doc.Signals {
		if _, dup := b.index[s.ID]; dup {
			return fmt.Errorf("signals[%d]: %s is defined twice", i, quote(s.ID))
		}
		if _, err := b.signal(Signal{ID: s.ID, Type: s.Type, Unit: s.Unit}); err != nil {
			return fmt.Errorf("signals[%d]: %w", i, err)
		}
	}
	for i, s := range doc.Samples {
		index, ok := b.index[s.Signal]
		if !ok {
			return fmt.Errorf("samples[%d]: signal %s is not defined in signals", i, quote(s.Signal))
		}
		if err := b.sample(s.Time, index, string(s.Value)); err != nil {
			return fmt.Errorf("samples[%d]: %w", i, err)
		}
	}
	return nil
}

// DecodeJSON decodes exactly one JSON document after checking its format identifier. Unknown fields are refused.
func DecodeJSON(data []byte, format string, into any) error {
	var head struct {
		Format string `json:"format"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return fmt.Errorf("not valid JSON: %w", err)
	}
	if head.Format != format {
		return fmt.Errorf("format is %s, expected %q", quote(head.Format), format)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(into)
}

func printable(s string, limit int) bool {
	if len(s) > limit {
		return false
	}
	for _, r := range s {
		if !strconv.IsPrint(r) {
			return false
		}
	}
	return true
}

// quote makes text from a file safe to print and keeps it short.
func quote(s string) string {
	if len(s) > 60 {
		s = s[:60] + "..."
	}
	return strconv.QuoteToASCII(s)
}
