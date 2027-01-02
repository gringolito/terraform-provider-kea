package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
)

// Lifetimes are the lease lifetimes of a subnet, in seconds. A nil one is inherited.
type Lifetimes struct {
	ValidLifetime    *int64 `json:"valid-lifetime,omitempty"`
	MinValidLifetime *int64 `json:"min-valid-lifetime,omitempty"`
	MaxValidLifetime *int64 `json:"max-valid-lifetime,omitempty"`
}

// DDNS is how the server handles DNS updates for a subnet. A nil setting is inherited.
type DDNS struct {
	SendUpdates            *bool    `json:"ddns-send-updates,omitempty"`
	OverrideNoUpdate       *bool    `json:"ddns-override-no-update,omitempty"`
	OverrideClientUpdate   *bool    `json:"ddns-override-client-update,omitempty"`
	ReplaceClientName      *string  `json:"ddns-replace-client-name,omitempty"`
	GeneratedPrefix        *string  `json:"ddns-generated-prefix,omitempty"`
	QualifyingSuffix       *string  `json:"ddns-qualifying-suffix,omitempty"`
	UpdateOnRenew          *bool    `json:"ddns-update-on-renew,omitempty"`
	ConflictResolutionMode *string  `json:"ddns-conflict-resolution-mode,omitempty"`
	TTLPercent             *float64 `json:"ddns-ttl-percent,omitempty"`
	TTL                    *int64   `json:"ddns-ttl,omitempty"`
	TTLMin                 *int64   `json:"ddns-ttl-min,omitempty"`
	TTLMax                 *int64   `json:"ddns-ttl-max,omitempty"`
}

// InheritedLifetimes tells which lifetimes of a subnet have the value it would
// have without setting them. Kea reports such a value the same way as a set one.
type InheritedLifetimes struct {
	ValidLifetime    bool
	MinValidLifetime bool
	MaxValidLifetime bool
}

// overrideKeys are the Kea names of the fields of Lifetimes and DDNS.
var overrideKeys = []string{
	"valid-lifetime", "min-valid-lifetime", "max-valid-lifetime",
	"ddns-send-updates", "ddns-override-no-update", "ddns-override-client-update", "ddns-replace-client-name",
	"ddns-generated-prefix", "ddns-qualifying-suffix", "ddns-update-on-renew", "ddns-conflict-resolution-mode",
	"ddns-ttl-percent", "ddns-ttl", "ddns-ttl-min", "ddns-ttl-max",
}

func putOverrides(subnet map[string]any, s Subnet) error {
	var overrides settings

	if err := convert(struct {
		Lifetimes
		DDNS
	}{s.Lifetimes, s.DDNS}, &overrides); err != nil {
		return err
	}

	for key, value := range overrides {
		subnet[key] = value
	}

	// Kea refuses a number without a decimal point here.
	if s.TTLPercent != nil {
		percent := strconv.AppendFloat(nil, *s.TTLPercent, 'g', -1, 64)
		if !bytes.ContainsAny(percent, ".e") {
			percent = append(percent, ".0"...)
		}

		subnet["ddns-ttl-percent"] = json.RawMessage(percent)
	}

	return nil
}

// replaceOverrides makes an update of current set the lifetimes and DDNS settings
// of s, and leave the others to be inherited.
func replaceOverrides(subnet map[string]any, current configuredSubnet, s Subnet) error {
	for _, key := range overrideKeys {
		delete(subnet, key)
	}

	// The server fills a subnet of a shared network that omits a lifetime with the
	// global one instead of the network's.
	if current.shared {
		for _, key := range []string{"valid-lifetime", "min-valid-lifetime", "max-valid-lifetime"} {
			value, ok := current.inherited[key]
			// A bound filled in from the network's valid-lifetime could exclude the
			// one the subnet sets.
			filled := key != "valid-lifetime" && s.ValidLifetime != nil && current.boundUnset(key)

			if ok && !filled {
				subnet[key] = value
			}
		}
	}

	return putOverrides(subnet, s)
}

// boundUnset reports whether neither the shared network nor the global settings
// set a lifetime bound, as far as config-get tells. It reports the network's unset
// bound as equal to its valid-lifetime, so one it does set to that looks unset.
func (s configuredSubnet) boundUnset(key string) bool {
	value, ok := s.inherited[key]

	return s.global[key] == nil && (!ok || bytes.Equal(value, s.inherited["valid-lifetime"]))
}

func readOverrides(found *FoundSubnet, current configuredSubnet) error {
	set, setErr := decodeLifetimes(current.settings)
	inherited, inheritedErr := decodeLifetimes(current.inherited)

	if err := errors.Join(setErr, inheritedErr, convert(current.settings, &found.DDNS)); err != nil {
		return err
	}

	found.Lifetimes = set

	same := func(a, b *int64) bool { return a != nil && b != nil && *a == *b }

	// A bound that the network or the global settings set reaches the subnet.
	// Without one, the subnet has its valid-lifetime.
	inheritedBound := func(found, reported *int64, key string) bool {
		return same(found, reported) || current.boundUnset(key) && same(found, set.ValidLifetime)
	}

	found.InheritedLifetimes = InheritedLifetimes{
		ValidLifetime:    same(set.ValidLifetime, inherited.ValidLifetime),
		MinValidLifetime: inheritedBound(set.MinValidLifetime, inherited.MinValidLifetime, "min-valid-lifetime"),
		MaxValidLifetime: inheritedBound(set.MaxValidLifetime, inherited.MaxValidLifetime, "max-valid-lifetime"),
	}

	return nil
}

func decodeLifetimes(from settings) (Lifetimes, error) {
	var lifetimes Lifetimes

	err := errors.Join(
		decode(from, "valid-lifetime", &lifetimes.ValidLifetime),
		decode(from, "min-valid-lifetime", &lifetimes.MinValidLifetime),
		decode(from, "max-valid-lifetime", &lifetimes.MaxValidLifetime),
	)

	return lifetimes, err
}

// convert reads from into out by way of their JSON forms.
func convert(from, out any) error {
	encoded, err := json.Marshal(from)
	if err != nil {
		return err
	}

	return json.Unmarshal(encoded, out)
}
