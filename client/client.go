// Package client talks to the control socket of a Kea daemon.
package client

import (
	"bytes"
	"context"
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

// Client sends commands to one Kea daemon. Share one Client per daemon, because
// it is what keeps two changes from running at the same time.
type Client struct {
	address  string
	username string
	password string
	http     *http.Client

	// writing is a lock that a canceled caller can stop waiting for.
	writing chan struct{}
}

type Option func(*Client)

func WithBasicAuth(username, password string) Option {
	return func(c *Client) { c.username, c.password = username, password }
}

func WithHTTPClient(httpClient *http.Client) Option {
	return func(c *Client) { c.http = httpClient }
}

// New returns a client for the HTTP control socket at address. It doesn't
// connect to the server.
func New(address string, opts ...Option) (*Client, error) {
	parsed, err := url.Parse(address)
	// The address is left out of the error, because it may hold a password.
	if err != nil || parsed.Scheme != "http" || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("client: the address is not of the form http://host:port, without a user name or password")
	}

	c := &Client{
		address: address,
		http:    &http.Client{Timeout: requestTimeout},
		writing: make(chan struct{}, 1),
	}
	for _, opt := range opts {
		opt(c)
	}

	return c, nil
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

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.address, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("client: %s: %w", name, err)
	}

	request.Header.Set("Content-Type", "application/json")

	if c.username != "" {
		request.SetBasicAuth(c.username, c.password)
	}

	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("client: %s: %w", name, err)
	}

	defer func() { _ = response.Body.Close() }()

	if response.StatusCode == http.StatusUnauthorized {
		return &Error{
			Command: name,
			Result:  response.StatusCode,
			Message: "authentication failed, check the username and password",
		}
	}

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("client: %s: HTTP status %s", name, response.Status)
	}

	var answers []struct {
		Result    int             `json:"result"`
		Text      string          `json:"text"`
		Arguments json.RawMessage `json:"arguments"`
	}

	if err := json.NewDecoder(response.Body).Decode(&answers); err != nil {
		return fmt.Errorf("client: %s: decode response: %w", name, err)
	}

	if len(answers) != 1 {
		return fmt.Errorf("client: %s: expected one answer, got %d", name, len(answers))
	}

	if answers[0].Result != resultSuccess {
		return &Error{Command: name, Result: answers[0].Result, Message: answers[0].Text}
	}

	if out == nil {
		return nil
	}

	if err := json.Unmarshal(answers[0].Arguments, out); err != nil {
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
