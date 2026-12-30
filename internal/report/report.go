// Package report describes a replay and its results, for people and for programs.
package report

import (
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/JSP-IT/industrial-signal-replay/internal/fixture"
	"github.com/JSP-IT/industrial-signal-replay/internal/replay"
	"github.com/JSP-IT/industrial-signal-replay/internal/scenario"
)

// Format identifies the JSON results.
const Format = "signal-replay-result/1"

// Report is the JSON result. A dry run has no Delivery, and is identical on every run.
type Report struct {
	Format   string    `json:"format"`
	Tool     string    `json:"tool"`
	Fixture  Fixture   `json:"fixture"`
	Scenario Scenario  `json:"scenario"`
	Replay   Settings  `json:"replay"`
	Plan     Plan      `json:"plan"`
	Delivery *Delivery `json:"delivery,omitempty"`
	Records  []Record  `json:"records,omitempty"`
}

// Fixture identifies the input.
type Fixture struct {
	Name                string `json:"name"`
	SHA256              string `json:"sha256"`
	Signals             int    `json:"signals"`
	Samples             int    `json:"samples"`
	SpanMS              int64  `json:"span_ms"`
	DuplicateTimestamps int    `json:"duplicate_timestamps"`
	CounterResets       int    `json:"counter_resets"`
}

// Scenario identifies the faults.
type Scenario struct {
	Name string `json:"name"`
	Seed uint64 `json:"seed"`
}

// Settings are the options that affect the pace and the messages.
type Settings struct {
	RunID       string  `json:"run_id"`
	Speed       float64 `json:"speed"` // 0 is max
	Rate        float64 `json:"rate"`
	Concurrency int     `json:"concurrency"`
	Attempts    int     `json:"attempts"`
	Timestamps  string  `json:"timestamps"`
	DurationMS  int64   `json:"planned_duration_ms"`
}

// Plan sums up the decisions.
type Plan struct {
	SHA256       string   `json:"sha256"`
	Send         int      `json:"send"`
	Delayed      int      `json:"delayed"`
	Buffered     int      `json:"buffered"`
	Missing      int      `json:"dropped_missing"`
	Disconnected int      `json:"dropped_disconnected"`
	Outages      []Outage `json:"outages"`
}

// Outage is one disconnection, from the first sample.
type Outage struct {
	AtMS       int64 `json:"at_ms"`
	DurationMS int64 `json:"duration_ms"`
}

// Delivery tells what happened.
type Delivery struct {
	Destination   string    `json:"destination"`
	Remote        bool      `json:"remote"`
	Authorization string    `json:"authorization,omitempty"`
	StartedAt     time.Time `json:"started_at"`
	DurationMS    int64     `json:"duration_ms"`
	Delivered     int       `json:"delivered"`
	Failed        int       `json:"failed"`
	NotSent       int       `json:"not_sent"`
	Retries       int       `json:"retries"`
	MaxLateMS     int64     `json:"max_late_ms"`
	Errors        []Count   `json:"errors"`
	Ended         string    `json:"ended_early,omitempty"`
}

// Count is an error and how many messages it stopped.
type Count struct {
	Error string `json:"error"`
	Count int    `json:"count"`
}

// Record is one sample. The values are not repeated here.
type Record struct {
	Seq       int           `json:"seq"`
	Signal    string        `json:"signal"`
	AtMS      float64       `json:"at_ms"`
	SendAtMS  *float64      `json:"send_at_ms,omitempty"`
	Decision  string        `json:"decision"` // send, or the reason for dropping
	DelayMS   int64         `json:"delay_ms,omitempty"`
	Buffered  bool          `json:"buffered,omitempty"`
	Status    replay.Status `json:"status,omitempty"`
	Attempts  int           `json:"attempts,omitempty"`
	LateMS    int64         `json:"late_ms,omitempty"`
	LastError string        `json:"error,omitempty"`
}

// New describes a plan.
func New(version string, f *fixture.Fixture, s *scenario.Scenario, p *scenario.Plan, o replay.Options) *Report {
	stats := f.Stats()
	r := &Report{
		Format:   Format,
		Tool:     "signal-replay " + version,
		Fixture:  Fixture{f.Name, f.SHA256, len(f.Signals), len(f.Samples), f.Span().Milliseconds(), stats.DuplicateTimestamps, stats.CounterResets},
		Scenario: Scenario{s.Name, s.Seed},
		Replay:   Settings{o.RunID, o.Speed, o.Rate, o.Concurrency, o.Attempts, "original", replay.Duration(p, o.Speed).Milliseconds()},
		Plan:     Plan{SHA256: p.SHA256, Send: len(p.Order), Outages: []Outage{}},
	}
	if o.Rebase {
		r.Replay.Timestamps = "now"
	}
	for _, w := range p.Outages {
		r.Plan.Outages = append(r.Plan.Outages, Outage{w.Start.Milliseconds(), (w.End - w.Start).Milliseconds()})
	}
	for _, d := range p.Decisions {
		switch {
		case d.Reason == scenario.ReasonMissing:
			r.Plan.Missing++
		case d.Reason == scenario.ReasonDisconnected:
			r.Plan.Disconnected++
		}
		if d.Send && d.Delay > 0 {
			r.Plan.Delayed++
		}
		if d.Buffered {
			r.Plan.Buffered++
		}
	}
	return r
}

// Finish adds the results of a real replay.
func (r *Report) Finish(destination string, remote bool, authorization string, started time.Time, took time.Duration, outcomes []replay.Outcome, err error) {
	d := &Delivery{Destination: destination, Remote: remote, StartedAt: started.UTC().Truncate(time.Millisecond), DurationMS: took.Milliseconds(), Errors: []Count{}}
	if remote {
		d.Authorization = authorization
	}
	if err != nil {
		d.Ended = err.Error()
	}
	errors := map[string]int{}
	for _, o := range outcomes {
		switch o.Status {
		case replay.Delivered:
			d.Delivered++
		case replay.Failed:
			d.Failed++
			errors[o.Error]++
		case replay.NotSent:
			d.NotSent++
		}
		d.Retries += max(0, o.Attempts-1)
		d.MaxLateMS = max(d.MaxLateMS, o.Late.Milliseconds())
	}
	for e, n := range errors {
		d.Errors = append(d.Errors, Count{e, n})
	}
	slices.SortFunc(d.Errors, func(a, b Count) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		if a.Error < b.Error {
			return -1
		}
		return 1
	})
	r.Delivery = d
}

// Complete tells whether every planned message was delivered.
func (r *Report) Complete() bool {
	return r.Delivery != nil && r.Delivery.Delivered == r.Plan.Send && r.Delivery.Ended == ""
}

// AddRecords adds every sample. outcomes is nil in a dry run.
func (r *Report) AddRecords(p *scenario.Plan, f *fixture.Fixture, outcomes []replay.Outcome) {
	r.Records = make([]Record, len(p.Decisions))
	for i, d := range p.Decisions {
		rec := Record{Seq: d.Seq, Signal: f.Signals[f.Samples[i].Signal].ID, AtMS: ms(d.At), Decision: "send", DelayMS: d.Delay.Milliseconds(), Buffered: d.Buffered}
		if d.Send {
			at := ms(d.SendAt)
			rec.SendAtMS = &at
		} else {
			rec.Decision = d.Reason
		}
		if outcomes != nil {
			o := outcomes[i]
			rec.Status, rec.Attempts, rec.LateMS, rec.LastError = o.Status, o.Attempts, o.Late.Milliseconds(), o.Error
		}
		r.Records[i] = rec
	}
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// Text writes the summary for people.
func (r *Report) Text(w io.Writer) {
	line := func(name, format string, a ...any) { fmt.Fprintf(w, "%-13s %s\n", name, fmt.Sprintf(format, a...)) }
	line("Fixture", "%s: %d signals, %d samples, %s", r.Fixture.Name, r.Fixture.Signals, r.Fixture.Samples, duration(r.Fixture.SpanMS))
	if r.Scenario.Name != "" {
		line("Scenario", "%s, seed %d", r.Scenario.Name, r.Scenario.Seed)
	}
	speed := "as fast as the rate limit allows"
	if r.Replay.Speed != 0 {
		speed = fmt.Sprintf("%vx, %s", r.Replay.Speed, duration(r.Replay.DurationMS))
	}
	line("Speed", "%s", speed)
	line("Decisions", "%d to send (%d delayed, %d buffered), %d missing, %d lost while disconnected",
		r.Plan.Send, r.Plan.Delayed, r.Plan.Buffered, r.Plan.Missing, r.Plan.Disconnected)
	for _, o := range r.Plan.Outages {
		line("Outage", "at %s for %s", duration(o.AtMS), duration(o.DurationMS))
	}
	line("Plan", "%s", r.Plan.SHA256)
	d := r.Delivery
	if d == nil {
		line("Result", "dry run, nothing was sent")
		return
	}
	line("Destination", "%s", d.Destination)
	if d.Authorization != "" {
		line("Authorized by", "%s", d.Authorization)
	}
	line("Result", "%d delivered, %d failed, %d not sent, %d retries, at most %d ms late", d.Delivered, d.Failed, d.NotSent, d.Retries, d.MaxLateMS)
	for _, e := range d.Errors {
		line("Error", "%d x %s", e.Count, e.Error)
	}
	if d.Ended != "" {
		line("Ended early", "%s", d.Ended)
	}
}

// TextRecords writes one line per sample.
func (r *Report) TextRecords(w io.Writer) {
	fmt.Fprintf(w, "\n%6s  %-28s %12s %12s  %s\n", "seq", "signal", "at", "send at", "decision")
	for _, x := range r.Records {
		at := "-"
		if x.SendAtMS != nil {
			at = duration(int64(*x.SendAtMS))
		}
		note := x.Decision
		if x.DelayMS > 0 {
			note += fmt.Sprintf(", %d ms late", x.DelayMS)
		}
		if x.Buffered {
			note += ", buffered"
		}
		if x.Status != "" {
			note += " -> " + string(x.Status)
		}
		fmt.Fprintf(w, "%6d  %-28s %12s %12s  %s\n", x.Seq, x.Signal, duration(int64(x.AtMS)), at, note)
	}
}

func duration(ms int64) string { return (time.Duration(ms) * time.Millisecond).String() }
