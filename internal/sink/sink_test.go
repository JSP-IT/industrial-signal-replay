package sink

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/JSP-IT/industrial-signal-replay/internal/fixture"
	"github.com/JSP-IT/industrial-signal-replay/internal/replay"
)

func message(seq int) replay.Message {
	return replay.Message{RunID: "run", Seq: seq, Signal: fixture.Signal{ID: "press-1/parts", Type: fixture.Counter}, Time: time.Unix(1e9, 0).UTC(), Value: "5"}
}

func TestParseDestination(t *testing.T) {
	allowed := Permission{AllowRemote: true, Authorization: "Ticket 1234"}
	for _, c := range []struct {
		url  string
		mqtt bool
		p    Permission
		want string // the address, or part of the error after "!"
	}{
		{"http://127.0.0.1:8640/events", false, Permission{}, "http://127.0.0.1:8640/events"},
		{"http://localhost/x?key=abc", false, Permission{}, "http://localhost:80/x?[redacted]"},
		{"http://[::1]:9/", false, Permission{}, "http://[::1]:9/"},
		{"mqtt://127.0.0.1", true, Permission{}, "mqtt://127.0.0.1:1883"},
		{"mqtts://test.example", true, allowed, "mqtts://test.example:8883"},
		{"https://test.example/in", false, allowed, "https://test.example:443/in"},
		{"https://test.example/in", false, Permission{}, "!-allow-remote"},
		{"http://192.0.2.1/", false, Permission{AllowRemote: true}, "!-authorization"},
		{"http://192.0.2.1/", false, Permission{AllowRemote: true, Authorization: "ok\x1b[2J 123456"}, "!-authorization"},
		{"http://localhost.example/", false, Permission{}, "!not this computer"},
		{"http://0.0.0.0/", false, Permission{}, "!not this computer"},
		{"http://user:hunter2@127.0.0.1/", false, Permission{}, "!user name"},
		{"modbus://127.0.0.1", false, Permission{}, "!http://"},
		{"tcp://127.0.0.1", true, Permission{}, "!mqtt://"},
		{"mqtt://127.0.0.1/topic", true, Permission{}, "!-topic-prefix"},
		{"http://127.0.0.1:0/", false, Permission{}, "!port"},
		{"http:///x", false, Permission{}, "!no host"},
	} {
		d, err := ParseDestination(c.url, c.mqtt, c.p)
		if part, bad := strings.CutPrefix(c.want, "!"); bad {
			if err == nil || !strings.Contains(err.Error(), part) || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("%s: got %v, want %q", c.url, err, part)
			}
		} else if err != nil || d.String() != c.want {
			t.Errorf("%s: got %v, %v", c.url, d, err)
		}
	}
}

func TestLocalNameMustLeadHere(t *testing.T) {
	d := &Destination{} // not remote
	if _, err := d.dial(t.Context(), "tcp", "192.0.2.1:80"); err == nil || !strings.Contains(err.Error(), "does not lead to this computer") {
		t.Errorf("got %v", err)
	}
}

func TestNoSecretsWithoutTLS(t *testing.T) {
	d, err := ParseDestination("http://192.0.2.1/", false, Permission{true, "Ticket 1234"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewHTTP(d, nil, "secret", "test"); err == nil {
		t.Error("a token would have gone out in the clear")
	}
	d, _ = ParseDestination("mqtt://192.0.2.1", true, Permission{true, "Ticket 1234"})
	if _, err := NewMQTT(d, nil, MQTTOptions{TopicPrefix: "t", Password: "secret"}); err == nil {
		t.Error("a password would have gone out in the clear")
	}
}

func httpSink(t *testing.T, url string, c *tls.Config, token string) *HTTP {
	t.Helper()
	d, err := ParseDestination(url, false, Permission{})
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewHTTP(d, c, token, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Disconnect)
	return s
}

func TestHTTP(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://192.0.2.1:3128")
	var got *http.Request
	var body []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		body, _ = io.ReadAll(r.Body)
	}))
	defer server.Close()
	if err := httpSink(t, server.URL+"/events", nil, "tok").Send(t.Context(), message(3)); err != nil {
		t.Fatal(err)
	}
	if got.Method != "POST" || got.Header.Get("Idempotency-Key") != "run-3" || got.Header.Get("Authorization") != "Bearer tok" ||
		got.Header.Get("Content-Type") != "application/json" || !bytes.Equal(body, message(3).JSON()) {
		t.Errorf("%v %v %s", got.Method, got.Header, body)
	}
}

func TestHTTPStatus(t *testing.T) {
	for status, permanent := range map[int]bool{301: true, 307: true, 400: true, 401: true, 408: false, 422: true, 429: false, 500: false, 503: false} {
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(status)
		}))
		err := httpSink(t, server.URL, nil, "").Send(t.Context(), message(1))
		server.Close()
		var p replay.PermanentError
		if err == nil || errors.As(err, &p) != permanent || calls != 1 {
			t.Errorf("%d: %v after %d calls", status, err, calls)
		}
	}
}

func TestHTTPCertificates(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	server.StartTLS()
	defer server.Close()
	plain, _ := TLSConfig("")
	err := httpSink(t, server.URL, plain, "").Send(t.Context(), message(1))
	var p replay.PermanentError
	if !errors.As(err, &p) {
		t.Fatalf("an unknown certificate: %v", err)
	}
	file := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	trusted, err := TLSConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := httpSink(t, server.URL, trusted, "").Send(t.Context(), message(1)); err != nil {
		t.Error(err)
	}
}

func TestHTTPRefusedConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	l.Close()
	err = httpSink(t, "http://"+address+"/?key=secret", nil, "").Send(t.Context(), message(1))
	var p replay.PermanentError
	if err == nil || errors.As(err, &p) || strings.Contains(err.Error(), "secret") {
		t.Errorf("got %v", err)
	}
}

// broker is a disposable MQTT broker on a free local port.
type broker struct {
	address  string
	mu       sync.Mutex
	messages map[string][]string
	flags    []packets.FixedHeader
	clients  func() int64
}

func (b *broker) count(topic string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.messages[topic])
}

func startBroker(t *testing.T, rules auth.AuthRules) *broker {
	t.Helper()
	b := &broker{messages: map[string][]string{}}
	server := mochi.New(&mochi.Options{InlineClient: true, Logger: slog.New(slog.DiscardHandler)})
	hook, config := mochi.Hook(new(auth.AllowHook)), any(nil)
	if rules != nil {
		hook, config = new(auth.Hook), &auth.Options{Ledger: &auth.Ledger{Auth: rules}}
	}
	if err := server.AddHook(hook, config); err != nil {
		t.Fatal(err)
	}
	listener := listeners.NewTCP(listeners.Config{ID: "t", Address: "127.0.0.1:0"})
	if err := server.AddListener(listener); err != nil {
		t.Fatal(err)
	}
	if err := server.Subscribe("#", 1, func(_ *mochi.Client, _ packets.Subscription, p packets.Packet) {
		if !strings.HasPrefix(p.TopicName, "test/") {
			return // the broker's own statistics
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		b.messages[p.TopicName] = append(b.messages[p.TopicName], string(p.Payload))
		b.flags = append(b.flags, p.FixedHeader)
	}); err != nil {
		t.Fatal(err)
	}
	if err := server.Serve(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	b.address = listener.Address()
	b.clients = func() int64 { return int64(server.Clients.Len()) }
	return b
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never happened: " + what)
		}
	}
}

func mqttSink(t *testing.T, address string, o MQTTOptions) *MQTT {
	t.Helper()
	d, err := ParseDestination("mqtt://"+address, true, Permission{})
	if err != nil {
		t.Fatal(err)
	}
	o.TopicPrefix, o.Timeout = "test/line", 3*time.Second
	s, err := NewMQTT(d, &tls.Config{}, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Disconnect)
	return s
}

func TestMQTT(t *testing.T) {
	t.Setenv("all_proxy", "socks5://192.0.2.1:1080")
	b := startBroker(t, nil)
	for _, qos := range []byte{0, 1} {
		s := mqttSink(t, b.address, MQTTOptions{QoS: qos})
		if err := s.Send(t.Context(), message(int(qos)+1)); err != nil { // connects by itself
			t.Fatal(err)
		}
	}
	const topic = "test/line/press-1/parts"
	eventually(t, "two messages", func() bool { return b.count(topic) == 2 })
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.messages[topic][1] != string(message(2).JSON()) {
		t.Errorf("got %s", b.messages[topic][1])
	}
	for _, f := range b.flags {
		if f.Retain {
			t.Error("a message was retained")
		}
	}
}

func TestMQTTDisconnectsAndReturns(t *testing.T) {
	b := startBroker(t, nil)
	before := b.clients()
	s := mqttSink(t, b.address, MQTTOptions{QoS: 1})
	if err := s.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "connected", func() bool { return b.clients() == before+1 })
	s.Disconnect()
	eventually(t, "disconnected", func() bool { return b.clients() == before })
	if err := s.Send(t.Context(), message(1)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a message", func() bool { return b.count("test/line/press-1/parts") == 1 })
}

func TestMQTTSignIn(t *testing.T) {
	b := startBroker(t, auth.AuthRules{{Username: "tester", Password: "right", Allow: true}})
	if err := mqttSink(t, b.address, MQTTOptions{Username: "tester", Password: "right"}).Connect(t.Context()); err != nil {
		t.Error(err)
	}
	err := mqttSink(t, b.address, MQTTOptions{Username: "tester", Password: "wrong-one"}).Connect(t.Context())
	if err == nil || strings.Contains(err.Error(), "wrong-one") {
		t.Errorf("got %v", err)
	}
}

func TestMQTTUnavailable(t *testing.T) {
	// Accepts the connection and never answers.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	if err := mqttSink(t, l.Addr().String(), MQTTOptions{}).Connect(ctx); err == nil || time.Since(began) > 3*time.Second {
		t.Errorf("got %v after %s", err, time.Since(began))
	}
}

func TestTopicPrefix(t *testing.T) {
	d, _ := ParseDestination("mqtt://127.0.0.1", true, Permission{})
	for _, prefix := range []string{"", "#", "a/+", "$SYS/a", "/a", "a/", "a b"} {
		if _, err := NewMQTT(d, nil, MQTTOptions{TopicPrefix: prefix}); err == nil {
			t.Errorf("accepted %q", prefix)
		}
	}
}
