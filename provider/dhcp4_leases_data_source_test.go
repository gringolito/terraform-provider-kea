package provider_test

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests aren't parallel: each one owns every lease of the lease server.

const leasesName = "data.kea_dhcp4_leases.test"

// emptyList tells an empty list from a null one, which TestCheckResourceAttr doesn't.
var emptyList = []statecheck.StateCheck{
	statecheck.ExpectKnownValue(leasesName, tfjsonpath.New("leases"), knownvalue.ListExact(nil)),
}

const leasesProvider = `
provider "kea" {
  dhcp4 {
    address = "` + keaLeasesAddress + `"
  }
}
`

// leasesConfig reads the leases, with arguments in the data source's block. The
// output makes a plan show any change between two reads.
func leasesConfig(arguments string) string {
	return leasesProvider + fmt.Sprintf(`
data "kea_dhcp4_leases" "test" {
  %s
}

output "leases" {
  value = data.kea_dhcp4_leases.test.leases
}
`, arguments)
}

func wipeLeases(t *testing.T) {
	t.Helper()

	a := sendTo(t, keaLeasesAddress, "lease4-wipe", nil)
	require.Contains(t, []int{0, 3}, a.Result, a.Text)
}

func addLease(t *testing.T, lease map[string]any) {
	t.Helper()

	a := sendTo(t, keaLeasesAddress, "lease4-add", lease)
	require.Zero(t, a.Result, a.Text)
}

func checkLeases(expected ...map[string]string) resource.TestCheckFunc {
	checks := []resource.TestCheckFunc{
		resource.TestCheckResourceAttr(leasesName, "leases.#", strconv.Itoa(len(expected))),
	}

	for i, lease := range expected {
		for _, attribute := range []string{
			"ip_address", "subnet_id", "hw_address", "client_id", "hostname", "state", "valid_lifetime", "last_renewal",
		} {
			name := fmt.Sprintf("leases.%d.%s", i, attribute)

			if value, ok := lease[attribute]; ok {
				checks = append(checks, resource.TestCheckResourceAttr(leasesName, name, value))
			} else {
				checks = append(checks, resource.TestCheckNoResourceAttr(leasesName, name))
			}
		}
	}

	return resource.ComposeAggregateTestCheckFunc(checks...)
}

func TestAccDHCP4Leases(t *testing.T) {
	// Every lease expires in 2096, so that the server leaves its state alone.
	const expire = 4000000000

	leases := []map[string]any{
		{
			"ip-address": "10.20.1.20", "hw-address": "AA:BB:CC:00:00:20", "client-id": "01:aa:bb:cc:00:00:20",
			"hostname": "twenty", "valid-lft": 3600, "expire": expire,
		},
		{"ip-address": "10.20.1.3", "hw-address": "aa:bb:cc:00:00:03", "valid-lft": 7200, "expire": expire},
		{"ip-address": "10.20.2.5", "hw-address": "", "state": 1, "valid-lft": 86400, "expire": expire},
		{"ip-address": "10.20.2.6", "hw-address": "aa:bb:cc:00:00:06", "state": 2, "valid-lft": 60, "expire": expire},
		{"ip-address": "10.20.3.7", "hw-address": "aa:bb:cc:00:00:07", "state": 3, "valid-lft": 60, "expire": expire},
	}

	three := map[string]string{
		"ip_address": "10.20.1.3", "subnet_id": "1", "hw_address": "aa:bb:cc:00:00:03",
		"state": "assigned", "valid_lifetime": "7200", "last_renewal": "2096-10-02T05:06:40Z",
	}
	twenty := map[string]string{
		"ip_address": "10.20.1.20", "subnet_id": "1", "hw_address": "aa:bb:cc:00:00:20",
		"client_id": "01:aa:bb:cc:00:00:20", "hostname": "twenty",
		"state": "assigned", "valid_lifetime": "3600", "last_renewal": "2096-10-02T06:06:40Z",
	}
	declined := map[string]string{
		"ip_address": "10.20.2.5", "subnet_id": "2",
		"state": "declined", "valid_lifetime": "86400", "last_renewal": "2096-10-01T07:06:40Z",
	}
	reclaimed := map[string]string{
		"ip_address": "10.20.2.6", "subnet_id": "2", "hw_address": "aa:bb:cc:00:00:06",
		"state": "expired-reclaimed", "valid_lifetime": "60", "last_renewal": "2096-10-02T07:05:40Z",
	}
	released := map[string]string{
		"ip_address": "10.20.3.7", "subnet_id": "3", "hw_address": "aa:bb:cc:00:00:07",
		"state": "released", "valid_lifetime": "60", "last_renewal": "2096-10-02T07:05:40Z",
	}

	var before, after serverSnapshot

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					wipeLeases(t)

					// Before the first read, so that a change every read makes shows up too.
					before = snapshot(t)
				},
				Config:            leasesConfig(""),
				ConfigStateChecks: emptyList,
			},
			{Config: leasesConfig("subnet_ids = [1]"), ConfigStateChecks: emptyList},
			{
				PreConfig: func() {
					for _, lease := range leases {
						addLease(t, lease)
					}

					before.leases = snapshot(t).leases
				},
				Config: leasesConfig(""),
				Check:  checkLeases(three, twenty, declined, reclaimed, released),
			},
			{Config: leasesConfig(""), PlanOnly: true},
			{Config: leasesConfig("subnet_ids = [2]"), Check: checkLeases(declined, reclaimed)},
			{Config: leasesConfig("subnet_ids = [3, 1]"), Check: checkLeases(three, twenty, released)},
			{Config: leasesConfig("subnet_ids = []"), ConfigStateChecks: emptyList},
			{
				Config:            leasesConfig("subnet_ids = [9]"),
				ConfigStateChecks: emptyList,
				Check: func(*terraform.State) error {
					after = snapshot(t)

					return nil
				},
			},
		},
	})

	assert.Equal(t, before, after, "reading changed the server")
}

// serverSnapshot is what reading leases must leave alone.
type serverSnapshot struct {
	leases, runningConfig, savedConfig any
}

func snapshot(t *testing.T) serverSnapshot {
	t.Helper()

	return serverSnapshot{
		leases:        sendTo(t, keaLeasesAddress, "lease4-get-all", nil).Arguments,
		runningConfig: sendTo(t, keaLeasesAddress, "config-get", nil).Arguments,
		savedConfig:   string(compose(t.Context(), t, "exec", "-T", "kea-leases", "cat", keaConfigFile)),
	}
}

func TestAccDHCP4LeasesErrors(t *testing.T) {
	clearConnectionEnv(t)

	const read = `data "kea_dhcp4_leases" "test" {}`

	expectErrors(t, map[string]struct{ config, message string }{
		// The resource tests run against this server, which shows that they don't need the library.
		"server without the lease_cmds library": {
			providerConfig + read,
			"libdhcp_lease_cmds.so",
		},
		"no dhcp4 block": {
			providerBlock("") + read,
			"DHCPv4 server not configured",
		},
		"subnet zero": {
			leasesConfig("subnet_ids = [0]"),
			"value must be between 1 and 4294967294",
		},
		"null subnet": {
			leasesConfig("subnet_ids = [1, null]"),
			"contains a null value",
		},
	})
}
