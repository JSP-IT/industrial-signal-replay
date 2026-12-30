package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JSP-IT/industrial-signal-replay/internal/receiver"
	"github.com/JSP-IT/industrial-signal-replay/internal/report"
)

const (
	press    = "../../examples/press-line.csv"
	cold     = "../../examples/cold-store.json"
	unstable = "../../examples/scenarios/unstable-network.json"
)

func none(string) string { return "" }

func call(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errs bytes.Buffer
	code := run(t.Context(), args, none, &out, &errs)
	return code, out.String(), errs.String()
}

func results(t *testing.T, text string) report.Report {
	t.Helper()
	var r report.Report
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		t.Fatalf("%v in %s", err, text)
	}
	return r
}

func TestExamplesAreValid(t *testing.T) {
	code, out, _ := call(t, "validate", press, cold)
	if code != 0 || strings.Count(out, "OK ") != 2 || !strings.Contains(out, "2 duplicate timestamps, 1 counter resets") {
		t.Errorf("%d\n%s", code, out)
	}
	scenarios, _ := filepath.Glob("../../examples/scenarios/*.json")
	if len(scenarios) != 3 {
		t.Fatal(scenarios)
	}
	for _, s := range scenarios {
		if code, _, errs := call(t, "replay", "-dry-run", "-scenario", s, press); code != 0 {
			t.Errorf("%s: %s", s, errs)
		}
	}
}

func TestDryRunIsRepeatable(t *testing.T) {
	args := []string{"replay", "-dry-run", "-scenario", unstable, "-records", "-output", "-", press}
	_, first, _ := call(t, args...)
	_, second, _ := call(t, args...)
	r := results(t, first)
	if first != second || r.Delivery != nil || len(r.Records) != r.Fixture.Samples {
		t.Error("two dry runs differ, or the result is incomplete")
	}
	_, fast, _ := call(t, append([]string{"replay", "-speed", "1000"}, args[1:]...)...)
	if results(t, fast).Plan.SHA256 != r.Plan.SHA256 {
		t.Error("the speed changed the decisions")
	}
	_, other, _ := call(t, append([]string{"replay", "-seed", "43"}, args[1:]...)...)
	if results(t, other).Plan.SHA256 == r.Plan.SHA256 {
		t.Error("the seed did not change the decisions")
	}
}

func TestReplayWithRetries(t *testing.T) {
	r := &receiver.Receiver{FailEvery: 7}
	server := httptest.NewServer(r.Server().Handler)
	defer server.Close()
	output := filepath.Join(t.TempDir(), "result.json")
	args := []string{"replay", "-http", server.URL + "/events", "-speed", "max", "-rate", "5000", "-backoff", "10ms", "-concurrency", "4", "-attempts", "10", // sends side by side can meet the 7th request again
		"-scenario", unstable, "-output", output, press}
	code, out, errs := call(t, args...)
	raw, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err, errs)
	}
	got, n := results(t, string(raw)), r.Counts()
	if code != 0 || got.Delivery.Delivered != got.Plan.Send || n.Accepted != got.Plan.Send || got.Delivery.Retries != n.Failures || n.Failures == 0 || n.Refused != 0 {
		t.Errorf("%d\n%s\n%+v\n%+v", code, out, got.Delivery, n)
	}
	before := n.Requests
	if code, _, errs := call(t, args...); code != exitUsage || !strings.Contains(errs, "-force") || r.Counts().Requests != before {
		t.Errorf("an existing file: %d %s", code, errs)
	}
}

func TestFailedDelivery(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	l.Close()
	code, out, _ := call(t, "replay", "-http", "http://"+address, "-speed", "max", "-attempts", "1", "-stop-after", "2", press)
	if code != exitIncomplete || !strings.Contains(out, "2 failed") || !strings.Contains(out, "Ended early") {
		t.Errorf("%d %s", code, out)
	}
}

func TestInterrupted(t *testing.T) {
	r := &receiver.Receiver{}
	server := httptest.NewServer(r.Server().Handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	if code := run(ctx, []string{"replay", "-http", server.URL + "/events", press}, none, &out, io.Discard); code != exitInterrupted || !strings.Contains(out.String(), "not sent") {
		t.Errorf("%d %s", code, out.String())
	}
}

func TestRefusals(t *testing.T) {
	for _, c := range []struct {
		want string
		args []string
	}{
		{"choose one", []string{"replay", press}},
		{"choose one", []string{"replay", "-dry-run", "-http", "http://127.0.0.1", press}},
		{"-allow-remote", []string{"replay", "-http", "http://192.0.2.1", press}},
		{"-authorization", []string{"replay", "-mqtt", "mqtt://192.0.2.1", "-allow-remote", press}},
		{"over the limit", []string{"replay", "-dry-run", "-speed", "0.001", press}},
		{"speed", []string{"replay", "-dry-run", "-speed", "0", press}},
		{"speed", []string{"replay", "-dry-run", "-speed", "NaN", press}},
		{"rate", []string{"replay", "-dry-run", "-rate", "NaN", press}},
		{"seed", []string{"replay", "-dry-run", "-seed", "-1", press}},
		{"run id", []string{"replay", "-dry-run", "-run-id", "a b", press}},
		{"missing.csv: open", []string{"replay", "-dry-run", "missing.csv"}},
		{"QoS", []string{"replay", "-mqtt", "mqtt://127.0.0.1", "-qos", "2", press}},
		{"other computers", []string{"receive", "-listen", "0.0.0.0:0"}},
		{"other computers", []string{"receive", "-listen", ":0"}},
		{"unknown command", []string{"write-plc"}},
	} {
		if code, _, errs := call(t, c.args...); code != exitUsage || !strings.Contains(strings.ToLower(errs), strings.ToLower(c.want)) {
			t.Errorf("%v: %d %s", c.args, code, errs)
		}
	}
}

func TestSecretsStayOut(t *testing.T) {
	var seen atomic.Bool
	r := &receiver.Receiver{FailEvery: 2}
	server := httptest.NewServer(r.Server().Handler)
	defer server.Close()
	env := func(name string) string {
		if name == "SIGNAL_REPLAY_HTTP_TOKEN" {
			seen.Store(true)
			return "very-secret-token"
		}
		return ""
	}
	var out, errs bytes.Buffer
	run(t.Context(), []string{"replay", "-http", server.URL + "/events?key=other-secret", "-speed", "max", "-rate", "5000", "-attempts", "1", "-records", "-output", "-", press}, env, &out, &errs)
	if all := out.String() + errs.String(); !seen.Load() || strings.Contains(all, "very-secret") || strings.Contains(all, "other-secret") {
		t.Error("a secret is in the output, or the token was not used")
	}
}

func TestReceiveStopsAfterCount(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	address := l.Addr().String()
	l.Close()
	var out bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"receive", "-listen", address, "-count", "5"}, none, &out, io.Discard)
	}()
	run(ctx, []string{"replay", "-http", "http://" + address + "/events", "-speed", "max", "-backoff", "50ms", "-attempts", "5", "-stop-after", "1", press}, none, io.Discard, io.Discard)
	if code := <-done; code != 0 || strings.Count(out.String(), "press-1/") < 5 {
		t.Errorf("%d %s", code, out.String())
	}
}
