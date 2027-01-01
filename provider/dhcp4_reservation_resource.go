package provider

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-nettypes/hwtypes"
	"github.com/hashicorp/terraform-plugin-framework-nettypes/iptypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/gringolito/terraform-provider-kea/client"
)

const (
	// maxSubnetID is the largest subnet ID that Kea accepts.
	maxSubnetID = 4294967294

	replaces = "Changing it replaces the reservation: the old one is removed first, " +
		"and stays removed if the server rejects the new one."
)

// The identifier lengths that Kea accepts.
var (
	clientIDFormat = hexString{"client ID", 1, 255}
	duidFormat     = hexString{"DUID", 3, 130}
)

var (
	_ resource.ResourceWithConfigure        = &dhcp4ReservationResource{}
	_ resource.ResourceWithConfigValidators = &dhcp4ReservationResource{}
	_ resource.ResourceWithImportState      = &dhcp4ReservationResource{}
	_ resource.ResourceWithModifyPlan       = &dhcp4ReservationResource{}
)

type dhcp4ReservationResource struct {
	client *client.Client
}

type dhcp4ReservationModel struct {
	ID        types.String        `tfsdk:"id"`
	SubnetID  types.Int64         `tfsdk:"subnet_id"`
	HWAddress hwtypes.MACAddress  `tfsdk:"hw_address"`
	ClientID  hexValue            `tfsdk:"client_id"`
	DUID      hexValue            `tfsdk:"duid"`
	IPAddress iptypes.IPv4Address `tfsdk:"ip_address"`
	Hostname  types.String        `tfsdk:"hostname"`
}

func newDHCP4ReservationResource() resource.Resource {
	return &dhcp4ReservationResource{}
}

func (r *dhcp4ReservationResource) Metadata(
	_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_dhcp4_reservation"
}

func (r *dhcp4ReservationResource) Schema(
	_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse,
) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A host reservation of the DHCPv4 server, identified by hardware address, " +
			"client ID or DUID, and stored in the server configuration. Set exactly one of `hw_address`, " +
			"`client_id` and `duid`. The server needs the `libdhcp_host_cmds.so` hook library. " +
			"During an update, the server briefly has no reservation for the client.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "`<subnet_id>/hw-address/<hw_address>`, `<subnet_id>/client-id/<client_id>` " +
					"or `<subnet_id>/duid/<duid>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"subnet_id": schema.Int64Attribute{
				MarkdownDescription: "ID of the subnet the reservation belongs to, from 1 to 4294967294. " +
					replaces,
				Required:      true,
				Validators:    []validator.Int64{int64validator.Between(1, maxSubnetID)},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"hw_address": schema.StringAttribute{
				MarkdownDescription: "Hardware (MAC) address of the client, written as `00:1a:2b:3c:4d:5e`, " +
					"`00-1a-2b-3c-4d-5e` or `001a.2b3c.4d5e`. " + replaces,
				CustomType: hwtypes.MACAddressType{},
				Optional:   true,
				PlanModifiers: []planmodifier.String{
					keepEquivalent{canonicalHWAddress},
					stringplanmodifier.RequiresReplace(),
				},
			},
			"client_id": hexAttribute(
				clientIDFormat,
				"Client identifier (DHCP option 61) that the client sends, type byte included.",
			),
			"duid": hexAttribute(
				duidFormat,
				"DUID of a client that sends one in its client identifier (RFC 4361).",
			),
			"ip_address": schema.StringAttribute{
				MarkdownDescription: "IPv4 address reserved for the client. It must be within the subnet.",
				CustomType:          iptypes.IPv4AddressType{},
				Optional:            true,
				Validators:          []validator.String{stringvalidator.NoneOf("0.0.0.0", "255.255.255.255")},
			},
			"hostname": schema.StringAttribute{
				MarkdownDescription: "Host name assigned to the client.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
		},
	}
}

func hexAttribute(accepted hexString, description string) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: fmt.Sprintf("%s From %d to %d bytes in hexadecimal, written as `01:aa:bb:cc`, "+
			"`01-aa-bb-cc` or `01aabbcc`. %s", description, accepted.minBytes, accepted.maxBytes, replaces),
		CustomType: hexType{},
		Optional:   true,
		Validators: []validator.String{accepted},
		PlanModifiers: []planmodifier.String{
			keepEquivalent{canonicalHex},
			stringplanmodifier.RequiresReplace(),
		},
	}
}

func (r *dhcp4ReservationResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{resourcevalidator.ExactlyOneOf(
		path.MatchRoot("hw_address"), path.MatchRoot("client_id"), path.MatchRoot("duid"),
	)}
}

func (r *dhcp4ReservationResource) Configure(
	_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse,
) {
	// Terraform validates resources before it configures the provider.
	if req.ProviderData == nil {
		return
	}

	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Got %T.", req.ProviderData))

		return
	}

	if data.dhcp4 == nil {
		resp.Diagnostics.AddError("DHCPv4 server not configured",
			"Add a `dhcp4` block to the provider configuration, or set the KEA_DHCP4_ADDRESS environment variable.")

		return
	}

	r.client = data.dhcp4
}

func (r *dhcp4ReservationResource) ModifyPlan(
	ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	planUnsaved(ctx, req, resp)
}

func (r *dhcp4ReservationResource) Create(
	ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var plan dhcp4ReservationModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)

	if resp.Diagnostics.HasError() {
		return
	}

	reservation := plan.reservation()
	plan.ID = types.StringValue(reservationID(reservation.ReservationKey))

	applied, diags := recordWrite(ctx, resp.Private, "Reservation "+plan.ID.ValueString(), "created",
		r.client.AddReservation(ctx, reservation))
	resp.Diagnostics.Append(diags...)

	if !applied {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dhcp4ReservationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state dhcp4ReservationModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	if resp.Diagnostics.HasError() {
		return
	}

	found, err := r.client.FindReservation(ctx, state.key())
	if errors.Is(err, client.ErrNotFound) {
		// An unsaved change keeps the resource, so that the next plan writes it again.
		if !hasUnsaved(ctx, req.Private, &resp.Diagnostics) {
			resp.State.RemoveResource(ctx)
		}

		return
	}

	if err != nil {
		resp.Diagnostics.AddError("Reservation "+state.ID.ValueString()+" not read", err.Error())

		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, newDHCP4ReservationModel(found))...)
}

func (r *dhcp4ReservationResource) Update(
	ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan dhcp4ReservationModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)

	if resp.Diagnostics.HasError() {
		return
	}

	reservation := plan.reservation()
	plan.ID = types.StringValue(reservationID(reservation.ReservationKey))

	applied, diags := recordWrite(ctx, resp.Private, "Reservation "+plan.ID.ValueString(), "updated",
		r.client.SetReservation(ctx, reservation))
	resp.Diagnostics.Append(diags...)

	if !applied {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dhcp4ReservationResource) Delete(
	ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state dhcp4ReservationModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	if resp.Diagnostics.HasError() {
		return
	}

	_, diags := recordWrite(ctx, resp.Private, "Reservation "+state.ID.ValueString(), "deleted",
		r.client.DeleteReservation(ctx, state.key()))
	resp.Diagnostics.Append(diags...)
}

func (r *dhcp4ReservationResource) ImportState(
	ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	key, err := parseReservationID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())

		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), reservationID(key))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("subnet_id"), int64(key.SubnetID))...)

	kind, value := key.Identifier()
	attribute := path.Root(strings.ReplaceAll(kind, "-", "_"))
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, attribute, value)...)
}

// key and reservation convert values that the schema has already validated.
func (m dhcp4ReservationModel) key() client.ReservationKey {
	return client.ReservationKey{
		SubnetID:  uint32(m.SubnetID.ValueInt64()), //nolint:gosec // bounded by the subnet_id validator
		HWAddress: canonicalHWAddress(m.HWAddress.ValueString()),
		ClientID:  canonicalHex(m.ClientID.ValueString()),
		DUID:      canonicalHex(m.DUID.ValueString()),
	}
}

func (m dhcp4ReservationModel) reservation() client.Reservation {
	return client.Reservation{
		ReservationKey: m.key(),
		IPAddress:      m.IPAddress.ValueString(),
		Hostname:       m.Hostname.ValueString(),
	}
}

func newDHCP4ReservationModel(r client.Reservation) *dhcp4ReservationModel {
	// Kea writes a client ID in upper case without separators.
	r.ClientID = canonicalHex(r.ClientID)

	model := &dhcp4ReservationModel{
		ID:        types.StringValue(reservationID(r.ReservationKey)),
		SubnetID:  types.Int64Value(int64(r.SubnetID)),
		HWAddress: hwtypes.NewMACAddressNull(),
		ClientID:  hexValue{types.StringNull()},
		DUID:      hexValue{types.StringNull()},
		IPAddress: iptypes.NewIPv4AddressNull(),
		Hostname:  types.StringNull(),
	}

	if r.HWAddress != "" {
		model.HWAddress = hwtypes.NewMACAddressValue(r.HWAddress)
	}

	if r.ClientID != "" {
		model.ClientID = hexValue{types.StringValue(r.ClientID)}
	}

	if r.DUID != "" {
		model.DUID = hexValue{types.StringValue(r.DUID)}
	}

	if r.IPAddress != "" {
		model.IPAddress = iptypes.NewIPv4AddressValue(r.IPAddress)
	}

	if r.Hostname != "" {
		model.Hostname = types.StringValue(r.Hostname)
	}

	return model
}

// canonicalHWAddress returns the notation Kea answers with, lower case with
// colons. Kea rejects some notations a user may write, such as dashes.
// An address that doesn't parse is returned as it is, for Kea to reject.
func canonicalHWAddress(address string) string {
	parsed, err := net.ParseMAC(address)
	if err != nil {
		return address
	}

	return parsed.String()
}

func reservationID(key client.ReservationKey) string {
	kind, value := key.Identifier()

	return fmt.Sprintf("%d/%s/%s", key.SubnetID, kind, value)
}

func parseReservationID(id string) (client.ReservationKey, error) {
	invalid := fmt.Errorf("%q is not of the form <subnet_id>/hw-address/<hw_address>, "+
		"<subnet_id>/client-id/<client_id> or <subnet_id>/duid/<duid>", id)

	parts := strings.Split(id, "/")
	if len(parts) != 3 {
		return client.ReservationKey{}, invalid
	}

	subnetID, err := strconv.ParseUint(parts[0], 10, 32)
	if err != nil || subnetID < 1 || subnetID > maxSubnetID {
		return client.ReservationKey{}, invalid
	}

	key := client.ReservationKey{SubnetID: uint32(subnetID)}

	switch parts[1] {
	case "hw-address":
		hwAddress, err := net.ParseMAC(parts[2])
		if err != nil {
			return client.ReservationKey{}, invalid
		}

		key.HWAddress = hwAddress.String()
	case "client-id":
		if !clientIDFormat.accepts(parts[2]) {
			return client.ReservationKey{}, invalid
		}

		key.ClientID = canonicalHex(parts[2])
	case "duid":
		if !duidFormat.accepts(parts[2]) {
			return client.ReservationKey{}, invalid
		}

		key.DUID = canonicalHex(parts[2])
	default:
		return client.ReservationKey{}, invalid
	}

	return key, nil
}

// keepEquivalent keeps the state's notation when the configuration writes the
// same identifier in another one, so it is neither a change nor a replacement.
type keepEquivalent struct {
	canonical func(string) string
}

func (keepEquivalent) Description(context.Context) string {
	return "Ignores changes of notation."
}

func (m keepEquivalent) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m keepEquivalent) PlanModifyString(
	_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse,
) {
	if req.StateValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}

	if m.canonical(req.PlanValue.ValueString()) == m.canonical(req.StateValue.ValueString()) {
		resp.PlanValue = req.StateValue
	}
}
