package scenario

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/JSP-IT/industrial-signal-replay/internal/fixture"
)

// seconds makes a fixture with one counter sample per second.
func seconds(t *testing.T, n int) *fixture.Fixture {
	t.Helper()
	var b strings.Builder
	b.WriteString("# signal-replay-csv/1\ntime,signal,type,value\n")
	start := time.Date(2026, 1, 15, 6, 0, 0, 0, time.UTC)
	for i := range n {
		fmt.Fprintf(&b, "%s,s%d,counter,%d\n", start.Add(time.Duration(i)*time.Second).Format(time.RFC3339), i%2, i)
	}
	f, err := fixture.Parse("t.csv", []byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func build(t *testing.T, f *fixture.Fixture, s Scenario) *Plan {
	t.Helper()
	p, err := Build(f, &s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func everything(seed uint64) Scenario {
	return Scenario{Seed: seed, WhileDisconnected: Buffer,
		Missing:    &Missing{Probability: 0.1},
		Delay:      &Delay{Probability: 0.3, MinMS: 100, MaxMS: 5000},
		Disconnect: &Disconnect{Probability: 0.02, MinMS: 1000, MaxMS: 20000}}
}

func TestSameInputSameDecisions(t *testing.T) {
	f := seconds(t, 2000)
	a, b := build(t, f, everything(42)), build(t, f, everything(42))
	if !reflect.DeepEqual(a, b) {
		t.Error("the same seed gave different plans")
	}
	if c := build(t, f, everything(43)); c.SHA256 == a.SHA256 {
		t.Error("another seed gave the same plan")
	}
	// Changes here mean that old seeds no longer reproduce old replays: that needs a new scenario version.
	const want = "015b00661e2645c8e8654c6570735eece15839f7410404ee2c6775a92f8cc6a9"
	if a.SHA256 != want {
		t.Errorf("the decisions of seed 42 have changed: %s", a.SHA256)
	}
}

func TestFaultsAreIndependent(t *testing.T) {
	f := seconds(t, 1000)
	s := everything(5)
	s.Disconnect = nil
	missing := func(p *Plan) (seqs []int) {
		for _, d := range p.Decisions {
			if d.Reason == ReasonMissing {
				seqs = append(seqs, d.Seq)
			}
		}
		return
	}
	before := missing(build(t, f, s))
	s.Delay = nil
	if after := missing(build(t, f, s)); !reflect.DeepEqual(before, after) || len(after) < 50 || len(after) > 150 {
		t.Errorf("removing the delays changed the missing samples, or their number is odd: %d", len(after))
	}
}

func TestMissingSelectedSignals(t *testing.T) {
	f := seconds(t, 100)
	p := build(t, f, Scenario{Missing: &Missing{Probability: 1, Signals: []string{"s1"}}})
	if len(p.Order) != 50 {
		t.Fatalf("%d left", len(p.Order))
	}
	for _, i := range p.Order {
		if f.Signals[f.Samples[i].Signal].ID != "s0" {
			t.Fatal("the wrong signal was left out")
		}
	}
	if _, err := Build(f, &Scenario{Missing: &Missing{Probability: 1, Signals: []string{"typo"}}}); err == nil {
		t.Error("an unknown signal was accepted")
	}
}

func TestOutages(t *testing.T) {
	f := seconds(t, 20)
	// Two that overlap and one that touches them: a single outage from 5 to 12 seconds.
	outages := []Outage{{AtMS: 8000, DurationMS: 2000}, {AtMS: 5000, DurationMS: 4000}, {AtMS: 10000, DurationMS: 2000}}
	p := build(t, f, Scenario{Outages: outages})
	if want := []Window{{5 * time.Second, 12 * time.Second}}; !reflect.DeepEqual(p.Outages, want) {
		t.Fatalf("got %v", p.Outages)
	}
	for i, d := range p.Decisions {
		if lost := i >= 5 && i < 12; d.Send == lost || lost && d.Reason != ReasonDisconnected {
			t.Errorf("sample at %d s: %+v", i, d)
		}
	}
	p = build(t, f, Scenario{Outages: outages, WhileDisconnected: Buffer})
	if len(p.Order) != 20 {
		t.Fatal("buffering lost samples")
	}
	for n, i := range p.Order {
		d := p.Decisions[i]
		if i != n {
			t.Errorf("place %d has sample %d", n, i)
		}
		if i >= 5 && i < 12 && (!d.Buffered || d.SendAt != 12*time.Second) {
			t.Errorf("sample %d: %+v", i, d)
		}
	}
}

func TestDelayChangesOrder(t *testing.T) {
	p := build(t, seconds(t, 200), Scenario{Seed: 3, Delay: &Delay{Probability: 0.5, MinMS: 2000, MaxMS: 4000}})
	last, moved := time.Duration(0), false
	for n, i := range p.Order {
		d := p.Decisions[i]
		if d.SendAt < last {
			t.Fatal("not in sending order")
		}
		if d.Delay != 0 && (d.Delay < 2*time.Second || d.Delay > 4*time.Second || d.SendAt != d.At+d.Delay) {
			t.Errorf("%+v", d)
		}
		last, moved = d.SendAt, moved || i != n
	}
	if !moved {
		t.Error("no sample came late")
	}
}

func TestParse(t *testing.T) {
	if _, err := Parse([]byte(`{"format":"signal-replay-scenario/1","name":"Älykäs","seed":9007199254740991,"outages":[{"at_ms":0,"duration_ms":1}]}`)); err != nil {
		t.Error(err)
	}
	for _, body := range []string{
		`"seed":9007199254740992`, `"seed":-1`, `"seed":1.5`, `"name":"a\nb"`, `"unknown":1`, `"while_disconnected":"wait"`,
		`"missing":{"probability":1.1}`, `"missing":{"probability":-0.1}`,
		`"delay":{"probability":0.5,"min_ms":0,"max_ms":5}`, `"delay":{"probability":0.5,"min_ms":6,"max_ms":5}`,
		`"disconnect":{"probability":0.5,"min_ms":1,"max_ms":86400001}`, `"disconnect":{"probability":2,"min_ms":1,"max_ms":1}`,
		`"outages":[{"at_ms":-1,"duration_ms":1}]`, `"outages":[{"at_ms":1,"duration_ms":0}]`,
	} {
		if _, err := Parse([]byte(`{"format":"signal-replay-scenario/1",` + body + `}`)); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}
