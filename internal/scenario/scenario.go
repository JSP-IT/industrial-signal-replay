// Package scenario turns a fixture, a fault scenario and a seed into a fixed list of replay decisions.
//
// Everything here is a pure function of its input: no clock, no global random source. The time scale is the
// fixture's own, before any acceleration, so the decisions are the same at every speed.
package scenario

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/JSP-IT/industrial-signal-replay/internal/fixture"
)

// Format identifies a scenario file.
const Format = "signal-replay-scenario/1"

const (
	maxFileBytes = 1 << 20
	maxOutages   = 10_000
	maxMillis    = 24 * 60 * 60 * 1000
	// MaxSeed is the largest seed: every JSON reader keeps it exact.
	MaxSeed = 1<<53 - 1
)

// What happens to samples that fall due while disconnected.
const (
	Drop   = "drop"
	Buffer = "buffer"
)

// Scenario describes the faults to add to a replay. The zero value adds none.
type Scenario struct {
	Format            string      `json:"format"`
	Name              string      `json:"name"`
	Seed              uint64      `json:"seed"`
	Missing           *Missing    `json:"missing"`
	Delay             *Delay      `json:"delay"`
	Disconnect        *Disconnect `json:"disconnect"`
	Outages           []Outage    `json:"outages"`
	WhileDisconnected string      `json:"while_disconnected"`
}

// Missing leaves out samples at random.
type Missing struct {
	Probability float64  `json:"probability"`
	Signals     []string `json:"signals"` // empty: all signals
}

// Delay sends samples late at random, which also changes their order.
type Delay struct {
	Probability float64 `json:"probability"`
	MinMS       int64   `json:"min_ms"`
	MaxMS       int64   `json:"max_ms"`
}

// Disconnect starts an outage at a random sample.
type Disconnect struct {
	Probability float64 `json:"probability"`
	MinMS       int64   `json:"min_ms"`
	MaxMS       int64   `json:"max_ms"`
}

// Outage is a disconnection at a fixed time from the first sample.
type Outage struct {
	AtMS       int64 `json:"at_ms"`
	DurationMS int64 `json:"duration_ms"`
}

// Load reads and validates a scenario file.
func Load(path string) (*Scenario, error) {
	data, err := fixture.ReadFile(path, maxFileBytes)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse validates a scenario.
func Parse(data []byte) (*Scenario, error) {
	var s Scenario
	if err := fixture.DecodeJSON(data, Format, &s); err != nil {
		return nil, err
	}
	if len(s.Name) > 200 || strconv.Quote(s.Name) != `"`+s.Name+`"` {
		return nil, errors.New("name must be printable text without quotes or backslashes, at most 200 characters")
	}
	if s.Seed > MaxSeed {
		return nil, fmt.Errorf("seed is over %d", uint64(MaxSeed))
	}
	if s.Missing != nil && !probability(s.Missing.Probability) {
		return nil, errors.New("missing.probability must be from 0 to 1")
	}
	if d := s.Delay; d != nil {
		if err := random("delay", d.Probability, d.MinMS, d.MaxMS); err != nil {
			return nil, err
		}
	}
	if d := s.Disconnect; d != nil {
		if err := random("disconnect", d.Probability, d.MinMS, d.MaxMS); err != nil {
			return nil, err
		}
	}
	if len(s.Outages) > maxOutages {
		return nil, fmt.Errorf("more than %d outages", maxOutages)
	}
	for i, o := range s.Outages {
		if o.AtMS < 0 || o.AtMS > int64(fixture.MaxSpan/time.Millisecond) || o.DurationMS < 1 || o.DurationMS > maxMillis {
			return nil, fmt.Errorf("outages[%d]: at_ms must be from 0 and duration_ms from 1 to %d", i, maxMillis)
		}
	}
	switch s.WhileDisconnected {
	case "", Drop, Buffer:
	default:
		return nil, fmt.Errorf("while_disconnected must be %q or %q", Drop, Buffer)
	}
	return &s, nil
}

func probability(p float64) bool { return p >= 0 && p <= 1 }

func random(name string, p float64, lo, hi int64) error {
	if !probability(p) {
		return fmt.Errorf("%s.probability must be from 0 to 1", name)
	}
	if lo < 1 || hi < lo || hi > maxMillis {
		return fmt.Errorf("%s: min_ms must be from 1, max_ms at least min_ms and at most %d", name, maxMillis)
	}
	return nil
}

// Reasons for not sending a sample.
const (
	ReasonMissing      = "missing"
	ReasonDisconnected = "disconnected"
)

// Decision is what the replay does with one sample.
type Decision struct {
	Seq      int           // 1-based position in the fixture
	At       time.Duration // from the first sample
	SendAt   time.Duration // At plus delay and buffering; meaningless when dropped
	Send     bool
	Reason   string // why the sample is dropped
	Delay    time.Duration
	Buffered bool // held back until the connection returns
}

// Window is one disconnection, [Start, End).
type Window struct{ Start, End time.Duration }

// Plan is the complete list of decisions.
type Plan struct {
	Decisions []Decision // in fixture order
	Order     []int      // indexes of the decisions to send, in sending order
	Outages   []Window   // in time order, not overlapping
	SHA256    string     // of the outages, decisions and values
}

// Build decides what happens to every sample.
func Build(f *fixture.Fixture, s *Scenario) (*Plan, error) {
	if s == nil {
		s = &Scenario{}
	}
	affected, err := missingSignals(f, s.Missing)
	if err != nil {
		return nil, err
	}
	start := f.Samples[0].Time
	p := &Plan{Decisions: make([]Decision, len(f.Samples))}
	if p.Outages, err = outages(f, s, start); err != nil {
		return nil, err
	}
	for i, sample := range f.Samples {
		d := Decision{Seq: i + 1, At: sample.Time.Sub(start), Send: true}
		d.SendAt = d.At
		if s.Missing != nil && affected[sample.Signal] && Chance(s.Seed, "missing", d.Seq) < s.Missing.Probability {
			d.Send, d.Reason = false, ReasonMissing
		}
		if d.Send && s.Delay != nil && Chance(s.Seed, "delay", d.Seq) < s.Delay.Probability {
			d.Delay = between(s.Seed, "delay-length", d.Seq, s.Delay.MinMS, s.Delay.MaxMS)
			d.SendAt += d.Delay
		}
		if d.Send {
			if w, ok := during(p.Outages, d.SendAt); ok {
				if s.WhileDisconnected == Buffer {
					d.SendAt, d.Buffered = w.End, true
				} else {
					d.Send, d.Reason = false, ReasonDisconnected
				}
			}
		}
		if d.Send {
			p.Order = append(p.Order, i)
		}
		p.Decisions[i] = d
	}
	sort.SliceStable(p.Order, func(a, b int) bool {
		return p.Decisions[p.Order[a]].SendAt < p.Decisions[p.Order[b]].SendAt
	})
	p.SHA256 = p.hash(f)
	return p, nil
}

func missingSignals(f *fixture.Fixture, m *Missing) ([]bool, error) {
	affected := make([]bool, len(f.Signals))
	if m == nil {
		return affected, nil
	}
	index := map[string]int{}
	for i, s := range f.Signals {
		index[s.ID] = i
		affected[i] = len(m.Signals) == 0
	}
	for _, id := range m.Signals {
		i, ok := index[id]
		if !ok {
			return nil, fmt.Errorf("missing.signals: the fixture has no signal %s", strconv.QuoteToASCII(id))
		}
		affected[i] = true
	}
	return affected, nil
}

func outages(f *fixture.Fixture, s *Scenario, start time.Time) ([]Window, error) {
	var all []Window
	for _, o := range s.Outages {
		at := time.Duration(o.AtMS) * time.Millisecond
		all = append(all, Window{at, at + time.Duration(o.DurationMS)*time.Millisecond})
	}
	if s.Disconnect != nil {
		var end time.Duration
		for i, sample := range f.Samples {
			at := sample.Time.Sub(start)
			if at >= end && Chance(s.Seed, "disconnect", i+1) < s.Disconnect.Probability {
				end = at + between(s.Seed, "disconnect-length", i+1, s.Disconnect.MinMS, s.Disconnect.MaxMS)
				all = append(all, Window{at, end})
			}
		}
	}
	if len(all) > maxOutages {
		return nil, fmt.Errorf("the scenario makes more than %d outages; lower disconnect.probability", maxOutages)
	}
	sort.Slice(all, func(a, b int) bool {
		return all[a].Start < all[b].Start || all[a].Start == all[b].Start && all[a].End < all[b].End
	})
	var merged []Window
	for _, w := range all {
		if n := len(merged); n > 0 && w.Start <= merged[n-1].End {
			merged[n-1].End = max(merged[n-1].End, w.End)
		} else {
			merged = append(merged, w)
		}
	}
	return merged, nil
}

func during(windows []Window, at time.Duration) (Window, bool) {
	i := sort.Search(len(windows), func(i int) bool { return windows[i].End > at })
	if i < len(windows) && windows[i].Start <= at {
		return windows[i], true
	}
	return Window{}, false
}

// hash covers everything the plan decides, including the values, in a fixed text form.
func (p *Plan) hash(f *fixture.Fixture) string {
	h := sha256.New()
	fmt.Fprintln(h, "signal-replay-plan/1")
	for _, w := range p.Outages {
		fmt.Fprintf(h, "outage %d %d\n", w.Start, w.End)
	}
	for i, d := range p.Decisions {
		s := f.Samples[i]
		sig := f.Signals[s.Signal]
		fmt.Fprintf(h, "%d %d %d %t %q %d %t %s %s %q %s\n", d.Seq, d.At, d.SendAt, d.Send, d.Reason, d.Delay, d.Buffered,
			sig.ID, sig.Type, sig.Unit, s.Value)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// draw gives an independent random number for each seed, purpose and sample. A change to one kind of fault therefore
// never moves the others, and the numbers do not depend on the Go version.
func draw(seed uint64, purpose string, seq int) uint64 {
	buf := make([]byte, 16, 16+len(purpose))
	binary.BigEndian.PutUint64(buf, seed)
	binary.BigEndian.PutUint64(buf[8:], uint64(seq))
	sum := sha256.Sum256(append(buf, purpose...))
	return binary.BigEndian.Uint64(sum[:])
}

// Chance gives a number in [0, 1) for a seed, purpose and sequence number.
func Chance(seed uint64, purpose string, seq int) float64 {
	return math.Ldexp(float64(draw(seed, purpose, seq)>>11), -53)
}

func between(seed uint64, purpose string, seq int, lo, hi int64) time.Duration {
	return time.Duration(lo+int64(draw(seed, purpose, seq)%uint64(hi-lo+1))) * time.Millisecond
}
