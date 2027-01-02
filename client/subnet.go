package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// Subnet is a DHCPv4 subnet. An empty Interface means it is tied to none, and an
// empty Allocator that it inherits one.
type Subnet struct {
	ID        uint32
	Prefix    string
	Interface string
	Allocator string
	Options   []DHCPOption
	// Pools are address ranges in the notations of ParsePoolRange.
	Pools []string
	Lifetimes
	DDNS
}

// FoundSubnet is a subnet as the server has it, where Allocator and Lifetimes are
// always set.
type FoundSubnet struct {
	Subnet

	// InheritedAllocator is the allocator the subnet would have without its own.
	InheritedAllocator string
	InheritedLifetimes InheritedLifetimes
}

// RefusedError is a change the client doesn't send, because the server would
// accept it and lose something.
type RefusedError struct {
	// Setting is the subnet setting at fault, by its Kea name.
	Setting string
	Reason  string
}

func (e *RefusedError) Error() string {
	return e.Reason
}

// PoolRange is the addresses of a pool. Two notations of one pool give equal values.
type PoolRange struct {
	First, Last netip.Addr
}

func (r PoolRange) overlaps(other PoolRange) bool {
	return !r.Last.Less(other.First) && !other.Last.Less(r.First)
}

// ParsePoolRange reads an IPv4 pool, written as 192.0.2.10-192.0.2.20 or 192.0.2.64/26.
func ParsePoolRange(pool string) (PoolRange, error) {
	invalid := fmt.Errorf("%q is not an IPv4 range, such as 192.0.2.10-192.0.2.20 or 192.0.2.64/26", pool)

	if from, to, found := strings.Cut(pool, "-"); found {
		first, err := netip.ParseAddr(strings.TrimSpace(from))
		if err != nil || !first.Is4() {
			return PoolRange{}, invalid
		}

		last, err := netip.ParseAddr(strings.TrimSpace(to))
		if err != nil || !last.Is4() || last.Less(first) {
			return PoolRange{}, invalid
		}

		return PoolRange{first, last}, nil
	}

	address, length, _ := strings.Cut(pool, "/")

	prefix, err := netip.ParsePrefix(strings.TrimSpace(address) + "/" + strings.TrimSpace(length))
	if err != nil || !prefix.Addr().Is4() || prefix != prefix.Masked() {
		return PoolRange{}, invalid
	}

	end := prefix.Addr().As4()
	for bit := prefix.Bits(); bit < 32; bit++ {
		end[bit/8] |= 0x80 >> (bit % 8)
	}

	return PoolRange{prefix.Addr(), netip.AddrFrom4(end)}, nil
}

// FindSubnet returns ErrNotFound when there is no subnet with id.
func (c *Client) FindSubnet(ctx context.Context, id uint32) (FoundSubnet, error) {
	found, err := c.findSubnet(tflog.SetField(ctx, "subnet_id", id), hasID(id))
	if err != nil {
		return FoundSubnet{}, fmt.Errorf("client: find subnet %d: %w", id, err)
	}

	return found, nil
}

// FindSubnetByPrefix returns ErrNotFound when there is no subnet with prefix, host
// bits included: the server tells subnets apart by the prefix as written.
func (c *Client) FindSubnetByPrefix(ctx context.Context, prefix string) (FoundSubnet, error) {
	found, err := c.findSubnet(tflog.SetField(ctx, "subnet", prefix), hasPrefix(prefix))
	if err != nil {
		return FoundSubnet{}, fmt.Errorf("client: find subnet %s: %w", prefix, err)
	}

	return found, nil
}

// AddSubnet creates a subnet and saves the configuration.
func (c *Client) AddSubnet(ctx context.Context, s Subnet) error {
	err := c.write(tflog.SetField(ctx, "subnet_id", s.ID), func(ctx context.Context) error {
		return c.addSubnet(ctx, s)
	})
	if err != nil {
		return fmt.Errorf("client: add subnet %d: %w", s.ID, err)
	}

	return nil
}

// SetSubnet makes the subnet match s, creating it if needed, and saves the
// configuration. Its reservations and the settings unknown to Subnet are kept.
func (c *Client) SetSubnet(ctx context.Context, s Subnet) error {
	err := c.write(tflog.SetField(ctx, "subnet_id", s.ID), func(ctx context.Context) error {
		return c.setSubnet(ctx, s)
	})
	if err != nil {
		return fmt.Errorf("client: set subnet %d: %w", s.ID, err)
	}

	return nil
}

// DeleteSubnet removes a subnet, its reservations included, and saves the
// configuration. A subnet that doesn't exist is not an error.
func (c *Client) DeleteSubnet(ctx context.Context, id uint32) error {
	err := c.write(tflog.SetField(ctx, "subnet_id", id), func(ctx context.Context) error {
		err := c.subnetCommand(ctx, "subnet4-del", map[string]any{"id": id})
		if errors.Is(err, ErrNotFound) {
			return nil
		}

		return err
	})
	if err != nil {
		return fmt.Errorf("client: delete subnet %d: %w", id, err)
	}

	return nil
}

type settings = map[string]json.RawMessage

// configuredSubnet is a subnet as config-get reports it, with what surrounds it.
type configuredSubnet struct {
	settings settings
	// inherited holds what the subnet gets from its shared network and the global settings.
	inherited settings
	global    settings
	shared    bool
}

// subnetMatch picks the subnet being looked for among those of the configuration.
type subnetMatch func(settings) bool

func hasID(id uint32) subnetMatch {
	return func(subnet settings) bool { return string(subnet["id"]) == fmt.Sprint(id) }
}

func hasPrefix(prefix string) subnetMatch {
	return func(subnet settings) bool {
		var found string

		return decode(subnet, "subnet", &found) == nil && found == prefix
	}
}

// yagni: reads the whole configuration for each subnet, because subnet4-get leaves
// out what it inherits from; cache it if plans get slow.
func (c *Client) configuredSubnet(ctx context.Context, match subnetMatch) (configuredSubnet, error) {
	var config struct {
		Dhcp4 settings `json:"Dhcp4"`
	}

	if err := c.command(ctx, "config-get", nil, &config); err != nil {
		return configuredSubnet{}, err
	}

	var (
		subnets  []settings
		networks []settings
	)

	if err := errors.Join(decode(config.Dhcp4, "subnet4", &subnets),
		decode(config.Dhcp4, "shared-networks", &networks)); err != nil {
		return configuredSubnet{}, fmt.Errorf("client: config-get: %w", err)
	}

	if i := slices.IndexFunc(subnets, match); i >= 0 {
		return configuredSubnet{settings: subnets[i], inherited: config.Dhcp4, global: config.Dhcp4}, nil
	}

	for _, network := range networks {
		var members []settings
		if err := decode(network, "subnet4", &members); err != nil {
			return configuredSubnet{}, fmt.Errorf("client: config-get: %w", err)
		}

		if i := slices.IndexFunc(members, match); i >= 0 {
			inherited := maps.Clone(config.Dhcp4)
			maps.Copy(inherited, network)

			return configuredSubnet{settings: members[i], inherited: inherited, global: config.Dhcp4, shared: true}, nil
		}
	}

	return configuredSubnet{}, ErrNotFound
}

// decode leaves out alone when the setting is absent.
func decode(from settings, key string, out any) error {
	value, ok := from[key]
	if !ok {
		return nil
	}

	if err := json.Unmarshal(value, out); err != nil {
		return fmt.Errorf("decode %s: %w", key, err)
	}

	return nil
}

func (c *Client) findSubnet(ctx context.Context, match subnetMatch) (FoundSubnet, error) {
	current, err := c.configuredSubnet(ctx, match)
	if err != nil {
		return FoundSubnet{}, err
	}

	var found FoundSubnet

	var pools []struct {
		Pool string `json:"pool"`
	}

	if err := errors.Join(
		decode(current.settings, "id", &found.ID),
		decode(current.settings, "subnet", &found.Prefix),
		decode(current.settings, "interface", &found.Interface),
		decode(current.settings, "allocator", &found.Allocator),
		decode(current.settings, "pools", &pools),
		decode(current.settings, "option-data", &found.Options),
		decode(current.inherited, "allocator", &found.InheritedAllocator),
	); err != nil {
		return FoundSubnet{}, err
	}

	// Like Pools, nil when the subnet has none.
	if len(found.Options) == 0 {
		found.Options = nil
	}

	for _, pool := range pools {
		found.Pools = append(found.Pools, pool.Pool)
	}

	if err := readOverrides(&found, current); err != nil {
		return FoundSubnet{}, err
	}

	return found, nil
}

func (c *Client) addSubnet(ctx context.Context, s Subnet) error {
	subnet := map[string]any{"id": s.ID, "subnet": s.Prefix}

	if s.Interface != "" {
		subnet["interface"] = s.Interface
	}

	if s.Allocator != "" {
		subnet["allocator"] = s.Allocator
	}

	if len(s.Options) > 0 {
		subnet["option-data"] = s.Options
	}

	if len(s.Pools) > 0 {
		pools := make([]map[string]string, len(s.Pools))
		for i, pool := range s.Pools {
			pools[i] = map[string]string{"pool": pool}
		}

		subnet["pools"] = pools
	}

	if err := putOverrides(subnet, s); err != nil {
		return &unchangedError{err}
	}

	return c.subnetCommand(ctx, "subnet4-add", map[string]any{"subnet4": []any{subnet}})
}

// setSubnet sends the whole subnet, because subnet4-update replaces it. The
// server keeps the reservations, and keeps the old subnet when it rejects the new one.
func (c *Client) setSubnet(ctx context.Context, s Subnet) error {
	current, err := c.configuredSubnet(ctx, hasID(s.ID))
	if errors.Is(err, ErrNotFound) {
		return c.addSubnet(ctx, s)
	}

	if err != nil {
		return &unchangedError{err}
	}

	subnet, err := updatedSubnet(current, s)
	if err != nil {
		return &unchangedError{err}
	}

	return c.subnetCommand(ctx, "subnet4-update", map[string]any{"subnet4": []any{subnet}})
}

func updatedSubnet(current configuredSubnet, s Subnet) (map[string]any, error) {
	if err := checkReservations(current.settings, s.Prefix); err != nil {
		return nil, err
	}

	options, err := mergeOptions(current.settings, s.Options)
	if err != nil {
		return nil, err
	}

	var pools []settings
	if err := decode(current.settings, "pools", &pools); err != nil {
		return nil, err
	}

	updatedPools, err := mergePools(pools, s.Pools)
	if err != nil {
		return nil, err
	}

	// What Kea filled in can't be told from what the subnet sets, and config-write
	// saves both, so everything that isn't managed is sent back.
	subnet := make(map[string]any, len(current.settings))
	for key, value := range current.settings {
		subnet[key] = value
	}

	delete(subnet, "reservations")
	delete(subnet, "interface")
	delete(subnet, "allocator")

	subnet["subnet"] = s.Prefix
	subnet["pools"] = updatedPools

	// A subnet without the key has no options, so it is added only to set or remove some.
	if _, ok := current.settings["option-data"]; ok || len(options) > 0 {
		subnet["option-data"] = options
	}

	if s.Interface != "" {
		subnet["interface"] = s.Interface
	}

	switch {
	case s.Allocator != "":
		subnet["allocator"] = s.Allocator
	// The server fills a subnet of a shared network that omits the allocator with
	// the global one instead of the network's.
	case current.shared:
		subnet["allocator"] = current.inherited["allocator"]
	}

	if err := replaceOverrides(subnet, current, s); err != nil {
		return nil, err
	}

	return subnet, nil
}

// mergePools gives each range the other settings of the pool it was: the one with
// the same addresses, or the one it overlaps, so that resizing a pool keeps them.
func mergePools(current []settings, ranges []string) ([]any, error) {
	type pool struct {
		settings settings
		written  string
		span     PoolRange
	}

	existing := make([]pool, len(current))

	for i, settings := range current {
		existing[i].settings = settings
		if err := decode(settings, "pool", &existing[i].written); err != nil {
			return nil, err
		}

		span, err := ParsePoolRange(existing[i].written)
		if err != nil {
			return nil, err
		}

		existing[i].span = span
	}

	merged := make([]any, len(ranges))

	for i, written := range ranges {
		span, err := ParsePoolRange(written)
		if err != nil {
			return nil, err
		}

		if same := slices.IndexFunc(existing, func(p pool) bool { return p.span == span }); same >= 0 {
			merged[i] = existing[same].settings

			continue
		}

		var overlapped []pool

		for _, p := range existing {
			if p.span.overlaps(span) && hasOtherSettings(p.settings) {
				overlapped = append(overlapped, p)
			}
		}

		switch len(overlapped) {
		case 0:
			merged[i] = map[string]string{"pool": written}
		case 1:
			resized := maps.Clone(overlapped[0].settings)

			resized["pool"], err = json.Marshal(written)
			if err != nil {
				return nil, err
			}

			merged[i] = resized
		default:
			return nil, &RefusedError{Setting: "pools", Reason: fmt.Sprintf(
				"pool %s covers %s and %s, which both have settings of their own that one pool can't keep. "+
					"To move addresses between them, shrink one and apply before growing the other. "+
					"To merge them, remove the settings of one first", written, overlapped[0].written, overlapped[1].written)}
		}
	}

	return merged, nil
}

func hasOtherSettings(pool settings) bool {
	for key, value := range pool {
		var options []json.RawMessage

		// Kea reports a pool without options with an empty list.
		if key == "pool" || (key == "option-data" && json.Unmarshal(value, &options) == nil && len(options) == 0) {
			continue
		}

		return true
	}

	return false
}

// Kea accepts a prefix that strands reservations, then fails to load the configuration it saved.
func checkReservations(subnet settings, newPrefix string) error {
	var (
		oldPrefix    string
		reservations []struct {
			IPAddress string `json:"ip-address"`
		}
	)

	if err := errors.Join(decode(subnet, "subnet", &oldPrefix),
		decode(subnet, "reservations", &reservations)); err != nil {
		return err
	}

	// A prefix that doesn't parse is left for the server to reject.
	prefix, err := netip.ParsePrefix(newPrefix)
	if err != nil {
		return nil //nolint:nilerr // the server's message is the better one
	}

	if old, err := netip.ParsePrefix(oldPrefix); err == nil && old.Masked() == prefix.Masked() {
		return nil
	}

	var outside []string

	for _, reservation := range reservations {
		address, err := netip.ParseAddr(reservation.IPAddress)
		if err == nil && !address.IsUnspecified() && !prefix.Contains(address) {
			outside = append(outside, reservation.IPAddress)
		}
	}

	if len(outside) > 0 {
		// The server accepts this, and then fails to load what it saved.
		return &RefusedError{Setting: "subnet", Reason: fmt.Sprintf(
			"reservations outside %s: %s. Remove or change them first", newPrefix, strings.Join(outside, ", "))}
	}

	return nil
}

func (c *Client) subnetCommand(ctx context.Context, name string, args any) error {
	return c.hookCommand(ctx, "libdhcp_subnet_cmds.so", name, args, nil)
}
