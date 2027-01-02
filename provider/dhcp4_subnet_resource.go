package provider

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-nettypes/cidrtypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/gringolito/terraform-provider-kea/client"
)

var (
	_ resource.ResourceWithConfigure   = &dhcp4SubnetResource{}
	_ resource.ResourceWithImportState = &dhcp4SubnetResource{}
	_ resource.ResourceWithModifyPlan  = &dhcp4SubnetResource{}

	poolObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{"pool": poolRangeType{}}}
)

type dhcp4SubnetResource struct {
	client *client.Client
}

type poolModel struct {
	Pool poolRange `tfsdk:"pool"`
}

type dhcp4SubnetModel struct {
	ID types.String `tfsdk:"id"`
	dhcp4SubnetAttributes
}

// dhcp4SubnetAttributes are what the resource and the data source have in common.
type dhcp4SubnetAttributes struct {
	SubnetID  types.Int64          `tfsdk:"subnet_id"`
	Subnet    cidrtypes.IPv4Prefix `tfsdk:"subnet"`
	Interface types.String         `tfsdk:"interface"`
	Options   types.Set            `tfsdk:"options"`
	Allocator types.String         `tfsdk:"allocator"`
	Pools     types.Set            `tfsdk:"pools"`
	dhcp4SubnetOverrides
}

func newDHCP4SubnetResource() resource.Resource {
	return &dhcp4SubnetResource{}
}

func (r *dhcp4SubnetResource) Metadata(
	_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_dhcp4_subnet"
}

func (r *dhcp4SubnetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A subnet of the DHCPv4 server. The server needs the `libdhcp_subnet_cmds.so` " +
			"hook library. Destroying the subnet also removes its reservations, including those Terraform " +
			"doesn't manage. Updating a subnet that is in a shared network sets the values it inherits " +
			"on the subnet itself. Importing a subnet leaves a lease lifetime unset when it equals the one " +
			"the subnet would inherit.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "`subnet_id` as a string.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"subnet_id": schema.Int64Attribute{
				MarkdownDescription: "ID of the subnet, from 1 to 4294967294. Changing it replaces the subnet: " +
					"the old one is removed first, with its reservations, and stays removed if the server " +
					"rejects the new one.",
				Required:      true,
				Validators:    []validator.Int64{int64validator.Between(1, maxSubnetID)},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"subnet": schema.StringAttribute{
				MarkdownDescription: "IPv4 prefix of the subnet, such as `192.0.2.0/24`. It can be changed " +
					"only when the addresses of all reservations in the subnet are within the new prefix.",
				CustomType: cidrtypes.IPv4PrefixType{},
				Required:   true,
			},
			"interface": schema.StringAttribute{
				MarkdownDescription: "Network interface of the server on which clients of this subnet are " +
					"directly connected, such as `eth0`. Without it, the subnet is tied to no interface.",
				Optional:   true,
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"allocator": schema.StringAttribute{
				MarkdownDescription: "How the server picks a free address from the pools: `iterative`, " +
					"`random`, `flq` or, from Kea 3.2, `shared-flq`. Without it, the subnet follows the " +
					"server's global allocator. Importing a subnet that has the global allocator leaves " +
					"this attribute unset.",
				Optional:   true,
				Validators: []validator.String{stringvalidator.OneOf("iterative", "random", "flq", "shared-flq")},
			},
			"options": dhcpOptionsAttribute("DHCP options sent to the clients of the subnet. Without it, the " +
				"subnet has none of its own."),
			"pools": schema.SetNestedAttribute{
				MarkdownDescription: "Address ranges the server leases addresses from. Without it, the " +
					"subnet has none.",
				Optional: true,
				Computed: true,
				Default:  setdefault.StaticValue(types.SetValueMust(poolObjectType, []attr.Value{})),
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"pool": schema.StringAttribute{
							MarkdownDescription: "Range within the subnet, written as " +
								"`192.0.2.10-192.0.2.20` or as a prefix such as `192.0.2.64/26`. A resized pool keeps " +
								"the settings Terraform doesn't manage.",
							CustomType: poolRangeType{},
							Required:   true,
						},
					},
				},
				PlanModifiers: []planmodifier.Set{keepEquivalentPools{}},
			},
		},
	}
	maps.Copy(resp.Schema.Attributes, dhcp4SubnetOverrideAttributes())
}

func (r *dhcp4SubnetResource) Configure(
	_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse,
) {
	daemon, diags := dhcp4Client(req.ProviderData)
	resp.Diagnostics.Append(diags...)

	r.client = daemon
}

func (r *dhcp4SubnetResource) ModifyPlan(
	ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	r.keepEquivalentOptions(ctx, req, resp)
	planUnsaved(ctx, req, resp)
}

// keepEquivalentOptions keeps the state's options when the configuration writes
// what the server had at the last refresh in another way. Only the server knows
// the name behind a code and whether it reads the data as hexadecimal.
//
// A value unknown while planning is compared only when applying, which then fails
// with an inconsistent plan if it is the same option written another way.
func (r *dhcp4SubnetResource) keepEquivalentOptions(
	ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	var plan, state dhcp4SubnetModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	if resp.Diagnostics.HasError() || plan.Options.Equal(state.Options) || !plan.SubnetID.Equal(state.SubnetID) {
		return
	}

	if value, err := plan.Options.ToTerraformValue(ctx); err != nil || !value.IsFullyKnown() {
		return
	}

	planned, diags := dhcpOptions(ctx, plan.Options)
	resp.Diagnostics.Append(diags...)

	found, diags := readOptions(ctx, req.Private)
	resp.Diagnostics.Append(diags...)

	if len(planned) != len(found) || len(planned) != len(state.Options.Elements()) {
		return
	}

	for i, j := range client.PairDHCPOptions(planned, found) {
		if j < 0 || !planned[i].Matches(found[j]) {
			return
		}
	}

	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("options"), state.Options)...)
}

func (r *dhcp4SubnetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan dhcp4SubnetModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)

	if resp.Diagnostics.HasError() {
		return
	}

	subnet, diags := plan.subnet(ctx)
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}

	plan.ID = types.StringValue(subnetID(subnet.ID))

	applied, diags := recordWrite(ctx, resp.Private, "Subnet "+plan.ID.ValueString(), "created",
		r.client.AddSubnet(ctx, subnet))
	resp.Diagnostics.Append(diags...)

	if !applied {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dhcp4SubnetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dhcp4SubnetModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	if resp.Diagnostics.HasError() {
		return
	}

	found, err := r.client.FindSubnet(ctx, state.subnetID())
	if errors.Is(err, client.ErrNotFound) {
		// An unsaved change keeps the resource, so that the next plan writes it again.
		if !hasUnsaved(ctx, req.Private, &resp.Diagnostics) {
			resp.State.RemoveResource(ctx)
		}

		return
	}

	if err != nil {
		resp.Diagnostics.AddError("Subnet "+state.ID.ValueString()+" not read", err.Error())

		return
	}

	model, diags := newDHCP4SubnetModel(ctx, found, state)
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(recordOptions(ctx, resp.Private, found.Options)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, model)...)
}

func (r *dhcp4SubnetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan dhcp4SubnetModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)

	if resp.Diagnostics.HasError() {
		return
	}

	subnet, diags := plan.subnet(ctx)
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}

	plan.ID = types.StringValue(subnetID(subnet.ID))
	object := "Subnet " + plan.ID.ValueString()
	err := r.client.SetSubnet(ctx, subnet)

	if refused, ok := errors.AsType[*client.RefusedError](err); ok {
		attribute := refused.Setting
		if attribute == "option-data" {
			attribute = "options"
		}

		resp.Diagnostics.AddAttributeError(path.Root(attribute), object+" not updated", err.Error())

		return
	}

	applied, diags := recordWrite(ctx, resp.Private, object, "updated", err)
	resp.Diagnostics.Append(diags...)

	if !applied {
		return
	}

	// The server's options are not the recorded ones anymore.
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, optionsKey, nil)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dhcp4SubnetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state dhcp4SubnetModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	if resp.Diagnostics.HasError() {
		return
	}

	_, diags := recordWrite(ctx, resp.Private, "Subnet "+state.ID.ValueString(), "deleted",
		r.client.DeleteSubnet(ctx, state.subnetID()))
	resp.Diagnostics.Append(diags...)
}

func (r *dhcp4SubnetResource) ImportState(
	ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	id, err := strconv.ParseUint(req.ID, 10, 32)
	if err != nil || id < 1 || id > maxSubnetID {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("%q is not a subnet ID, from 1 to %d", req.ID, maxSubnetID))

		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), subnetID(uint32(id)))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("subnet_id"), int64(id))...)
}

func subnetID(id uint32) string {
	return strconv.FormatUint(uint64(id), 10)
}

// subnetID and subnet convert values that the schema has already validated.
func (m dhcp4SubnetAttributes) subnetID() uint32 {
	return uint32(m.SubnetID.ValueInt64()) //nolint:gosec // bounded by the subnet_id validator
}

func (m dhcp4SubnetModel) subnet(ctx context.Context) (client.Subnet, diag.Diagnostics) {
	var pools []poolModel

	diags := m.Pools.ElementsAs(ctx, &pools, false)

	subnet := client.Subnet{
		ID:        m.subnetID(),
		Prefix:    m.Subnet.ValueString(),
		Interface: m.Interface.ValueString(),
		Allocator: m.Allocator.ValueString(),
		Lifetimes: m.lifetimes(),
		DDNS:      m.ddns(),
	}
	for _, pool := range pools {
		subnet.Pools = append(subnet.Pools, pool.Pool.ValueString())
	}

	options, optionDiags := dhcpOptions(ctx, m.Options)
	diags.Append(optionDiags...)

	subnet.Options = options

	return subnet, diags
}

// newDHCP4SubnetModel takes from the previous state which of the values that Kea
// always reports are managed, because it reports an inherited one the same way as
// one set on the subnet.
func newDHCP4SubnetModel(
	ctx context.Context, s client.FoundSubnet, previous dhcp4SubnetModel,
) (*dhcp4SubnetModel, diag.Diagnostics) {
	attributes, diags := newDHCP4SubnetAttributes(ctx, s)

	options, optionDiags := newDHCPOptionsSet(ctx, s.Options, previous.Options)
	diags.Append(optionDiags...)

	attributes.Options = options

	if previous.Allocator.IsNull() && s.Allocator == s.InheritedAllocator {
		attributes.Allocator = types.StringNull()
	}

	attributes.leaveInherited(previous.dhcp4SubnetOverrides, s.InheritedLifetimes)

	return &dhcp4SubnetModel{ID: types.StringValue(subnetID(s.ID)), dhcp4SubnetAttributes: attributes}, diags
}

// newDHCP4SubnetAttributes has every value as the server reports it. Options are
// left to the caller, because the resource and the data source write them differently.
func newDHCP4SubnetAttributes(ctx context.Context, s client.FoundSubnet) (dhcp4SubnetAttributes, diag.Diagnostics) {
	pools := make([]poolModel, len(s.Pools))
	for i, pool := range s.Pools {
		pools[i] = poolModel{Pool: poolRange{types.StringValue(pool)}}
	}

	set, diags := types.SetValueFrom(ctx, poolObjectType, pools)

	return dhcp4SubnetAttributes{
		SubnetID:             types.Int64Value(int64(s.ID)),
		Subnet:               cidrtypes.NewIPv4PrefixValue(s.Prefix),
		Interface:            stringOrNull(s.Interface),
		Allocator:            types.StringValue(s.Allocator),
		Pools:                set,
		dhcp4SubnetOverrides: newDHCP4SubnetOverrides(s),
	}, diags
}

// keepEquivalentPools keeps the state's notations when the configuration writes
// the same ranges in other ones.
type keepEquivalentPools struct{}

func (keepEquivalentPools) Description(context.Context) string {
	return "Ignores changes of notation."
}

func (m keepEquivalentPools) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (keepEquivalentPools) PlanModifySet(ctx context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	if req.StateValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}

	var planned, current []poolModel

	// Elements that are still unknown don't convert, and are left as planned.
	if req.PlanValue.ElementsAs(ctx, &planned, false).HasError() ||
		req.StateValue.ElementsAs(ctx, &current, false).HasError() || len(planned) != len(current) {
		return
	}

	for _, pool := range planned {
		matches := func(other poolModel) bool { return samePool(pool.Pool.ValueString(), other.Pool.ValueString()) }

		// Each state pool matches once, so that a range written twice doesn't stand in for another.
		i := slices.IndexFunc(current, matches)
		if i < 0 {
			return
		}

		current = slices.Delete(current, i, i+1)
	}

	resp.PlanValue = req.StateValue
}
