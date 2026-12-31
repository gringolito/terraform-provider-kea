package provider_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gringolito/terraform-provider-kea/provider"
)

const otherSubnetReservation = `
resource "kea_dhcp4_reservation" "test" {
  subnet_id  = 1
  hw_address = "aa:bb:cc:00:00:01"
  ip_address = "10.10.1.200"
}
`

func providerBlock(attributes string) string {
	return fmt.Sprintf("provider \"kea\" {\n%s\n}\n", attributes)
}

// expectErrors plans one configuration per case, none of which may change a server.
func expectErrors(t *testing.T, cases map[string]struct{ config, message string }) {
	t.Helper()

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: tc.config, ExpectError: errorText(tc.message)},
				},
			})
		})
	}
}

// clearConnectionEnv keeps the developer's environment out of a test.
func clearConnectionEnv(t *testing.T) {
	t.Helper()

	for _, name := range []string{"KEA_DHCP4_ADDRESS", "KEA_DHCP4_USERNAME", "KEA_DHCP4_PASSWORD"} {
		t.Setenv(name, "")
	}
}

func TestAccProviderErrors(t *testing.T) {
	clearConnectionEnv(t)

	expectErrors(t, map[string]struct{ config, message string }{
		"no dhcp4 block": {
			providerBlock("") + otherSubnetReservation,
			"DHCPv4 server not configured",
		},
		"no address": {
			providerBlock("dhcp4 {}") + otherSubnetReservation,
			"Missing server address",
		},
		"address known only after apply": {
			`resource "terraform_data" "address" { input = "` + keaAddress + `" }
` +
				providerBlock("dhcp4 { address = terraform_data.address.output }") + otherSubnetReservation,
			"Unknown connection setting",
		},
		"address of another scheme": {
			providerBlock(`dhcp4 { address = "https://127.0.0.1:8000" }`) + otherSubnetReservation,
			"Invalid server address",
		},
		"user name without password": {
			providerBlock("dhcp4 {\naddress = \""+keaAddress+"\"\nusername = \"admin\"\n}") + otherSubnetReservation,
			"Incomplete basic authentication",
		},
		"wrong password": {
			providerBlock("dhcp4 {\naddress = \""+keaAuthAddress+"\"\nusername = \"admin\"\npassword = \"wrong\"\n}") +
				otherSubnetReservation,
			"authentication failed, check the username and password",
		},
		"server without the host_cmds library": {
			providerBlock(`dhcp4 { address = "`+keaNoHooksAddress+`" }`) + otherSubnetReservation,
			"libdhcp_host_cmds.so",
		},
		"invalid hardware address": {
			reservationConfig(1, "not-a-mac", "10.10.1.10", ""),
			"Invalid MAC Address String Value",
		},
		"IPv6 address": {
			reservationConfig(1, "aa:bb:cc:00:00:01", "2001:db8::1", ""),
			"Invalid IPv4 Address String Value",
		},
		"unspecified address": {
			reservationConfig(1, "aa:bb:cc:00:00:01", "0.0.0.0", ""),
			"value must be none of",
		},
		"subnet zero": {
			reservationConfig(0, "aa:bb:cc:00:00:01", "10.10.1.10", ""),
			"value must be between 1 and 4294967294",
		},
		"empty host name": {
			providerConfig + `
resource "kea_dhcp4_reservation" "test" {
  subnet_id  = 1
  hw_address = "aa:bb:cc:00:00:01"
  ip_address = "10.10.1.10"
  hostname   = ""
}
`,
			"string length must be at least 1",
		},
	})
}

func TestAccProviderBasicAuthentication(t *testing.T) {
	const config = `
resource "kea_dhcp4_reservation" "test" {
  subnet_id  = 6
  hw_address = "aa:bb:cc:00:06:02"
  ip_address = "10.10.6.20"
}
`

	cases := map[string]struct {
		environment map[string]string
		provider    string
	}{
		"from the configuration": {
			provider: providerBlock("dhcp4 {\naddress = \"" + keaAuthAddress + "\"\nusername = \"admin\"\npassword = \"secret\"\n}"),
		},
		"from the configuration over the environment": {
			environment: map[string]string{
				"KEA_DHCP4_ADDRESS":  "http://127.0.0.1:1",
				"KEA_DHCP4_USERNAME": "nobody",
				"KEA_DHCP4_PASSWORD": "wrong",
			},
			provider: providerBlock("dhcp4 {\naddress = \"" + keaAuthAddress + "\"\nusername = \"admin\"\npassword = \"secret\"\n}"),
		},
		"opted out with empty strings": {
			environment: map[string]string{"KEA_DHCP4_USERNAME": "nobody"},
			provider:    providerBlock("dhcp4 {\naddress = \"" + keaAddress + "\"\nusername = \"\"\npassword = \"\"\n}"),
		},
		"from the environment": {
			environment: map[string]string{
				"KEA_DHCP4_ADDRESS":  keaAuthAddress,
				"KEA_DHCP4_USERNAME": "admin",
				"KEA_DHCP4_PASSWORD": "secret",
			},
			provider: providerBlock(""),
		},
	}

	// Not parallel: the cases set environment variables.
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			clearConnectionEnv(t)

			for key, value := range tc.environment {
				t.Setenv(key, value)
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				CheckDestroy:             checkSubnetEmpty(t, 6),
				Steps: []resource.TestStep{
					{Config: tc.provider + config, Check: checkReservation(t, 6, "aa:bb:cc:00:06:02", "10.10.6.20", "")},
				},
			})
		})
	}
}

func TestProviderPasswordIsSensitive(t *testing.T) {
	response := &fwprovider.SchemaResponse{}
	provider.New("test")().Schema(t.Context(), fwprovider.SchemaRequest{}, response)

	block, ok := response.Schema.Blocks["dhcp4"].(schema.SingleNestedBlock)
	require.True(t, ok)
	assert.True(t, block.Attributes["password"].IsSensitive())
}

func TestAccProviderPasswordStaysSecret(t *testing.T) {
	const password = "Distinctive-Passw0rd-9f3a"

	logFile := filepath.Join(t.TempDir(), "terraform.log")

	clearConnectionEnv(t)
	t.Setenv("KEA_DHCP4_ADDRESS", keaAuthAddress)
	t.Setenv("KEA_DHCP4_USERNAME", "leakcheck")
	t.Setenv("KEA_DHCP4_PASSWORD", password)
	t.Setenv("TF_LOG", "TRACE")
	t.Setenv("TF_ACC_LOG_PATH", logFile)

	secrets := []string{password, base64.StdEncoding.EncodeToString([]byte("leakcheck:" + password))}
	assertNoSecret := func(where string, content []byte) {
		t.Helper()

		for _, secret := range secrets {
			assert.False(t, bytes.Contains(content, []byte(secret)), "the password is in the %s", where)
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             checkSubnetEmpty(t, 11),
		Steps: []resource.TestStep{
			{
				Config: providerBlock("") + `
resource "kea_dhcp4_reservation" "test" {
  subnet_id  = 11
  hw_address = "aa:bb:cc:00:11:01"
  ip_address = "10.10.11.10"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					planCheck(func(plan any) {
						encoded, err := json.Marshal(plan)
						require.NoError(t, err)
						assertNoSecret("plan", encoded)
					}),
				}},
				Check: func(state *terraform.State) error {
					assertNoSecret("state", []byte(state.String()))

					return nil
				},
			},
		},
	})

	logs, err := os.ReadFile(logFile) //nolint:gosec // a path this test chose
	require.NoError(t, err)
	require.Contains(t, string(logs), "Kea command succeeded", "the provider logs weren't captured")
	assertNoSecret("logs", logs)
}

type planCheck func(plan any)

func (check planCheck) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, _ *plancheck.CheckPlanResponse) {
	check(req.Plan)
}
