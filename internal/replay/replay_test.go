package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/JSP-IT/industrial-signal-replay/internal/fixture"
	"github.com/JSP-IT/industrial-signal-replay/internal/scenario"
)

// These tests run in synctest bubbles: time is fake, moves only when everything waits, and is exact.

type fake struct {
	mu      sync.Mutex
	start   time.Time
	log     []string // "<time since start> <what>"
	active  int
	peak    int
	takes   time.Duration
	answers func(m Message, call int) error
	calls   int
}

func (s *fake) note(what string) { s.log = append(s.log, fmt.Sprint(time.Since(s.start), " ", what)) }

func (s *fake) Connect(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.note("connect")
	return nil
}

func (s *fake) Disconnect() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.note("disconnect")
}

func (s *fake) Send(ctx context.Context, m Message) error {
	s.mu.Lock()
	s.calls++
	call := s.calls
	s.active++
	s.peak = max(s.peak, s.active)
	s.note(fmt.Sprint(m.Seq))
	s.mu.Unlock()
	err := wait(ctx, s.takes)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active--
	if err != nil {
		return err
	}
	if s.answers != nil {
		return s.answers(m, call)
	}
	return nil
}

func samples(t *testing.T, seconds ...float64) *fixture.Fixture {
	t.Helper()
	var b strings.Builder
	b.WriteString("# signal-replay-csv/1\ntime,signal,type,unit,value\n")
	for i, s := range seconds {
		at := time.Date(2026, 1, 15, 6, 0, 0, 0, time.UTC).Add(time.Duration(s * float64(time.Second)))
		fmt.Fprintf(&b, "%s,a,number,Cel,%d.50\n", at.Format(time.RFC3339Nano), i)
	}
	f, err := fixture.Parse("t.csv", []byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func options() Options {
	return Options{RunID: "run", Speed: 1, Rate: 1000, Concurrency: 1, Attempts: 3, Backoff: time.Second, Timeout: 5 * time.Second, StopAfter: 3}
}

// play runs in a bubble and returns what the sink saw.
func play(t *testing.T, f *fixture.Fixture, sc scenario.Scenario, o Options, s *fake) (out []Outcome, err error) {
	t.Helper()
	p, err := scenario.Build(f, &sc)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		s.start = time.Now()
		out, err = Run(t.Context(), f, p, s, o)
	})
	return out, err
}

func same(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestSchedule(t *testing.T) {
	// Connecting uses the first turn of the rate limit, so sample 1 leaves after 1 ms. Samples 3 and 4 share a moment,
	// and the rate limit keeps them 1 ms apart.
	f := samples(t, 0, 1.5, 60, 60, 3600)
	s := &fake{}
	if _, err := play(t, f, scenario.Scenario{}, options(), s); err != nil {
		t.Fatal(err)
	}
	same(t, s.log, "0s connect", "1ms 1", "1.5s 2", "1m0s 3", "1m0.001s 4", "1h0m0s 5", "1h0m0s disconnect")

	o := options()
	o.Speed = 60
	s = &fake{}
	if _, err := play(t, f, scenario.Scenario{}, o, s); err != nil {
		t.Fatal(err)
	}
	same(t, s.log, "0s connect", "1ms 1", "25ms 2", "1s 3", "1.001s 4", "1m0s 5", "1m0s disconnect")
}

func TestMaxSpeedKeepsToTheRate(t *testing.T) {
	o := options()
	o.Speed, o.Rate = 0, 2
	s := &fake{}
	if _, err := play(t, samples(t, 0, 100, 200), scenario.Scenario{}, o, s); err != nil {
		t.Fatal(err)
	}
	same(t, s.log, "0s connect", "500ms 1", "1s 2", "1.5s 3", "1.5s disconnect")
}

func TestOutageDisconnects(t *testing.T) {
	sc := scenario.Scenario{Outages: []scenario.Outage{{AtMS: 1000, DurationMS: 2500}}, WhileDisconnected: scenario.Buffer}
	s := &fake{}
	if _, err := play(t, samples(t, 0, 1, 2, 4), sc, options(), s); err != nil {
		t.Fatal(err)
	}
	same(t, s.log, "0s connect", "1ms 1", "1s disconnect", "3.5s connect", "3.5s 2", "3.501s 3", "4s 4", "4s disconnect")
	sc.WhileDisconnected = scenario.Drop
	out, err := play(t, samples(t, 0, 1, 2, 4), sc, options(), &fake{})
	if err != nil || out[1].Status != Dropped || out[2].Status != Dropped || out[3].Status != Delivered {
		t.Errorf("%v %+v", err, out)
	}
}

func TestRetriesAreBoundedAndRepeatable(t *testing.T) {
	run := func() ([]string, []Outcome) {
		s := &fake{answers: func(m Message, _ int) error {
			if m.Seq == 1 {
				return errors.New("HTTP 503")
			}
			return nil
		}}
		o := options()
		o.Attempts = 4
		out, err := play(t, samples(t, 0, 1), scenario.Scenario{}, o, s)
		if err != nil {
			t.Fatal(err)
		}
		return s.log, out
	}
	log, out := run()
	if out[0].Status != Failed || out[0].Attempts != 4 || out[0].Error != "HTTP 503" || out[1].Status != Delivered {
		t.Errorf("%+v", out)
	}
	if out[1].Late < 3*time.Second {
		t.Errorf("the second message waited for the first: late %s", out[1].Late)
	}
	again, _ := run()
	same(t, again, log...)
	var at []time.Duration
	for _, l := range log[1:5] {
		d, _ := time.ParseDuration(strings.Fields(l)[0])
		at = append(at, d)
	}
	for i, limits := range [][2]time.Duration{{500, 1001}, {1000, 2001}, {2000, 4001}} {
		if gap := at[i+1] - at[i]; gap < limits[0]*time.Millisecond || gap > limits[1]*time.Millisecond {
			t.Errorf("retry %d came after %s", i+1, gap)
		}
	}
}

func TestRetrySucceeds(t *testing.T) {
	s := &fake{answers: func(_ Message, call int) error {
		if call == 1 {
			return errors.New("connection refused")
		}
		return nil
	}}
	out, err := play(t, samples(t, 0), scenario.Scenario{}, options(), s)
	if err != nil || out[0].Status != Delivered || out[0].Attempts != 2 || out[0].Error != "" {
		t.Errorf("%v %+v", err, out)
	}
}

func TestPermanentErrorIsNotRetried(t *testing.T) {
	s := &fake{answers: func(Message, int) error { return PermanentError{errors.New("HTTP 400")} }}
	out, _ := play(t, samples(t, 0), scenario.Scenario{}, options(), s)
	if out[0].Attempts != 1 || out[0].Status != Failed {
		t.Errorf("%+v", out)
	}
}

func TestStopsAfterFailures(t *testing.T) {
	s := &fake{answers: func(Message, int) error { return PermanentError{errors.New("HTTP 401")} }}
	out, err := play(t, samples(t, 0, 1, 2, 3, 4), scenario.Scenario{}, options(), s)
	if !errors.Is(err, ErrStopped) || s.calls != 3 || out[2].Status != Failed || out[3].Status != NotSent {
		t.Errorf("%v, %d calls, %+v", err, s.calls, out)
	}
}

func TestTimeout(t *testing.T) {
	o := options()
	o.Attempts = 1
	out, _ := play(t, samples(t, 0), scenario.Scenario{}, o, &fake{takes: time.Hour})
	if out[0].Error != "timeout" {
		t.Errorf("%+v", out)
	}
}

func TestConcurrencyIsBounded(t *testing.T) {
	o := options()
	o.Speed, o.Concurrency = 0, 3
	s := &fake{takes: time.Second}
	if _, err := play(t, samples(t, 0, 0, 0, 0, 0, 0, 0, 0), scenario.Scenario{}, o, s); err != nil || s.peak != 3 {
		t.Errorf("%v, %d at once", err, s.peak)
	}
}

func TestInterrupt(t *testing.T) {
	f := samples(t, 0, 10, 20)
	p, _ := scenario.Build(f, nil)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		out, err := Run(ctx, f, p, &fake{start: time.Now()}, options())
		if err == nil || out[1].Status != Delivered || out[2].Status != NotSent {
			t.Errorf("%v %+v", err, out)
		}
	})
}

func TestMessage(t *testing.T) {
	m := Message{RunID: "r", Seq: 7, Signal: fixture.Signal{ID: "a/b", Type: fixture.Number, Unit: "Cel"}, Time: time.Date(2026, 1, 15, 6, 0, 0, 5e8, time.UTC), Value: "1.50"}
	const want = `{"format":"signal-replay-event/1","run_id":"r","seq":7,"signal":"a/b","type":"number","unit":"Cel","time":"2026-01-15T06:00:00.5Z","value":1.50}`
	if got := string(m.JSON()); got != want || !json.Valid([]byte(got)) || m.ID() != "r-7" {
		t.Errorf("got %s", got)
	}
}

func TestRebase(t *testing.T) {
	o := options()
	o.Speed, o.Rebase = 2, true
	var times []time.Time
	s := &fake{answers: func(m Message, _ int) error { times = append(times, m.Time); return nil }}
	if _, err := play(t, samples(t, 0, 10), scenario.Scenario{}, o, s); err != nil {
		t.Fatal(err)
	}
	if times[1].Sub(times[0]) != 5*time.Second || times[0].Sub(s.start).Abs() > 10*time.Millisecond {
		t.Errorf("%v from %v", times, s.start)
	}
}

func TestOptionLimits(t *testing.T) {
	for name, change := range map[string]func(*Options){
		"speed": func(o *Options) { o.Speed = MaxSpeed * 2 }, "slow": func(o *Options) { o.Speed = -1 },
		"rate": func(o *Options) { o.Rate = MaxRate + 1 }, "no rate": func(o *Options) { o.Rate = 0 },
		"concurrency": func(o *Options) { o.Concurrency = MaxConcurrency + 1 }, "attempts": func(o *Options) { o.Attempts = MaxAttempts + 1 },
		"backoff": func(o *Options) { o.Backoff = 0 }, "timeout": func(o *Options) { o.Timeout = 0 }, "stop": func(o *Options) { o.StopAfter = 0 },
	} {
		o := options()
		change(&o)
		if o.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
