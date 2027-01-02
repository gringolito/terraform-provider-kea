package client_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gringolito/terraform-provider-kea/client"
)

// boundedConfig answers config-get with distinct global lifetimes, and one subnet
// or shared network.
func boundedConfig(globalBounds, subnets, networks string) string {
	return fmt.Sprintf(`[{"result": 0, "arguments": {"Dhcp4": {"allocator": "iterative", "valid-lifetime": 3600,
		%s "subnet4": [%s], "shared-networks": [%s]}}}]`, globalBounds, subnets, networks)
}

const (
	bounds  = `"min-valid-lifetime": 1000, "max-valid-lifetime": 9000,`
	network = `{"valid-lifetime": 2000, "min-valid-lifetime": 1500, "max-valid-lifetime": 2500, "subnet4": [%s]}`
	// Kea reports the bounds a network doesn't set as equal to its valid-lifetime.
	unboundedNetwork = `{"valid-lifetime": 2000, "min-valid-lifetime": 2000, "max-valid-lifetime": 2000,
		"subnet4": [%s]}`
)

func lifetimesOf(valid, minimum, maximum int) string {
	return fmt.Sprintf(`{"id": 1, "subnet": "10.0.0.0/24", "valid-lifetime": %d, "min-valid-lifetime": %d,
		"max-valid-lifetime": %d}`, valid, minimum, maximum)
}

func TestFindSubnetInheritedLifetimes(t *testing.T) {
	member := func(subnet string) string { return fmt.Sprintf(network, subnet) }
	cases := map[string]struct {
		config                  string
		valid, minimum, maximum bool
	}{
		"nothing of its own": {boundedConfig(bounds, lifetimesOf(3600, 1000, 9000), ""), true, true, true},
		"all of its own":     {boundedConfig(bounds, lifetimesOf(2000, 1500, 2500), ""), false, false, false},
		"only a valid lifetime, with global bounds": {
			boundedConfig(bounds, lifetimesOf(2000, 1000, 9000), ""), false, true, true,
		},
		"only a valid lifetime, without global bounds": {
			boundedConfig("", lifetimesOf(600, 600, 600), ""), false, true, true,
		},
		"bounds of its own, without global ones": {
			boundedConfig("", lifetimesOf(3600, 600, 7200), ""), true, false, false,
		},
		"bounds equal to its own valid lifetime, with global ones": {
			boundedConfig(bounds, lifetimesOf(2000, 2000, 2000), ""), false, false, false,
		},
		"bounds equal to its own valid lifetime, with only a global minimum": {
			boundedConfig(`"min-valid-lifetime": 3600,`, lifetimesOf(5000, 5000, 5000), ""), false, false, true,
		},
		"a member with the network's": {
			boundedConfig(bounds, "", member(lifetimesOf(2000, 1500, 2500))), true, true, true,
		},
		"a member that lost the network's bounds": {
			boundedConfig(bounds, "", member(lifetimesOf(2000, 1000, 9000))), true, false, false,
		},
		"a member of a network without bounds, with a valid lifetime of its own": {
			boundedConfig("", "", fmt.Sprintf(unboundedNetwork, lifetimesOf(600, 600, 600))), false, true, true,
		},
		"a member of a network without bounds, with the global valid lifetime": {
			boundedConfig("", "", fmt.Sprintf(unboundedNetwork, lifetimesOf(3600, 3600, 3600))), false, true, true,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{"config-get": {tc.config}}}

			found, err := newClient(t, kea).FindSubnet(t.Context(), 1)

			require.NoError(t, err)
			assert.Equal(t, client.InheritedLifetimes{
				ValidLifetime: tc.valid, MinValidLifetime: tc.minimum, MaxValidLifetime: tc.maximum,
			}, found.InheritedLifetimes)
		})
	}
}

const everyDDNSSetting = `"ddns-send-updates": false, "ddns-override-no-update": true,
	"ddns-override-client-update": true, "ddns-replace-client-name": "always", "ddns-generated-prefix": "host",
	"ddns-qualifying-suffix": "", "ddns-update-on-renew": true,
	"ddns-conflict-resolution-mode": "no-check-with-dhcid", "ddns-ttl-percent": 1.0, "ddns-ttl": 60,
	"ddns-ttl-min": 30, "ddns-ttl-max": 90`

func everyOverride() client.Subnet {
	var (
		yes, no                     = true, false
		replace, prefix, suffix     = "always", "host", ""
		mode                        = "no-check-with-dhcid"
		percent                     = 1.0
		valid, minimum, maximum     = int64(600), int64(300), int64(900)
		ttl, ttlMinimum, ttlMaximum = int64(60), int64(30), int64(90)
	)

	return client.Subnet{
		ID: 1, Prefix: "10.0.0.0/24",
		ValidLifetime: &valid, MinValidLifetime: &minimum, MaxValidLifetime: &maximum,
		SendUpdates: &no, OverrideNoUpdate: &yes, OverrideClientUpdate: &yes, ReplaceClientName: &replace,
		GeneratedPrefix: &prefix, QualifyingSuffix: &suffix, UpdateOnRenew: &yes, ConflictResolutionMode: &mode,
		TTLPercent: &percent, TTL: &ttl, TTLMin: &ttlMinimum, TTLMax: &ttlMaximum,
	}
}

func TestSubnetOverridesAreSent(t *testing.T) {
	sent := `{"id": 1, "subnet": "10.0.0.0/24", "valid-lifetime": 600, "min-valid-lifetime": 300,
		"max-valid-lifetime": 900, ` + everyDDNSSetting

	t.Run("on add", func(t *testing.T) {
		kea := &fakeKea{}

		require.NoError(t, newClient(t, kea).AddSubnet(t.Context(), everyOverride()))

		assertRequests(t, kea,
			`{"command": "subnet4-add", "arguments": {"subnet4": [`+sent+`}]}}`, writeSubnet)
		// Kea refuses the number without its decimal point, which JSONEq doesn't tell apart.
		assert.Contains(t, kea.requests()[0], `"ddns-ttl-percent":1.0`)
	})

	// A number with an exponent needs no decimal point.
	t.Run("with a small TTL share", func(t *testing.T) {
		kea := &fakeKea{}
		percent := 0.00001
		subnet := client.Subnet{ID: 1, Prefix: "10.0.0.0/24", TTLPercent: &percent}

		require.NoError(t, newClient(t, kea).AddSubnet(t.Context(), subnet))

		assert.Contains(t, kea.requests()[0], `"ddns-ttl-percent":1e-05,`)
	})

	t.Run("on update", func(t *testing.T) {
		kea := &fakeKea{replies: map[string][]string{"config-get": {configReply(configured, "")}}}
		subnet := everyOverride()
		subnet.Interface, subnet.Allocator = "eth0", "random"

		require.NoError(t, newClient(t, kea).SetSubnet(t.Context(), subnet))

		assertRequests(t, kea, `{"command": "config-get"}`,
			`{"command": "subnet4-update", "arguments": {"subnet4": [`+sent+`, "interface": "eth0",
				"allocator": "random", "pools": [], "next-server": "0.0.0.0", "match-client-id": false,
				"option-data": [], "user-context": {"owner": "ops"}}]}}`, writeSubnet)
	})
}

func TestSetSubnetLeavesOutWhatIsInherited(t *testing.T) {
	current := `{"id": 1, "subnet": "10.0.0.0/24", "valid-lifetime": 600, "min-valid-lifetime": 300,
		"max-valid-lifetime": 900, ` + everyDDNSSetting + `}`
	valid, minimum, networkValid := int64(700), int64(650), int64(1800)
	cases := map[string]struct {
		config    string
		lifetimes client.Lifetimes
		sent      string
	}{
		"every setting": {boundedConfig(bounds, current, ""), client.Lifetimes{}, ""},
		"of a network member": {
			boundedConfig(bounds, "", fmt.Sprintf(network, current)),
			client.Lifetimes{},
			`, "valid-lifetime": 2000, "min-valid-lifetime": 1500, "max-valid-lifetime": 2500, "allocator": "iterative"`,
		},
		"of a network member with a valid lifetime": {
			boundedConfig(bounds, "", fmt.Sprintf(network, current)),
			client.Lifetimes{ValidLifetime: &networkValid},
			`, "valid-lifetime": 1800, "min-valid-lifetime": 1500, "max-valid-lifetime": 2500, "allocator": "iterative"`,
		},
		// Bounds Kea filled in could exclude the new value.
		"of a member of a network without bounds, with a valid lifetime": {
			boundedConfig("", "", fmt.Sprintf(unboundedNetwork, current)),
			client.Lifetimes{ValidLifetime: &valid},
			`, "valid-lifetime": 700, "allocator": "iterative"`,
		},
		"of a member of a network without bounds, with nothing of its own": {
			boundedConfig("", "", fmt.Sprintf(unboundedNetwork, current)),
			client.Lifetimes{},
			`, "valid-lifetime": 2000, "min-valid-lifetime": 2000, "max-valid-lifetime": 2000, "allocator": "iterative"`,
		},
		// With global bounds, a bound of the network is one it sets.
		"of a member of a network with a maximum equal to its valid lifetime": {
			boundedConfig(bounds, "", fmt.Sprintf(unboundedNetwork, current)),
			client.Lifetimes{ValidLifetime: &valid},
			`, "valid-lifetime": 700, "min-valid-lifetime": 2000, "max-valid-lifetime": 2000, "allocator": "iterative"`,
		},
		"of a network member with a minimum": {
			boundedConfig(bounds, "", fmt.Sprintf(network, current)),
			client.Lifetimes{MinValidLifetime: &minimum},
			`, "valid-lifetime": 2000, "min-valid-lifetime": 650, "max-valid-lifetime": 2500, "allocator": "iterative"`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{"config-get": {tc.config}}}
			subnet := client.Subnet{ID: 1, Prefix: "10.0.0.0/24", Lifetimes: tc.lifetimes}

			require.NoError(t, newClient(t, kea).SetSubnet(t.Context(), subnet))

			assertRequests(t, kea, `{"command": "config-get"}`,
				`{"command": "subnet4-update", "arguments": {"subnet4": [
					{"id": 1, "subnet": "10.0.0.0/24", "pools": []`+tc.sent+`}]}}`, writeSubnet)
		})
	}
}
