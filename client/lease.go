package client

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// LeaseState is what the server last recorded about a lease.
type LeaseState int

const (
	LeaseAssigned LeaseState = iota
	LeaseDeclined
	LeaseExpiredReclaimed
	LeaseReleased
)

func (s LeaseState) String() string {
	switch s {
	case LeaseAssigned:
		return "assigned"
	case LeaseDeclined:
		return "declined"
	case LeaseExpiredReclaimed:
		return "expired-reclaimed"
	case LeaseReleased:
		return "released"
	default:
		return strconv.Itoa(int(s))
	}
}

// Lease is a DHCPv4 lease. An empty HWAddress, ClientID or Hostname means it
// has none.
type Lease struct {
	IPAddress netip.Addr `json:"ip-address"`
	SubnetID  uint32     `json:"subnet-id"`
	HWAddress string     `json:"hw-address"`
	ClientID  string     `json:"client-id"`
	Hostname  string     `json:"hostname"`
	State     LeaseState `json:"state"`
	// ValidLifetime is in seconds. The largest value means the lease doesn't expire.
	ValidLifetime uint32    `json:"valid-lft"`
	LastRenewal   time.Time `json:"-"`
}

// Leases returns the leases of the given subnets ordered by IP address, or
// those of every subnet when subnetIDs is nil.
//
// yagni: reads every lease in one command. Kea warns that a very large answer
// makes it unresponsive; page with lease4-get-page if that shows up.
func (c *Client) Leases(ctx context.Context, subnetIDs []uint32) ([]Lease, error) {
	var args any

	if subnetIDs != nil {
		ctx = tflog.SetField(ctx, "subnet_ids", subnetIDs)
		args = map[string]any{"subnets": subnetIDs}
	}

	var answer struct {
		Leases []struct {
			Lease

			// CLTT is the "client last transaction time", in Unix seconds.
			CLTT int64 `json:"cltt"`
		} `json:"leases"`
	}

	err := c.hookCommand(ctx, "libdhcp_lease_cmds.so", "lease4-get-all", args, &answer)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("client: list leases: %w", err)
	}

	leases := make([]Lease, len(answer.Leases))
	for i, found := range answer.Leases {
		leases[i] = found.Lease
		leases[i].LastRenewal = time.Unix(found.CLTT, 0).UTC()
	}

	slices.SortFunc(leases, func(a, b Lease) int { return a.IPAddress.Compare(b.IPAddress) })

	return leases, nil
}
