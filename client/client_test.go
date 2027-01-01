package client_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gringolito/terraform-provider-kea/client"
)

const (
	success = `[{"result": 0, "text": "ok"}]`
	drop    = "drop"
)

// fakeKea answers each command with the next reply scripted for it, and with success otherwise.
type fakeKea struct {
	mu       sync.Mutex
	replies  map[string][]string
	received []string
	// onCommand runs when a command arrives, before it is answered.
	onCommand map[string]func()
}

func (f *fakeKea) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	}

	var request struct {
		Command string `json:"command"`
	}

	if err := json.Unmarshal(body, &request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.received = append(f.received, string(body))

	reply := success
	if queued := f.replies[request.Command]; len(queued) > 0 {
		reply, f.replies[request.Command] = queued[0], queued[1:]
	}

	if hook := f.onCommand[request.Command]; hook != nil {
		hook()
	}

	if reply == drop {
		panic(http.ErrAbortHandler)
	}

	_, _ = io.WriteString(w, reply)
}

func (f *fakeKea) commands(t *testing.T) []string {
	t.Helper()

	requests := f.requests()
	commands := make([]string, 0, len(requests))

	for _, received := range requests {
		var request struct {
			Command string `json:"command"`
		}

		require.NoError(t, json.Unmarshal([]byte(received), &request))

		commands = append(commands, request.Command)
	}

	return commands
}

func (f *fakeKea) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.received
}

// assertRequests compares every request the fake received, in order, as JSON.
func assertRequests(t *testing.T, kea *fakeKea, expected ...string) {
	t.Helper()

	received := kea.requests()
	require.Len(t, received, len(expected), "requests: %v", received)

	for i, request := range expected {
		assert.JSONEq(t, request, received[i])
	}
}

func newClient(t *testing.T, kea http.Handler, opts ...client.Option) *client.Client {
	t.Helper()

	server := httptest.NewServer(kea)
	t.Cleanup(server.Close)

	c, err := client.New(server.URL, opts...)
	require.NoError(t, err)

	return c
}

func TestNewRejectsAddresses(t *testing.T) {
	cases := map[string]string{ //nolint:gosec // a made-up password that must not be echoed
		"without a scheme":      "kea.example.com:8000",
		"with another scheme":   "ftp://kea.example.com",
		"of a relative socket":  "unix://run/kea.sock",
		"of no socket":          "unix://",
		"without a host":        "http://",
		"that are not URLs":     "http://[::1",
		"with no content":       "",
		"of a UNIX socket path": "/run/kea/kea4-ctrl-socket",
		"with a password":       "http://admin:hunter2@kea.example.com:8000",
	}

	for name, address := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := client.New(address)

			require.ErrorContains(t, err, "http://host:port")
			assert.NotContains(t, err.Error(), "hunter2")
		})
	}
}

func TestBasicAuthentication(t *testing.T) {
	var username, password string

	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, _ = r.BasicAuth()
		_, _ = io.WriteString(w, success)
	}), client.WithBasicAuth("admin", "s3cret"))

	require.NoError(t, c.DeleteReservation(t.Context(), key))
	assert.Equal(t, "admin", username)
	assert.Equal(t, "s3cret", password)
}

func TestHTTPErrors(t *testing.T) {
	cases := map[string]struct {
		status  int
		message string
	}{
		"rejected credentials": {http.StatusUnauthorized, "check the username and password"},
		"other statuses":       {http.StatusBadGateway, "HTTP status 502 Bad Gateway"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))

			_, err := c.FindReservation(t.Context(), key)

			require.ErrorContains(t, err, tc.message)
		})
	}
}

// Rejected credentials are an answer: the server didn't run the command.
func TestRejectedCredentialsDoNotLeaveAChangeInDoubt(t *testing.T) {
	c := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))

	err := c.DeleteReservation(t.Context(), key)

	require.ErrorAs(t, err, new(*client.Error))
	assert.NotErrorAs(t, err, new(*client.UnansweredError))
}

func TestCanceledWriteSendsNothing(t *testing.T) {
	kea := &fakeKea{}
	c := newClient(t, kea)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	// Repeated, because the lock and the cancellation race when both are ready.
	for range 50 {
		require.ErrorIs(t, c.DeleteReservation(ctx, key), context.Canceled)
	}

	assert.Empty(t, kea.requests())
}

func TestCancelingStopsTheWaitForAnotherWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kea := &fakeKea{}
		release := make(chan struct{})
		server := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			kea.ServeHTTP(w, r)
			<-release
		}))

		c, err := client.New("http://example.com", client.WithHTTPClient(server.Client()))
		require.NoError(t, err)

		var first sync.WaitGroup

		first.Go(func() { assert.NoError(t, c.DeleteReservation(t.Context(), key)) })
		synctest.Wait()

		ctx, cancel := context.WithCancel(t.Context())
		second := make(chan error)

		go func() { second <- c.DeleteReservation(ctx, key) }()

		synctest.Wait()
		cancel()

		require.ErrorIs(t, <-second, context.Canceled)
		assert.Len(t, kea.requests(), 1)

		close(release)
		first.Wait()
	})
}

// Writes from parallel resources must not interleave: the second one waits until the first is saved.
func TestWritesRunOneAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kea := &fakeKea{}
		release := make(chan struct{})
		server := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			kea.ServeHTTP(w, r)
			<-release
		}))

		c, err := client.New("http://example.com", client.WithHTTPClient(server.Client()))
		require.NoError(t, err)

		var writes sync.WaitGroup

		for _, address := range []string{"aa:bb:cc:00:00:01", "aa:bb:cc:00:00:02"} {
			writes.Go(func() {
				assert.NoError(t, c.AddReservation(t.Context(), client.Reservation{SubnetID: 1, HWAddress: address}))
			})
		}

		synctest.Wait()
		require.Len(t, kea.requests(), 1)

		release <- struct{}{}

		synctest.Wait()
		require.Len(t, kea.requests(), 2)
		assert.JSONEq(t, `{"command": "config-write"}`, kea.requests()[1])

		close(release)
		writes.Wait()
		assert.Len(t, kea.requests(), 4)
	})
}
