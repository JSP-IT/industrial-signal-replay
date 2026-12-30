// Package sink sends messages to an HTTP receiver or an MQTT broker that the user has named.
package sink

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"

	"github.com/JSP-IT/industrial-signal-replay/internal/fixture"
)

// Destination is a checked address.
type Destination struct {
	URL    *url.URL
	Remote bool // not this computer
	MQTT   bool
	TLS    bool
}

// Permission is what the user has said about using a system other than this computer.
type Permission struct {
	AllowRemote   bool
	Authorization string // who allowed the test, or a reference to the permission
}

// ParseDestination checks an address. Nothing is contacted or resolved.
func ParseDestination(raw string, mqtt bool, p Permission) (*Destination, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("the address is not a valid URL") // the parser's own message repeats the address
	}
	d := &Destination{URL: u, MQTT: mqtt}
	schemes := map[string]string{"http": "80", "https": "443"}
	if mqtt {
		schemes = map[string]string{"mqtt": "1883", "mqtts": "8883"}
	}
	port, ok := schemes[u.Scheme]
	switch {
	case !ok && mqtt:
		return nil, errors.New("the broker address must start with mqtt:// or mqtts://")
	case !ok:
		return nil, errors.New("the receiver address must start with http:// or https://")
	case u.User != nil:
		return nil, errors.New("the address must not contain a user name or password; use the environment variables")
	case u.Hostname() == "":
		return nil, errors.New("the address has no host")
	case mqtt && (strings.Trim(u.Path, "/") != "" || u.RawQuery != ""):
		return nil, errors.New("a broker address has only a host and a port; use -topic-prefix for the topic")
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), port)
	} else if n, err := strconv.Atoi(u.Port()); err != nil || n < 1 || n > 65535 {
		return nil, errors.New("the port must be from 1 to 65535")
	}
	u.Fragment = ""
	d.TLS = u.Scheme == "https" || u.Scheme == "mqtts"
	d.Remote = !IsLocal(u.Hostname())
	if !d.Remote {
		return d, nil
	}
	if !p.AllowRemote {
		return nil, fmt.Errorf("%s is not this computer; a test elsewhere needs -allow-remote and -authorization", u.Hostname())
	}
	if n := len(strings.TrimSpace(p.Authorization)); n < 8 || n > 200 || strings.ContainsFunc(p.Authorization, func(r rune) bool { return !strconv.IsPrint(r) }) {
		return nil, errors.New("-authorization must tell in 8 to 200 characters who has allowed the test, for example a ticket number")
	}
	return d, nil
}

// String is the address without anything that could be secret.
func (d *Destination) String() string {
	s := d.URL.Scheme + "://" + d.URL.Host + d.URL.EscapedPath()
	if d.URL.RawQuery != "" {
		s += "?[redacted]"
	}
	return s
}

// IsLocal tells whether a host is this computer by its own words, without a name lookup.
func IsLocal(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

// dial opens a connection directly, never through a proxy. For a local destination it also checks the address that
// the name led to, so that a changed hosts file cannot send a local test elsewhere.
func (d *Destination) dial(ctx context.Context, network, address string) (net.Conn, error) {
	var dialer net.Dialer
	if !d.Remote {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			if a, err := netip.ParseAddrPort(address); err != nil || !a.Addr().Unmap().IsLoopback() {
				return errors.New("the local name does not lead to this computer")
			}
			return nil
		}
	}
	return dialer.DialContext(ctx, network, address)
}

// TLSConfig verifies certificates always. caFile adds a private certificate authority.
func TLSConfig(caFile string) (*tls.Config, error) {
	c := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile == "" {
		return c, nil
	}
	pem, err := fixture.ReadFile(caFile, 1<<20)
	if err != nil {
		return nil, err
	}
	c.RootCAs = x509.NewCertPool()
	if !c.RootCAs.AppendCertsFromPEM(pem) {
		return nil, errors.New("no certificate in the file")
	}
	return c, nil
}

// checkSecret keeps credentials off unencrypted connections to other computers.
func (d *Destination) checkSecret(secret string) error {
	if secret != "" && d.Remote && !d.TLS {
		return errors.New("credentials are not sent to another computer without TLS; use https:// or mqtts://")
	}
	return nil
}

// reason shortens a network error to its cause: the full text can repeat the address.
func reason(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		err = u.Err
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Err != nil {
		return fmt.Errorf("%s: %w", op.Op, op.Err)
	}
	return err
}
