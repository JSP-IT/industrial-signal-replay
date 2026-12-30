package receiver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const event = `{"format":"signal-replay-event/1","run_id":"r","seq":1,"signal":"a","type":"number","time":"2026-01-15T06:00:00Z","value":1.5}`

func post(r *Receiver, kind, body string) int {
	req := httptest.NewRequest("POST", "/events", strings.NewReader(body))
	req.Header.Set("Content-Type", kind)
	w := httptest.NewRecorder()
	r.Server().Handler.ServeHTTP(w, req)
	return w.Code
}

func TestReceiver(t *testing.T) {
	var events int
	r := &Receiver{OnEvent: func(Event) { events++ }}
	for _, c := range []struct {
		kind, body string
		want       int
	}{
		{"application/json; charset=utf-8", event, http.StatusAccepted},
		{"application/json", event, http.StatusOK}, // the same message again
		{"text/plain", event, http.StatusUnsupportedMediaType},
		{"application/json", strings.Replace(event, "1.5", `"x"`, 1), http.StatusUnprocessableEntity},
		{"application/json", strings.Replace(event, `"a"`, `"\u001b[2J"`, 1), http.StatusUnprocessableEntity},
		{"application/json", strings.Replace(event, `"r"`, `"r r"`, 1), http.StatusUnprocessableEntity},
		{"application/json", "{", http.StatusUnprocessableEntity},
		{"application/json", strings.Repeat(" ", maxBody+1), http.StatusRequestEntityTooLarge},
	} {
		if got := post(r, c.kind, c.body); got != c.want {
			t.Errorf("%.60s: %d, want %d", c.body, got, c.want)
		}
	}
	if n := r.Counts(); events != 1 || n != (Counts{Requests: 8, Accepted: 1, Duplicates: 1, Refused: 6}) {
		t.Errorf("%d events, %+v", events, n)
	}
}

func TestFailEvery(t *testing.T) {
	r := &Receiver{FailEvery: 2}
	if a, b, c := post(r, "application/json", event), post(r, "application/json", event), post(r, "application/json", event); a != 202 || b != 503 || c != 200 {
		t.Error(a, b, c)
	}
}
