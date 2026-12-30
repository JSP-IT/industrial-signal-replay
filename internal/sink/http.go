package sink

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/JSP-IT/industrial-signal-replay/internal/replay"
)

// HTTP posts every message as one JSON request.
type HTTP struct {
	destination *Destination
	client      *http.Client
	token       string
	agent       string
}

// NewHTTP makes a sink. token, when not empty, is sent as a bearer token.
func NewHTTP(d *Destination, c *tls.Config, token, version string) (*HTTP, error) {
	if err := d.checkSecret(token); err != nil {
		return nil, err
	}
	return &HTTP{
		destination: d,
		token:       token,
		agent:       "signal-replay/" + version,
		client: &http.Client{
			Transport: &http.Transport{
				Proxy:               nil, // also ignores HTTP_PROXY and HTTPS_PROXY
				DialContext:         d.dial,
				TLSClientConfig:     c,
				ForceAttemptHTTP2:   true,
				MaxConnsPerHost:     replay.MaxConcurrency,
				MaxIdleConnsPerHost: replay.MaxConcurrency,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Connect does nothing: the first request opens the connection.
func (h *HTTP) Connect(context.Context) error { return nil }

// Disconnect closes the idle connections.
func (h *HTTP) Disconnect() { h.client.CloseIdleConnections() }

// Send posts one message.
func (h *HTTP) Send(ctx context.Context, m replay.Message) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.destination.URL.String(), bytes.NewReader(m.JSON()))
	if err != nil {
		return replay.PermanentError{Err: errors.New("the request could not be made")}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", m.ID())
	req.Header.Set("User-Agent", h.agent)
	if h.token != "" {
		req.Header.Set("Authorization", "Bearer "+h.token)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		err = reason(err)
		var bad *tls.CertificateVerificationError
		if errors.As(err, &bad) {
			return replay.PermanentError{Err: err}
		}
		return err
	}
	defer resp.Body.Close()
	_, _ = io.CopyN(io.Discard, resp.Body, 64<<10) // lets the connection be used again; the content is never kept
	switch s := resp.StatusCode; {
	case s >= 200 && s < 300:
		return nil
	case s >= 300 && s < 400:
		return replay.PermanentError{Err: fmt.Errorf("HTTP %d: redirects are not followed", s)}
	case s == http.StatusRequestTimeout || s == http.StatusTooManyRequests || s >= 500:
		return fmt.Errorf("HTTP %d", s)
	default:
		return replay.PermanentError{Err: fmt.Errorf("HTTP %d", s)}
	}
}
