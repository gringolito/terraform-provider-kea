package provider

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/gringolito/terraform-provider-kea/client"
)

var _ datasource.DataSourceWithConfigure = &dhcp4LeasesDataSource{}

type dhcp4LeasesDataSource struct {
	client *client.Client
}

type dhcp4LeasesModel struct {
	SubnetIDs types.Set         `tfsdk:"subnet_ids"`
	Leases    []dhcp4LeaseModel `tfsdk:"leases"`
}

type dhcp4LeaseModel struct {
	IPAddress     types.String `tfsdk:"ip_address"`
	SubnetID      types.Int64  `tfsdk:"subnet_id"`
	HWAddress     types.String `tfsdk:"hw_address"`
	ClientID      types.String `tfsdk:"client_id"`
	Hostname      types.String `tfsdk:"hostname"`
	State         types.String `tfsdk:"state"`
	ValidLifetime types.Int64  `tfsdk:"valid_lifetime"`
	LastRenewal   types.String `tfsdk:"last_renewal"`
}

func newDHCP4LeasesDataSource() datasource.DataSource {
	return &dhcp4LeasesDataSource{}
}

func (d *dhcp4LeasesDataSource) Metadata(
	_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_dhcp4_leases"
}

func (d *dhcp4LeasesDataSource) Schema(
	_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse,
) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The leases the DHCPv4 server currently holds. The server needs the " +
			"`libdhcp_lease_cmds.so` hook library, listed in the configuration file it starts from.\n\n" +
			"~> **The result changes as clients come and go**, so anything built from it can differ from " +
			"one plan to the next.\n\n" +
			"~> **The leases are stored in the Terraform state**, including hardware addresses and host names " +
			"of the clients. Protect the state accordingly.",
		Attributes: map[string]schema.Attribute{
			"subnet_ids": schema.SetAttribute{
				MarkdownDescription: "IDs of the subnets to return the leases of, each from 1 to 4294967294. " +
					"An empty set returns no leases. Leave it out to return the leases of every subnet.",
				ElementType: types.Int64Type,
				Optional:    true,
				Validators: []validator.Set{
					setvalidator.NoNullValues(),
					setvalidator.ValueInt64sAre(int64validator.Between(1, maxSubnetID)),
				},
			},
			"leases": schema.ListNestedAttribute{
				MarkdownDescription: "The leases, ordered by IP address.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"ip_address": schema.StringAttribute{
							MarkdownDescription: "Leased IPv4 address.",
							Computed:            true,
						},
						"subnet_id": schema.Int64Attribute{
							MarkdownDescription: "ID of the subnet the address belongs to.",
							Computed:            true,
						},
						"hw_address": schema.StringAttribute{
							MarkdownDescription: "Hardware (MAC) address of the client, written as `00:1a:2b:3c:4d:5e`. " +
								"Null when the lease has none, as a declined lease usually does.",
							Computed: true,
						},
						"client_id": schema.StringAttribute{
							MarkdownDescription: "Client identifier, as hexadecimal bytes separated by colons. " +
								"Null when the lease has none, as a declined lease usually does.",
							Computed: true,
						},
						"hostname": schema.StringAttribute{
							MarkdownDescription: "Host name of the client. Null when the lease has none.",
							Computed:            true,
						},
						"state": schema.StringAttribute{
							MarkdownDescription: "`assigned`, `declined` (a client found the address already in use), " +
								"`expired-reclaimed` or `released`. A lease that has just expired stays `assigned` until " +
								"the server reclaims it; compare `last_renewal` plus `valid_lifetime` with the current " +
								"time to tell.",
							Computed: true,
						},
						"valid_lifetime": schema.Int64Attribute{
							MarkdownDescription: "Seconds the lease is valid for, counted from `last_renewal`. " +
								"`4294967295` means it doesn't expire.",
							Computed: true,
						},
						"last_renewal": schema.StringAttribute{
							MarkdownDescription: "Time the client last obtained or renewed the lease, in RFC 3339 " +
								"format, such as `2026-01-31T15:04:05Z`.",
							Computed: true,
						},
					},
				},
			},
		},
	}
}

func (d *dhcp4LeasesDataSource) Configure(
	_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse,
) {
	daemon, diags := dhcp4Client(req.ProviderData)
	resp.Diagnostics.Append(diags...)

	d.client = daemon
}

func (d *dhcp4LeasesDataSource) Read(
	ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse,
) {
	var config dhcp4LeasesModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	if resp.Diagnostics.HasError() {
		return
	}

	// A nil slice asks for every subnet, an empty one for none.
	var subnetIDs []uint32

	if !config.SubnetIDs.IsNull() {
		var ids []int64

		resp.Diagnostics.Append(config.SubnetIDs.ElementsAs(ctx, &ids, false)...)

		if resp.Diagnostics.HasError() {
			return
		}

		subnetIDs = make([]uint32, len(ids))
		for i, id := range ids {
			subnetIDs[i] = uint32(id) //nolint:gosec // bounded by the subnet_ids validator
		}
	}

	leases, err := d.client.Leases(ctx, subnetIDs)
	if err != nil {
		resp.Diagnostics.AddError("DHCPv4 leases not read", err.Error())

		return
	}

	config.Leases = make([]dhcp4LeaseModel, len(leases))
	for i, lease := range leases {
		config.Leases[i] = newDHCP4LeaseModel(lease)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func newDHCP4LeaseModel(l client.Lease) dhcp4LeaseModel {
	return dhcp4LeaseModel{
		IPAddress:     types.StringValue(l.IPAddress.String()),
		SubnetID:      types.Int64Value(int64(l.SubnetID)),
		HWAddress:     stringOrNull(l.HWAddress),
		ClientID:      stringOrNull(l.ClientID),
		Hostname:      stringOrNull(l.Hostname),
		State:         types.StringValue(l.State.String()),
		ValidLifetime: types.Int64Value(int64(l.ValidLifetime)),
		LastRenewal:   types.StringValue(l.LastRenewal.Format(time.RFC3339)),
	}
}
