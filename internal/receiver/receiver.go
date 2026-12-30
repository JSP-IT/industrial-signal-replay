// Package receiver is a small HTTP receiver for trying a replay on one computer.
package receiver

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"sync"
	"time"

	"github.com/JSP-IT/industrial-signal-replay/internal/fixture"
	"github.com/JSP-IT/industrial-signal-replay/internal/replay"
)

const (
	maxBody = 64 << 10
	maxKeys = 1_000_000 // the most message ids remembered for finding duplicates
)

// Event is a received message.
type Event struct {
	Format string          `json:"format"`
	RunID  string          `json:"run_id"`
	Seq    int             `json:"seq"`
	Signal string          `json:"signal"`
	Type   fixture.Type    `json:"type"`
	Unit   string          `json:"unit,omitempty"`
	Time   string          `json:"time"`
	Value  json.RawMessage `json:"value"`
}

// Counts sum up what a receiver has seen.
type Counts struct {
	Requests   int `json:"requests"`
	Accepted   int `json:"accepted"`
	Duplicates int `json:"duplicates"`
	Refused    int `json:"refused"`
	Failures   int `json:"simulated_failures"`
}

// Receiver accepts events on POST /events.
type Receiver struct {
	FailEvery int         // answer every nth request with 503
	OnEvent   func(Event) // called for each new event, one at a time

	mu     sync.Mutex
	counts Counts
	seen   map[string]bool
}

// Counts returns the numbers so far.
func (r *Receiver) Counts() Counts {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counts
}

// Server wraps the receiver with timeouts.
func (r *Receiver) Server() *http.Server {
	mux := http.NewServeMux()
	mux.Handle("POST /events", r)
	return &http.Server{
		Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10,
	}
}

func (r *Receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, readErr := io.ReadAll(http.MaxBytesReader(w, req.Body, maxBody))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counts.Requests++
	if r.FailEvery > 0 && r.counts.Requests%r.FailEvery == 0 {
		r.counts.Failures++
		http.Error(w, "simulated failure", http.StatusServiceUnavailable)
		return
	}
	refuse := func(status int, text string) {
		r.counts.Refused++
		http.Error(w, text, status)
	}
	// A web page cannot send this content type to another site without asking first, so no page can add events.
	if t, _, err := mime.ParseMediaType(req.Header.Get("Content-Type")); err != nil || t != "application/json" {
		refuse(http.StatusUnsupportedMediaType, "the content type must be application/json")
		return
	}
	var tooLarge *http.MaxBytesError
	if errors.As(readErr, &tooLarge) {
		refuse(http.StatusRequestEntityTooLarge, "the body is too large")
		return
	}
	var e Event
	if readErr != nil || fixture.DecodeJSON(body, replay.EventFormat, &e) != nil || !valid(e) {
		refuse(http.StatusUnprocessableEntity, "not a valid "+replay.EventFormat)
		return
	}
	id := replay.Message{RunID: e.RunID, Seq: e.Seq}.ID()
	if r.seen[id] {
		r.counts.Duplicates++
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.seen == nil {
		r.seen = map[string]bool{}
	}
	if len(r.seen) < maxKeys {
		r.seen[id] = true
	}
	r.counts.Accepted++
	if r.OnEvent != nil {
		r.OnEvent(e)
	}
	w.WriteHeader(http.StatusAccepted)
}

func valid(e Event) bool {
	if _, err := time.Parse(time.RFC3339Nano, e.Time); err != nil || e.Seq < 1 || !ValidRunID(e.RunID) {
		return false
	}
	return fixture.CheckSignal(fixture.Signal{ID: e.Signal, Type: e.Type, Unit: e.Unit}) == nil &&
		fixture.CheckValue(e.Type, string(e.Value)) == nil
}

// ValidRunID allows 1 to 64 letters, digits, '.', '_' and '-'.
func ValidRunID(s string) bool {
	if len(s) < 1 || len(s) > 64 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
