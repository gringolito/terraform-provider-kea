package provider_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gringolito/terraform-provider-kea/provider"
)

// The servers of docker-compose.yml.
const (
	keaAddress            = "http://127.0.0.1:8000"
	keaAuthAddress        = "http://127.0.0.1:8001"
	keaNoHooksAddress     = "http://127.0.0.1:8002"
	keaTLSAuthAddress     = "https://127.0.0.1:8003"
	keaTLSCertAddress     = "https://127.0.0.1:8004"
	keaTLSCertAuthAddress = "https://127.0.0.1:8005"
	// keaSocketRelay carries bytes to and from the UNIX socket of Kea.
	keaSocketRelay   = "127.0.0.1:8006"
	keaLeasesAddress = "http://127.0.0.1:8010"

	keaConfigFile = "/etc/kea/test-dhcp4.conf"

	providerConfig = `
provider "kea" {
  dhcp4 {
    address = "` + keaAddress + `"
  }
}
`
)

var protoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"kea": providerserver.NewProtocol6WithError(provider.New("test")()),
}

type answer struct {
	Result    int            `json:"result"`
	Text      string         `json:"text"`
	Arguments map[string]any `json:"arguments"`
}

// send talks to Kea without going through the client under test.
func send(t *testing.T, command string, arguments any) answer {
	t.Helper()

	return sendTo(t, keaAddress, command, arguments)
}

func sendTo(t *testing.T, address, command string, arguments any) answer {
	t.Helper()

	body, err := json.Marshal(map[string]any{"command": command, "arguments": arguments})
	require.NoError(t, err)

	if arguments == nil {
		body = []byte(`{"command": "` + command + `"}`)
	}

	// Cleanups send commands too, after the test context is canceled.
	req, err := http.NewRequestWithContext(context.WithoutCancel(t.Context()), http.MethodPost, address,
		bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	var answers []answer

	require.NoError(t, json.NewDecoder(resp.Body).Decode(&answers))
	require.Len(t, answers, 1)

	return answers[0]
}

func mustSend(t *testing.T, command string, arguments any) answer {
	t.Helper()

	a := send(t, command, arguments)
	require.Zero(t, a.Result, "%s: %s", command, a.Text)

	return a
}

func addReservation(t *testing.T, reservation map[string]any) {
	t.Helper()

	mustSend(t, "reservation-add", map[string]any{"reservation": reservation, "operation-target": "memory"})
}

func deleteReservation(t *testing.T, subnetID int, identifierType, identifier string) {
	t.Helper()

	mustSend(t, "reservation-del", map[string]any{
		"subnet-id": subnetID, "identifier-type": identifierType, "identifier": identifier, "operation-target": "memory",
	})
}

func compose(ctx context.Context, t *testing.T, args ...string) []byte {
	t.Helper()

	args = append([]string{"compose", "--file", "../docker-compose.yml"}, args...)
	cmd := exec.CommandContext(ctx, "docker", args...) //nolint:gosec // only the tests choose the arguments

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	output, err := cmd.Output()
	require.NoError(t, err, stderr.String())

	return output
}

func runningConfig(t *testing.T) map[string]any {
	t.Helper()

	return mustSend(t, "config-get", nil).Arguments
}

func savedConfig(t *testing.T) map[string]any {
	t.Helper()

	var config map[string]any

	// Tests running in parallel save too, and a read can catch the file half written.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		config = nil
		require.NoError(c, json.Unmarshal(compose(t.Context(), t, "exec", "-T", "kea", "cat", keaConfigFile), &config))
	}, time.Minute, 100*time.Millisecond)

	return config
}

// reservations returns those of one subnet, by identifier as Kea writes it.
func reservations(t *testing.T, config map[string]any, subnetID int) map[string]map[string]any {
	t.Helper()

	var decoded struct {
		Dhcp4 struct {
			Subnet4 []struct {
				ID           int              `json:"id"`
				Reservations []map[string]any `json:"reservations"`
			} `json:"subnet4"`
		}
	}

	encoded, err := json.Marshal(config)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(encoded, &decoded))

	found := map[string]map[string]any{}

	for _, subnet := range decoded.Dhcp4.Subnet4 {
		if subnet.ID != subnetID {
			continue
		}

		for _, reservation := range subnet.Reservations {
			identifier, ok := cmp.Or(reservation["hw-address"], reservation["client-id"], reservation["duid"]).(string)
			require.True(t, ok)

			found[identifier] = reservation
		}
	}

	return found
}

// checkReservation asserts the address and host name that both the running and
// the saved configuration hold for one reservation. Empty means it has none.
func checkReservation(t *testing.T, subnetID int, hwAddress, ipAddress, hostname string) func(*terraform.State) error {
	return func(*terraform.State) error {
		t.Helper()

		for name, config := range map[string]map[string]any{"running": runningConfig(t), "saved": savedConfig(t)} {
			found := reservations(t, config, subnetID)[hwAddress]
			require.NotNil(t, found, "%s configuration has no reservation for %s in subnet %d", name, hwAddress, subnetID)

			for key, expected := range map[string]string{"ip-address": ipAddress, "hostname": hostname} {
				actual, _ := found[key].(string)
				assert.Equal(t, expected, actual, "%s of %s in subnet %d, %s configuration", key, hwAddress, subnetID, name)
			}
		}

		return nil
	}
}

func checkSubnetEmpty(t *testing.T, subnetID int) func(*terraform.State) error {
	return func(*terraform.State) error {
		t.Helper()

		assert.Empty(t, reservations(t, runningConfig(t), subnetID), "subnet %d, running configuration", subnetID)
		assert.Empty(t, reservations(t, savedConfig(t), subnetID), "subnet %d, saved configuration", subnetID)

		return nil
	}
}

func breakConfigWrite(t *testing.T) (repair func()) {
	t.Helper()

	// Cleanup runs after the test context is canceled.
	ctx := context.WithoutCancel(t.Context())
	compose(ctx, t, "exec", "-T", "kea", "sh", "-c",
		"mv "+keaConfigFile+" "+keaConfigFile+".bak && mkdir "+keaConfigFile)

	repair = sync.OnceFunc(func() {
		compose(ctx, t, "exec", "-T", "kea", "sh", "-c",
			"rmdir "+keaConfigFile+" && mv "+keaConfigFile+".bak "+keaConfigFile)
	})
	t.Cleanup(repair)

	return repair
}

func restartKea(t *testing.T) {
	t.Helper()

	compose(t.Context(), t, "restart", "kea")
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, keaAddress,
			strings.NewReader(`{"command": "version-get"}`))
		require.NoError(c, err)
		req.Header.Set("Content-Type", "application/json")

		resp, err := http.DefaultClient.Do(req)
		require.NoError(c, err)
		require.NoError(c, resp.Body.Close())
	}, 30*time.Second, 200*time.Millisecond)
}

// flakyProxy relays commands to Kea. While broken, the answer to reservation-del
// is lost and config-write doesn't reach the server.
type flakyProxy struct {
	broken atomic.Bool
}

func (p *flakyProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		panic(http.ErrAbortHandler)
	}

	broken := p.broken.Load()
	if broken && bytes.Contains(body, []byte(`"config-write"`)) {
		panic(http.ErrAbortHandler)
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, keaAddress, bytes.NewReader(body))
	if err != nil {
		panic(http.ErrAbortHandler)
	}

	req.Header = r.Header

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(http.ErrAbortHandler)
	}

	defer func() { _ = resp.Body.Close() }()

	if broken && bytes.Contains(body, []byte(`"reservation-del"`)) {
		panic(http.ErrAbortHandler)
	}

	_, _ = io.Copy(w, resp.Body)
}

// errorText matches a diagnostic message that Terraform may have wrapped over several lines.
func errorText(message string) *regexp.Regexp {
	words := strings.Fields(message)
	for i, word := range words {
		words[i] = regexp.QuoteMeta(word)
	}

	return regexp.MustCompile(strings.Join(words, `\s+`))
}
