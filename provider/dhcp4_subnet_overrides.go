package provider

import (
	"context"
	"math"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/float64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/gringolito/terraform-provider-kea/client"
)

// dhcp4SubnetOverrides are the lifetimes and DDNS settings of a subnet. A null
// one is inherited.
type dhcp4SubnetOverrides struct {
	ValidLifetime              types.Int64   `tfsdk:"valid_lifetime"`
	MinValidLifetime           types.Int64   `tfsdk:"min_valid_lifetime"`
	MaxValidLifetime           types.Int64   `tfsdk:"max_valid_lifetime"`
	DDNSSendUpdates            types.Bool    `tfsdk:"ddns_send_updates"`
	DDNSOverrideNoUpdate       types.Bool    `tfsdk:"ddns_override_no_update"`
	DDNSOverrideClientUpdate   types.Bool    `tfsdk:"ddns_override_client_update"`
	DDNSReplaceClientName      types.String  `tfsdk:"ddns_replace_client_name"`
	DDNSGeneratedPrefix        types.String  `tfsdk:"ddns_generated_prefix"`
	DDNSQualifyingSuffix       types.String  `tfsdk:"ddns_qualifying_suffix"`
	DDNSUpdateOnRenew          types.Bool    `tfsdk:"ddns_update_on_renew"`
	DDNSConflictResolutionMode types.String  `tfsdk:"ddns_conflict_resolution_mode"`
	DDNSTTLPercent             types.Float64 `tfsdk:"ddns_ttl_percent"`
	DDNSTTL                    types.Int64   `tfsdk:"ddns_ttl"`
	DDNSTTLMin                 types.Int64   `tfsdk:"ddns_ttl_min"`
	DDNSTTLMax                 types.Int64   `tfsdk:"ddns_ttl_max"`
}

var _ resource.ResourceWithConfigValidators = &dhcp4SubnetResource{}

func (r *dhcp4SubnetResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		notGreaterThan{"min_valid_lifetime", "valid_lifetime"},
		notGreaterThan{"valid_lifetime", "max_valid_lifetime"},
		notGreaterThan{"min_valid_lifetime", "max_valid_lifetime"},
		notGreaterThan{"ddns_ttl_min", "ddns_ttl_max"},
	}
}

// notGreaterThan refuses a configuration whose lower number is above the higher one.
type notGreaterThan struct {
	lower, higher string
}

func (v notGreaterThan) Description(context.Context) string {
	return v.lower + " must not be greater than " + v.higher
}

func (v notGreaterThan) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v notGreaterThan) ValidateResource(
	ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var lower, higher types.Int64

	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(v.lower), &lower)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(v.higher), &higher)...)

	if lower.IsNull() || lower.IsUnknown() || higher.IsNull() || higher.IsUnknown() {
		return
	}

	if lower.ValueInt64() > higher.ValueInt64() {
		resp.Diagnostics.AddAttributeError(path.Root(v.lower), "Invalid Attribute Combination", v.Description(ctx))
	}
}

// dhcp4SubnetOverrideAttributes are the schema of dhcp4SubnetOverrides.
func dhcp4SubnetOverrideAttributes() map[string]schema.Attribute {
	// Kea wraps a number outside this range into another one.
	unsigned32 := int64validator.Between(0, math.MaxUint32)
	seconds := func(description string) schema.Int64Attribute {
		return schema.Int64Attribute{
			MarkdownDescription: description,
			Optional:            true,
			Validators:          []validator.Int64{unsigned32},
		}
	}
	flag := func(description string) schema.BoolAttribute {
		return schema.BoolAttribute{MarkdownDescription: description, Optional: true}
	}
	text := func(description string, validators ...validator.String) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: description, Optional: true, Validators: validators}
	}

	return map[string]schema.Attribute{
		"valid_lifetime": seconds("Lease lifetime in seconds, from `min_valid_lifetime` to " +
			"`max_valid_lifetime`. Without it, the subnet inherits the server's."),
		"min_valid_lifetime": seconds("Shortest lease lifetime in seconds that a client can ask for, at " +
			"most `valid_lifetime`. Without it, the subnet inherits the server's, or uses its own " +
			"`valid_lifetime` when the server has none."),
		"max_valid_lifetime": seconds("Longest lease lifetime in seconds that a client can ask for, at " +
			"least `valid_lifetime`. Without it, the subnet inherits the server's, or uses its own " +
			"`valid_lifetime` when the server has none."),
		"ddns_send_updates": flag("Whether the server asks for DNS updates for leases of this subnet. " +
			"Without it, the subnet inherits the server's setting."),
		"ddns_override_no_update": flag("Whether the server updates DNS for a client that asks for no " +
			"updates. Without it, the subnet inherits the server's setting."),
		"ddns_override_client_update": flag("Whether the server updates the forward record for a client " +
			"that asks to do it itself. Without it, the subnet inherits the server's setting."),
		"ddns_replace_client_name": text("When the server replaces the host name a client sends with a "+
			"generated one: `never`, `always`, `when-present` or `when-not-present`. Without it, the subnet "+
			"inherits the server's setting.",
			stringvalidator.OneOf("never", "always", "when-present", "when-not-present")),
		"ddns_generated_prefix": text("Prefix of the host names the server generates. Without it, the " +
			"subnet inherits the server's setting."),
		"ddns_qualifying_suffix": text("Domain suffix added to a host name that isn't fully qualified, " +
			"such as `example.org`. Without it, the subnet inherits the server's setting."),
		"ddns_update_on_renew": flag("Whether the server updates DNS again each time a lease is renewed. " +
			"Without it, the subnet inherits the server's setting."),
		"ddns_conflict_resolution_mode": text("How an update treats a name that already has records: "+
			"`check-with-dhcid`, `no-check-with-dhcid`, `check-exists-with-dhcid` or "+
			"`no-check-without-dhcid`. Without it, the subnet inherits the server's setting.",
			stringvalidator.OneOf("check-with-dhcid", "no-check-with-dhcid", "check-exists-with-dhcid",
				"no-check-without-dhcid")),
		"ddns_ttl_percent": schema.Float64Attribute{
			MarkdownDescription: "TTL of the DNS records as a fraction of the lease lifetime, such as " +
				"`0.5`, with at most six significant digits. Without it, the subnet inherits the server's " +
				"setting. Can't be used with `ddns_ttl`.",
			Optional:   true,
			Validators: []validator.Float64{float64validator.AtLeast(0), sixSignificantDigits{}},
		},
		"ddns_ttl": schema.Int64Attribute{
			MarkdownDescription: "TTL of the DNS records in seconds. Without it, the subnet inherits the " +
				"server's setting. Can't be used with `ddns_ttl_percent`, `ddns_ttl_min` or `ddns_ttl_max`.",
			Optional: true,
			Validators: []validator.Int64{unsigned32, int64validator.ConflictsWith(
				path.MatchRoot("ddns_ttl_percent"), path.MatchRoot("ddns_ttl_min"), path.MatchRoot("ddns_ttl_max"),
			)},
		},
		"ddns_ttl_min": seconds("Shortest TTL of the DNS records in seconds, at most `ddns_ttl_max`. " +
			"Without it, the subnet inherits the server's setting. Can't be used with `ddns_ttl`."),
		"ddns_ttl_max": seconds("Longest TTL of the DNS records in seconds, at least `ddns_ttl_min`. " +
			"Without it, the subnet inherits the server's setting. Can't be used with `ddns_ttl`."),
	}
}

func (m dhcp4SubnetOverrides) lifetimes() client.Lifetimes {
	return client.Lifetimes{
		ValidLifetime:    m.ValidLifetime.ValueInt64Pointer(),
		MinValidLifetime: m.MinValidLifetime.ValueInt64Pointer(),
		MaxValidLifetime: m.MaxValidLifetime.ValueInt64Pointer(),
	}
}

func (m dhcp4SubnetOverrides) ddns() client.DDNS {
	return client.DDNS{
		SendUpdates:            m.DDNSSendUpdates.ValueBoolPointer(),
		OverrideNoUpdate:       m.DDNSOverrideNoUpdate.ValueBoolPointer(),
		OverrideClientUpdate:   m.DDNSOverrideClientUpdate.ValueBoolPointer(),
		ReplaceClientName:      m.DDNSReplaceClientName.ValueStringPointer(),
		GeneratedPrefix:        m.DDNSGeneratedPrefix.ValueStringPointer(),
		QualifyingSuffix:       m.DDNSQualifyingSuffix.ValueStringPointer(),
		UpdateOnRenew:          m.DDNSUpdateOnRenew.ValueBoolPointer(),
		ConflictResolutionMode: m.DDNSConflictResolutionMode.ValueStringPointer(),
		TTLPercent:             m.DDNSTTLPercent.ValueFloat64Pointer(),
		TTL:                    m.DDNSTTL.ValueInt64Pointer(),
		TTLMin:                 m.DDNSTTLMin.ValueInt64Pointer(),
		TTLMax:                 m.DDNSTTLMax.ValueInt64Pointer(),
	}
}

// newDHCP4SubnetOverrides has every value as the server reports it, which for a
// DDNS setting is only when the subnet sets it.
func newDHCP4SubnetOverrides(s client.FoundSubnet) dhcp4SubnetOverrides {
	return dhcp4SubnetOverrides{
		ValidLifetime:              types.Int64PointerValue(s.ValidLifetime),
		MinValidLifetime:           types.Int64PointerValue(s.MinValidLifetime),
		MaxValidLifetime:           types.Int64PointerValue(s.MaxValidLifetime),
		DDNSSendUpdates:            types.BoolPointerValue(s.SendUpdates),
		DDNSOverrideNoUpdate:       types.BoolPointerValue(s.OverrideNoUpdate),
		DDNSOverrideClientUpdate:   types.BoolPointerValue(s.OverrideClientUpdate),
		DDNSReplaceClientName:      types.StringPointerValue(s.ReplaceClientName),
		DDNSGeneratedPrefix:        types.StringPointerValue(s.GeneratedPrefix),
		DDNSQualifyingSuffix:       types.StringPointerValue(s.QualifyingSuffix),
		DDNSUpdateOnRenew:          types.BoolPointerValue(s.UpdateOnRenew),
		DDNSConflictResolutionMode: types.StringPointerValue(s.ConflictResolutionMode),
		DDNSTTLPercent:             types.Float64PointerValue(s.TTLPercent),
		DDNSTTL:                    types.Int64PointerValue(s.TTL),
		DDNSTTLMin:                 types.Int64PointerValue(s.TTLMin),
		DDNSTTLMax:                 types.Int64PointerValue(s.TTLMax),
	}
}

// clearInherited takes from the previous state which lifetimes are managed, because
// the server reports an inherited one the same way as one set on the subnet.
func (m *dhcp4SubnetOverrides) clearInherited(previous dhcp4SubnetOverrides, inherited client.InheritedLifetimes) {
	if previous.ValidLifetime.IsNull() && inherited.ValidLifetime {
		m.ValidLifetime = types.Int64Null()
	}

	if previous.MinValidLifetime.IsNull() && inherited.MinValidLifetime {
		m.MinValidLifetime = types.Int64Null()
	}

	if previous.MaxValidLifetime.IsNull() && inherited.MaxValidLifetime {
		m.MaxValidLifetime = types.Int64Null()
	}
}

// sixSignificantDigits refuses a number that Kea would round, which would leave a
// change in every plan.
type sixSignificantDigits struct{}

func (sixSignificantDigits) Description(context.Context) string {
	return "value must have at most six significant digits"
}

func (v sixSignificantDigits) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v sixSignificantDigits) ValidateFloat64(
	ctx context.Context, req validator.Float64Request, resp *validator.Float64Response,
) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	value := req.ConfigValue.ValueFloat64()

	rounded, err := strconv.ParseFloat(strconv.FormatFloat(value, 'g', 6, 64), 64)
	if err != nil || rounded != value {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid Attribute Value",
			v.Description(ctx)+", got: "+strconv.FormatFloat(value, 'g', -1, 64))
	}
}
