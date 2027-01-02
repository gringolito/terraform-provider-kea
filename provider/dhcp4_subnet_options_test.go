package provider_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Like the other subnet tests, these don't run in parallel. Their IDs start at 120.

func checkOptions(t *testing.T, id int, expected string) func(*terraform.State) error {
	return func(*terraform.State) error {
		t.Helper()

		var want []any

		require.NoError(t, json.Unmarshal([]byte(expected), &want))

		for name, config := range map[string]map[string]any{"running": runningConfig(t), "saved": savedConfig(t)} {
			found := findSubnet(t, config, id)
			require.NotNil(t, found, "%s configuration has no subnet %d", name, id)
			assert.ElementsMatch(t, want, found["option-data"], "subnet %d, %s configuration", id, name)
		}

		return nil
	}
}

// reported is an option as config-get writes it, with the defaults Kea fills in.
func reported(code int, name, space, data string, csvFormat, alwaysSend bool) string {
	named := ""
	if name != "" {
		named = fmt.Sprintf(`"name": %q,`, name)
	}

	return fmt.Sprintf(`{%s "code": %d, "space": %q, "data": %q, "csv-format": %t, "always-send": %t,
		"never-send": false}`, named, code, space, data, csvFormat, alwaysSend)
}

func TestAccDHCP4SubnetOptions(t *testing.T) {
	every := `options = [
		{ name = "routers", data = "10.120.0.1" },
		{ name = "domain-name-servers", data = "10.120.0.2, 10.120.0.3", always_send = true },
		{ code = 222, data = "0a:0b" },
		{ code = 223, data = "'hi'" },
		{ name = "tftp-servers", space = "vendor-4491", data = "10.120.0.4" },
		{ code = 1, space = "local", data = "ab" },
		{ name = "log-servers", never_send = true },
		{ code = 15, data = "example.org", space = "dhcp4", csv_format = true, always_send = false },
		{ name = "time-servers", code = 4, data = "0a780005", csv_format = false },
		{ code = 0, space = "local", data = "01" },
		{ code = 255, space = "local", data = "02" },
		{ name = "ntp-servers", csv_format = true },
	]`
	stored := []string{
		reported(3, "routers", "dhcp4", "10.120.0.1", true, false),
		reported(6, "domain-name-servers", "dhcp4", "10.120.0.2, 10.120.0.3", true, true),
		reported(222, "", "dhcp4", "0A0B", false, false),
		reported(223, "", "dhcp4", "6869", false, false),
		reported(2, "tftp-servers", "vendor-4491", "10.120.0.4", true, false),
		reported(1, "", "local", "AB", false, false),
		// Kea reports no data or format for an option that has neither and is never sent.
		`{"name": "log-servers", "code": 7, "space": "dhcp4", "always-send": false, "never-send": true}`,
		reported(15, "domain-name", "dhcp4", "example.org", true, false),
		reported(4, "time-servers", "dhcp4", "0A780005", false, false),
		reported(0, "", "local", "01", false, false),
		reported(255, "", "local", "02", false, false),
		reported(42, "ntp-servers", "dhcp4", "", false, false),
	}

	all := "[" + strings.Join(stored, ",") + "]"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 120),
		Steps: []resource.TestStep{
			{Config: subnetConfig(120, ""), Check: checkOptions(t, 120, `[]`)},
			{
				Config:           subnetConfig(120, every),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkOptions(t, 120, all),
					resource.TestCheckResourceAttr(subnetResourceName, "options.#", "12"),
					// The state keeps what the configuration writes.
					resource.TestCheckTypeSetElemNestedAttrs(subnetResourceName, "options.*",
						map[string]string{"code": "222", "data": "0a:0b"}),
				),
			},
			{Config: subnetConfig(120, every), PlanOnly: true},
			// The order makes no difference.
			{
				Config: subnetConfig(120, `options = [
					{ name = "time-servers", code = 4, data = "0a780005", csv_format = false },
					{ code = 15, data = "example.org", space = "dhcp4", csv_format = true, always_send = false },
					{ name = "log-servers", never_send = true },
					{ code = 1, space = "local", data = "ab" },
					{ name = "tftp-servers", space = "vendor-4491", data = "10.120.0.4" },
					{ code = 223, data = "'hi'" },
					{ code = 222, data = "0a:0b" },
					{ name = "domain-name-servers", data = "10.120.0.2, 10.120.0.3", always_send = true },
					{ name = "routers", data = "10.120.0.1" },
					{ code = 0, space = "local", data = "01" },
					{ code = 255, space = "local", data = "02" },
					{ name = "ntp-servers", csv_format = true },
				]`),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionNoop),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckTypeSetElemNestedAttrs(subnetResourceName, "options.*",
						map[string]string{"code": "222", "data": "0a:0b"}),
					resource.TestCheckTypeSetElemNestedAttrs(subnetResourceName, "options.*",
						map[string]string{"code": "1", "space": "local", "data": "ab"}),
				),
			},
			{
				Config: subnetConfig(120, `options = [
					{ name = "routers", data = "10.120.0.9" },
					{ name = "domain-name", data = "example.net" },
				]`),
				Check: checkOptions(t, 120, "["+reported(3, "routers", "dhcp4", "10.120.0.9", true, false)+","+
					reported(15, "domain-name", "dhcp4", "example.net", true, false)+"]"),
			},
			{
				Config: subnetConfig(120, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkOptions(t, 120, `[]`),
					resource.TestCheckResourceAttr(subnetResourceName, "options.#", "0"),
				),
			},
			{
				Taint:  []string{subnetResourceName},
				Config: subnetConfig(120, every),
				Check:  checkOptions(t, 120, all),
			},
		},
	})
}

func TestAccDHCP4SubnetOptionsImport(t *testing.T) {
	config := subnetConfig(121, `options = [
		{ name = "routers", data = "10.121.0.1" },
		{ code = 222, data = "0A0B" },
		{ name = "tftp-servers", space = "vendor-4491", data = "10.121.0.4", always_send = true },
		{ name = "log-servers" },
		{ name = "time-servers", data = "0A790005", csv_format = false, never_send = true },
	]`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 121),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					addSubnet(t, `{"id": 121, "subnet": "10.121.0.0/24", "option-data": [
						{"code": 3, "data": "10.121.0.1"},
						{"code": 222, "data": "0a0b"},
						{"code": 2, "space": "vendor-4491", "data": "10.121.0.4", "always-send": true},
						{"name": "log-servers"},
						{"code": 4, "data": "0a790005", "csv-format": false, "never-send": true}]}`)
				},
				Config:             config,
				ResourceName:       subnetResourceName,
				ImportState:        true,
				ImportStateId:      "121",
				ImportStatePersist: true,
			},
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckTypeSetElemNestedAttrs(subnetResourceName, "options.*",
						map[string]string{"code": "222", "data": "0A0B"}),
					resource.TestCheckTypeSetElemNestedAttrs(subnetResourceName, "options.*",
						map[string]string{"name": "tftp-servers", "space": "vendor-4491", "always_send": "true"}),
					resource.TestCheckTypeSetElemNestedAttrs(subnetResourceName, "options.*",
						map[string]string{"name": "time-servers", "never_send": "true"}),
				),
			},
			// What the server has, written another way.
			{
				Config: subnetConfig(121, `options = [
					{ code = 3, space = "dhcp4", data = "10.121.0.1", always_send = false, never_send = false },
					{ code = 222, data = "0a:0b", csv_format = false },
					{ code = 2, space = "vendor-4491", data = "10.121.0.4", always_send = true },
					{ name = "log-servers", code = 7 },
					{ code = 4, data = "0x0a790005", csv_format = false, never_send = true },
				]`),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionNoop),
			},
			{
				ResourceName:      subnetResourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccDHCP4SubnetOptionsChangedOutside(t *testing.T) {
	config := subnetConfig(122, `options = [
		{ name = "routers", data = "10.122.0.1", always_send = false, never_send = false },
		{ code = 222, data = "0a:0b" },
		{ name = "domain-name", data = "6162" },
	]`)
	domain := `{"name": "domain-name", "data": "6162"}`
	routers := `{"name": "routers", "data": "10.122.0.1"}`
	unnamed := `{"code": 222, "data": "0A0B"}`
	outside := func(options ...string) func() {
		return func() {
			updateSubnet(t, `{"id": 122, "subnet": "10.122.0.0/24", "option-data": [`+
				strings.Join(append(options, domain), ",")+`]}`)
		}
	}
	check := checkOptions(t, 122, "["+reported(3, "routers", "dhcp4", "10.122.0.1", true, false)+","+
		reported(222, "", "dhcp4", "0A0B", false, false)+","+
		reported(15, "domain-name", "dhcp4", "6162", true, false)+"]")

	cases := [][]string{
		{`{"name": "routers", "data": "10.122.0.2"}`, unnamed},
		{`{"name": "routers", "data": "10.122.0.1", "always-send": true}`, unnamed},
		{`{"name": "routers", "data": "10.122.0.1", "never-send": true}`, unnamed},
		{`{"name": "routers", "data": "0a7a0001", "csv-format": false}`, unnamed},
		{routers, `{"code": 222, "data": "0A0C"}`},
		{routers, unnamed, `{"name": "log-servers", "data": "10.122.0.9"}`},
		{},
	}

	// The same data, read in another format, is another value.
	reformatted := func() {
		updateSubnet(t, `{"id": 122, "subnet": "10.122.0.0/24", "option-data": [`+routers+`, `+unnamed+`,
			{"name": "domain-name", "data": "6162", "csv-format": false}]}`)
	}

	steps := make([]resource.TestStep, 0, 2*len(cases)+3)
	steps = append(steps, resource.TestStep{Config: config})

	for _, options := range cases {
		steps = append(steps,
			resource.TestStep{PreConfig: outside(options...), Config: config, PlanOnly: true, ExpectNonEmptyPlan: true},
			resource.TestStep{
				Config:           config,
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate),
				Check:            check,
			},
		)
	}

	steps = append(steps,
		resource.TestStep{PreConfig: reformatted, Config: config, PlanOnly: true, ExpectNonEmptyPlan: true},
		resource.TestStep{Config: config, Check: check},
	)

	// Two that differ only in what isn't managed would be one in the state.
	twice := outside(unnamed, `{"name": "routers", "data": "10.122.0.1", "client-classes": ["ALL"]}`,
		`{"name": "routers", "data": "10.122.0.1", "client-classes": ["KNOWN"]}`)
	// The state tells them apart by the flags the configuration spells out, and the update is refused.
	steps = append(steps,
		resource.TestStep{
			PreConfig: twice, Config: config,
			ExpectError: errorText("which of the options routers keeps"),
		},
		resource.TestStep{PreConfig: outside(routers, unnamed), Config: config},
	)

	// Without the flags spelled out, the two look the same in the state too.
	bare := subnetConfig(122, `options = [
		{ name = "routers", data = "10.122.0.1" },
		{ code = 222, data = "0a:0b" },
		{ name = "domain-name", data = "6162" },
	]`)
	steps = append(steps,
		resource.TestStep{Config: subnetConfig(122, "")},
		resource.TestStep{Config: bare},
		resource.TestStep{
			PreConfig: twice, Config: bare, PlanOnly: true,
			ExpectError: errorText("Options can't be told apart"),
		},
		resource.TestStep{PreConfig: outside(routers, unnamed), Config: bare, PlanOnly: true},
	)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 122),
		Steps:                    steps,
	})
}

func TestAccDHCP4SubnetOptionsKeepOtherSettings(t *testing.T) {
	// A global option, which subnet commands can't set.
	setGlobalOptions := func(options []any) {
		config := runningConfig(t)
		delete(config, "hash")

		dhcp4, ok := config["Dhcp4"].(map[string]any)
		require.True(t, ok)

		dhcp4["option-data"] = options

		mustSend(t, "config-set", config)
		mustSend(t, "config-write", nil)
	}

	var before map[string]any

	// The global options, and those of the pool and the reservation.
	others := func(config map[string]any) map[string]any {
		dhcp4, ok := config["Dhcp4"].(map[string]any)
		require.True(t, ok)

		subnet := findSubnet(t, config, 123)
		require.NotNil(t, subnet)

		return map[string]any{
			"global": dhcp4["option-data"], "pools": subnet["pools"], "reservations": subnet["reservations"],
		}
	}
	unchanged := func(*terraform.State) error {
		assert.Equal(t, before, others(runningConfig(t)), "running configuration")
		assert.Equal(t, before, others(savedConfig(t)), "saved configuration")

		return nil
	}
	// The settings of an option that the resource doesn't manage.
	withContext := func(data string) string {
		return fmt.Sprintf(`[{"name": "routers", "code": 3, "space": "dhcp4", "data": %q, "csv-format": true,
			"always-send": false, "never-send": false, "user-context": {"owner": "ops"},
			"client-classes": ["ALL"]}]`, data)
	}

	pools := `pools = [{ pool = "10.123.0.10-10.123.0.20" }]
		`
	config := func(data string) string {
		return subnetConfig(123, pools+`options = [{ name = "routers", data = "`+data+`" }]`)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 123),
		Steps: []resource.TestStep{
			{Config: subnetConfig(123, pools)},
			{
				PreConfig: func() {
					t.Cleanup(func() { setGlobalOptions([]any{}) })
					setGlobalOptions([]any{map[string]any{"name": "domain-name", "data": "global.example"}})
					updateSubnet(t, `{"id": 123, "subnet": "10.123.0.0/24",
						"option-data": [{"name": "routers", "data": "10.123.0.1",
							"user-context": {"owner": "ops"}, "client-classes": ["ALL"]}],
						"pools": [{"pool": "10.123.0.10-10.123.0.20",
							"option-data": [{"name": "routers", "data": "10.123.0.4"}]}]}`)
					addReservation(t, map[string]any{
						"subnet-id": 123, "hw-address": "aa:bb:cc:01:23:01", "ip-address": "10.123.0.50",
						"option-data": []any{map[string]any{"name": "routers", "data": "10.123.0.5"}},
					})
					mustSend(t, "config-write", nil)
					before = others(runningConfig(t))
				},
				Config:           config("10.123.0.1"),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionNoop),
				Check:            resource.ComposeAggregateTestCheckFunc(checkOptions(t, 123, withContext("10.123.0.1")), unchanged),
			},
			{
				Config: config("10.123.0.2"),
				Check:  resource.ComposeAggregateTestCheckFunc(checkOptions(t, 123, withContext("10.123.0.2")), unchanged),
			},
			{
				Config: subnetConfig(123, pools),
				Check:  resource.ComposeAggregateTestCheckFunc(checkOptions(t, 123, `[]`), unchanged),
			},
		},
	})
}

func TestAccDHCP4SubnetOptionsRejected(t *testing.T) {
	var running, saved map[string]any

	unchanged := func() {
		assert.Equal(t, running, runningConfig(t), "running configuration")
		assert.Equal(t, saved, savedConfig(t), "saved configuration")
	}

	valid := subnetConfig(124, `options = [{ name = "routers", data = "10.124.0.1" }]`)
	options := func(option string) string {
		return subnetConfig(124, `options = [`+option+`]`)
	}

	cases := []struct {
		option   string
		expected *regexp.Regexp
	}{
		{`{ name = "nope", data = "1" }`, errorText("definition for the option 'dhcp4.nope' does not exist")},
		{`{ name = "routers", data = "nope" }`, errorText("Failed to convert string to address 'nope'")},
		{`{ code = 222, data = "hello", csv_format = true }`, errorText("having code '222' does not exist")},
		{`{ name = "routers", code = 6, data = "10.124.0.1" }`, errorText("does not match the option definition")},
	}

	steps := make([]resource.TestStep, 0, len(cases)+3)

	steps = append(steps,
		// A subnet with a rejected option isn't created.
		resource.TestStep{
			Config:      options(cases[0].option),
			ExpectError: cases[0].expected,
		},
		resource.TestStep{Config: valid, Check: func(*terraform.State) error {
			running, saved = runningConfig(t), savedConfig(t)

			return nil
		}},
	)
	for _, tc := range cases {
		steps = append(steps, resource.TestStep{PreConfig: unchanged, Config: options(tc.option), ExpectError: tc.expected})
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 124),
		Steps:                    append(steps, resource.TestStep{PreConfig: unchanged, Config: valid, PlanOnly: true}),
	})
}

func TestAccDHCP4SubnetOptionsInvalidValues(t *testing.T) {
	cases := map[string]struct {
		option, message string
	}{
		"neither name nor code": {`{ data = "10.125.0.1" }`, "Invalid Attribute Combination"},
		"an empty name":         {`{ name = "" }`, "Invalid Attribute Value Length"},
		"a code too large":      {`{ code = 256 }`, "Invalid Attribute Value"},
		"a negative code":       {`{ code = -1 }`, "Invalid Attribute Value"},
		"an empty space":        {`{ code = 3, space = "" }`, "Invalid Attribute Value Match"},
		"a space with a blank":  {`{ code = 3, space = "a b" }`, "Invalid Attribute Value Match"},
		"a reserved code":       {`{ code = 255 }`, "Invalid option code"},
		"the other one":         {`{ code = 0, space = "dhcp4" }`, "Invalid option code"},
		"no hexadecimal":        {`{ code = 222, data = "0a-0b", csv_format = false }`, "Invalid option data"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      subnetConfig(125, `options = [`+tc.option+`]`),
					PlanOnly:    true,
					ExpectError: errorText(tc.message),
				}},
			})
		})
	}
}

func TestAccDHCP4SubnetOptionsSurviveRestart(t *testing.T) {
	config := subnetConfig(126, `options = [
		{ name = "routers", data = "10.126.0.1" },
		{ code = 222, data = "0a:0b" },
		{ name = "tftp-servers", space = "vendor-4491", data = "10.126.0.4" },
		{ code = 1, space = "local", data = "'hi'" },
		{ name = "log-servers", never_send = true },
		{ name = "ntp-servers", never_send = true, csv_format = false },
	]`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 126),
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

func TestAccDHCP4SubnetOptionsFromUnknownValues(t *testing.T) {
	config := func(address, code, options string) string {
		return fmt.Sprintf(`
resource "terraform_data" "address" {
  input = %q
}

resource "terraform_data" "code" {
  input = %s
}
`, address, code) + subnetConfig(127, options)
	}
	each := `options = [
		{ name = "routers", data = terraform_data.address.output },
		{ code = terraform_data.code.output, data = "0A", csv_format = terraform_data.code.output < 0 },
	]`
	whole := `options = terraform_data.address.output == "" ? [] : [
		{ name = "routers", data = terraform_data.address.output },
	]`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 127),
		Steps: []resource.TestStep{
			{
				Config: config("10.127.0.1", "222", each),
				Check: checkOptions(t, 127, "["+reported(3, "routers", "dhcp4", "10.127.0.1", true, false)+","+
					reported(222, "", "dhcp4", "0A", false, false)+"]"),
			},
			{
				Config: config("10.127.0.2", "223", each),
				Check: checkOptions(t, 127, "["+reported(3, "routers", "dhcp4", "10.127.0.2", true, false)+","+
					reported(223, "", "dhcp4", "0A", false, false)+"]"),
			},
			{
				Config: config("10.127.0.3", "223", whole),
				Check:  checkOptions(t, 127, "["+reported(3, "routers", "dhcp4", "10.127.0.3", true, false)+"]"),
			},
		},
	})
}

// Planning compares with what the last refresh read, so without one it has to keep
// to what it knows.
func TestAccDHCP4SubnetOptionsWithoutRefresh(t *testing.T) {
	config := func(address string) string {
		return subnetConfig(128, `options = [{ name = "routers", data = "`+address+`" }]`)
	}
	check := func(address string) resource.TestCheckFunc {
		return checkOptions(t, 128, "["+reported(3, "routers", "dhcp4", address, true, false)+"]")
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkNoSubnets(t, 128),
		AdditionalCLIOptions: &resource.AdditionalCLIOptions{
			Plan: resource.PlanOptions{NoRefresh: true},
		},
		Steps: []resource.TestStep{
			{Config: config("10.128.0.1")},
			{RefreshState: true},
			{Config: config("10.128.0.2"), Check: check("10.128.0.2")},
			{
				Config:           config("10.128.0.1"),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate),
				Check:            check("10.128.0.1"),
			},
			{RefreshState: true},
			{
				PreConfig: func() {
					updateSubnet(t, `{"id": 128, "subnet": "10.128.0.0/24",
						"option-data": [{"name": "routers", "data": "10.128.0.3"}]}`)
					mustSend(t, "config-write", nil)
				},
				Config:           config("10.128.0.3"),
				ConfigPlanChecks: expectSubnetAction(plancheck.ResourceActionUpdate),
				Check:            check("10.128.0.3"),
			},
		},
	})
}
