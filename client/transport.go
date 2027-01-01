package client

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
)

type answer struct {
	Result    int             `json:"result"`
	Text      string          `json:"text"`
	Arguments json.RawMessage `json:"arguments"`
}

func (c *Client) exchangeHTTP(ctx context.Context, name string, body []byte) (answer, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.address, bytes.NewReader(body))
	if err != nil {
		return answer{}, fmt.Errorf("client: %s: %w", name, err)
	}

	request.Header.Set("Content-Type", "application/json")

	if c.username != "" {
		request.SetBasicAuth(c.username, c.password)
	}

	response, err := c.http.Do(request)
	if err != nil {
		return answer{}, fmt.Errorf("client: %s: %w", name, c.explainTLS(err))
	}

	defer func() { _ = response.Body.Close() }()

	if response.StatusCode == http.StatusUnauthorized {
		return answer{}, &Error{
			Command: name,
			Result:  response.StatusCode,
			Message: "authentication failed, check the username and password",
		}
	}

	if response.StatusCode != http.StatusOK {
		return answer{}, fmt.Errorf("client: %s: HTTP status %s", name, response.Status)
	}

	var answers []answer

	if err := json.NewDecoder(response.Body).Decode(&answers); err != nil {
		return answer{}, fmt.Errorf("client: %s: decode response: %w", name, err)
	}

	if len(answers) != 1 {
		return answer{}, fmt.Errorf("client: %s: expected one answer, got %d", name, len(answers))
	}

	return answers[0], nil
}

// explainTLS names the cause of the TLS failures that Go describes only by their
// protocol alert.
func (c *Client) explainTLS(err error) error {
	if _, unknown := errors.AsType[x509.UnknownAuthorityError](err); unknown {
		return fmt.Errorf("the server certificate isn't signed by a trusted CA: %w", err)
	}

	alert, ok := errors.AsType[*net.OpError](err)
	if !ok || alert.Op != "remote error" {
		return err
	}

	configured := c.tls != nil && len(c.tls.Certificates) > 0

	switch alert.Err.Error() {
	// TLS 1.3 has an alert for a missing certificate, and TLS 1.2 doesn't.
	case "tls: handshake failure":
		return fmt.Errorf("the server refused the TLS connection, "+
			"possibly because of a missing or unaccepted client certificate: %w", err)
	case "tls: certificate required":
		if !configured {
			return fmt.Errorf("the server requires a client certificate and none is configured: %w", err)
		}
	case "tls: bad certificate", "tls: unsupported certificate", "tls: revoked certificate",
		"tls: expired certificate", "tls: unknown certificate", "tls: unknown certificate authority",
		// OpenSSL sends this when the signature on the certificate doesn't verify.
		"tls: error decrypting message":
		if !configured {
			return err
		}
	default:
		return err
	}

	return fmt.Errorf("the server didn't accept the client certificate: %w", err)
}

// exchangeUnix sends one command over its own connection, which Kea closes
// after answering.
func (c *Client) exchangeUnix(ctx context.Context, name string, body []byte) (reply answer, err error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", c.socket)
	if err != nil {
		return answer{}, fmt.Errorf("client: %s: %w", name, err)
	}

	defer func() { _ = conn.Close() }()

	// Closing the connection is what interrupts a blocked read or write.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	if _, err = conn.Write(body); err == nil {
		err = json.NewDecoder(conn).Decode(&reply)
	}

	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}

		return answer{}, fmt.Errorf("client: %s on %s: %w", name, c.socket, err)
	}

	return reply, nil
}
