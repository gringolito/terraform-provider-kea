package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework-nettypes/cidrtypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"github.com/gringolito/terraform-provider-kea/client"
)

var (
	_ datasource.DataSourceWithConfigure        = &dhcp4SubnetDataSource{}
	_ datasource.DataSourceWithConfigValidators = &dhcp4SubnetDataSource{}
)

type dhcp4SubnetDataSource struct {
	client *client.Client
}

func newDHCP4SubnetDataSource() datasource.DataSource {
	return &dhcp4SubnetDataSource{}
}

func (d *dhcp4SubnetDataSource) Metadata(
	_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_dhcp4_subnet"
}

func computedInt64(description string) schema.Int64Attribute {
	return schema.Int64Attribute{MarkdownDescription: description, Computed: true}
}

func computedBool(description string) schema.BoolAttribute {
	return schema.BoolAttribute{MarkdownDescription: description, Computed: true}
}

func computedString(description string) schema.StringAttribute {
	return schema.StringAttribute{MarkdownDescription: description, Computed: true}
}

func (d *dhcp4SubnetDataSource) Schema(
	_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse,
) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A subnet of the DHCPv4 server, looked up by `subnet_id` or by `subnet`, " +
			"whether or not Terraform manages it. Set exactly one of the two.\n\n" +
			"`allocator` and the lease lifetimes are the values that apply to the subnet, which it may set " +
			"itself or inherit from its shared network or the server: Kea reports both in the same way. " +
			"A `ddns_*` setting is null unless the subnet sets it.\n\n" +
			"The subnet's reservations and the settings Terraform doesn't manage are left out.",
		Attributes: map[string]schema.Attribute{
			"subnet_id": schema.Int64Attribute{
				MarkdownDescription: "ID of the subnet, from 1 to 4294967294.",
				Optional:            true,
				Computed:            true,
				Validators:          []validator.Int64{int64validator.Between(1, maxSubnetID)},
			},
			"subnet": schema.StringAttribute{
				MarkdownDescription: "IPv4 prefix of the subnet, such as `192.0.2.0/24`. To look the subnet " +
					"up, write the prefix as the server has it, host bits included.",
				CustomType: cidrtypes.IPv4PrefixType{},
				Optional:   true,
				Computed:   true,
			},
			"interface": computedString("Network interface of the server on which clients of this subnet are " +
				"directly connected. Null when the subnet sets none itself, even if its shared network does."),
			"allocator": computedString("How the server picks a free address from the pools: `iterative`, " +
				"`random`, `flq` or `shared-flq`. It can be an inherited value."),
			"options": dhcpOptionsDataSourceAttribute("DHCP options set on the subnet itself, without those " +
				"it inherits. Options that differ only in settings Terraform doesn't manage, such as client " +
				"classes, appear once."),
			"pools": schema.SetNestedAttribute{
				MarkdownDescription: "Address ranges the server leases addresses from.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"pool": schema.StringAttribute{
							MarkdownDescription: "Range within the subnet, such as `192.0.2.10-192.0.2.20` or " +
								"`192.0.2.64/26`.",
							CustomType: poolRangeType{},
							Computed:   true,
						},
					},
				},
			},
			"valid_lifetime": computedInt64("Lease lifetime in seconds. It can be an inherited value."),
			"min_valid_lifetime": computedInt64("Shortest lease lifetime in seconds that a client can ask for. It " +
				"can be an inherited value."),
			"max_valid_lifetime": computedInt64("Longest lease lifetime in seconds that a client can ask for. It " +
				"can be an inherited value."),
			"ddns_send_updates": computedBool("Whether the server asks for DNS updates for leases of this subnet."),
			"ddns_override_no_update": computedBool("Whether the server updates DNS for a client that asks for no " +
				"updates."),
			"ddns_override_client_update": computedBool("Whether the server updates the forward record for a client " +
				"that asks to do it itself."),
			"ddns_replace_client_name": computedString("When the server replaces the host name a client sends with a " +
				"generated one: `never`, `always`, `when-present` or `when-not-present`."),
			"ddns_generated_prefix":  computedString("Prefix of the host names the server generates."),
			"ddns_qualifying_suffix": computedString("Domain suffix added to a host name that isn't fully qualified."),
			"ddns_update_on_renew":   computedBool("Whether the server updates DNS again each time a lease is renewed."),
			"ddns_conflict_resolution_mode": computedString("How an update treats a name that already has records: " +
				"`check-with-dhcid`, `no-check-with-dhcid`, `check-exists-with-dhcid` or " +
				"`no-check-without-dhcid`."),
			"ddns_ttl_percent": schema.Float64Attribute{
				MarkdownDescription: "TTL of the DNS records as a fraction of the lease lifetime.",
				Computed:            true,
			},
			"ddns_ttl":     computedInt64("TTL of the DNS records in seconds."),
			"ddns_ttl_min": computedInt64("Shortest TTL of the DNS records in seconds."),
			"ddns_ttl_max": computedInt64("Longest TTL of the DNS records in seconds."),
		},
	}
}

func (d *dhcp4SubnetDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(path.MatchRoot("subnet_id"), path.MatchRoot("subnet")),
	}
}

func (d *dhcp4SubnetDataSource) Configure(
	_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse,
) {
	daemon, diags := dhcp4Client(req.ProviderData)
	resp.Diagnostics.Append(diags...)

	d.client = daemon
}

func (d *dhcp4SubnetDataSource) Read(
	ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse,
) {
	var config dhcp4SubnetAttributes

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	if resp.Diagnostics.HasError() {
		return
	}

	var (
		found     client.FoundSubnet
		err       error
		attribute string
		object    string
	)

	if config.SubnetID.IsNull() {
		attribute, object = "subnet", "Subnet "+config.Subnet.ValueString()
		found, err = d.client.FindSubnetByPrefix(ctx, config.Subnet.ValueString())
	} else {
		attribute, object = "subnet_id", "Subnet "+subnetID(config.subnetID())
		found, err = d.client.FindSubnet(ctx, config.subnetID())
	}

	if errors.Is(err, client.ErrNotFound) {
		resp.Diagnostics.AddAttributeError(path.Root(attribute), object+" not read", err.Error())

		return
	}

	if err != nil {
		resp.Diagnostics.AddError(object+" not read", err.Error())

		return
	}

	options, diags := newServerDHCPOptionsSet(ctx, found.Options)
	resp.Diagnostics.Append(diags...)

	model, diags := newDHCP4SubnetAttributes(ctx, found, options)
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}
