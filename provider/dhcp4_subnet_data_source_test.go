package provider_test

import (
	"encoding/json"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/stretchr/testify/assert"
)

// Like the subnet resource tests, these don't run in parallel. Their IDs start at 150.

const subnetDataName = "data.kea_dhcp4_subnet.test"

// subnetDataConfig reads one subnet. The output makes a plan show any change between two reads.
func subnetDataConfig(lookup string) string {
	return providerConfig + `
data "kea_dhcp4_subnet" "test" {
  ` + lookup + `
}

output "subnet" {
  value = data.kea_dhcp4_subnet.test
}
`
}

// addOutsideSubnet creates a subnet Terraform doesn't manage, and removes it after the
// test. It isn't saved, so that a read that saves the configuration shows.
func addOutsideSubnet(t *testing.T, id int, subnet string) {
	t.Helper()

	addSubnet(t, subnet)
	t.Cleanup(func() {
		mustSend(t, "subnet4-del", map[string]any{"id": id})
		mustSend(t, "config-write", nil)
	})
}

func subnetValues(expected map[string]knownvalue.Check) []statecheck.StateCheck {
	attributes := []string{
		"subnet_id", "subnet", "interface", "pools", "allocator", "options",
		"valid_lifetime", "min_valid_lifetime", "max_valid_lifetime",
		"ddns_send_updates", "ddns_override_no_update", "ddns_override_client_update", "ddns_replace_client_name",
		"ddns_generated_prefix", "ddns_qualifying_suffix", "ddns_update_on_renew", "ddns_conflict_resolution_mode",
		"ddns_ttl_percent", "ddns_ttl", "ddns_ttl_min", "ddns_ttl_max",
	}
	checks := make([]statecheck.StateCheck, len(attributes))

	for i, attribute := range attributes {
		value, ok := expected[attribute]
		if !ok {
			value = knownvalue.Null()
		}

		checks[i] = statecheck.ExpectKnownValue(subnetDataName, tfjsonpath.New(attribute), value)
	}

	return checks
}

func optionValue(code int, name, space, data string, csvFormat, alwaysSend, neverSend bool) knownvalue.Check {
	values := map[string]knownvalue.Check{
		"code":        knownvalue.Int64Exact(int64(code)),
		"name":        knownvalue.Null(),
		"space":       knownvalue.StringExact(space),
		"data":        knownvalue.Null(),
		"csv_format":  knownvalue.Bool(csvFormat),
		"always_send": knownvalue.Bool(alwaysSend),
		"never_send":  knownvalue.Bool(neverSend),
	}
	if name != "" {
		values["name"] = knownvalue.StringExact(name)
	}

	if data != "" {
		values["data"] = knownvalue.StringExact(data)
	}

	return knownvalue.ObjectExact(values)
}

func poolValue(pool string) knownvalue.Check {
	return knownvalue.ObjectExact(map[string]knownvalue.Check{"pool": knownvalue.StringExact(pool)})
}

func checkUnchanged(t *testing.T, running, saved *map[string]any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		t.Helper()

		assert.Equal(t, *running, runningConfig(t), "running configuration")
		assert.Equal(t, *saved, savedConfig(t), "saved configuration")

		return nil
	}
}

func TestAccDHCP4SubnetData(t *testing.T) {
	var running, saved map[string]any

	expected := subnetValues(map[string]knownvalue.Check{
		"subnet_id": knownvalue.Int64Exact(150),
		"subnet":    knownvalue.StringExact("10.150.0.0/24"),
		"interface": knownvalue.StringExact("eth0"),
		"allocator": knownvalue.StringExact("random"),
		"pools": knownvalue.SetExact([]knownvalue.Check{
			poolValue("10.150.0.100-10.150.0.150"), poolValue("10.150.0.192/26"),
		}),
		// The two routers options differ only in their client classes, which aren't returned.
		"options": knownvalue.SetExact([]knownvalue.Check{
			optionValue(3, "routers", "dhcp4", "10.150.0.1", true, false, false),
			optionValue(222, "", "dhcp4", "0A0B", false, true, false),
			optionValue(2, "tftp-servers", "vendor-4491", "10.150.0.4", true, false, true),
		}),
		"valid_lifetime":                knownvalue.Int64Exact(1200),
		"min_valid_lifetime":            knownvalue.Int64Exact(600),
		"max_valid_lifetime":            knownvalue.Int64Exact(1800),
		"ddns_send_updates":             knownvalue.Bool(false),
		"ddns_override_no_update":       knownvalue.Bool(true),
		"ddns_override_client_update":   knownvalue.Bool(true),
		"ddns_replace_client_name":      knownvalue.StringExact("always"),
		"ddns_generated_prefix":         knownvalue.StringExact("host"),
		"ddns_qualifying_suffix":        knownvalue.StringExact("example.org."),
		"ddns_update_on_renew":          knownvalue.Bool(true),
		"ddns_conflict_resolution_mode": knownvalue.StringExact("no-check-with-dhcid"),
		"ddns_ttl_percent":              knownvalue.Float64Exact(0.5),
		"ddns_ttl_min":                  knownvalue.Int64Exact(100),
		"ddns_ttl_max":                  knownvalue.Int64Exact(200),
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					addOutsideSubnet(t, 150, `{"id": 150, "subnet": "10.150.0.0/24", "interface": "eth0",
						"allocator": "random",
						"pools": [{"pool": "10.150.0.100 - 10.150.0.150"}, {"pool": "10.150.0.192/26"}],
						"option-data": [
							{"name": "routers", "data": "10.150.0.1"},
							{"name": "routers", "data": "10.150.0.1", "client-classes": ["ALL"]},
							{"code": 222, "data": "0a0b", "always-send": true},
							{"code": 2, "space": "vendor-4491", "data": "10.150.0.4", "never-send": true}],
						"valid-lifetime": 1200, "min-valid-lifetime": 600, "max-valid-lifetime": 1800,
						"ddns-send-updates": false, "ddns-override-no-update": true,
						"ddns-override-client-update": true, "ddns-replace-client-name": "always",
						"ddns-generated-prefix": "host", "ddns-qualifying-suffix": "example.org.",
						"ddns-update-on-renew": true, "ddns-conflict-resolution-mode": "no-check-with-dhcid",
						"ddns-ttl-percent": 0.5, "ddns-ttl-min": 100, "ddns-ttl-max": 200}`)

					running, saved = runningConfig(t), savedConfig(t)
				},
				Config:            subnetDataConfig("subnet_id = 150"),
				ConfigStateChecks: expected,
			},
			{Config: subnetDataConfig("subnet_id = 150"), PlanOnly: true},
			{Config: subnetDataConfig(`subnet = "10.150.0.0/24"`), ConfigStateChecks: expected},
			{Config: subnetDataConfig(`subnet = "10.150.0.0/24"`), PlanOnly: true},
			{
				Config: subnetDataConfig("subnet_id = 150"),
				Check:  checkUnchanged(t, &running, &saved),
			},
		},
	})
}

func TestAccDHCP4SubnetDataInheritedValues(t *testing.T) {
	// Only these values are inherited: the DDNS settings of a network or of the server stay null.
	inherited := func(id int64, prefix, allocator string, lifetime int64) []statecheck.StateCheck {
		return subnetValues(map[string]knownvalue.Check{
			"subnet_id":          knownvalue.Int64Exact(id),
			"subnet":             knownvalue.StringExact(prefix),
			"allocator":          knownvalue.StringExact(allocator),
			"pools":              knownvalue.SetExact(nil),
			"options":            knownvalue.SetExact(nil),
			"valid_lifetime":     knownvalue.Int64Exact(lifetime),
			"min_valid_lifetime": knownvalue.Int64Exact(lifetime),
			"max_valid_lifetime": knownvalue.Int64Exact(lifetime),
		})
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() { addOutsideSubnet(t, 151, `{"id": 151, "subnet": "10.151.0.0/24"}`) },
				// The server's global allocator and lifetime.
				Config:            subnetDataConfig("subnet_id = 151"),
				ConfigStateChecks: inherited(151, "10.151.0.0/24", "iterative", 3600),
			},
			{
				PreConfig: func() {
					t.Cleanup(func() { setSharedNetworks(t) })
					setSharedNetworks(t, json.RawMessage(`{"name": "data", "allocator": "random", "interface": "eth0",
						"valid-lifetime": 900, "ddns-send-updates": false,
						"option-data": [{"name": "routers", "data": "10.152.0.1"}],
						"subnet4": [{"id": 152, "subnet": "10.152.0.0/24"}]}`))
				},
				Config:            subnetDataConfig(`subnet = "10.152.0.0/24"`),
				ConfigStateChecks: inherited(152, "10.152.0.0/24", "random", 900),
			},
		},
	})
}

func TestAccDHCP4SubnetDataWithoutTheHookLibrary(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlock(`dhcp4 { address = "`+keaNoHooksAddress+`" }`) + `
data "kea_dhcp4_subnet" "test" {
  subnet = "10.10.1.0/24"
}`,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(subnetDataName, tfjsonpath.New("subnet_id"), knownvalue.Int64Exact(1)),
				},
			},
		},
	})
}

// A subnet that isn't found points at the argument it was looked up by.
func TestAccDHCP4SubnetDataNotFound(t *testing.T) {
	cases := map[string]struct{ lookup, object string }{
		"by ID":     {`subnet_id = 999`, "Subnet 999"},
		"by prefix": {`subnet = "10.99.0.0/24"`, "Subnet 10.99.0.0/24"},
		// Kea takes two subnets that differ only in the host bits as different ones.
		"by a host address of an existing prefix": {`subnet = "10.10.1.1/24"`, "Subnet 10.10.1.1/24"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: subnetDataConfig(tc.lookup),
						ExpectError: regexp.MustCompile(`(?s)` + regexp.QuoteMeta(tc.object) + ` not read.*` +
							regexp.QuoteMeta(tc.lookup)),
					},
				},
			})
		})
	}
}

func TestAccDHCP4SubnetDataErrors(t *testing.T) {
	clearConnectionEnv(t)

	const exactlyOne = "Exactly one of these attributes must be configured"

	expectErrors(t, map[string]struct{ config, message string }{
		"neither ID nor prefix": {subnetDataConfig(""), exactlyOne},
		"both ID and prefix": {
			subnetDataConfig("subnet_id = 1\n" + `subnet = "10.10.1.0/24"`),
			exactlyOne,
		},
		"server that doesn't answer": {
			providerBlock(`dhcp4 { address = "http://127.0.0.1:1" }`) +
				`data "kea_dhcp4_subnet" "test" { subnet_id = 1 }`,
			"Subnet 1 not read",
		},
		"subnet zero": {
			subnetDataConfig("subnet_id = 0"),
			"value must be between 1 and 4294967294",
		},
		"not a prefix": {
			subnetDataConfig(`subnet = "10.10.1.0"`),
			"Invalid IPv4 CIDR String Value",
		},
		"no dhcp4 block": {
			providerBlock("") + `data "kea_dhcp4_subnet" "test" { subnet_id = 1 }`,
			"DHCPv4 server not configured",
		},
	})
}
