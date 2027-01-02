package provider_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The subnet tests don't run in parallel: they change the list of subnets, which
// other tests compare, and some change global settings. Their IDs start at 101.

const subnetResourceName = "kea_dhcp4_subnet.test"

// subnetConfig is a subnet resource for 10.<id>.0.0/24 with extra attributes.
func subnetConfig(id int, attributes string) string {
	return providerConfig + subnetBlock("test", id, fmt.Sprintf("10.%d.0.0/24", id), attributes)
}

func subnetBlock(name string, id int, prefix, attributes string) string {
	return fmt.Sprintf(`
resource "kea_dhcp4_subnet" %q {
  subnet_id = %d
  subnet    = %q
  %s
}
`, name, id, prefix, attributes)
}

func expectSubnetAction(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(subnetResourceName, action)},
	}
}

// findSubnet returns nil when the configuration has no subnet with id.
func findSubnet(t *testing.T, config map[string]any, id int) map[string]any {
	t.Helper()

	dhcp4, ok := config["Dhcp4"].(map[string]any)
	require.True(t, ok)
	subnets, ok := dhcp4["subnet4"].([]any)
	require.True(t, ok)

	for _, subnet := range subnets {
		settings, ok := subnet.(map[string]any)
		require.True(t, ok)

		if settings["id"] == float64(id) {
			return settings
		}
	}

	return nil
}

// checkSubnet compares the managed settings that both the running and the saved
// configuration hold with expected, written as JSON.
func checkSubnet(t *testing.T, id int, expected string) func(*terraform.State) error {
	return func(*terraform.State) error {
		t.Helper()

		for name, config := range map[string]map[string]any{"running": runningConfig(t), "saved": savedConfig(t)} {
			found := findSubnet(t, config, id)
			require.NotNil(t, found, "%s configuration has no subnet %d", name, id)

			managed := map[string]any{"subnet": found["subnet"], "allocator": found["allocator"]}
			if iface, ok := found["interface"]; ok {
				managed["interface"] = iface
			}

			pools, ok := found["pools"].([]any)
			require.True(t, ok)

			ranges := make([]any, 0, len(pools))

			for _, pool := range pools {
				settings, ok := pool.(map[string]any)
				require.True(t, ok)

				ranges = append(ranges, settings["pool"])
			}

			managed["pools"] = ranges

			encoded, err := json.Marshal(managed)
			require.NoError(t, err)
			assert.JSONEq(t, expected, string(encoded), "subnet %d, %s configuration", id, name)
		}

		return nil
	}
}

func checkNoSubnets(t *testing.T, ids ...int) func(*terraform.State) error {
	return func(*terraform.State) error {
		t.Helper()

		for _, id := range ids {
			assert.Nil(t, findSubnet(t, runningConfig(t), id), "subnet %d, running configuration", id)
			assert.Nil(t, findSubnet(t, savedConfig(t), id), "subnet %d, saved configuration", id)
		}

		return nil
	}
}

// addSubnet creates a subnet without going through the provider.
func addSubnet(t *testing.T, subnet string) {
	t.Helper()

	mustSend(t, "subnet4-add", map[string]any{"subnet4": []any{json.RawMessage(subnet)}})
}

func updateSubnet(t *testing.T, subnet string) {
	t.Helper()

	mustSend(t, "subnet4-update", map[string]any{"subnet4": []any{json.RawMessage(subnet)}})
}

func TestAccDHCP4Subnet(t *testing.T) {
	both := `pools = [{ pool = "10.101.0.100 - 10.101.0.150" }, { pool = "10.101.0.192/26" }]`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 101, 102),
		Steps: []resource.TestStep{
			{
				Config: subnetConfig(101, `interface = "eth0"
					allocator = "random"
					`+both),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkSubnet(t, 101, `{"subnet": "10.101.0.0/24", "interface": "eth0", "allocator": "random",
						"pools": ["10.101.0.100-10.101.0.150", "10.101.0.192/26"]}`),
					resource.TestCheckResourceAttr(subnetResourceName, "id", "101"),
					resource.TestCheckTypeSetElemNestedAttrs(subnetResourceName, "pools.*",
						map[string]string{"pool": "10.101.0.100 - 10.101.0.150"}),
				),
			},
			// A refresh keeps the notation of the configuration.
			{
				RefreshState: true,
				Check: resource.TestCheckTypeSetElemNestedAttrs(subnetResourceName, "pools.*",
					map[string]string{"pool": "10.101.0.100 - 10.101.0.150"}),
			},
			// One range written twice doesn't stand in for the two in the state.
			{
				Config: subnetConfig(101, `interface = "eth0"
					allocator = "random"
					pools = [{ pool = "10.101.0.192/26" }, { pool = "10.101.0.192-10.101.0.255" }]`),
				ExpectError: errorText("overlaps with an existing pool"),
			},
			// The same ranges in other notations and order.
			{
				Config: subnetConfig(101, `interface = "eth0"
					allocator = "random"
					pools = [{ pool = "10.101.0.192-10.101.0.255" }, { pool = "10.101.0.100-10.101.0.150" }]`),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionNoop),
			},
			// Merging pools that have no settings of their own on the server.
			{
				Config: subnetConfig(101, `interface = "eth0"
					allocator = "random"
					pools = [{ pool = "10.101.0.100-10.101.0.255" }]`),
				Check: checkSubnet(t, 101, `{"subnet": "10.101.0.0/24", "interface": "eth0", "allocator": "random",
					"pools": ["10.101.0.100-10.101.0.255"]}`),
			},
			{
				Config: subnetConfig(101, `allocator = "flq"
					pools = [{ pool = "10.101.0.10-10.101.0.20" }]`),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate),
				Check: checkSubnet(t, 101, `{"subnet": "10.101.0.0/24", "allocator": "flq",
					"pools": ["10.101.0.10-10.101.0.20"]}`),
			},
			{
				ResourceName:      subnetResourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config:           providerConfig + subnetBlock("test", 101, "10.101.0.0/23", ""),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkSubnet(t, 101, `{"subnet": "10.101.0.0/23", "allocator": "iterative", "pools": []}`),
					resource.TestCheckNoResourceAttr(subnetResourceName, "allocator"),
					resource.TestCheckResourceAttr(subnetResourceName, "pools.#", "0"),
				),
			},
			{
				Config:           subnetConfig(102, ""),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionReplace),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkNoSubnets(t, 101),
					checkSubnet(t, 102, `{"subnet": "10.102.0.0/24", "allocator": "iterative", "pools": []}`),
				),
			},
		},
	})
}

func TestAccDHCP4SubnetsWithReservations(t *testing.T) {
	config := func(prefix, attributes string) string {
		return providerConfig + subnetBlock("test", 103, prefix, attributes) +
			subnetBlock("other", 104, "10.104.0.0/24", "") + `
resource "kea_dhcp4_reservation" "test" {
  subnet_id  = kea_dhcp4_subnet.test.subnet_id
  hw_address = "aa:bb:cc:01:03:01"
  ip_address = "10.103.0.10"
}

resource "kea_dhcp4_reservation" "other" {
  subnet_id  = kea_dhcp4_subnet.other.subnet_id
  hw_address = "aa:bb:cc:01:04:01"
  ip_address = "10.104.0.10"
}
`
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 103, 104),
		Steps: []resource.TestStep{
			{
				Config: config("10.103.0.0/24", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkReservation(t, 103, "aa:bb:cc:01:03:01", "10.103.0.10", ""),
					checkReservation(t, 104, "aa:bb:cc:01:04:01", "10.104.0.10", ""),
				),
			},
			{
				Config: config("10.103.0.0/22", `pools = [{ pool = "10.103.1.0/24" }]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkReservation(t, 103, "aa:bb:cc:01:03:01", "10.103.0.10", ""),
					checkSubnet(t, 103, `{"subnet": "10.103.0.0/22", "allocator": "iterative",
						"pools": ["10.103.1.0/24"]}`),
				),
			},
			{Config: config("10.103.0.0/22", `pools = [{ pool = "10.103.1.0/24" }]`), PlanOnly: true},
		},
	})
}

func TestAccDHCP4SubnetKeepsOtherSettings(t *testing.T) {
	// Everything but subnet 105, without the hash that covers it.
	others := func() map[string]any {
		config := runningConfig(t)
		delete(config, "hash")

		dhcp4, ok := config["Dhcp4"].(map[string]any)
		require.True(t, ok)
		subnets, ok := dhcp4["subnet4"].([]any)
		require.True(t, ok)

		kept := []any{}

		for _, subnet := range subnets {
			settings, ok := subnet.(map[string]any)
			require.True(t, ok)

			if settings["id"] != float64(105) {
				kept = append(kept, subnet)
			}
		}

		dhcp4["subnet4"] = kept

		return config
	}

	var before, unmanaged map[string]any

	unchanged := func(*terraform.State) error {
		assert.Equal(t, before, others())

		return nil
	}

	// The settings of subnet 105 that the resource doesn't manage.
	rest := func(config map[string]any) map[string]any {
		subnet := findSubnet(t, config, 105)
		require.NotNil(t, subnet)
		delete(subnet, "interface")
		delete(subnet, "allocator")
		delete(subnet, "subnet")

		pools, ok := subnet["pools"].([]any)
		require.True(t, ok)

		subnet["pools"] = pools[:1]

		return subnet
	}
	unmanagedKept := func(*terraform.State) error {
		assert.Equal(t, unmanaged, rest(runningConfig(t)), "running configuration")
		assert.Equal(t, unmanaged, rest(savedConfig(t)), "saved configuration")

		return nil
	}

	first := `{ pool = "10.105.0.10-10.105.0.20" }`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             resource.ComposeAggregateTestCheckFunc(checkNoSubnets(t, 105), unchanged),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { before = others() },
				Config:    subnetConfig(105, `pools = [`+first+`]`),
				Check:     unchanged,
			},
			{
				PreConfig: func() {
					updateSubnet(t, `{"id": 105, "subnet": "10.105.0.0/24", "valid-lifetime": 600,
						"min-valid-lifetime": 600, "max-valid-lifetime": 900, "next-server": "10.105.0.2",
						"match-client-id": false, "authoritative": false, "ddns-send-updates": true,
						"user-context": {"owner": "ops"},
						"relay": {"ip-addresses": ["10.105.0.3"]},
						"option-data": [{"name": "routers", "data": "10.105.0.1", "user-context": {"option": 1}}],
						"pools": [{"pool": "10.105.0.10-10.105.0.20", "user-context": {"pool": 1},
							"option-data": [{"name": "routers", "data": "10.105.0.4"}]}]}`)
					addReservation(t, map[string]any{
						"subnet-id": 105, "hw-address": "aa:bb:cc:01:05:01", "ip-address": "10.105.0.50",
						"user-context": map[string]any{"owner": "ops"},
					})
					unmanaged = rest(runningConfig(t))
					assert.Len(t, unmanaged["reservations"], 1)
				},
				Config: subnetConfig(105, `interface = "eth0"
					allocator = "random"
					options = [{ name = "routers", data = "10.105.0.1" }]
					pools = [`+first+`, { pool = "10.105.0.30-10.105.0.40" }]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkSubnet(t, 105, `{"subnet": "10.105.0.0/24", "interface": "eth0", "allocator": "random",
						"pools": ["10.105.0.10-10.105.0.20", "10.105.0.30-10.105.0.40"]}`),
					unmanagedKept,
					unchanged,
				),
			},
		},
	})
}

// setGlobalAllocator changes the global allocator the way a change of global
// settings has to, without leaving the inherited one on the subnets.
func setGlobalAllocator(t *testing.T, allocator string) {
	t.Helper()

	config := runningConfig(t)
	delete(config, "hash")

	dhcp4, ok := config["Dhcp4"].(map[string]any)
	require.True(t, ok)
	subnets, ok := dhcp4["subnet4"].([]any)
	require.True(t, ok)

	for _, subnet := range subnets {
		settings, ok := subnet.(map[string]any)
		require.True(t, ok)

		if settings["allocator"] == dhcp4["allocator"] {
			delete(settings, "allocator")
		}
	}

	dhcp4["allocator"] = allocator

	mustSend(t, "config-set", config)
	mustSend(t, "config-write", nil)
}

func TestAccDHCP4SubnetFollowsTheGlobalAllocator(t *testing.T) {
	pools := `pools = [{ pool = "10.106.0.10-10.106.0.20" }]`
	expect := func(allocator, pools string) resource.TestCheckFunc {
		return checkSubnet(t, 106,
			`{"subnet": "10.106.0.0/24", "allocator": "`+allocator+`", "pools": [`+pools+`]}`)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 106),
		Steps: []resource.TestStep{
			{Config: subnetConfig(106, ""), Check: expect("iterative", "")},
			{
				PreConfig: func() {
					t.Cleanup(func() { setGlobalAllocator(t, "iterative") })
					setGlobalAllocator(t, "random")
				},
				Config:           subnetConfig(106, ""),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionNoop),
				Check:            expect("random", ""),
			},
			{
				Config: subnetConfig(106, pools),
				Check: resource.ComposeAggregateTestCheckFunc(
					expect("random", `"10.106.0.10-10.106.0.20"`),
					resource.TestCheckNoResourceAttr(subnetResourceName, "allocator"),
				),
			},
			{
				PreConfig: func() { setGlobalAllocator(t, "flq") },
				Config:    subnetConfig(106, pools),
				PlanOnly:  true,
			},
			// An allocator of its own, and back to the global one.
			{Config: subnetConfig(106, `allocator = "iterative"`), Check: expect("iterative", "")},
			{
				Config:           subnetConfig(106, ""),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate),
				Check:            expect("flq", ""),
			},
			// One equal to the global allocator stays in the state.
			{
				Config: subnetConfig(106, `allocator = "flq"`),
				Check:  resource.TestCheckResourceAttr(subnetResourceName, "allocator", "flq"),
			},
			{Config: subnetConfig(106, `allocator = "flq"`), PlanOnly: true},
		},
	})
}

func TestAccDHCP4SubnetImportExisting(t *testing.T) {
	cases := map[string]struct {
		existing, attributes string
	}{
		"with only a prefix": {`{"id": 107, "subnet": "10.107.0.0/24"}`, ""},
		"with every managed setting": {
			`{"id": 107, "subnet": "10.107.0.0/24", "interface": "eth0", "allocator": "random",
				"pools": [{"pool": "10.107.0.10 - 10.107.0.20"}, {"pool": "10.107.0.64-10.107.0.127"}]}`,
			`interface = "eth0"
			allocator = "random"
			pools = [{ pool = "10.107.0.64-10.107.0.127" }, { pool = "10.107.0.10 - 10.107.0.20" }]`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			config := subnetConfig(107, tc.attributes)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				CheckDestroy:             checkNoSubnets(t, 107),
				Steps: []resource.TestStep{
					{
						PreConfig:          func() { addSubnet(t, tc.existing) },
						Config:             config,
						ResourceName:       subnetResourceName,
						ImportState:        true,
						ImportStateId:      "107",
						ImportStatePersist: true,
					},
					{Config: config, PlanOnly: true},
				},
			})
		})
	}
}

// Kea reports the global allocator and one set on the subnet the same way.
func TestAccDHCP4SubnetImportWithTheGlobalAllocator(t *testing.T) {
	config := subnetConfig(107, `allocator = "iterative"`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 107),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					addSubnet(t, `{"id": 107, "subnet": "10.107.0.0/24", "allocator": "iterative"}`)
				},
				Config:             config,
				ResourceName:       subnetResourceName,
				ImportState:        true,
				ImportStateId:      "107",
				ImportStatePersist: true,
			},
			{Config: config, ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate)},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestAccDHCP4SubnetInvalidImportID(t *testing.T) {
	cases := map[string]string{
		"not a number": "lan",
		"zero":         "0",
		"too large":    "4294967295",
	}

	for name, id := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:        subnetConfig(108, ""),
					ResourceName:  subnetResourceName,
					ImportState:   true,
					ImportStateId: id,
					ExpectError:   errorText("Invalid import ID"),
				}},
			})
		})
	}
}

func TestAccDHCP4SubnetInvalidValues(t *testing.T) {
	cases := map[string]struct {
		attributes, message string
	}{
		"an unknown allocator": {`allocator = "fastest"`, "Invalid Attribute Value Match"},
		"an empty interface":   {`interface = ""`, "Invalid Attribute Value Length"},
		"a pool that is no range": {
			`pools = [{ pool = "10.108.0.1" }]`, "is not an IPv4 range",
		},
	}

	for name, id := range map[string]int{"subnet zero": 0, "subnet too large": 4294967295} {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      providerConfig + subnetBlock("test", id, "10.108.0.0/24", ""),
					PlanOnly:    true,
					ExpectError: errorText("Invalid Attribute Value"),
				}},
			})
		})
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      subnetConfig(108, tc.attributes),
					PlanOnly:    true,
					ExpectError: errorText(tc.message),
				}},
			})
		})
	}
}

func TestAccDHCP4SubnetRejected(t *testing.T) {
	var running, saved map[string]any

	remember := func(*terraform.State) error {
		running, saved = runningConfig(t), savedConfig(t)

		return nil
	}
	unchanged := func() {
		assert.Equal(t, running, runningConfig(t), "running configuration")
		assert.Equal(t, saved, savedConfig(t), "saved configuration")
	}

	reserved := `
resource "kea_dhcp4_reservation" "test" {
  subnet_id  = kea_dhcp4_subnet.test.subnet_id
  hw_address = "aa:bb:cc:01:09:01"
  ip_address = "10.109.0.10"
}
`
	valid := subnetConfig(109, "") + reserved
	changed := func(prefix, attributes string) string {
		return providerConfig + subnetBlock("test", 109, prefix, attributes) + reserved
	}
	another := func(id int, prefix, attributes string) string {
		return valid + subnetBlock("rejected", id, prefix, attributes)
	}
	outsidePool := `pools = [{ pool = "10.9.0.1-10.9.0.2" }]`

	steps := []struct {
		config   string
		expected *regexp.Regexp
	}{
		{another(110, "10.110.0.0/24", outsidePool), errorText("does not match the prefix of a subnet: 10.110.0.0/24")},
		{another(1, "10.110.0.0/24", ""), errorText("ID of the new IPv4 subnet '1' is already in use")},
		{another(110, "10.10.1.0/24", ""), errorText("subnet with the prefix of '10.10.1.0/24' already exists")},
		{changed("10.109.0.0/24", outsidePool), errorText("does not match the prefix of a subnet: 10.109.0.0/24")},
		// Terraform points at the line of the attribute at fault.
		{
			changed("10.10.1.0/24", ""),
			regexp.MustCompile(`(?s)subnet\s+=\s+"10\.10\.1\.0/24".*reservations\s+outside\s+10\.10\.1\.0/24:\s+10\.109\.0\.10`),
		},
		{changed("10.109.0.0/24", `interface = "missing0"`), errorText("interface name missing0")},
	}

	testSteps := make([]resource.TestStep, 0, len(steps)+2)

	testSteps = append(testSteps, resource.TestStep{Config: valid, Check: remember})
	for _, step := range steps {
		testSteps = append(testSteps, resource.TestStep{
			PreConfig: unchanged, Config: step.config, ExpectError: step.expected,
		})
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 109, 110),
		Steps:                    append(testSteps, resource.TestStep{PreConfig: unchanged, Config: valid, PlanOnly: true}),
	})
}

func TestAccDHCP4SubnetChangedOutside(t *testing.T) {
	config := subnetConfig(111, `allocator = "random"
		pools = [{ pool = "10.111.0.10-10.111.0.20" }]`)
	managed := `{"id": 111, "subnet": "10.111.0.0/24", "allocator": "random",
		"pools": [{"pool": "10.111.0.10-10.111.0.20"}]}`
	check := checkSubnet(t, 111, `{"subnet": "10.111.0.0/24", "allocator": "random",
		"pools": ["10.111.0.10-10.111.0.20"]}`)

	planned := func(preConfig func()) resource.TestStep {
		return resource.TestStep{PreConfig: preConfig, Config: config, PlanOnly: true, ExpectNonEmptyPlan: true}
	}
	applied := func(action plancheck.ResourceActionType) resource.TestStep {
		return resource.TestStep{Config: config, ConfigPlanChecks: expectSubnetAction(action), Check: check}
	}
	outside := map[string]string{
		"prefix": `{"id": 111, "subnet": "10.111.0.0/23", "allocator": "random",
			"pools": [{"pool": "10.111.0.10-10.111.0.20"}]}`,
		"interface": `{"id": 111, "subnet": "10.111.0.0/24", "allocator": "random", "interface": "eth0",
			"pools": [{"pool": "10.111.0.10-10.111.0.20"}]}`,
		"allocator": `{"id": 111, "subnet": "10.111.0.0/24",
			"pools": [{"pool": "10.111.0.10-10.111.0.20"}]}`,
		"pools": `{"id": 111, "subnet": "10.111.0.0/24", "allocator": "random"}`,
	}

	steps := make([]resource.TestStep, 0, 12)

	steps = append(steps, resource.TestStep{Config: config})
	for _, name := range []string{"prefix", "interface", "allocator", "pools"} {
		steps = append(steps,
			planned(func() { updateSubnet(t, outside[name]) }),
			applied(plancheck.ResourceActionUpdate),
		)
	}

	steps = append(steps,
		planned(func() { mustSend(t, "subnet4-del", map[string]any{"id": 111}) }),
		applied(plancheck.ResourceActionCreate),
		// A change that leaves the managed settings alone plans nothing.
		resource.TestStep{
			PreConfig: func() { updateSubnet(t, managed[:len(managed)-1]+`, "next-server": "10.111.0.2"}`) },
			Config:    config,
			PlanOnly:  true,
		},
	)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 111),
		Steps:                    steps,
	})
}

func TestAccDHCP4SubnetSurvivesRestart(t *testing.T) {
	config := subnetConfig(112, `pools = [{ pool = "10.112.0.10 - 10.112.0.20" }]`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 112),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() { restartKea(t) },
				Config:    config,
				PlanOnly:  true,
			},
		},
	})
}

func TestAccDHCP4SubnetConfigWriteFails(t *testing.T) {
	var repair func()

	breakWrites := func() { repair = breakConfigWrite(t) }
	repairWrites := func() { repair() }
	notSaved := errorText("Unable to open file " + keaConfigFile + " for writing")
	created := subnetConfig(113, "")
	updated := subnetConfig(113, `pools = [{ pool = "10.113.0.10-10.113.0.20" }]`)
	check := checkSubnet(t, 113, `{"subnet": "10.113.0.0/24", "allocator": "iterative",
		"pools": ["10.113.0.10-10.113.0.20"]}`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 113),
		Steps: []resource.TestStep{
			{PreConfig: breakWrites, Config: created, ExpectError: notSaved},
			{PreConfig: repairWrites, Config: created},
			{PreConfig: breakWrites, Config: updated, ExpectError: notSaved},
			{
				PreConfig:        repairWrites,
				Config:           updated,
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate),
				Check:            check,
			},
			{PreConfig: breakWrites, Config: updated, Destroy: true, ExpectError: notSaved},
			{PreConfig: repairWrites, Config: updated, Destroy: true, Check: checkNoSubnets(t, 113)},
		},
	})
}

func TestAccDHCP4SubnetWithoutTheHookLibrary(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: providerBlock(`dhcp4 { address = "`+keaNoHooksAddress+`" }`) +
				subnetBlock("test", 114, "10.114.0.0/24", ""),
			ExpectError: errorText("libdhcp_subnet_cmds.so"),
		}},
	})
}
