package client

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
)

// defaultSpace is the space of the standard DHCPv4 options.
const defaultSpace = "dhcp4"

// DHCPOption is a DHCP option. It is identified by its Name, its Code or both, within
// its Space, where an empty Space means dhcp4.
type DHCPOption struct {
	Name  string `json:"name,omitempty"`
	Code  *uint8 `json:"code,omitempty"`
	Space string `json:"space,omitempty"`
	Data  string `json:"data,omitempty"`
	// CSVFormat says whether Data is written as the option's type rather than as
	// hexadecimal. Nil leaves it to the server.
	CSVFormat  *bool `json:"csv-format,omitempty"`
	AlwaysSend bool  `json:"always-send"`
	NeverSend  bool  `json:"never-send"`
}

// identifies reports whether found, which has a name and a code as far as the
// server knows them, is the option o refers to.
func (o DHCPOption) identifies(found DHCPOption) bool {
	return cmp.Or(o.Space, defaultSpace) == cmp.Or(found.Space, defaultSpace) &&
		(o.Name == "" || o.Name == found.Name) &&
		(o.Code == nil || found.Code != nil && *o.Code == *found.Code)
}

// Matches reports whether found is o with the same settings, whatever the
// notation and whether or not o spells out the server's defaults.
func (o DHCPOption) Matches(found DHCPOption) bool {
	if !o.identifies(found) || !o.sameSettings(found) {
		return false
	}

	// The format means nothing without data.
	if found.Data == "" || found.CSVFormat == nil {
		return true
	}

	csvFormat := found.DefaultCSVFormat()
	if o.CSVFormat != nil {
		csvFormat = *o.CSVFormat
	}

	return csvFormat == *found.CSVFormat
}

// DefaultCSVFormat is the format the server gives the data of o, as it reports o,
// when nothing sets it: an option it has a name for is written as its type.
func (o DHCPOption) DefaultCSVFormat() bool {
	return o.Name != ""
}

func (o DHCPOption) sameSettings(found DHCPOption) bool {
	return o.HasData(found) && o.AlwaysSend == found.AlwaysSend && o.NeverSend == found.NeverSend
}

// HasData reports whether found holds the data of o. The server rewrites
// hexadecimal data in its own notation.
func (o DHCPOption) HasData(found DHCPOption) bool {
	if o.Data == found.Data {
		return true
	}

	if found.CSVFormat == nil || *found.CSVFormat {
		return false
	}

	written, ok := hexData(o.Data)
	reported, reportedOK := hexData(found.Data)

	return ok && reportedOK && bytes.Equal(written, reported)
}

// IsHexData reports whether the server can read data as hexadecimal.
func IsHexData(data string) bool {
	_, ok := hexData(data)

	return ok
}

// hexData reads the notations Kea accepts for an option in hexadecimal: quoted
// text, octets separated by colons or spaces, and digits with an optional 0x.
func hexData(data string) ([]byte, bool) {
	// Kea trims around the quotes and inside them.
	if quoted := strings.TrimSpace(data); len(quoted) > 2 && quoted[0] == '\'' && quoted[len(quoted)-1] == '\'' {
		return []byte(strings.TrimSpace(quoted[1 : len(quoted)-1])), true
	}

	for _, separator := range []string{":", " "} {
		if !strings.Contains(data, separator) {
			continue
		}

		var decoded []byte

		for octet := range strings.SplitSeq(data, separator) {
			if len(octet) == 1 {
				octet = "0" + octet
			}

			value, err := hex.DecodeString(octet)
			if err != nil || len(value) != 1 {
				return nil, false
			}

			decoded = append(decoded, value[0])
		}

		return decoded, true
	}

	digits := strings.TrimPrefix(data, "0x")
	if len(digits)%2 == 1 {
		digits = "0" + digits
	}

	decoded, err := hex.DecodeString(digits)

	return decoded, err == nil
}

// PairDHCPOptions returns, for each of wanted, the index of the option in found
// that it is, or -1. Each of found is paired once.
func PairDHCPOptions(wanted, found []DHCPOption) []int {
	pairs, _ := pairDHCPOptions(wanted, found, make([]settings, len(found)))

	return pairs
}

// pairDHCPOptions pairs the options with the same settings first, then those with
// the same data, then the rest. others holds the settings of each of found that
// DHCPOption doesn't have. unclear is the index of one of wanted whose pair could
// as well have other settings, or -1.
func pairDHCPOptions(wanted, found []DHCPOption, others []settings) (pairs []int, unclear int) {
	pairs, unclear = make([]int, len(wanted)), -1
	for i := range pairs {
		pairs[i] = -1
	}

	paired := make([]bool, len(found))
	interchangeable := func(j, k int) bool {
		return maps.EqualFunc(others[j], others[k], func(a, b json.RawMessage) bool { return bytes.Equal(a, b) })
	}

	for _, alike := range []func(DHCPOption, DHCPOption) bool{
		DHCPOption.sameSettings,
		DHCPOption.HasData,
		func(DHCPOption, DHCPOption) bool { return true },
	} {
		fits := func(option DHCPOption, j int) bool {
			return !paired[j] && option.identifies(found[j]) && alike(option, found[j])
		}

		for i, option := range wanted {
			if pairs[i] >= 0 {
				continue
			}

			for j := range found {
				switch {
				case !fits(option, j):
				case pairs[i] < 0:
					pairs[i] = j
				case !interchangeable(pairs[i], j):
					unclear = i
				}
			}

			j := pairs[i]
			if j < 0 {
				continue
			}

			if len(others[j]) > 0 && contested(wanted[i:], pairs[i:], j, len(found),
				func(option DHCPOption, k int) bool { return fits(option, k) && interchangeable(j, k) }) {
				unclear = i
			}

			paired[j] = true
		}
	}

	return pairs, unclear
}

// contested reports whether more options claim the one just paired than there are
// like it to go round. The first of wanted is the one that got it, at index
// paired of found options, and pairs are those of wanted.
func contested(wanted []DHCPOption, pairs []int, paired, found int, alike func(DHCPOption, int) bool) bool {
	claims, supply := 1, 0

	for i, option := range wanted[1:] {
		if pairs[i+1] < 0 && alike(option, paired) {
			claims++
		}
	}

	for j := range found {
		if alike(wanted[0], j) {
			supply++
		}
	}

	return claims > supply
}

// mergeOptions gives each wanted option the settings DHCPOption doesn't have,
// such as the client classes, of the option it was.
func mergeOptions(subnet settings, wanted []DHCPOption) ([]any, error) {
	var (
		current []settings
		found   []DHCPOption
	)

	if err := errors.Join(decode(subnet, "option-data", &current), decode(subnet, "option-data", &found)); err != nil {
		return nil, err
	}

	others := make([]settings, len(current))
	for j, option := range current {
		others[j] = otherSettings(option)
	}

	pairs, unclear := pairDHCPOptions(wanted, found, others)
	if unclear >= 0 {
		return nil, &RefusedError{Setting: "option-data", Reason: fmt.Sprintf(
			"the new values don't say which of the options %s keeps the client classes or user context it has "+
				"on the server. Change one of them in each apply. If that isn't enough, remove them, which drops "+
				"those settings, and apply before adding them again", optionLabel(wanted[unclear]))}
	}

	merged := make([]any, len(wanted))

	for i, option := range wanted {
		encoded, err := json.Marshal(option)
		if err != nil {
			return nil, err
		}

		var sent settings
		if err := json.Unmarshal(encoded, &sent); err != nil {
			return nil, err
		}

		if j := pairs[i]; j >= 0 {
			maps.Copy(sent, others[j])
		}

		merged[i] = sent
	}

	return merged, nil
}

// otherSettings are the settings of an option that DHCPOption doesn't have.
func otherSettings(option settings) settings {
	other := maps.Clone(option)
	for _, key := range []string{"name", "code", "space", "data", "csv-format", "always-send", "never-send"} {
		delete(other, key)
	}

	return other
}

func optionLabel(o DHCPOption) string {
	if o.Name != "" {
		return o.Name
	}

	return fmt.Sprintf("with code %d", *o.Code)
}
