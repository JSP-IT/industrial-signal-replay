// Package replay sends a plan's samples to a receiver at the right time, within fixed limits.
package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/JSP-IT/industrial-signal-replay/internal/fixture"
	"github.com/JSP-IT/industrial-signal-replay/internal/scenario"
)

// EventFormat identifies the JSON body of every message.
const EventFormat = "signal-replay-event/1"

// Hard limits that no option can exceed.
const (
	MaxSpeed       = 100_000
	MinSpeed       = 0.001
	MaxRate        = 5_000 // attempts per second, retries included
	MaxConcurrency = 16
	MaxAttempts    = 10
	maxBackoff     = 30 * time.Second
)

// Message is one sample on its way to the receiver.
type Message struct {
	RunID  string
	Seq    int
	Signal fixture.Signal
	Time   time.Time
	Value  string // a JSON literal
}

// ID identifies the message across retries, so that a receiver can recognize a duplicate.
func (m Message) ID() string { return m.RunID + "-" + strconv.Itoa(m.Seq) }

// JSON is the message body.
func (m Message) JSON() []byte {
	b, err := json.Marshal(struct {
		Format string          `json:"format"`
		RunID  string          `json:"run_id"`
		Seq    int             `json:"seq"`
		Signal string          `json:"signal"`
		Type   fixture.Type    `json:"type"`
		Unit   string          `json:"unit,omitempty"`
		Time   string          `json:"time"`
		Value  json.RawMessage `json:"value"`
	}{EventFormat, m.RunID, m.Seq, m.Signal.ID, m.Signal.Type, m.Signal.Unit, m.Time.Format(time.RFC3339Nano), json.RawMessage(m.Value)})
	if err != nil {
		panic("replay: a validated value is not JSON: " + err.Error())
	}
	return b
}

// Sink delivers messages. Send must be safe for concurrent use.
type Sink interface {
	Connect(ctx context.Context) error
	Send(ctx context.Context, m Message) error
	Disconnect() // a planned outage; Connect or Send connects again
}

// PermanentError marks a failure that a retry cannot help.
type PermanentError struct{ Err error }

func (e PermanentError) Error() string { return e.Err.Error() }
func (e PermanentError) Unwrap() error { return e.Err }

// Options control the pace and the retries.
type Options struct {
	RunID       string
	Seed        uint64
	Speed       float64 // 1 is real time; 0 sends without waiting for the fixture's own times
	Rate        float64 // attempts per second at most
	Concurrency int
	Attempts    int
	Backoff     time.Duration // before the second attempt; doubles after each
	Timeout     time.Duration // of one attempt
	StopAfter   int           // consecutive failed messages that end the replay
	Rebase      bool          // move the times so that the first sample happens at the start of the replay
}

// Validate checks the options against the hard limits.
func (o Options) Validate() error {
	switch {
	case o.Speed != 0 && !(o.Speed >= MinSpeed && o.Speed <= MaxSpeed):
		return fmt.Errorf("the speed must be from %v to %v, or max", MinSpeed, MaxSpeed)
	case !(o.Rate >= 0.1 && o.Rate <= MaxRate):
		return fmt.Errorf("the rate must be from 0.1 to %d messages per second", MaxRate)
	case o.Concurrency < 1 || o.Concurrency > MaxConcurrency:
		return fmt.Errorf("the concurrency must be from 1 to %d", MaxConcurrency)
	case o.Attempts < 1 || o.Attempts > MaxAttempts:
		return fmt.Errorf("the attempts must be from 1 to %d", MaxAttempts)
	case o.Backoff < 10*time.Millisecond || o.Backoff > maxBackoff:
		return fmt.Errorf("the backoff must be from 10ms to %s", maxBackoff)
	case o.Timeout < 10*time.Millisecond || o.Timeout > 5*time.Minute:
		return errors.New("the timeout must be from 10ms to 5m")
	case o.StopAfter < 1:
		return errors.New("stop-after must be at least 1")
	}
	return nil
}

// Duration is how long the plan takes at a speed, without retries and rate limiting.
func Duration(p *scenario.Plan, speed float64) time.Duration {
	if len(p.Order) == 0 {
		return 0
	}
	return scale(p.Decisions[p.Order[len(p.Order)-1]].SendAt, speed)
}

func scale(d time.Duration, speed float64) time.Duration {
	if speed == 0 {
		return 0
	}
	v := float64(d) / speed
	if v >= math.MaxInt64 {
		return math.MaxInt64
	}
	return time.Duration(v)
}

// Status is what happened to a sample.
type Status string

// The possible outcomes.
const (
	Delivered Status = "delivered"
	Failed    Status = "failed"
	NotSent   Status = "not_sent" // the replay ended first
	Dropped   Status = "dropped"  // by the scenario
)

// Outcome is the result for one sample.
type Outcome struct {
	Status   Status
	Attempts int
	Late     time.Duration // from the planned time to the first attempt
	Error    string
}

// ErrStopped ends a replay after too many consecutive failures.
var ErrStopped = errors.New("stopped after too many consecutive failures")

type event struct {
	at    time.Duration
	kind  int // the order of events at the same moment
	index int
}

const (
	reconnect = iota
	disconnect
	send
)

func timeline(p *scenario.Plan) []event {
	if len(p.Order) == 0 {
		return nil
	}
	last := p.Decisions[p.Order[len(p.Order)-1]].SendAt
	var events []event
	for _, w := range p.Outages {
		if w.Start <= last {
			events = append(events, event{at: w.Start, kind: disconnect})
			if w.End <= last {
				events = append(events, event{at: w.End, kind: reconnect})
			}
		}
	}
	for _, i := range p.Order {
		events = append(events, event{at: p.Decisions[i].SendAt, kind: send, index: i})
	}
	sort.SliceStable(events, func(a, b int) bool {
		return events[a].at < events[b].at || events[a].at == events[b].at && events[a].kind < events[b].kind
	})
	return events
}

type runner struct {
	fixture *fixture.Fixture
	options Options
	sink    Sink
	start   time.Time
	stop    context.CancelCauseFunc

	mu       sync.Mutex
	next     time.Time // when the rate limit allows the next attempt
	failures int       // consecutive
}

// Run replays the plan. It returns one outcome per sample, also when it ends early with an error.
func Run(ctx context.Context, f *fixture.Fixture, p *scenario.Plan, sink Sink, o Options) ([]Outcome, error) {
	outcomes := make([]Outcome, len(p.Decisions))
	for i, d := range p.Decisions {
		outcomes[i].Status = NotSent
		if !d.Send {
			outcomes[i].Status = Dropped
		}
	}
	if err := o.Validate(); err != nil {
		return outcomes, err
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	r := &runner{fixture: f, options: o, sink: sink, stop: stop}
	if _, err := r.attempts(ctx, 0, sink.Connect); err != nil {
		return outcomes, fmt.Errorf("cannot connect: %w", err)
	}
	defer sink.Disconnect()

	r.start = time.Now()
	slots := make(chan struct{}, o.Concurrency)
	var inFlight sync.WaitGroup
	defer inFlight.Wait()
	for _, e := range timeline(p) {
		if wait(ctx, time.Until(r.start.Add(scale(e.at, o.Speed)))) != nil {
			break
		}
		switch e.kind {
		case disconnect:
			inFlight.Wait()
			sink.Disconnect()
		case reconnect:
			c, cancel := context.WithTimeout(ctx, o.Timeout)
			_ = sink.Connect(c) // a failure shows in the next Send, which connects by itself
			cancel()
		case send:
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
			}
			if ctx.Err() != nil {
				break
			}
			inFlight.Go(func() {
				defer func() { <-slots }()
				outcomes[e.index] = r.deliver(ctx, p.Decisions[e.index])
			})
		}
	}
	inFlight.Wait()
	if ctx.Err() != nil {
		return outcomes, context.Cause(ctx)
	}
	return outcomes, nil
}

func (r *runner) deliver(ctx context.Context, d scenario.Decision) Outcome {
	s := r.fixture.Samples[d.Seq-1]
	m := Message{RunID: r.options.RunID, Seq: d.Seq, Signal: r.fixture.Signals[s.Signal], Time: s.Time, Value: s.Value}
	if r.options.Rebase {
		m.Time = r.start.Add(scale(d.At, r.options.Speed)).UTC().Truncate(time.Millisecond)
	}
	var late time.Duration
	first := true
	n, err := r.attempts(ctx, d.Seq, func(c context.Context) error {
		if first {
			first = false
			late = max(0, time.Since(r.start)-scale(d.SendAt, r.options.Speed))
		}
		return r.sink.Send(c, m)
	})
	out := Outcome{Status: Delivered, Attempts: n, Late: late}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case err == nil:
		r.failures = 0
	case ctx.Err() != nil:
		// Interrupted. After an attempt nobody knows whether the receiver got the message.
		out.Status = NotSent
		if n > 0 {
			out.Status, out.Error = Failed, "interrupted"
		}
	default:
		out.Status, out.Error = Failed, err.Error()
		if r.failures++; r.failures >= r.options.StopAfter {
			r.stop(ErrStopped)
		}
	}
	return out
}

// attempts calls do until it succeeds, fails for good or runs out of attempts. It returns the number of calls.
func (r *runner) attempts(ctx context.Context, seq int, do func(context.Context) error) (int, error) {
	backoff := r.options.Backoff
	for n := 1; ; n++ {
		if err := r.limit(ctx); err != nil {
			return n - 1, err
		}
		c, cancel := context.WithTimeout(ctx, r.options.Timeout)
		err := do(c)
		if err != nil && ctx.Err() == nil && c.Err() != nil {
			err = errors.New("timeout")
		}
		cancel()
		var permanent PermanentError
		if err == nil || n == r.options.Attempts || errors.As(err, &permanent) || ctx.Err() != nil {
			return n, err
		}
		// Half to all of the backoff, chosen by the seed.
		jitter := 0.5 + 0.5*scenario.Chance(r.options.Seed, "retry-"+strconv.Itoa(n), seq)
		if err := wait(ctx, time.Duration(float64(backoff)*jitter)); err != nil {
			return n, err
		}
		backoff = min(2*backoff, maxBackoff)
	}
}

// limit spaces all attempts evenly, retries included.
func (r *runner) limit(ctx context.Context) error {
	r.mu.Lock()
	now := time.Now()
	at := r.next
	if at.Before(now) {
		at = now
	}
	r.next = at.Add(time.Duration(float64(time.Second) / r.options.Rate))
	r.mu.Unlock()
	return wait(ctx, at.Sub(now))
}

func wait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}
