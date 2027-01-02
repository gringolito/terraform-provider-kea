package client_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gringolito/terraform-provider-kea/client"
)

// configReply answers config-get with global settings, as Kea 3.0 reports them,
// and one subnet or shared network.
func configReply(subnets, networks string) string {
	return fmt.Sprintf(`[{"result": 0, "arguments": {"Dhcp4": {"allocator": "iterative", "valid-lifetime": 3600,
		"next-server": "0.0.0.0", "match-client-id": true, "option-data": [],
		"subnet4": [%s], "shared-networks": [%s]}}}]`, subnets, networks)
}

// configured has every kind of setting: inherited, overridden and managed.
const configured = `{"id": 1, "subnet": "10.0.0.0/24", "interface": "eth0", "allocator": "random",
	"valid-lifetime": 3600, "min-valid-lifetime": 3600, "max-valid-lifetime": 3600,
	"next-server": "0.0.0.0", "match-client-id": false, "option-data": [], "user-context": {"owner": "ops"},
	"pools": [{"pool": "10.0.0.64/26", "option-data": [{"code": 3}]}, {"pool": "10.0.0.10-10.0.0.20"}],
	"reservations": [{"hw-address": "aa:bb:cc:dd:ee:ff", "ip-address": "10.0.0.5"}, {"hostname": "no-address"}]}`

const writeSubnet = `{"command": "config-write"}`

func TestFindSubnet(t *testing.T) {
	lifetime := int64(3600)
	expected := client.FoundSubnet{
		ID: 1, Prefix: "10.0.0.0/24", Interface: "eth0", Allocator: "random",
		Pools:         []string{"10.0.0.64/26", "10.0.0.10-10.0.0.20"},
		ValidLifetime: &lifetime, MinValidLifetime: &lifetime, MaxValidLifetime: &lifetime,
		InheritedAllocator: "iterative",
		InheritedLifetimes: client.InheritedLifetimes{
			ValidLifetime: true, MinValidLifetime: true, MaxValidLifetime: true,
		},
	}
	cases := map[string]struct {
		reply     string
		inherited string
	}{
		"a subnet":                              {configReply(configured, ""), "iterative"},
		"a member of a shared network":          {configReply("", `{"allocator": "flq", "subnet4": [`+configured+`]}`), "flq"},
		"a member of a network without its own": {configReply("", `{"subnet4": [`+configured+`]}`), "iterative"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{"config-get": {tc.reply}}}

			found, err := newClient(t, kea).FindSubnet(t.Context(), 1)

			require.NoError(t, err)

			expected.InheritedAllocator = tc.inherited
			assert.Equal(t, expected, found)
		})
	}
}

func TestFindMissingSubnet(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{"config-get": {configReply(configured, "")}}}

	_, err := newClient(t, kea).FindSubnet(t.Context(), 2)

	require.ErrorIs(t, err, client.ErrNotFound)
}

func TestAddSubnet(t *testing.T) {
	cases := map[string]struct {
		subnet  client.Subnet
		request string
	}{
		"with only what is required": {
			client.Subnet{ID: 1, Prefix: "10.0.0.0/24"},
			`{"id": 1, "subnet": "10.0.0.0/24"}`,
		},
		"with everything": {
			client.Subnet{
				ID: 1, Prefix: "10.0.0.0/24", Interface: "eth0", Allocator: "random",
				Pools: []string{"10.0.0.10 - 10.0.0.20"},
			},
			`{"id": 1, "subnet": "10.0.0.0/24", "interface": "eth0", "allocator": "random",
				"pools": [{"pool": "10.0.0.10 - 10.0.0.20"}]}`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{}

			require.NoError(t, newClient(t, kea).AddSubnet(t.Context(), tc.subnet))

			assertRequests(t, kea,
				`{"command": "subnet4-add", "arguments": {"subnet4": [`+tc.request+`]}}`, writeSubnet)
		})
	}
}

func TestSubnetChangesWithoutTheHookLibrary(t *testing.T) {
	subnet := client.Subnet{ID: 1, Prefix: "10.0.0.0/24"}
	cases := map[string]struct {
		command string
		change  func(context.Context, *client.Client) error
	}{
		"add":    {"subnet4-add", func(ctx context.Context, c *client.Client) error { return c.AddSubnet(ctx, subnet) }},
		"update": {"subnet4-update", func(ctx context.Context, c *client.Client) error { return c.SetSubnet(ctx, subnet) }},
		"delete": {"subnet4-del", func(ctx context.Context, c *client.Client) error { return c.DeleteSubnet(ctx, 1) }},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{
				"config-get": {configReply(configured, "")},
				tc.command:   {`[{"result": 2, "text": "command not supported."}]`},
			}}

			err := tc.change(t.Context(), newClient(t, kea))

			require.ErrorIs(t, err, client.ErrUnsupportedCommand)
			require.ErrorContains(t, err, "libdhcp_subnet_cmds.so")
		})
	}
}

func TestSetSubnet(t *testing.T) {
	member := `{"name": "n", "allocator": "flq", "subnet4": [` + configured + `]}`
	cases := map[string]struct {
		config string
		subnet client.Subnet
		sent   string
	}{
		// Pools that stay keep their settings, whatever the notation.
		// next-server equals the global one, and the subnet still sets it.
		"keeps what it doesn't manage": {
			configReply(configured, ""),
			client.Subnet{ID: 1, Prefix: "10.0.0.0/23", Pools: []string{"10.0.0.64 - 10.0.0.127", "10.0.1.1-10.0.1.9"}},
			`{"id": 1, "subnet": "10.0.0.0/23", "match-client-id": false, "option-data": [],
				"user-context": {"owner": "ops"}, "next-server": "0.0.0.0",
				"pools": [{"pool": "10.0.0.64/26", "option-data": [{"code": 3}]}, {"pool": "10.0.1.1-10.0.1.9"}]}`,
		},
		"sets what it manages": {
			configReply(configured, ""),
			client.Subnet{ID: 1, Prefix: "10.0.0.0/24", Interface: "eth1", Allocator: "iterative"},
			`{"id": 1, "subnet": "10.0.0.0/24", "interface": "eth1", "allocator": "iterative", "pools": [],
				"match-client-id": false, "option-data": [], "user-context": {"owner": "ops"},
				"next-server": "0.0.0.0"}`,
		},
		"gives a shared network member the network's allocator": {
			configReply("", member),
			client.Subnet{ID: 1, Prefix: "10.0.0.0/24"},
			`{"id": 1, "subnet": "10.0.0.0/24", "allocator": "flq", "pools": [], "valid-lifetime": 3600,
				"next-server": "0.0.0.0",
				"match-client-id": false, "option-data": [], "user-context": {"owner": "ops"}}`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{"config-get": {tc.config}}}

			require.NoError(t, newClient(t, kea).SetSubnet(t.Context(), tc.subnet))

			assertRequests(t, kea, `{"command": "config-get"}`,
				`{"command": "subnet4-update", "arguments": {"subnet4": [`+tc.sent+`]}}`, writeSubnet)
		})
	}
}

func TestSetSubnetPools(t *testing.T) {
	const (
		first  = `{"pool": "10.0.0.10-10.0.0.20", "user-context": {"pool": 1}}`
		second = `{"pool": "10.0.0.30-10.0.0.40", "option-data": [{"code": 3}]}`
		// Kea writes an empty list with spaces.
		bare = `{"pool": "10.0.0.50-10.0.0.60", "option-data": [  ]}`
	)

	cases := map[string]struct {
		pools []string
		sent  string
	}{
		"a resized pool keeps its settings": {
			[]string{"10.0.0.10-10.0.0.25"},
			`[{"pool": "10.0.0.10-10.0.0.25", "user-context": {"pool": 1}}]`,
		},
		"both halves of a split pool keep them": {
			[]string{"10.0.0.10-10.0.0.14", "10.0.0.15-10.0.0.20"},
			`[{"pool": "10.0.0.10-10.0.0.14", "user-context": {"pool": 1}},
				{"pool": "10.0.0.15-10.0.0.20", "user-context": {"pool": 1}}]`,
		},
		"merging with a pool that has none keeps them": {
			[]string{"10.0.0.35-10.0.0.55"},
			`[{"pool": "10.0.0.35-10.0.0.55", "option-data": [{"code": 3}]}]`,
		},
		"a pool sharing one address keeps them": {
			[]string{"10.0.0.20-10.0.0.25"},
			`[{"pool": "10.0.0.20-10.0.0.25", "user-context": {"pool": 1}}]`,
		},
		"merging pools that have none": {
			[]string{"10.0.0.45-10.0.0.65"},
			`[{"pool": "10.0.0.45-10.0.0.65"}]`,
		},
		"a pool elsewhere starts without them": {
			[]string{"10.0.0.70-10.0.0.80"},
			`[{"pool": "10.0.0.70-10.0.0.80"}]`,
		},
	}

	config := configReply(`{"id": 1, "subnet": "10.0.0.0/24", "pools": [`+first+`,`+second+`,`+bare+`]}`, "")

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{"config-get": {config}}}
			subnet := client.Subnet{ID: 1, Prefix: "10.0.0.0/24", Pools: tc.pools}

			require.NoError(t, newClient(t, kea).SetSubnet(t.Context(), subnet))

			assertRequests(t, kea, `{"command": "config-get"}`,
				`{"command": "subnet4-update", "arguments": {"subnet4": [
					{"id": 1, "subnet": "10.0.0.0/24", "pools": `+tc.sent+`}]}}`, writeSubnet)
		})
	}

	t.Run("two pools with settings can't be merged", func(t *testing.T) {
		kea := &fakeKea{replies: map[string][]string{"config-get": {config}}}
		subnet := client.Subnet{ID: 1, Prefix: "10.0.0.0/24", Pools: []string{"10.0.0.10-10.0.0.40"}}

		err := newClient(t, kea).SetSubnet(t.Context(), subnet)

		var refused *client.RefusedError

		require.ErrorAs(t, err, &refused)
		assert.Equal(t, "pools", refused.Setting)
		require.ErrorContains(t, err, "10.0.0.10-10.0.0.20 and 10.0.0.30-10.0.0.40")
		assert.Equal(t, []string{"config-get"}, kea.commands(t))
	})
}

func TestSetSubnetRefusesToStrandReservations(t *testing.T) {
	subnet := `{"id": 1, "subnet": "10.0.0.0/23", "reservations": [{"ip-address": "10.0.0.5"},
		{"ip-address": "10.0.1.5"}, {"hostname": "no-address"}, {"ip-address": "10.0.0.6"}]}`
	kea := &fakeKea{replies: map[string][]string{"config-get": {configReply(subnet, "")}}}

	err := newClient(t, kea).SetSubnet(t.Context(), client.Subnet{ID: 1, Prefix: "10.0.1.0/24"})

	var refused *client.RefusedError

	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "subnet", refused.Setting)
	require.ErrorContains(t, err, "reservations outside 10.0.1.0/24: 10.0.0.5, 10.0.0.6. ")
	assert.NotErrorAs(t, err, new(*client.UnansweredError))
	assert.Equal(t, []string{"config-get"}, kea.commands(t))
}

// Nothing was sent to change the server, so there is nothing to save or write again.
func TestSetSubnetWithoutTheCurrentOne(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{"config-get": {drop}}}

	err := newClient(t, kea).SetSubnet(t.Context(), client.Subnet{ID: 1, Prefix: "10.0.0.0/24"})

	require.Error(t, err)
	assert.NotErrorAs(t, err, new(*client.UnansweredError))
	assert.Equal(t, []string{"config-get"}, kea.commands(t))
}

func TestSetSubnetWithoutAnAnswer(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{
		"config-get": {configReply(configured, "")}, "subnet4-update": {drop},
	}}

	err := newClient(t, kea).SetSubnet(t.Context(), client.Subnet{ID: 1, Prefix: "10.0.0.0/24"})

	require.ErrorAs(t, err, new(*client.UnansweredError))
	assert.Equal(t, []string{"config-get", "subnet4-update", "config-write"}, kea.commands(t))
}

func TestSetSubnetAddsAMissingOne(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{"config-get": {configReply("", "")}}}

	require.NoError(t, newClient(t, kea).SetSubnet(t.Context(), client.Subnet{ID: 1, Prefix: "10.0.0.0/24"}))

	assertRequests(t, kea, `{"command": "config-get"}`,
		`{"command": "subnet4-add", "arguments": {"subnet4": [{"id": 1, "subnet": "10.0.0.0/24"}]}}`, writeSubnet)
}

func TestDeleteMissingSubnet(t *testing.T) {
	kea := &fakeKea{replies: map[string][]string{
		"subnet4-del": {`[{"result": 3, "text": "no subnet with id 1 found"}]`},
	}}

	require.NoError(t, newClient(t, kea).DeleteSubnet(t.Context(), 1))

	assertRequests(t, kea, `{"command": "subnet4-del", "arguments": {"id": 1}}`, writeSubnet)
}

func TestParsePoolRange(t *testing.T) {
	cases := map[string]struct {
		pool, first, last string
	}{
		"a range":              {"10.0.0.1-10.0.0.9", "10.0.0.1", "10.0.0.9"},
		"a range with spaces":  {" 10.0.0.1 - 10.0.0.9 ", "10.0.0.1", "10.0.0.9"},
		"a single address":     {"10.0.0.1-10.0.0.1", "10.0.0.1", "10.0.0.1"},
		"a prefix":             {"10.0.0.64/26", "10.0.0.64", "10.0.0.127"},
		"a prefix with spaces": {"10.0.4.0 / 22", "10.0.4.0", "10.0.7.255"},
		"a host prefix":        {"10.0.0.5/32", "10.0.0.5", "10.0.0.5"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			span, err := client.ParsePoolRange(tc.pool)

			require.NoError(t, err)
			assert.Equal(t, tc.first, span.First.String())
			assert.Equal(t, tc.last, span.Last.String())
		})
	}
}

func TestParsePoolRangeRejects(t *testing.T) {
	cases := map[string]string{
		"one address":                 "10.0.0.1",
		"a range that ends before":    "10.0.0.9-10.0.0.1",
		"a prefix with host bits set": "10.0.0.5/24",
		"IPv6":                        "2001:db8::/64",
		"an IPv6 range":               "2001:db8::1-2001:db8::2",
		"nothing":                     "",
	}

	for name, pool := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := client.ParsePoolRange(pool)

			require.ErrorContains(t, err, "is not an IPv4 range")
		})
	}
}
