package provider_test

import (
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each test owns a subnet of the test server, so that tests can run in parallel.

const resourceName = "kea_dhcp4_reservation.test"

func reservationConfig(subnetID int, hwAddress, ipAddress, hostname string) string {
	optional := ""
	if ipAddress != "" {
		optional = fmt.Sprintf("ip_address = %q\n", ipAddress)
	}

	if hostname != "" {
		optional += fmt.Sprintf("hostname = %q", hostname)
	}

	return providerConfig + fmt.Sprintf(`
resource "kea_dhcp4_reservation" "test" {
  subnet_id  = %d
  hw_address = %q
  %s
}
`, subnetID, hwAddress, optional)
}

func expectAction(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(resourceName, action)},
	}
}

func TestAccDHCP4Reservation(t *testing.T) {
	const hwAddress = "aa:bb:cc:00:01:01"

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkSubnetEmpty(t, 1),
		Steps: []resource.TestStep{
			{
				Config: reservationConfig(1, hwAddress, "10.10.1.10", "Host-One"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkReservation(t, 1, hwAddress, "10.10.1.10", "Host-One"),
					resource.TestCheckResourceAttr(resourceName, "id", "1/hw-address/"+hwAddress),
				),
			},
			{
				Config:           reservationConfig(1, "AA-BB-CC-00-01-01", "10.10.1.10", "Host-One"),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionNoop),
			},
			{
				Config:           reservationConfig(1, hwAddress, "10.10.1.11", "host-two"),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check:            checkReservation(t, 1, hwAddress, "10.10.1.11", "host-two"),
			},
			{
				Config:           reservationConfig(1, hwAddress, "10.10.1.11", ""),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check:            checkReservation(t, 1, hwAddress, "10.10.1.11", ""),
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config:           reservationConfig(1, "aa:bb:cc:00:01:02", "10.10.1.11", ""),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionReplace),
				Check: func(*terraform.State) error {
					found := reservations(t, savedConfig(t), 1)
					assert.Len(t, found, 1)
					assert.Contains(t, found, "aa:bb:cc:00:01:02")

					return nil
				},
			},
		},
	})
}

func TestAccDHCP4ReservationImportExisting(t *testing.T) {
	cases := map[string]struct {
		subnetID            int
		ipAddress, hostname string
	}{
		"with address and host name": {6, "10.10.6.10", "imported"},
		"with a host name only":      {11, "", "imported"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			config := reservationConfig(tc.subnetID, "AA:BB:CC:00:06:01", tc.ipAddress, tc.hostname)
			existing := map[string]any{"subnet-id": tc.subnetID, "hw-address": "aa:bb:cc:00:06:01", "hostname": tc.hostname}

			if tc.ipAddress != "" {
				existing["ip-address"] = tc.ipAddress
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				CheckDestroy:             checkSubnetEmpty(t, tc.subnetID),
				Steps: []resource.TestStep{
					{
						PreConfig:          func() { addReservation(t, existing) },
						Config:             config,
						ResourceName:       resourceName,
						ImportState:        true,
						ImportStateId:      fmt.Sprintf("%d/hw-address/AA:BB:CC:00:06:01", tc.subnetID),
						ImportStatePersist: true,
					},
					{
						Config:   config,
						PlanOnly: true,
					},
				},
			})
		})
	}
}

func TestAccDHCP4ReservationInvalidImportID(t *testing.T) {
	cases := map[string]string{
		"missing parts":        "6/aa:bb:cc:00:06:01",
		"another identifier":   "6/duid/aa:bb:cc:00:06:01",
		"subnet zero":          "0/hw-address/aa:bb:cc:00:06:01",
		"subnet too large":     "4294967295/hw-address/aa:bb:cc:00:06:01",
		"bad hardware address": "6/hw-address/not-a-mac",
	}

	for name, id := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:        reservationConfig(6, "aa:bb:cc:00:06:01", "10.10.6.10", ""),
						ResourceName:  resourceName,
						ImportState:   true,
						ImportStateId: id,
						ExpectError:   errorText("Invalid import ID"),
					},
				},
			})
		})
	}
}

// The notation the user wrote stays in the state, and the server gets the one it answers with.
func TestAccDHCP4ReservationNotationAndSubnetChange(t *testing.T) {
	const written, stored = "AA-BB-CC-00-09-01", "aa:bb:cc:00:09:01"

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkSubnetEmpty(t, 10),
		Steps: []resource.TestStep{
			{
				Config: reservationConfig(9, written, "10.10.9.10", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkReservation(t, 9, stored, "10.10.9.10", ""),
					resource.TestCheckResourceAttr(resourceName, "hw_address", written),
					resource.TestCheckResourceAttr(resourceName, "id", "9/hw-address/"+stored),
				),
			},
			{
				Config:           reservationConfig(9, stored, "10.10.9.10", ""),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionNoop),
			},
			{
				Config:           reservationConfig(10, stored, "10.10.10.10", ""),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionReplace),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkSubnetEmpty(t, 9),
					checkReservation(t, 10, stored, "10.10.10.10", ""),
				),
			},
		},
	})
}

func TestAccDHCP4ReservationMany(t *testing.T) {
	config := providerConfig + `
resource "kea_dhcp4_reservation" "test" {
  count      = 30
  subnet_id  = 2
  hw_address = format("aa:bb:cc:00:02:%02x", count.index)
  ip_address = "10.10.2.${count.index + 10}"
}
`

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkSubnetEmpty(t, 2),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(*terraform.State) error {
					for _, saved := range []map[string]any{runningConfig(t), savedConfig(t)} {
						found := reservations(t, saved, 2)
						require.Len(t, found, 30)

						for i := range 30 {
							reservation := found[fmt.Sprintf("aa:bb:cc:00:02:%02x", i)]
							assert.Equal(t, fmt.Sprintf("10.10.2.%d", i+10), reservation["ip-address"])
						}
					}

					return nil
				},
			},
		},
	})
}

// Not parallel: another test saving during a rejected update would write the file without the reservation.
func TestAccDHCP4ReservationRejected(t *testing.T) {
	const hwAddress = "aa:bb:cc:00:03:01"

	var running, saved map[string]map[string]any

	// Other tests change their own subnets meanwhile, so only this one is compared.
	remember := func(*terraform.State) error {
		running, saved = reservations(t, runningConfig(t), 3), reservations(t, savedConfig(t), 3)

		return nil
	}
	unchanged := func() {
		assert.Equal(t, running, reservations(t, runningConfig(t), 3), "running configuration")
		assert.Equal(t, saved, reservations(t, savedConfig(t), 3), "saved configuration")
	}

	other := `
resource "kea_dhcp4_reservation" "other" {
  subnet_id  = 3
  hw_address = "aa:bb:cc:00:03:02"
  ip_address = "10.10.3.20"
}
`
	valid := reservationConfig(3, hwAddress, "10.10.3.10", "valid") + other

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkSubnetEmpty(t, 3),
		Steps: []resource.TestStep{
			{Config: valid, Check: remember},
			{
				Config:      valid + rejectedReservation(3, "10.10.9.10"),
				ExpectError: errorText("specified reservation '10.10.9.10' is not matching the IPv4 subnet prefix"),
			},
			{
				PreConfig:   unchanged,
				Config:      valid + rejectedReservation(99, "10.10.3.30"),
				ExpectError: errorText("IPv4 subnet with ID of '99' is not configured"),
			},
			{
				PreConfig:   unchanged,
				Config:      reservationConfig(3, hwAddress, "10.10.3.20", "valid") + other,
				ExpectError: errorText("There's already a reservation for this address"),
			},
			{
				PreConfig: unchanged,
				Config:    valid,
				PlanOnly:  true,
			},
		},
	})
}

func rejectedReservation(subnetID int, ipAddress string) string {
	return fmt.Sprintf(`
resource "kea_dhcp4_reservation" "rejected" {
  subnet_id  = %d
  hw_address = "aa:bb:cc:00:03:03"
  ip_address = %q
}
`, subnetID, ipAddress)
}

func TestAccDHCP4ReservationChangedOutside(t *testing.T) {
	const hwAddress = "aa:bb:cc:00:04:01"

	config := reservationConfig(4, hwAddress, "10.10.4.10", "managed")

	changeOutside := func(ipAddress, hostname string) func() {
		return func() {
			deleteReservation(t, 4, hwAddress)
			addReservation(t, map[string]any{
				"subnet-id": 4, "hw-address": hwAddress, "ip-address": ipAddress, "hostname": hostname,
			})
		}
	}
	planned := func(preConfig func()) resource.TestStep {
		return resource.TestStep{PreConfig: preConfig, Config: config, PlanOnly: true, ExpectNonEmptyPlan: true}
	}
	applied := func(action plancheck.ResourceActionType) resource.TestStep {
		return resource.TestStep{
			Config:           config,
			ConfigPlanChecks: expectAction(action),
			Check:            checkReservation(t, 4, hwAddress, "10.10.4.10", "managed"),
		}
	}

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkSubnetEmpty(t, 4),
		Steps: []resource.TestStep{
			{Config: config},
			planned(changeOutside("10.10.4.99", "managed")),
			applied(plancheck.ResourceActionUpdate),
			planned(changeOutside("10.10.4.10", "changed")),
			applied(plancheck.ResourceActionUpdate),
			planned(func() { deleteReservation(t, 4, hwAddress) }),
			applied(plancheck.ResourceActionCreate),
		},
	})
}

func TestAccDHCP4ReservationKeepsOtherSettings(t *testing.T) {
	const hwAddress = "aa:bb:cc:00:05:01"

	// Everything but the reservations, which the other tests change meanwhile.
	unmanaged := func() map[string]any {
		config := runningConfig(t)
		delete(config, "hash")

		dhcp4, ok := config["Dhcp4"].(map[string]any)
		require.True(t, ok)
		subnets, ok := dhcp4["subnet4"].([]any)
		require.True(t, ok)

		for _, subnet := range subnets {
			settings, ok := subnet.(map[string]any)
			require.True(t, ok)
			delete(settings, "reservations")
		}

		return config
	}

	var before map[string]any

	unchanged := func(*terraform.State) error {
		assert.Equal(t, before, unmanaged())

		return nil
	}

	checkExtras := func(*terraform.State) error {
		found := reservations(t, savedConfig(t), 5)[hwAddress]
		assert.Equal(t, "10.10.5.2", found["next-server"])
		assert.Equal(t, map[string]any{"owner": "ops"}, found["user-context"])

		return nil
	}

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             resource.ComposeAggregateTestCheckFunc(checkSubnetEmpty(t, 5), unchanged),
		Steps: []resource.TestStep{
			{
				PreConfig: func() { before = unmanaged() },
				Config:    reservationConfig(5, hwAddress, "10.10.5.10", ""),
				Check:     unchanged,
			},
			{
				PreConfig: func() {
					deleteReservation(t, 5, hwAddress)
					addReservation(t, map[string]any{
						"subnet-id": 5, "hw-address": hwAddress, "ip-address": "10.10.5.10",
						"next-server": "10.10.5.2", "user-context": map[string]any{"owner": "ops"},
					})
				},
				Config: reservationConfig(5, hwAddress, "10.10.5.11", "renamed"),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkReservation(t, 5, hwAddress, "10.10.5.11", "renamed"), checkExtras, unchanged),
			},
		},
	})
}

// Not parallel: it restarts the daemon that the other tests use.
func TestAccDHCP4ReservationSurvivesRestart(t *testing.T) {
	const hwAddress = "aa:bb:cc:00:07:01"

	config := reservationConfig(7, hwAddress, "10.10.7.10", "durable")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkSubnetEmpty(t, 7),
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

// Not parallel: it stops the daemon that the other tests use from saving.
func TestAccDHCP4ReservationConfigWriteFails(t *testing.T) {
	const hwAddress = "aa:bb:cc:00:08:01"

	var repair func()

	breakWrites := func() { repair = breakConfigWrite(t) }
	repairWrites := func() { repair() }
	notSaved := errorText("Unable to open file " + keaConfigFile + " for writing")
	created := reservationConfig(8, hwAddress, "10.10.8.10", "")
	updated := reservationConfig(8, hwAddress, "10.10.8.11", "")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkSubnetEmpty(t, 8),
		Steps: []resource.TestStep{
			{PreConfig: breakWrites, Config: created, ExpectError: notSaved},
			{PreConfig: repairWrites, Config: created, Check: checkReservation(t, 8, hwAddress, "10.10.8.10", "")},
			{PreConfig: breakWrites, Config: updated, ExpectError: notSaved},
			{
				PreConfig:        repairWrites,
				Config:           updated,
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check:            checkReservation(t, 8, hwAddress, "10.10.8.11", ""),
			},
			{PreConfig: breakWrites, Config: updated, Destroy: true, ExpectError: notSaved},
			{PreConfig: repairWrites, Config: updated, Destroy: true, Check: checkSubnetEmpty(t, 8)},
		},
	})
}

func TestAccDHCP4ReservationWithoutAddress(t *testing.T) {
	const hwAddress = "aa:bb:cc:00:13:01"

	step := func(ipAddress string) resource.TestStep {
		return resource.TestStep{
			Config: reservationConfig(13, hwAddress, ipAddress, "named"),
			Check:  checkReservation(t, 13, hwAddress, ipAddress, "named"),
		}
	}

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkSubnetEmpty(t, 13),
		Steps:                    []resource.TestStep{step(""), step("10.10.13.10"), step("")},
	})
}

// Not parallel: a save by another test would hide a delete this one failed to save.
func TestAccDHCP4ReservationUnansweredDelete(t *testing.T) {
	proxy := &flakyProxy{}
	server := httptest.NewServer(proxy)
	t.Cleanup(server.Close)

	config := providerBlock(`dhcp4 { address = "`+server.URL+`" }`) + `
resource "kea_dhcp4_reservation" "test" {
  subnet_id  = 12
  hw_address = "aa:bb:cc:00:12:01"
  ip_address = "10.10.12.10"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { proxy.broken.Store(true) },
				Config:      config,
				Destroy:     true,
				ExpectError: errorText("Reservation 12/hw-address/aa:bb:cc:00:12:01 may not have been deleted"),
			},
			{
				PreConfig: func() { proxy.broken.Store(false) },
				Config:    config,
				Destroy:   true,
				// CheckDestroy wouldn't run once the state is empty.
				Check: checkSubnetEmpty(t, 12),
			},
		},
	})
}
