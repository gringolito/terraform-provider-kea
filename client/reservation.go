package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// memoryTarget makes the host commands act on the server configuration instead of a hosts database.
const memoryTarget = "memory"

// ReservationKey identifies a DHCPv4 host reservation by its subnet and one of
// HWAddress, ClientID and DUID, written in a notation Kea accepts, such as 00:1a:2b:3c:4d:5e.
type ReservationKey struct {
	SubnetID  uint32 `json:"subnet-id"`
	HWAddress string `json:"hw-address,omitempty"`
	ClientID  string `json:"client-id,omitempty"`
	DUID      string `json:"duid,omitempty"`
}

// Identifier returns the identifier that is set, after Kea's name for its type.
func (k ReservationKey) Identifier() (kind, value string) {
	switch {
	case k.ClientID != "":
		return "client-id", k.ClientID
	case k.DUID != "":
		return "duid", k.DUID
	default:
		return "hw-address", k.HWAddress
	}
}

func (k ReservationKey) String() string {
	kind, value := k.Identifier()

	return fmt.Sprintf("reservation for %s %s in subnet %d", kind, value, k.SubnetID)
}

func (k ReservationKey) logContext(ctx context.Context) context.Context {
	kind, value := k.Identifier()

	return tflog.SetField(tflog.SetField(ctx, "subnet_id", k.SubnetID), strings.ReplaceAll(kind, "-", "_"), value)
}

func (k ReservationKey) query() reservationQuery {
	kind, value := k.Identifier()

	return reservationQuery{k.SubnetID, kind, value, memoryTarget}
}

// Reservation is a host reservation. An empty IPAddress or Hostname means it has none.
type Reservation struct {
	ReservationKey

	IPAddress string `json:"ip-address,omitempty"`
	Hostname  string `json:"hostname,omitempty"`
}

type reservationQuery struct {
	SubnetID        uint32 `json:"subnet-id"`
	IdentifierType  string `json:"identifier-type"`
	Identifier      string `json:"identifier"`
	OperationTarget string `json:"operation-target"`
}

// FindReservation returns ErrNotFound when there is no reservation with key.
func (c *Client) FindReservation(ctx context.Context, key ReservationKey) (Reservation, error) {
	var reservation Reservation

	err := c.hostCommand(key.logContext(ctx), "reservation-get", key.query(), &reservation)
	if err != nil {
		return Reservation{}, fmt.Errorf("client: find %s: %w", key, err)
	}

	return reservation, nil
}

// AddReservation creates a reservation and saves the configuration.
func (c *Client) AddReservation(ctx context.Context, r Reservation) error {
	err := c.write(r.logContext(ctx), func(ctx context.Context) error { return c.addReservation(ctx, r) })
	if err != nil {
		return fmt.Errorf("client: add %s: %w", r.ReservationKey, err)
	}

	return nil
}

// SetReservation makes the reservation have r's IP address and hostname,
// creating it if needed, and saves the configuration. The other settings of an
// existing reservation are kept.
func (c *Client) SetReservation(ctx context.Context, r Reservation) error {
	err := c.write(r.logContext(ctx), func(ctx context.Context) error { return c.setReservation(ctx, r) })
	if err != nil {
		return fmt.Errorf("client: set %s: %w", r.ReservationKey, err)
	}

	return nil
}

// DeleteReservation removes a reservation and saves the configuration. A
// reservation that doesn't exist is not an error.
func (c *Client) DeleteReservation(ctx context.Context, key ReservationKey) error {
	err := c.write(key.logContext(ctx), func(ctx context.Context) error { return c.deleteReservation(ctx, key) })
	if err != nil {
		return fmt.Errorf("client: delete %s: %w", key, err)
	}

	return nil
}

// setReservation deletes and adds instead of sending reservation-update, which
// loses the reservation when the server rejects the new values.
func (c *Client) setReservation(ctx context.Context, r Reservation) error {
	// A map, so that settings unknown to Reservation survive.
	var current map[string]json.RawMessage

	err := c.hostCommand(ctx, "reservation-get", r.query(), &current)
	if errors.Is(err, ErrNotFound) {
		return c.addReservation(ctx, r)
	}

	if err != nil {
		return err
	}

	updated := make(map[string]any, len(current))
	for key, value := range current {
		updated[key] = value
	}

	setOrDelete(updated, "ip-address", r.IPAddress)
	setOrDelete(updated, "hostname", r.Hostname)

	err = c.hostCommand(ctx, "reservation-del", r.query(), nil)
	if _, rejected := errors.AsType[*Error](err); rejected {
		return err
	}

	if err == nil {
		err = c.addReservation(ctx, updated)
	}

	if err == nil {
		return nil
	}

	// Deletes first, because an unanswered command may have left either version.
	restoreErr := c.deleteReservation(ctx, r.ReservationKey)
	if restoreErr == nil {
		restoreErr = c.addReservation(ctx, current)
	}

	if restoreErr != nil {
		return errors.Join(err, fmt.Errorf("the previous reservation could not be restored: %w", restoreErr))
	}

	return err
}

func (c *Client) deleteReservation(ctx context.Context, key ReservationKey) error {
	err := c.hostCommand(ctx, "reservation-del", key.query(), nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}

	return err
}

func setOrDelete(settings map[string]any, key, value string) {
	if value == "" {
		delete(settings, key)

		return
	}

	settings[key] = value
}

func (c *Client) addReservation(ctx context.Context, reservation any) error {
	return c.hostCommand(ctx, "reservation-add", map[string]any{
		"reservation":      reservation,
		"operation-target": memoryTarget,
	}, nil)
}

func (c *Client) hostCommand(ctx context.Context, name string, args, out any) error {
	err := c.command(ctx, name, args, out)
	if errors.Is(err, ErrUnsupportedCommand) {
		return fmt.Errorf("%w (the server needs the libdhcp_host_cmds.so hook library)", err)
	}

	return err
}
