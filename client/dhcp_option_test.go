package client_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gringolito/terraform-provider-kea/client"
)

func TestFindSubnetOptions(t *testing.T) {
	// As config-get reports a named option and one Kea has no definition for.
	subnet := `{"id": 1, "subnet": "10.0.0.0/24", "option-data": [
		{"always-send": true, "code": 3, "csv-format": true, "data": "10.0.0.1", "name": "routers",
			"never-send": false, "space": "dhcp4"},
		{"always-send": false, "code": 222, "csv-format": false, "data": "0102", "never-send": true,
			"space": "dhcp4"}]}`
	kea := &fakeKea{replies: map[string][]string{"config-get": {configReply(subnet, "")}}}

	found, err := newClient(t, kea).FindSubnet(t.Context(), 1)

	require.NoError(t, err)
	assert.Equal(t, []client.DHCPOption{
		{Name: "routers", Code: new(uint8(3)), Space: "dhcp4", Data: "10.0.0.1", CSVFormat: new(true), AlwaysSend: true},
		{Code: new(uint8(222)), Space: "dhcp4", Data: "0102", CSVFormat: new(false), NeverSend: true},
	}, found.Options)
}

func TestAddSubnetWithOptions(t *testing.T) {
	kea := &fakeKea{}
	subnet := client.Subnet{ID: 1, Prefix: "10.0.0.0/24", Options: []client.DHCPOption{
		{Name: "routers", Data: "10.0.0.1"},
		{Code: new(uint8(0)), Space: "vendor-4491", Data: "01", CSVFormat: new(false), AlwaysSend: true},
	}}

	require.NoError(t, newClient(t, kea).AddSubnet(t.Context(), subnet))

	assertRequests(t, kea, `{"command": "subnet4-add", "arguments": {"subnet4": [
		{"id": 1, "subnet": "10.0.0.0/24", "option-data": [
			{"name": "routers", "data": "10.0.0.1", "always-send": false, "never-send": false},
			{"code": 0, "space": "vendor-4491", "data": "01", "csv-format": false,
				"always-send": true, "never-send": false}]}]}}`, writeSubnet)
}

func TestSetSubnetOptions(t *testing.T) {
	const (
		routers = `{"code": 3, "name": "routers", "space": "dhcp4", "data": "10.0.0.1", "csv-format": true,
			"user-context": {"option": 1}}`
		forA = `{"code": 6, "name": "domain-name-servers", "space": "dhcp4", "data": "10.0.0.2",
			"csv-format": true, "client-classes": ["a"]}`
		forB = `{"code": 6, "name": "domain-name-servers", "space": "dhcp4", "data": "10.0.0.3",
			"csv-format": true, "client-classes": ["b"]}`
		vendor = `{"code": 3, "space": "vendor-4491", "data": "0A0B", "csv-format": false,
			"user-context": {"option": 2}}`
	)

	config := configReply(`{"id": 1, "subnet": "10.0.0.0/24", "option-data": [`+
		routers+`,`+forA+`,`+forB+`,`+vendor+`]}`, "")

	cases := map[string]struct {
		options []client.DHCPOption
		sent    string
	}{
		"changed options keep what isn't managed": {
			[]client.DHCPOption{
				{Code: new(uint8(3)), Data: "10.0.0.9"},
				{Code: new(uint8(3)), Space: "vendor-4491", Data: "0c"},
			},
			`[{"code": 3, "data": "10.0.0.9", "always-send": false, "never-send": false,
				"user-context": {"option": 1}},
			{"code": 3, "space": "vendor-4491", "data": "0c", "always-send": false, "never-send": false,
				"user-context": {"option": 2}}]`,
		},
		"options sharing a code are told apart by their data": {
			[]client.DHCPOption{
				{Name: "domain-name-servers", Data: "10.0.0.3"},
				{Name: "domain-name-servers", Data: "10.0.0.2"},
			},
			`[{"name": "domain-name-servers", "data": "10.0.0.3", "always-send": false, "never-send": false,
				"client-classes": ["b"]},
			{"name": "domain-name-servers", "data": "10.0.0.2", "always-send": false, "never-send": false,
				"client-classes": ["a"]}]`,
		},
		// Hexadecimal data is the same option however it is written.
		"hexadecimal data matches in any notation": {
			[]client.DHCPOption{{Code: new(uint8(3)), Space: "vendor-4491", Data: "0a:0b"}},
			`[{"code": 3, "space": "vendor-4491", "data": "0a:0b", "always-send": false, "never-send": false,
				"user-context": {"option": 2}}]`,
		},
		"removing one of two that share a code keeps the other's": {
			[]client.DHCPOption{{Name: "domain-name-servers", Data: "10.0.0.3"}},
			`[{"name": "domain-name-servers", "data": "10.0.0.3", "always-send": false, "never-send": false,
				"client-classes": ["b"]}]`,
		},
		"changing one of two that share a code keeps both's": {
			[]client.DHCPOption{
				{Name: "domain-name-servers", Data: "10.0.0.9"},
				{Name: "domain-name-servers", Data: "10.0.0.2"},
			},
			`[{"name": "domain-name-servers", "data": "10.0.0.9", "always-send": false, "never-send": false,
				"client-classes": ["b"]},
			{"name": "domain-name-servers", "data": "10.0.0.2", "always-send": false, "never-send": false,
				"client-classes": ["a"]}]`,
		},
		"an option of another space isn't the same": {
			[]client.DHCPOption{{Code: new(uint8(3)), Space: "vendor-4491", Data: "0A0B"}},
			`[{"code": 3, "space": "vendor-4491", "data": "0A0B", "always-send": false, "never-send": false,
				"user-context": {"option": 2}}]`,
		},
		"a second option with a code doesn't copy the first": {
			[]client.DHCPOption{{Name: "routers", Data: "10.0.0.1"}, {Name: "routers", Data: "10.0.0.8"}},
			`[{"name": "routers", "data": "10.0.0.1", "always-send": false, "never-send": false,
				"user-context": {"option": 1}},
			{"name": "routers", "data": "10.0.0.8", "always-send": false, "never-send": false}]`,
		},
		"options told apart by their data keep their settings with another flag": {
			[]client.DHCPOption{
				{Name: "domain-name-servers", Data: "10.0.0.2", AlwaysSend: true},
				{Name: "domain-name-servers", Data: "10.0.0.3", AlwaysSend: true},
			},
			`[{"name": "domain-name-servers", "data": "10.0.0.2", "always-send": true, "never-send": false,
				"client-classes": ["a"]},
			{"name": "domain-name-servers", "data": "10.0.0.3", "always-send": true, "never-send": false,
				"client-classes": ["b"]}]`,
		},
		"a new option starts with only what is set": {
			[]client.DHCPOption{{Name: "domain-name", Data: "example.org"}},
			`[{"name": "domain-name", "data": "example.org", "always-send": false, "never-send": false}]`,
		},
		"no options removes them all": {nil, `[]`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{"config-get": {config}}}
			subnet := client.Subnet{ID: 1, Prefix: "10.0.0.0/24", Options: tc.options}

			require.NoError(t, newClient(t, kea).SetSubnet(t.Context(), subnet))

			assertRequests(t, kea, `{"command": "config-get"}`,
				`{"command": "subnet4-update", "arguments": {"subnet4": [
					{"id": 1, "subnet": "10.0.0.0/24", "pools": [], "option-data": `+tc.sent+`}]}}`, writeSubnet)
		})
	}

	refusals := map[string][]client.DHCPOption{
		"one left of two": {{Name: "domain-name-servers", Data: "10.0.0.4"}},
		"both changed": {
			{Name: "domain-name-servers", Data: "10.0.0.4"},
			{Name: "domain-name-servers", Data: "10.0.0.5"},
		},
		"two for one with settings of its own": {
			{Name: "routers", Data: "10.0.0.8"},
			{Name: "routers", Data: "10.0.0.9"},
		},
	}

	for name, options := range refusals {
		t.Run("refused: "+name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{"config-get": {config}}}
			subnet := client.Subnet{ID: 1, Prefix: "10.0.0.0/24", Options: options}

			err := newClient(t, kea).SetSubnet(t.Context(), subnet)

			var refused *client.RefusedError

			require.ErrorAs(t, err, &refused)
			assert.Equal(t, "option-data", refused.Setting)
			require.ErrorContains(t, err, "which of the options "+options[0].Name+" keeps")
			assert.Equal(t, []string{"config-get"}, kea.commands(t))
		})
	}
}

// Options that share their data and a code are told apart by their flags.
func TestSetSubnetOptionsWithTheSameData(t *testing.T) {
	option := func(alwaysSend bool, others string) string {
		return fmt.Sprintf(`{"code": 3, "name": "routers", "space": "dhcp4", "data": "10.0.0.1",
			"always-send": %t%s}`, alwaysSend, others)
	}
	config := func(first, second string) string {
		return configReply(`{"id": 1, "subnet": "10.0.0.0/24", "option-data": [`+first+`,`+second+`]}`, "")
	}
	routers := client.DHCPOption{Name: "routers", Data: "10.0.0.1"}
	sent := `{"id": 1, "subnet": "10.0.0.0/24", "pools": [], "option-data": [
		{"name": "routers", "data": "10.0.0.1", "always-send": %t, "never-send": false%s}]}`

	t.Run("the one with the same flags keeps its settings", func(t *testing.T) {
		kea := &fakeKea{replies: map[string][]string{"config-get": {
			config(option(false, `, "client-classes": ["a"]`), option(true, `, "client-classes": ["b"]`)),
		}}}
		wanted := routers
		wanted.AlwaysSend = true

		require.NoError(t, newClient(t, kea).SetSubnet(t.Context(),
			client.Subnet{ID: 1, Prefix: "10.0.0.0/24", Options: []client.DHCPOption{wanted}}))

		assertRequests(t, kea, `{"command": "config-get"}`, `{"command": "subnet4-update", "arguments": {"subnet4": [`+
			fmt.Sprintf(sent, true, `, "client-classes": ["b"]`)+`]}}`, writeSubnet)
	})

	t.Run("without one they are refused", func(t *testing.T) {
		kea := &fakeKea{replies: map[string][]string{"config-get": {
			config(option(true, `, "client-classes": ["a"]`), option(true, `, "client-classes": ["b"]`)),
		}}}

		err := newClient(t, kea).SetSubnet(t.Context(),
			client.Subnet{ID: 1, Prefix: "10.0.0.0/24", Options: []client.DHCPOption{routers}})

		var refused *client.RefusedError

		require.ErrorAs(t, err, &refused)
	})

	t.Run("without settings of their own either will do", func(t *testing.T) {
		kea := &fakeKea{replies: map[string][]string{"config-get": {config(option(true, ""), option(true, ""))}}}

		require.NoError(t, newClient(t, kea).SetSubnet(t.Context(),
			client.Subnet{ID: 1, Prefix: "10.0.0.0/24", Options: []client.DHCPOption{routers}}))

		assertRequests(t, kea, `{"command": "config-get"}`, `{"command": "subnet4-update", "arguments": {"subnet4": [`+
			fmt.Sprintf(sent, false, "")+`]}}`, writeSubnet)
	})
}

func TestSetSubnetOptionsChangesThatNeedNoChoice(t *testing.T) {
	routers := func(data, others string) string {
		return fmt.Sprintf(`{"code": 3, "name": "routers", "space": "dhcp4", "data": %q%s}`, data, others)
	}
	sent := func(data, others string) string {
		return fmt.Sprintf(`{"name": "routers", "data": %q, "always-send": false, "never-send": false%s}`, data, others)
	}
	classes := `, "client-classes": ["a"]`
	cases := map[string]struct {
		current, sent string
	}{
		"two with the same settings of their own": {
			routers("10.0.0.1", classes) + `,` + routers("10.0.0.2", classes),
			sent("10.0.0.8", classes) + `,` + sent("10.0.0.9", classes),
		},
		"one without settings of its own becoming two": {
			routers("10.0.0.1", ""),
			sent("10.0.0.8", "") + `,` + sent("10.0.0.9", ""),
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kea := &fakeKea{replies: map[string][]string{"config-get": {
				configReply(`{"id": 1, "subnet": "10.0.0.0/24", "option-data": [`+tc.current+`]}`, ""),
			}}}

			require.NoError(t, newClient(t, kea).SetSubnet(t.Context(), client.Subnet{
				ID: 1, Prefix: "10.0.0.0/24",
				Options: []client.DHCPOption{{Name: "routers", Data: "10.0.0.8"}, {Name: "routers", Data: "10.0.0.9"}},
			}))

			assertRequests(t, kea, `{"command": "config-get"}`, `{"command": "subnet4-update", "arguments": {"subnet4": [
				{"id": 1, "subnet": "10.0.0.0/24", "pools": [], "option-data": [`+tc.sent+`]}]}}`, writeSubnet)
		})
	}
}

func TestDHCPOptionMatches(t *testing.T) {
	routers := client.DHCPOption{
		Name: "routers", Code: new(uint8(3)), Space: "dhcp4", Data: "10.0.0.1", CSVFormat: new(true),
	}
	unnamed := client.DHCPOption{Code: new(uint8(222)), Space: "dhcp4", Data: "0A0B", CSVFormat: new(false)}
	cases := map[string]struct {
		written, found client.DHCPOption
		matches        bool
	}{
		"by name":               {client.DHCPOption{Name: "routers", Data: "10.0.0.1"}, routers, true},
		"by code":               {client.DHCPOption{Code: new(uint8(3)), Data: "10.0.0.1"}, routers, true},
		"with defaults":         {client.DHCPOption{Name: "routers", Space: "dhcp4", Data: "10.0.0.1"}, routers, true},
		"hexadecimal otherwise": {client.DHCPOption{Code: new(uint8(222)), Data: "0a:0b"}, unnamed, true},
		"other data":            {client.DHCPOption{Name: "routers", Data: "10.0.0.2"}, routers, false},
		"another flag":          {client.DHCPOption{Name: "routers", Data: "10.0.0.1", NeverSend: true}, routers, false},
		"another format":        {client.DHCPOption{Name: "routers", Data: "10.0.0.1", CSVFormat: new(false)}, routers, false},
		"another space":         {client.DHCPOption{Name: "routers", Space: "local", Data: "10.0.0.1"}, routers, false},
		"the default format back": {
			client.DHCPOption{Name: "routers", Data: "0A000001"},
			client.DHCPOption{Name: "routers", Data: "0A000001", CSVFormat: new(false)},
			false,
		},
		"a format without data": {
			client.DHCPOption{Name: "routers", CSVFormat: new(true)},
			client.DHCPOption{Name: "routers", CSVFormat: new(false)},
			true,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.matches, tc.written.Matches(tc.found))
		})
	}
}

func TestDHCPOptionHasData(t *testing.T) {
	hex := client.DHCPOption{Data: "0A0B", CSVFormat: new(false)}
	cases := map[string]struct {
		data  string
		found client.DHCPOption
		same  bool
	}{
		"as written":                 {"0A0B", hex, true},
		"lower case":                 {"0a0b", hex, true},
		"with a prefix":              {"0x0a0b", hex, true},
		"with colons":                {"0a:0b", hex, true},
		"with spaces":                {"a b", hex, true},
		"an odd number of digits":    {"a0b", hex, true},
		"quoted text":                {"'hi'", client.DHCPOption{Data: "6869", CSVFormat: new(false)}, true},
		"spaces around quoted text":  {" 'hi' ", client.DHCPOption{Data: "6869", CSVFormat: new(false)}, true},
		"spaces inside the quotes":   {"' hi '", client.DHCPOption{Data: "6869", CSVFormat: new(false)}, true},
		"other bytes":                {"0a0c", hex, false},
		"not hexadecimal":            {"0a-0b", hex, false},
		"text that looks like hex":   {"0a0b", client.DHCPOption{Data: "0A0B", CSVFormat: new(true)}, false},
		"text without a format flag": {"0a0b", client.DHCPOption{Data: "0A0B"}, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.same, client.DHCPOption{Data: tc.data}.HasData(tc.found))
		})
	}
}
