// Package client talks to the control socket of a Kea daemon.
package client

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var (
	// ErrNotFound means the server has no object matching the command.
	ErrNotFound = errors.New("not found")
	// ErrUnsupportedCommand means the server doesn't know the command, usually
	// because the hook library that provides it isn't loaded.
	ErrUnsupportedCommand = errors.New("command not supported")
)

const (
	resultSuccess            = 0
	resultUnsupportedCommand = 2
	resultEmpty              = 3

	requestTimeout = 30 * time.Second
)

// Error is a command the server answered with a failure. For rejected
// credentials, Result is the HTTP status.
type Error struct {
	Command string
	Result  int
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("client: %s: %s", e.Command, e.Message)
}

func (e *Error) Is(target error) bool {
	switch e.Result {
	case resultUnsupportedCommand:
		return target == ErrUnsupportedCommand
	case resultEmpty:
		return target == ErrNotFound
	default:
		return false
	}
}

// UnansweredError means a change failed without an answer from the server, so
// its configuration, running or saved, may or may not have the change.
type UnansweredError struct {
	Err error
}

func (e *UnansweredError) Error() string {
	return e.Err.Error()
}

func (e *UnansweredError) Unwrap() error {
	return e.Err
}

// UnsavedError means the server applied a change to its running configuration
// but couldn't save it, so a restart would lose it.
type UnsavedError struct {
	Err error
}

func (e *UnsavedError) Error() string {
	return "client: change applied but not saved: " + e.Err.Error()
}

func (e *UnsavedError) Unwrap() error {
	return e.Err
}

// unchangedError is a change that failed before anything was sent to change the
// server, so there is nothing to save and no doubt about what it has.
type unchangedError struct {
	error
}

// Client sends commands to one Kea daemon. Share one Client per daemon, because
// it is what keeps two changes from running at the same time.
type Client struct {
	address  string
	socket   string
	username string
	password string
	tls      *tls.Config
	http     *http.Client
	timeout  time.Duration

	// writing is a lock that a canceled caller can stop waiting for.
	writing chan struct{}
}

type Option func(*Client)

// WithBasicAuth logs in to an HTTP or HTTPS control socket.
func WithBasicAuth(username, password string) Option {
	return func(c *Client) { c.username, c.password = username, password }
}

// WithTLSConfig sets the trusted authorities and the client certificate for HTTPS.
// It and WithHTTPClient each replace the HTTP client, so the last one wins.
func WithTLSConfig(config *tls.Config) Option {
	return func(c *Client) { c.tls, c.http = config, nil }
}

func WithHTTPClient(httpClient *http.Client) Option {
	return func(c *Client) { c.tls, c.http = nil, httpClient }
}

// WithTimeout sets how long each request waits for an answer, 30 seconds by
// default. A client given to WithHTTPClient keeps its own timeout over HTTP.
func WithTimeout(timeout time.Duration) Option {
	return func(c *Client) { c.timeout = timeout }
}

// New returns a client for the control socket at address, which is
// http://host:port, https://host:port or unix:///path/to/socket. It doesn't
// connect to the server.
func New(address string, opts ...Option) (*Client, error) {
	parsed, err := url.Parse(address)
	// The address is left out of the error, because it may hold a password.
	if err != nil || !isControlSocket(parsed) {
		return nil, errors.New("client: the address is not of the form http://host:port, https://host:port " +
			"or unix:///path/to/socket, without a user name or password")
	}

	c := &Client{
		address: address,
		timeout: requestTimeout,
		writing: make(chan struct{}, 1),
	}
	if parsed.Scheme == "unix" {
		c.socket = parsed.Path
	}

	for _, opt := range opts {
		opt(c)
	}

	if c.http == nil {
		c.http = &http.Client{Timeout: c.timeout}

		if c.tls != nil {
			c.http.Transport = &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: c.tls}
		}
	}

	return c, nil
}

func isControlSocket(address *url.URL) bool {
	if address.User != nil {
		return false
	}

	switch address.Scheme {
	case "http", "https":
		return address.Host != ""
	case "unix":
		return address.Host == "" && address.Path != ""
	default:
		return false
	}
}

// write runs change and saves the configuration, without any other write in between.
// Only the wait for the lock is cancelable: Kea may apply a command nobody waits for.
func (c *Client) write(ctx context.Context, change func(context.Context) error) error {
	select {
	case c.writing <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}

	defer func() { <-c.writing }()

	// select picks either case when the lock is free and ctx is already canceled.
	if err := ctx.Err(); err != nil {
		return err
	}

	ctx = context.WithoutCancel(ctx)

	err := change(ctx)
	if unchanged, ok := errors.AsType[*unchangedError](err); ok {
		return unchanged.error
	}

	if _, rejected := errors.AsType[*Error](err); rejected {
		return err
	}

	// Without an answer, the server may have applied the change, so save anyway.
	saveErr := c.command(ctx, "config-write", nil, nil)

	if err != nil {
		return &UnansweredError{Err: err}
	}

	if saveErr != nil {
		return &UnsavedError{Err: saveErr}
	}

	return nil
}

// command sends one command and decodes the arguments of the answer into out,
// unless out is nil.
func (c *Client) command(ctx context.Context, name string, args, out any) (err error) {
	ctx = tflog.SetField(ctx, "command", name)

	defer func() {
		if err != nil {
			tflog.Debug(ctx, "Kea command failed", map[string]any{"error": err.Error()})

			return
		}

		tflog.Debug(ctx, "Kea command succeeded")
	}()

	body, err := json.Marshal(struct {
		Command   string `json:"command"`
		Arguments any    `json:"arguments,omitempty"`
	}{name, args})
	if err != nil {
		return fmt.Errorf("client: %s: encode request: %w", name, err)
	}

	var reply answer

	if c.socket != "" {
		reply, err = c.exchangeUnix(ctx, name, body)
	} else {
		reply, err = c.exchangeHTTP(ctx, name, body)
	}

	if err != nil {
		return err
	}

	if reply.Result != resultSuccess {
		return &Error{Command: name, Result: reply.Result, Message: reply.Text}
	}

	if out == nil {
		return nil
	}

	if err := json.Unmarshal(reply.Arguments, out); err != nil {
		return fmt.Errorf("client: %s: decode arguments: %w", name, err)
	}

	return nil
}

func (c *Client) hookCommand(ctx context.Context, library, name string, args, out any) error {
	err := c.command(ctx, name, args, out)
	if errors.Is(err, ErrUnsupportedCommand) {
		return fmt.Errorf("%w (the server needs the %s hook library)", err, library)
	}

	return err
}
