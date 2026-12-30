package sink

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/JSP-IT/industrial-signal-replay/internal/replay"
)

// MQTTOptions are the settings of a broker connection.
type MQTTOptions struct {
	TopicPrefix string
	QoS         byte // 0 or 1
	Username    string
	Password    string
	Timeout     time.Duration
}

var prefixPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)*$`)

// MQTT publishes every message to <prefix>/<signal>. It never subscribes, retains messages or leaves a will.
type MQTT struct {
	destination *Destination
	tls         *tls.Config
	options     MQTTOptions
	clientID    string

	mu     sync.Mutex
	client mqtt.Client
}

// NewMQTT makes a sink.
func NewMQTT(d *Destination, c *tls.Config, o MQTTOptions) (*MQTT, error) {
	if err := d.checkSecret(o.Username + o.Password); err != nil {
		return nil, err
	}
	if len(o.TopicPrefix) > 128 || !prefixPattern.MatchString(o.TopicPrefix) {
		return nil, errors.New("the topic prefix may have letters, digits, '.', '_' and '-', in parts separated by '/'")
	}
	if o.QoS > 1 {
		return nil, errors.New("the QoS must be 0 or 1")
	}
	id := make([]byte, 6)
	_, _ = rand.Read(id) // never fails
	return &MQTT{destination: d, tls: c, options: o, clientID: "signal-replay-" + hex.EncodeToString(id)}, nil
}

// Connect opens the connection unless there is one.
func (s *MQTT) Connect(ctx context.Context) error {
	_, err := s.connected(ctx)
	return err
}

func (s *MQTT) connected(ctx context.Context) (mqtt.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		if s.client.IsConnectionOpen() {
			return s.client, nil
		}
		s.client.Disconnect(0)
		s.client = nil
	}
	o := mqtt.NewClientOptions().
		AddBroker("tcp://" + s.destination.URL.Host). // only a label: open does the connecting
		SetClientID(s.clientID).
		SetCleanSession(true).
		SetProtocolVersion(4).
		SetAutoReconnect(false).
		SetConnectRetry(false).
		SetConnectTimeout(s.options.Timeout).
		SetWriteTimeout(s.options.Timeout).
		SetOrderMatters(false).
		SetUsername(s.options.Username).
		SetPassword(s.options.Password).
		SetCustomOpenConnectionFn(func(*url.URL, mqtt.ClientOptions) (net.Conn, error) { return s.open(ctx) })
	c := mqtt.NewClient(o)
	if err := finished(ctx, c.Connect()); err != nil {
		c.Disconnect(0)
		return nil, reason(err)
	}
	s.client = c
	return c, nil
}

// open replaces the library's own dialling, which would use a proxy from the environment.
func (s *MQTT) open(ctx context.Context) (net.Conn, error) {
	conn, err := s.destination.dial(ctx, "tcp", s.destination.URL.Host)
	if err != nil || !s.destination.TLS {
		return conn, err
	}
	c := s.tls.Clone()
	c.ServerName = s.destination.URL.Hostname()
	secure := tls.Client(conn, c)
	if err := secure.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return secure, nil
}

// Disconnect ends the connection.
func (s *MQTT) Disconnect() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		s.client.Disconnect(50)
		s.client = nil
	}
}

// Send publishes one message. With QoS 1 it waits for the broker's acknowledgement.
func (s *MQTT) Send(ctx context.Context, m replay.Message) error {
	c, err := s.connected(ctx)
	if err != nil {
		return err
	}
	if err := finished(ctx, c.Publish(s.options.TopicPrefix+"/"+m.Signal.ID, s.options.QoS, false, m.JSON())); err != nil {
		return fmt.Errorf("publish: %w", reason(err))
	}
	return nil
}

func finished(ctx context.Context, t mqtt.Token) error {
	select {
	case <-t.Done():
		return t.Error()
	case <-ctx.Done():
		return ctx.Err()
	}
}
