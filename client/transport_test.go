package client_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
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

func selfSigned(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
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

func TestHTTPS(t *testing.T) {
	trusted, trustedPool := selfSigned(t)
	untrusted, otherPool := selfSigned(t)
	requireClientCertificate := func(version uint16) func(*tls.Config) {
		return func(config *tls.Config) {
			config.ClientAuth = tls.RequireAndVerifyClientCert
			config.ClientCAs = trustedPool
			config.MaxVersion = version
		}
	}

	cases := map[string]struct {
		server      func(*tls.Config)
		roots       *x509.CertPool
		certificate []tls.Certificate
		message     string
	}{
		"server signed by the CA": {
			server: func(*tls.Config) {},
		},
		"server signed by another CA": {
			server:  func(*tls.Config) {},
			roots:   otherPool,
			message: "the server certificate isn't signed by a trusted CA",
		},
		"client certificate": {
			server:      requireClientCertificate(0),
			certificate: []tls.Certificate{trusted},
		},
		"client certificate missing": {
			server:  requireClientCertificate(0),
			message: "the server requires a client certificate and none is configured",
		},
		"client certificate missing, TLS 1.2": {
			server:  requireClientCertificate(tls.VersionTLS12),
			message: "the server refused the TLS connection, possibly because it requires a client certificate",
		},
		"client certificate of another CA": {
			server:      requireClientCertificate(0),
			certificate: []tls.Certificate{untrusted},
			message:     "the server didn't accept the client certificate",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			url, roots := newTLSServer(t, &fakeKea{}, tc.server)
			if tc.roots != nil {
				roots = tc.roots
			}

			c, err := client.New(url, client.WithTLSConfig(&tls.Config{
				MinVersion: tls.VersionTLS12, RootCAs: roots, Certificates: tc.certificate,
			}))
			require.NoError(t, err)

			err = c.DeleteReservation(t.Context(), key)
			if tc.message == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, tc.message)
		})
	}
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
