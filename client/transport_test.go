package client_test

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gringolito/terraform-provider-kea/client"
)

func newTLSServer(t *testing.T, handler http.Handler, configure func(*tls.Config)) (string, *x509.CertPool) {
	t.Helper()

	server := httptest.NewUnstartedServer(handler)
	// The refused handshakes are what the tests are about.
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	configure(server.TLS)
	server.StartTLS()
	t.Cleanup(server.Close)

	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())

	return server.URL, roots
}

func selfSigned(t *testing.T, name string) (tls.Certificate, *x509.CertPool) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	parsed, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	pool := x509.NewCertPool()
	pool.AddCert(parsed)

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

// deleteOverTLS sends a command to a server set up by configure, trusting roots,
// or the server's own certificate when roots is nil.
func deleteOverTLS(
	t *testing.T, configure func(*tls.Config), roots *x509.CertPool, certificates ...tls.Certificate,
) error {
	t.Helper()

	url, serverRoots := newTLSServer(t, &fakeKea{}, configure)

	c, err := client.New(url, client.WithTLSConfig(&tls.Config{
		MinVersion: tls.VersionTLS12, RootCAs: cmp.Or(roots, serverRoots), Certificates: certificates,
	}))
	require.NoError(t, err)

	return c.DeleteReservation(t.Context(), key)
}

func requireClientCertificate(trusted *x509.CertPool, maxVersion uint16) func(*tls.Config) {
	return func(config *tls.Config) {
		config.ClientAuth = tls.RequireAndVerifyClientCert
		config.ClientCAs = trusted
		config.MaxVersion = maxVersion
	}
}

func TestHTTPS(t *testing.T) {
	certificate, trusted := selfSigned(t, "CA")

	require.NoError(t, deleteOverTLS(t, func(*tls.Config) {}, nil))
	require.NoError(t, deleteOverTLS(t, requireClientCertificate(trusted, 0), nil, certificate))
}

func TestHTTPSRefused(t *testing.T) {
	_, trusted := selfSigned(t, "CA")
	// The same name makes Go send it, and the server refuse its signature.
	untrusted, otherRoots := selfSigned(t, "CA")
	// Go keeps back a certificate of an authority the server doesn't name.
	unnamed, _ := selfSigned(t, "another CA")

	cases := map[string]struct {
		server      func(*tls.Config)
		roots       *x509.CertPool
		certificate []tls.Certificate
		message     string
	}{
		"server signed by another CA": {
			server:  func(*tls.Config) {},
			roots:   otherRoots,
			message: "the server certificate isn't signed by a trusted CA",
		},
		"client certificate missing": {
			server:  requireClientCertificate(trusted, 0),
			message: "the server requires a client certificate and none is configured",
		},
		"client certificate missing, TLS 1.2": {
			server:  requireClientCertificate(trusted, tls.VersionTLS12),
			message: "possibly because of a missing or unaccepted client certificate",
		},
		"client certificate of another CA": {
			server:      requireClientCertificate(trusted, 0),
			certificate: []tls.Certificate{untrusted},
			message:     "the server didn't accept the client certificate",
		},
		"client certificate of an authority the server doesn't name": {
			server:      requireClientCertificate(trusted, 0),
			certificate: []tls.Certificate{unnamed},
			message:     "the server didn't accept the client certificate",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			require.ErrorContains(t, deleteOverTLS(t, tc.server, tc.roots, tc.certificate...), tc.message)
		})
	}
}

// A server certificate of a public authority needs no TLS setting at all.
func TestHTTPSWithoutTLSSettingsNamesTheMissingCertificate(t *testing.T) {
	_, trusted := selfSigned(t, "CA")
	url, roots := newTLSServer(t, &fakeKea{}, requireClientCertificate(trusted, 0))

	c, err := client.New(url, client.WithHTTPClient(&http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
	}}))
	require.NoError(t, err)

	err = c.DeleteReservation(t.Context(), key)

	require.ErrorContains(t, err, "the server requires a client certificate and none is configured")
}

func TestHTTPSServerThatNeverAnswersLeavesTheChangeInDoubt(t *testing.T) {
	release := make(chan struct{})
	url, roots := newTLSServer(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }),
		func(*tls.Config) {})

	// Closing the server waits for its handlers, so this runs first.
	t.Cleanup(func() { close(release) })

	c, err := client.New(url,
		client.WithTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}),
		client.WithTimeout(50*time.Millisecond))
	require.NoError(t, err)

	err = c.DeleteReservation(t.Context(), key)

	require.ErrorAs(t, err, new(*client.UnansweredError))
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestOtherTLSAlertsAreNotBlamedOnTheClientCertificate(t *testing.T) {
	certificate, _ := selfSigned(t, "CA")

	err := deleteOverTLS(t, func(config *tls.Config) {
		config.MinVersion, config.MaxVersion = tls.VersionTLS10, tls.VersionTLS11 //nolint:gosec // to be refused
	}, nil, certificate)

	require.ErrorContains(t, err, "protocol version not supported")
	assert.NotContains(t, err.Error(), "client certificate")
}

func TestUnixSocketThatNeverAnswersLeavesTheChangeInDoubt(t *testing.T) {
	release := make(chan struct{})

	t.Cleanup(func() { close(release) })

	c, err := client.New(listenUnix(t, func(net.Conn) { <-release }), client.WithTimeout(50*time.Millisecond))
	require.NoError(t, err)

	err = c.DeleteReservation(t.Context(), key)

	require.ErrorAs(t, err, new(*client.UnansweredError))
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// listenUnix serves each connection to a UNIX socket with serve and returns the socket's address.
func listenUnix(t *testing.T, serve func(net.Conn)) string {
	t.Helper()

	// t.TempDir can be too long for a socket path.
	dir, err := os.MkdirTemp("", "kea") //nolint:usetesting // see above
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	path := filepath.Join(dir, "kea.sock")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			go func() {
				defer func() { _ = conn.Close() }()

				serve(conn)
			}()
		}
	}()

	return "unix://" + path
}

// unixKea answers like the UNIX socket of Kea: one object, not a list.
func unixKea(t *testing.T, received chan<- string, reply string) string {
	t.Helper()

	return listenUnix(t, func(conn net.Conn) {
		var request json.RawMessage
		if err := json.NewDecoder(conn).Decode(&request); err != nil {
			return
		}

		received <- string(request)

		_, _ = io.WriteString(conn, reply)
	})
}

func TestUnixSocket(t *testing.T) {
	received := make(chan string, 2)
	c, err := client.New(unixKea(t, received, `{"result": 0, "text": "ok"}`))
	require.NoError(t, err)

	require.NoError(t, c.AddReservation(t.Context(), client.Reservation{ReservationKey: key}))

	assert.JSONEq(t, `{"command": "reservation-add", "arguments": {"operation-target": "memory",
		"reservation": {"subnet-id": 1, "hw-address": "aa:bb:cc:dd:ee:ff"}}}`, <-received)
	assert.JSONEq(t, `{"command": "config-write"}`, <-received)
}

func TestUnixSocketResultCodes(t *testing.T) {
	c, err := client.New(unixKea(t, make(chan string, 1), `{"result": 3, "text": "Host not found."}`))
	require.NoError(t, err)

	_, err = c.FindReservation(t.Context(), key)

	require.ErrorIs(t, err, client.ErrNotFound)
}

func TestUnixSocketHangUpLeavesTheChangeInDoubt(t *testing.T) {
	c, err := client.New(unixKea(t, make(chan string, 2), ""))
	require.NoError(t, err)

	err = c.DeleteReservation(t.Context(), key)

	require.ErrorAs(t, err, new(*client.UnansweredError))
}

func TestUnixSocketMissing(t *testing.T) {
	c, err := client.New("unix:///nowhere/kea.sock")
	require.NoError(t, err)

	_, err = c.FindReservation(t.Context(), key)

	require.ErrorContains(t, err, "/nowhere/kea.sock")
}

func TestUnixSocketReadStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	release := make(chan struct{})

	t.Cleanup(func() { close(release) })

	c, err := client.New(listenUnix(t, func(net.Conn) {
		cancel()
		<-release
	}))
	require.NoError(t, err)

	_, err = c.FindReservation(ctx, key)

	require.ErrorIs(t, err, context.Canceled)
}
