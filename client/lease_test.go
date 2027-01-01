package client_test

import (
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gringolito/terraform-provider-kea/client"
)

const noLeases = `[{"result": 3, "text": "0 IPv4 lease(s) found.", "arguments": {"leases": []}}]`

func TestLeases(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{"lease4-get-all": {`[{"result": 0, "text": "2 IPv4 lease(s) found.",
		"arguments": {"leases": [
			{"ip-address": "10.0.0.20", "subnet-id": 1, "hw-address": "aa:bb:cc:00:00:02", "client-id": "01:aa:bb",
				"hostname": "two", "state": 0, "valid-lft": 3600, "cltt": 1700000000, "fqdn-fwd": false},
			{"ip-address": "10.0.0.3", "subnet-id": 2, "hw-address": "", "hostname": "", "state": 1,
				"valid-lft": 4294967295, "cltt": 1700000060}
		]}}]`}}}

	leases, err := newClient(t, kea).Leases(t.Context(), nil)

	require.NoError(t, err)
	assert.Equal(t, []client.Lease{
		{
			IPAddress:     netip.MustParseAddr("10.0.0.3"),
			SubnetID:      2,
			State:         client.LeaseDeclined,
			ValidLifetime: 4294967295,
			LastRenewal:   time.Date(2023, 11, 14, 22, 14, 20, 0, time.UTC),
		},
		{
			IPAddress:     netip.MustParseAddr("10.0.0.20"),
			SubnetID:      1,
			HWAddress:     "aa:bb:cc:00:00:02",
			ClientID:      "01:aa:bb",
			Hostname:      "two",
			State:         client.LeaseAssigned,
			ValidLifetime: 3600,
			LastRenewal:   time.Date(2023, 11, 14, 22, 13, 20, 0, time.UTC),
		},
	}, leases)
	assertRequests(t, kea, `{"command": "lease4-get-all"}`)
}

func TestLeasesOfSubnets(t *testing.T) {
	cases := map[string]struct {
		subnetIDs []uint32
		request   string
	}{
		"of two subnets": {
			[]uint32{1, 7},
			`{"command": "lease4-get-all", "arguments": {"subnets": [1, 7]}}`,
		},
		"of no subnet": {
			[]uint32{},
			`{"command": "lease4-get-all", "arguments": {"subnets": []}}`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{"lease4-get-all": {noLeases}}}

			leases, err := newClient(t, kea).Leases(t.Context(), tc.subnetIDs)

			require.NoError(t, err)
			assert.Empty(t, leases)
			assertRequests(t, kea, tc.request)
		})
	}
}

func TestLeasesErrors(t *testing.T) {
	cases := map[string]struct{ reply, message string }{
		"missing hook library": {
			`[{"result": 2, "text": "'lease4-get-all' command not supported."}]`,
			"libdhcp_lease_cmds.so",
		},
		"server failure": {
			`[{"result": 1, "text": "lease database is gone"}]`,
			"lease database is gone",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{"lease4-get-all": {tc.reply}}}

			_, err := newClient(t, kea).Leases(t.Context(), nil)

			require.ErrorContains(t, err, tc.message)
		})
	}
}

func TestLeaseStateNames(t *testing.T) {
	names := map[client.LeaseState]string{
		0: "assigned",
		1: "declined",
		2: "expired-reclaimed",
		3: "released",
		9: "9",
	}

	for state, name := range names {
		assert.Equal(t, name, state.String(), "state %d", int(state))
	}
}
