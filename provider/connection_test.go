package provider_test

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testCert returns one of the files that testing/certs.sh creates for the acceptance tests.
func testCert(t *testing.T, name string) string {
	t.Helper()

	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skip("acceptance tests are skipped unless TF_ACC is set")
	}

	content, err := os.ReadFile(filepath.Join("..", "testing", "certs", name)) //nolint:gosec // a test fixture
	require.NoError(t, err, "run make testacc-up first")

	return string(content)
}

func dhcp4Block(settings ...string) string {
	var attributes strings.Builder

	for setting := range slices.Chunk(settings, 2) {
		fmt.Fprintf(&attributes, "%s = %q\n", setting[0], setting[1])
	}

	return providerBlock("dhcp4 {\n" + attributes.String() + "}")
}

// keaSocket returns the address of a local UNIX socket that leads to the one of Kea.
func keaSocket(t *testing.T) string {
	t.Helper()

	// t.TempDir can be too long for a socket path.
	dir, err := os.MkdirTemp("", "kea") //nolint:usetesting // see above
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	path := filepath.Join(dir, "kea.sock")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			local, err := listener.Accept()
			if err != nil {
				return
			}

			go relay(local)
		}
	}()

	return "unix://" + path
}

func relay(local net.Conn) {
	defer func() { _ = local.Close() }()

	remote, err := net.Dial("tcp", keaSocketRelay) //nolint:noctx // outlives the request that opened it
	if err != nil {
		return
	}

	defer func() { _ = remote.Close() }()

	go func() { _, _ = io.Copy(remote, local) }()

	// Kea closes the connection after answering, which ends the relay.
	_, _ = io.Copy(local, remote)
}

func TestAccProviderConnections(t *testing.T) {
	cases := map[string]struct {
		subnet   int
		provider func(t *testing.T) string
	}{
		"HTTPS with basic authentication": {14, func(t *testing.T) string {
			return dhcp4Block("address", keaTLSAuthAddress, "ca_cert", testCert(t, "ca.pem"),
				"username", "admin", "password", "secret")
		}},
		"HTTPS with a client certificate": {15, func(t *testing.T) string {
			return dhcp4Block("address", keaTLSCertAddress, "ca_cert", testCert(t, "ca.pem"),
				"client_cert", testCert(t, "client.pem"), "client_key", testCert(t, "client.key"))
		}},
		"HTTPS with a client certificate and basic authentication": {16, func(t *testing.T) string {
			return dhcp4Block("address", keaTLSCertAuthAddress, "ca_cert", testCert(t, "ca.pem"),
				"client_cert", testCert(t, "client.pem"), "client_key", testCert(t, "client.key"),
				"username", "admin", "password", "secret")
		}},
		"HTTPS set up by the environment": {17, func(t *testing.T) string {
			t.Setenv("KEA_DHCP4_ADDRESS", keaTLSCertAddress)
			t.Setenv("KEA_DHCP4_CA_CERT", testCert(t, "ca.pem"))
			t.Setenv("KEA_DHCP4_CLIENT_CERT", testCert(t, "client.pem"))
			t.Setenv("KEA_DHCP4_CLIENT_KEY", testCert(t, "client.key"))

			return providerBlock("")
		}},
		"UNIX socket": {18, func(t *testing.T) string {
			return dhcp4Block("address", keaSocket(t))
		}},
	}

	// Not parallel: a case sets environment variables, and they all check the saved configuration.
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			clearConnectionEnv(t)

			hwAddress := fmt.Sprintf("aa:bb:cc:00:%02d:01", tc.subnet)
			ipAddress := fmt.Sprintf("10.10.%d.10", tc.subnet)
			provider := tc.provider(t)
			config := func(hostname string) string {
				return provider + fmt.Sprintf(`
resource "kea_dhcp4_reservation" "test" {
  subnet_id  = %d
  hw_address = %q
  ip_address = %q
  hostname   = %q
}
`, tc.subnet, hwAddress, ipAddress, hostname)
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				CheckDestroy:             checkSubnetEmpty(t, tc.subnet),
				Steps: []resource.TestStep{
					{Config: config("printer"), Check: checkReservation(t, tc.subnet, hwAddress, ipAddress, "printer")},
					{Config: config("scanner"), Check: checkReservation(t, tc.subnet, hwAddress, ipAddress, "scanner")},
					{
						Config:            config("scanner"),
						ResourceName:      "kea_dhcp4_reservation.test",
						ImportState:       true,
						ImportStateVerify: true,
					},
				},
			})
		})
	}
}

// A connection the server or the provider refuses changes nothing.
func TestAccProviderConnectionRefused(t *testing.T) {
	ca, otherCA := testCert(t, "ca.pem"), testCert(t, "other-ca.pem")
	clientCert, clientKey := testCert(t, "client.pem"), testCert(t, "client.key")

	clearConnectionEnv(t)

	expectErrors(t, map[string]struct{ config, message string }{
		"server certificate of another CA": {
			dhcp4Block("address", keaTLSAuthAddress, "ca_cert", otherCA, "username", "admin", "password", "secret") +
				otherSubnetReservation,
			"the server certificate isn't signed by a trusted CA",
		},
		"no client certificate": {
			dhcp4Block("address", keaTLSCertAddress, "ca_cert", ca) + otherSubnetReservation,
			"the server requires a client certificate and none is configured",
		},
		"client certificate of another CA": {
			dhcp4Block("address", keaTLSCertAddress, "ca_cert", ca,
				"client_cert", testCert(t, "other-client.pem"), "client_key", testCert(t, "other-client.key")) +
				otherSubnetReservation,
			"the server didn't accept the client certificate",
		},
		"wrong password over HTTPS": {
			dhcp4Block("address", keaTLSCertAuthAddress, "ca_cert", ca,
				"client_cert", clientCert, "client_key", clientKey, "username", "admin", "password", "wrong") +
				otherSubnetReservation,
			"authentication failed, check the username and password",
		},
	})
}

func TestAccProviderSettingsThatDontFit(t *testing.T) {
	const (
		socket = "unix:///run/kea/kea4-ctrl-socket"
		https  = "https://127.0.0.1:8004"
	)

	ca, clientCert, clientKey := testCert(t, "ca.pem"), testCert(t, "client.pem"), testCert(t, "client.key")

	cases := map[string]struct {
		environment map[string]string
		provider    string
		message     string
	}{
		"client certificate with a UNIX socket": {
			provider: dhcp4Block("address", socket, "client_cert", clientCert, "client_key", clientKey),
			message:  "`client_cert` applies only to an https:// address",
		},
		"CA certificate with plain HTTP": {
			provider: dhcp4Block("address", keaAddress, "ca_cert", ca),
			message:  "`ca_cert` applies only to an https:// address",
		},
		"basic authentication with a UNIX socket": {
			provider: dhcp4Block("address", socket, "username", "admin", "password", "secret"),
			message:  "`password` applies only to an http:// or https:// address",
		},
		"client key from the environment with a UNIX socket": {
			environment: map[string]string{"KEA_DHCP4_CLIENT_KEY": "anything"},
			provider:    dhcp4Block("address", socket),
			message:     "ignore KEA_DHCP4_CLIENT_KEY",
		},
		"user name from the environment with a UNIX socket": {
			environment: map[string]string{"KEA_DHCP4_USERNAME": "admin"},
			provider:    dhcp4Block("address", socket),
			message:     "ignore KEA_DHCP4_USERNAME",
		},
		"client certificate without a key": {
			provider: dhcp4Block("address", https, "client_cert", clientCert),
			message:  "Set both `client_cert` and `client_key`, or neither.",
		},
		"client key without a certificate": {
			provider: dhcp4Block("address", https, "client_key", clientKey),
			message:  "Set both `client_cert` and `client_key`, or neither.",
		},
		"CA certificate that is a path": {
			provider: dhcp4Block("address", https, "ca_cert", "/etc/kea/ca.pem"),
			message:  "There is no certificate in PEM format in `ca_cert`",
		},
		"key of another certificate": {
			provider: dhcp4Block("address", https, "client_cert", clientCert,
				"client_key", testCert(t, "other-client.key")),
			message: "private key does not match public key",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			clearConnectionEnv(t)

			for key, value := range tc.environment {
				t.Setenv(key, value)
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: tc.provider + otherSubnetReservation, PlanOnly: true, ExpectError: errorText(tc.message)},
				},
			})
		})
	}
}

// keyLines are the lines of a private key. A log or an error may escape or wrap
// the key, so each line is searched on its own.
func keyLines(key string) []string {
	var lines []string

	for line := range strings.Lines(key) {
		if !strings.HasPrefix(line, "-----") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}

	return lines
}

func TestAccProviderRefusedPrivateKeyStaysSecret(t *testing.T) {
	key := testCert(t, "other-client.key")
	logFile := filepath.Join(t.TempDir(), "terraform.log")

	clearConnectionEnv(t)
	t.Setenv("KEA_DHCP4_CLIENT_KEY", key)
	t.Setenv("TF_LOG", "TRACE")
	t.Setenv("TF_ACC_LOG_PATH", logFile)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: dhcp4Block("address", keaTLSCertAddress, "client_cert", testCert(t, "client.pem")) +
				otherSubnetReservation,
			PlanOnly:    true,
			ExpectError: errorText("private key does not match public key"),
		}},
	})

	logs, err := os.ReadFile(logFile) //nolint:gosec // a path this test chose
	require.NoError(t, err)
	require.Contains(t, string(logs), "private key does not match public key", "the logs weren't captured")

	for i, line := range keyLines(key) {
		assert.NotContains(t, string(logs), line, "line %d of the key is in the logs", i)
	}
}

func TestAccProviderPrivateKeyStaysSecret(t *testing.T) {
	cases := map[string]struct {
		subnet    int
		configure func(t *testing.T, ca, cert, key string) string
		checkPlan bool
	}{
		"from the environment": {19, func(t *testing.T, ca, cert, key string) string {
			t.Setenv("KEA_DHCP4_ADDRESS", keaTLSCertAuthAddress)
			t.Setenv("KEA_DHCP4_USERNAME", "leakcheck")
			t.Setenv("KEA_DHCP4_PASSWORD", leakPassword)
			t.Setenv("KEA_DHCP4_CA_CERT", ca)
			t.Setenv("KEA_DHCP4_CLIENT_CERT", cert)
			t.Setenv("KEA_DHCP4_CLIENT_KEY", key)

			return providerBlock("")
		}, true},
		"from sensitive variables": {19, func(t *testing.T, ca, cert, key string) string {
			t.Setenv("TF_VAR_password", leakPassword)
			t.Setenv("TF_VAR_client_key", key)

			return fmt.Sprintf(`
variable "password" {
  type      = string
  sensitive = true
}

variable "client_key" {
  type      = string
  sensitive = true
}

provider "kea" {
  dhcp4 {
    address     = %q
    username    = "leakcheck"
    password    = var.password
    ca_cert     = %q
    client_cert = %q
    client_key  = var.client_key
  }
}
`, keaTLSCertAuthAddress, ca, cert)
		}, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			key := testCert(t, "client.key")

			clearConnectionEnv(t)

			secrets := append(passwordForms(), keyLines(key)...)
			require.Greater(t, len(secrets), 10)

			config := tc.configure(t, testCert(t, "ca.pem"), testCert(t, "client.pem"), key)
			assertSecretsStayOut(t, config, tc.subnet, secrets, tc.checkPlan)
		})
	}
}
