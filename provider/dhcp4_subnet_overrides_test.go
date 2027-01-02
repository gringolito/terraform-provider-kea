package provider_test

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests don't run in parallel, for the reasons the subnet tests don't. Their IDs start at 131.

var lifetimeKeys = []string{"valid-lifetime", "min-valid-lifetime", "max-valid-lifetime"}

// checkOverrides compares the lifetimes and DDNS settings that both the running
// and the saved configuration hold with expected, written as JSON.
func checkOverrides(t *testing.T, id int, expected string) func(*terraform.State) error {
	return func(*terraform.State) error {
		t.Helper()

		for name, config := range map[string]map[string]any{"running": runningConfig(t), "saved": savedConfig(t)} {
			found := findSubnet(t, config, id)
			require.NotNil(t, found, "%s configuration has no subnet %d", name, id)

			maps.DeleteFunc(found, func(key string, _ any) bool {
				return !strings.HasPrefix(key, "ddns-") && !strings.HasSuffix(key, "valid-lifetime")
			})

			encoded, err := json.Marshal(found)
			require.NoError(t, err)
			assert.JSONEq(t, expected, string(encoded), "subnet %d, %s configuration", id, name)
		}

		return nil
	}
}

const (
	inheritedLifetimes = `{"valid-lifetime": 3600, "min-valid-lifetime": 3600, "max-valid-lifetime": 3600}`

	everyOverrideAttribute = `
		valid_lifetime                = 600
		min_valid_lifetime            = 300
		max_valid_lifetime            = 900
		ddns_send_updates             = false
		ddns_override_no_update       = true
		ddns_override_client_update   = true
		ddns_replace_client_name      = "always"
		ddns_generated_prefix         = "guest"
		ddns_qualifying_suffix        = "guest.example.org."
		ddns_update_on_renew          = true
		ddns_conflict_resolution_mode = "no-check-with-dhcid"
		ddns_ttl_percent              = 1
		ddns_ttl_min                  = 30
		ddns_ttl_max                  = 90`

	everyOverrideSetting = `{"valid-lifetime": 600, "min-valid-lifetime": 300, "max-valid-lifetime": 900,
		"ddns-send-updates": false, "ddns-override-no-update": true, "ddns-override-client-update": true,
		"ddns-replace-client-name": "always", "ddns-generated-prefix": "guest",
		"ddns-qualifying-suffix": "guest.example.org.", "ddns-update-on-renew": true,
		"ddns-conflict-resolution-mode": "no-check-with-dhcid", "ddns-ttl-percent": 1.0, "ddns-ttl-min": 30,
		"ddns-ttl-max": 90}`
)

func TestAccDHCP4SubnetOverrides(t *testing.T) {
	changed := `
		valid_lifetime                = 1200
		min_valid_lifetime            = 1000
		max_valid_lifetime            = 1400
		ddns_send_updates             = true
		ddns_override_no_update       = false
		ddns_override_client_update   = false
		ddns_replace_client_name      = "when-present"
		ddns_generated_prefix         = ""
		ddns_qualifying_suffix        = ""
		ddns_update_on_renew          = false
		ddns_conflict_resolution_mode = "check-exists-with-dhcid"
		ddns_ttl                      = 60`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 131),
		Steps: []resource.TestStep{
			{Config: subnetConfig(131, ""), Check: checkOverrides(t, 131, inheritedLifetimes)},
			{
				Config:           subnetConfig(131, everyOverrideAttribute),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate),
				Check:            checkOverrides(t, 131, everyOverrideSetting),
			},
			{ResourceName: subnetResourceName, ImportState: true, ImportStateVerify: true},
			{PreConfig: func() { restartKea(t) }, Config: subnetConfig(131, everyOverrideAttribute), PlanOnly: true},
			{
				Config:           subnetConfig(131, changed),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate),
				Check: checkOverrides(t, 131, `{"valid-lifetime": 1200, "min-valid-lifetime": 1000,
					"max-valid-lifetime": 1400, "ddns-send-updates": true, "ddns-override-no-update": false,
					"ddns-override-client-update": false, "ddns-replace-client-name": "when-present",
					"ddns-generated-prefix": "", "ddns-qualifying-suffix": "", "ddns-update-on-renew": false,
					"ddns-conflict-resolution-mode": "check-exists-with-dhcid", "ddns-ttl": 60}`),
			},
			{
				Config:           subnetConfig(131, ""),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkOverrides(t, 131, inheritedLifetimes),
					resource.TestCheckNoResourceAttr(subnetResourceName, "valid_lifetime"),
					resource.TestCheckNoResourceAttr(subnetResourceName, "ddns_send_updates"),
				),
			},
		},
	})
}

// A new subnet with settings, whose bounds Kea takes from its valid lifetime.
func TestAccDHCP4SubnetWithOnlyAValidLifetime(t *testing.T) {
	expect := func(seconds string) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			checkOverrides(t, 132, `{"valid-lifetime": `+seconds+`, "min-valid-lifetime": `+seconds+`,
				"max-valid-lifetime": `+seconds+`}`),
			resource.TestCheckResourceAttr(subnetResourceName, "valid_lifetime", seconds),
			resource.TestCheckNoResourceAttr(subnetResourceName, "min_valid_lifetime"),
			resource.TestCheckNoResourceAttr(subnetResourceName, "max_valid_lifetime"),
		)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 132),
		Steps: []resource.TestStep{
			{Config: subnetConfig(132, `valid_lifetime = 600`), Check: expect("600")},
			{ResourceName: subnetResourceName, ImportState: true, ImportStateVerify: true},
			{Config: subnetConfig(132, `valid_lifetime = 700`), Check: expect("700")},
			// One equal to the inherited one stays in the state.
			{Config: subnetConfig(132, `valid_lifetime = 3600`), Check: expect("3600")},
			{Config: subnetConfig(132, `valid_lifetime = 3600`), PlanOnly: true},
		},
	})
}

// Kea reports a bound the subnet doesn't set the same way as one equal to the global.
func TestAccDHCP4SubnetBoundEqualToTheInheritedOne(t *testing.T) {
	for _, bound := range []string{"min_valid_lifetime", "max_valid_lifetime"} {
		t.Run(bound, func(t *testing.T) {
			config := subnetConfig(139, bound+" = 3600")

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				CheckDestroy:             checkNoSubnets(t, 139),
				Steps: []resource.TestStep{
					{Config: config, Check: resource.TestCheckResourceAttr(subnetResourceName, bound, "3600")},
					{Config: config, PlanOnly: true},
				},
			})
		})
	}
}

// setGlobals changes the global lifetime and suffix the way a change of global
// settings has to, without leaving the inherited lifetimes on the subnets.
func setGlobals(t *testing.T, lifetime int, suffix string) {
	t.Helper()

	config := runningConfig(t)
	delete(config, "hash")

	dhcp4, ok := config["Dhcp4"].(map[string]any)
	require.True(t, ok)
	subnets, ok := dhcp4["subnet4"].([]any)
	require.True(t, ok)

	inherited := func(subnet map[string]any) bool {
		for _, key := range lifetimeKeys {
			if subnet[key] != dhcp4["valid-lifetime"] {
				return false
			}
		}

		return true
	}

	for _, subnet := range subnets {
		settings, ok := subnet.(map[string]any)
		require.True(t, ok)

		if inherited(settings) {
			for _, key := range lifetimeKeys {
				delete(settings, key)
			}
		}
	}

	dhcp4["valid-lifetime"] = lifetime
	dhcp4["ddns-qualifying-suffix"] = suffix

	mustSend(t, "config-set", config)
	mustSend(t, "config-write", nil)
}

func TestAccDHCP4SubnetFollowsTheGlobalOverrides(t *testing.T) {
	pools := `pools = [{ pool = "10.133.0.10-10.133.0.20" }]`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 133),
		Steps: []resource.TestStep{
			{Config: subnetConfig(133, "")},
			{
				PreConfig: func() {
					t.Cleanup(func() { setGlobals(t, 3600, "") })
					setGlobals(t, 7200, "global.example.org.")
				},
				Config:           subnetConfig(133, ""),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionNoop),
			},
			{
				Config: subnetConfig(133, pools),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkOverrides(t, 133, `{"valid-lifetime": 7200, "min-valid-lifetime": 7200,
						"max-valid-lifetime": 7200}`),
					resource.TestCheckNoResourceAttr(subnetResourceName, "valid_lifetime"),
					resource.TestCheckNoResourceAttr(subnetResourceName, "ddns_qualifying_suffix"),
				),
			},
		},
	})
}

func TestAccDHCP4SubnetImportOverrides(t *testing.T) {
	cases := map[string]struct {
		settings, attributes string
	}{
		"every setting":         {strings.Trim(everyOverrideSetting, "{}"), everyOverrideAttribute},
		"only a valid lifetime": {`"valid-lifetime": 600`, `valid_lifetime = 600`},
		// Kea reports a DDNS setting only when the subnet sets it.
		"DDNS settings equal to the global ones": {
			`"ddns-send-updates": true, "ddns-qualifying-suffix": ""`,
			`ddns_send_updates = true
			ddns_qualifying_suffix = ""`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			config := subnetConfig(134, tc.attributes)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				CheckDestroy:             checkNoSubnets(t, 134),
				Steps: []resource.TestStep{
					{
						PreConfig: func() {
							addSubnet(t, `{"id": 134, "subnet": "10.134.0.0/24", `+tc.settings+`}`)
						},
						Config:             config,
						ResourceName:       subnetResourceName,
						ImportState:        true,
						ImportStateId:      "134",
						ImportStatePersist: true,
					},
					{Config: config, PlanOnly: true},
				},
			})
		})
	}
}

// Kea reports the global lifetime and one set on the subnet the same way.
func TestAccDHCP4SubnetImportWithTheGlobalLifetime(t *testing.T) {
	config := subnetConfig(134, `valid_lifetime = 3600`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 134),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					addSubnet(t, `{"id": 134, "subnet": "10.134.0.0/24", "valid-lifetime": 3600}`)
				},
				Config:             config,
				ResourceName:       subnetResourceName,
				ImportState:        true,
				ImportStateId:      "134",
				ImportStatePersist: true,
			},
			{Config: config, ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate)},
			{Config: config, PlanOnly: true},
		},
	})
}

func TestAccDHCP4SubnetRejectedOverrides(t *testing.T) {
	var running, saved map[string]any

	remember := func(*terraform.State) error {
		running, saved = runningConfig(t), savedConfig(t)

		return nil
	}
	unchanged := func() {
		assert.Equal(t, running, runningConfig(t), "running configuration")
		assert.Equal(t, saved, savedConfig(t), "saved configuration")
	}

	valid := subnetConfig(135, "")
	another := func(attributes string) string {
		return valid + subnetBlock("rejected", 136, "10.136.0.0/24", attributes)
	}
	cases := []struct {
		attributes, message string
	}{
		{`max_valid_lifetime = 100`, "is not less than max-valid-lifetime (100)"},
		{`min_valid_lifetime = 7200`, "the value of min-valid-lifetime (7200) is not less than"},
	}

	steps := []resource.TestStep{{Config: valid, Check: remember}}

	for _, tc := range cases {
		for _, config := range []string{another(tc.attributes), subnetConfig(135, tc.attributes)} {
			steps = append(steps, resource.TestStep{
				PreConfig: unchanged, Config: config, ExpectError: errorText(tc.message),
			})
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 135, 136),
		Steps:                    append(steps, resource.TestStep{PreConfig: unchanged, Config: valid, PlanOnly: true}),
	})
}

func TestAccDHCP4SubnetInvalidOverrides(t *testing.T) {
	cases := map[string]struct {
		attributes, message string
	}{
		"a negative lifetime":  {`valid_lifetime = -1`, "Invalid Attribute Value"},
		"a lifetime too large": {`max_valid_lifetime = 4294967296`, "Invalid Attribute Value"},
		"a TTL too large":      {`ddns_ttl = 4294967296`, "Invalid Attribute Value"},
		"an unknown way to replace names": {
			`ddns_replace_client_name = "sometimes"`, "Invalid Attribute Value Match",
		},
		"an unknown conflict resolution": {
			`ddns_conflict_resolution_mode = "none"`, "Invalid Attribute Value Match",
		},
		"a negative TTL share":     {`ddns_ttl_percent = -0.5`, "Invalid Attribute Value"},
		"a TTL share Kea rounds":   {`ddns_ttl_percent = 0.1234567`, "at most six significant digits"},
		"a TTL and a share of one": {"ddns_ttl = 60\n ddns_ttl_percent = 0.5", "Invalid Attribute Combination"},
		"a TTL and its minimum":    {"ddns_ttl = 60\n ddns_ttl_min = 30", "Invalid Attribute Combination"},
		"a TTL and its maximum":    {"ddns_ttl = 60\n ddns_ttl_max = 90", "Invalid Attribute Combination"},
		"a minimum above the lifetime": {
			"valid_lifetime = 600\n min_valid_lifetime = 700",
			"min_valid_lifetime must not be greater than valid_lifetime",
		},
		"a lifetime above the maximum": {
			"valid_lifetime = 600\n max_valid_lifetime = 500",
			"valid_lifetime must not be greater than max_valid_lifetime",
		},
		"a minimum above the maximum": {
			"min_valid_lifetime = 700\n max_valid_lifetime = 500",
			"min_valid_lifetime must not be greater than max_valid_lifetime",
		},
		"a minimum TTL above the maximum": {
			"ddns_ttl_min = 900\n ddns_ttl_max = 100", "ddns_ttl_min must not be greater than ddns_ttl_max",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      subnetConfig(136, tc.attributes),
					PlanOnly:    true,
					ExpectError: errorText(tc.message),
				}},
			})
		})
	}
}

// A value the server accepts plans without an error.
func TestAccDHCP4SubnetAcceptedOverrides(t *testing.T) {
	cases := []string{
		`valid_lifetime = 4294967295`,
		`ddns_ttl_percent = 0.123456`,
		`ddns_ttl_percent = 1.5`,
		"min_valid_lifetime = 600\n valid_lifetime = 600\n max_valid_lifetime = 600",
		"ddns_ttl_min = 60\n ddns_ttl_max = 60",
		`ddns_replace_client_name = "never"`,
		`ddns_replace_client_name = "always"`,
		`ddns_replace_client_name = "when-present"`,
		`ddns_replace_client_name = "when-not-present"`,
		`ddns_conflict_resolution_mode = "check-with-dhcid"`,
		`ddns_conflict_resolution_mode = "no-check-with-dhcid"`,
		`ddns_conflict_resolution_mode = "check-exists-with-dhcid"`,
		`ddns_conflict_resolution_mode = "no-check-without-dhcid"`,
	}

	for _, attributes := range cases {
		t.Run(attributes, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: subnetConfig(136, attributes), PlanOnly: true, ExpectNonEmptyPlan: true},
				},
			})
		})
	}
}

// addSharedNetwork adds a network with lifetimes of its own, holding subnet 138.
// No resource can create one.
func addSharedNetwork(t *testing.T) {
	t.Helper()

	setSharedNetworks(t, json.RawMessage(`{"name": "test", "valid-lifetime": 3600,
		"min-valid-lifetime": 300, "max-valid-lifetime": 86400,
		"subnet4": [{"id": 138, "subnet": "10.138.0.0/24", "valid-lifetime": 1800}]}`))
}

func setSharedNetworks(t *testing.T, networks ...any) {
	t.Helper()

	config := runningConfig(t)
	delete(config, "hash")

	dhcp4, ok := config["Dhcp4"].(map[string]any)
	require.True(t, ok)

	dhcp4["shared-networks"] = append([]any{}, networks...)

	mustSend(t, "config-set", config)
	mustSend(t, "config-write", nil)
}

func TestAccDHCP4SubnetKeepsTheLifetimesOfItsSharedNetwork(t *testing.T) {
	config := func(attributes string) string {
		return subnetConfig(138, "valid_lifetime = 1800\n"+attributes)
	}
	pools := `pools = [{ pool = "10.138.0.10-10.138.0.20" }]`
	members := func(config map[string]any) []map[string]any {
		var decoded struct {
			Dhcp4 struct {
				Networks []struct {
					Subnets []map[string]any `json:"subnet4"`
				} `json:"shared-networks"`
			}
		}

		encoded, err := json.Marshal(config)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(encoded, &decoded))
		require.Len(t, decoded.Dhcp4.Networks, 1)

		return decoded.Dhcp4.Networks[0].Subnets
	}
	lifetimes := func(*terraform.State) error {
		for name, config := range map[string]map[string]any{"running": runningConfig(t), "saved": savedConfig(t)} {
			found := members(config)
			require.Len(t, found, 1, "%s configuration", name)

			for key, expected := range map[string]float64{
				"valid-lifetime": 1800, "min-valid-lifetime": 300, "max-valid-lifetime": 86400,
			} {
				assert.InDelta(t, expected, found[0][key], 0, "%s, %s configuration", key, name)
			}
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			assert.Empty(t, members(runningConfig(t)), "running configuration")
			assert.Empty(t, members(savedConfig(t)), "saved configuration")

			return nil
		},
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					t.Cleanup(func() { setSharedNetworks(t) })
					addSharedNetwork(t)
				},
				Config:             config(""),
				ResourceName:       subnetResourceName,
				ImportState:        true,
				ImportStateId:      "138",
				ImportStatePersist: true,
			},
			{Config: config(""), PlanOnly: true},
			{Config: config(pools), Check: lifetimes},
			{Config: config(pools), PlanOnly: true},
		},
	})
}

// outsideSubnet is subnet 137 with settings, changed by what changes holds. A nil
// value removes a setting.
func outsideSubnet(t *testing.T, settings string, changes map[string]any) string {
	t.Helper()

	var subnet map[string]any

	require.NoError(t, json.Unmarshal([]byte(settings), &subnet))
	subnet["id"], subnet["subnet"] = 137, "10.137.0.0/24"

	maps.Copy(subnet, changes)
	maps.DeleteFunc(subnet, func(_ string, value any) bool { return value == nil })

	encoded, err := json.Marshal(subnet)
	require.NoError(t, err)

	// Kea refuses a share of the TTL without a decimal point, which Marshal drops.
	return strings.Replace(string(encoded), `"ddns-ttl-percent":1,`, `"ddns-ttl-percent":1.0,`, 1)
}

func TestAccDHCP4SubnetOverridesChangedOutside(t *testing.T) {
	config := subnetConfig(137, everyOverrideAttribute)
	check := checkOverrides(t, 137, everyOverrideSetting)
	changes := []map[string]any{
		{"valid-lifetime": 800},
		{"min-valid-lifetime": 400},
		{"max-valid-lifetime": 1000},
		{"ddns-send-updates": true},
		{"ddns-override-no-update": false},
		{"ddns-override-client-update": nil},
		{"ddns-replace-client-name": "never"},
		{"ddns-generated-prefix": "other"},
		{"ddns-qualifying-suffix": nil},
		{"ddns-update-on-renew": false},
		{"ddns-conflict-resolution-mode": "check-with-dhcid"},
		{"ddns-ttl-percent": 0.5},
		{"ddns-ttl-min": 40},
		{"ddns-ttl-max": nil},
	}

	settings := []string{`"valid-lifetime": 600`, `"max-valid-lifetime": 7200`, `"ddns-ttl": 60`}
	steps := make([]resource.TestStep, 0, 2+2*(len(changes)+len(settings)))
	steps = append(steps, resource.TestStep{Config: config})

	for _, change := range changes {
		steps = append(steps,
			resource.TestStep{
				PreConfig:          func() { updateSubnet(t, outsideSubnet(t, everyOverrideSetting, change)) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			resource.TestStep{
				Config:           config,
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate),
				Check:            check,
			},
		)
	}

	// Settings the configuration leaves to be inherited.
	steps = append(steps, resource.TestStep{Config: subnetConfig(137, "")})
	for _, setting := range settings {
		steps = append(steps,
			resource.TestStep{
				PreConfig: func() {
					updateSubnet(t, `{"id": 137, "subnet": "10.137.0.0/24", `+setting+`}`)
				},
				Config:             subnetConfig(137, ""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			resource.TestStep{
				Config: subnetConfig(137, ""),
				Check:  checkOverrides(t, 137, inheritedLifetimes),
			},
		)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 137),
		Steps:                    steps,
	})
}
