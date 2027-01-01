package client

import "time"

// WithTimeout shortens the wait for an answer. It goes before WithTLSConfig.
func WithTimeout(timeout time.Duration) Option {
	return func(c *Client) { c.timeout = timeout }
}
