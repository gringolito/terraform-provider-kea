package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/gringolito/terraform-provider-kea/client"
)

// dhcpSpaceName is what the server accepts as the name of an option space.
var dhcpSpaceName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9_-]*[A-Za-z0-9])?$`)

var dhcpOptionObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"name":        types.StringType,
	"code":        types.Int64Type,
	"space":       types.StringType,
	"data":        types.StringType,
	"csv_format":  types.BoolType,
	"always_send": types.BoolType,
	"never_send":  types.BoolType,
}}

type dhcpOptionModel struct {
	Name       types.String `tfsdk:"name"`
	Code       types.Int64  `tfsdk:"code"`
	Space      types.String `tfsdk:"space"`
	Data       types.String `tfsdk:"data"`
	CSVFormat  types.Bool   `tfsdk:"csv_format"`
	AlwaysSend types.Bool   `tfsdk:"always_send"`
	NeverSend  types.Bool   `tfsdk:"never_send"`
}

func dhcpOptionsAttribute(description string) schema.SetNestedAttribute {
	return schema.SetNestedAttribute{
		MarkdownDescription: description,
		Optional:            true,
		Computed:            true,
		Default:             setdefault.StaticValue(types.SetValueMust(dhcpOptionObjectType, []attr.Value{})),
		NestedObject: schema.NestedAttributeObject{
			Validators: []validator.Object{dhcpOptionValidator{}},
			Attributes: map[string]schema.Attribute{
				"name": schema.StringAttribute{
					MarkdownDescription: "Name of the option, such as `routers` or `domain-name-servers`. " +
						"An option needs a `name`, a `code` or both.",
					Optional: true,
					Validators: []validator.String{
						stringvalidator.LengthAtLeast(1),
						stringvalidator.AtLeastOneOf(path.MatchRelative().AtParent().AtName("code")),
					},
				},
				"code": schema.Int64Attribute{
					MarkdownDescription: "Code of the option, from 0 to 255, where `dhcp4` reserves 0 and 255. Use " +
						"it for an option the server has no name for. Importing writes an option by `name` when " +
						"it has one.",
					Optional:   true,
					Validators: []validator.Int64{int64validator.Between(0, 255)},
				},
				"space": schema.StringAttribute{
					MarkdownDescription: "Option space, such as `vendor-4491`. Default: `dhcp4`, the space of " +
						"the standard options.",
					Optional: true,
					Validators: []validator.String{
						stringvalidator.RegexMatches(dhcpSpaceName, "must be letters, digits, `-` and `_`, "+
							"starting and ending with a letter or digit"),
					},
				},
				"data": schema.StringAttribute{
					MarkdownDescription: "Value of the option. Several values are separated by commas, such " +
						"as `192.0.2.1, 192.0.2.2`. The value of an option the server has no name for is " +
						"written in hexadecimal, such as `0A0B` or `0a:0b`. Without it, the option has none.",
					Optional: true,
				},
				"csv_format": schema.BoolAttribute{
					MarkdownDescription: "Whether `data` is written as the option's type, such as a list of " +
						"addresses, rather than in hexadecimal. Default: `true` for an option that has a name " +
						"and data.",
					Optional: true,
				},
				"always_send": schema.BoolAttribute{
					MarkdownDescription: "Whether the option is sent to clients that don't ask for it. " +
						"Default: `false`.",
					Optional: true,
				},
				"never_send": schema.BoolAttribute{
					MarkdownDescription: "Whether the option is withheld from clients, even when a setting " +
						"of wider scope defines it. Default: `false`.",
					Optional: true,
				},
			},
		},
	}
}

func dhcpOptionsDataSourceAttribute(description string) datasourceschema.SetNestedAttribute {
	text := func(description string) datasourceschema.StringAttribute {
		return datasourceschema.StringAttribute{MarkdownDescription: description, Computed: true}
	}
	flag := func(description string) datasourceschema.BoolAttribute {
		return datasourceschema.BoolAttribute{MarkdownDescription: description, Computed: true}
	}

	return datasourceschema.SetNestedAttribute{
		MarkdownDescription: description,
		Computed:            true,
		NestedObject: datasourceschema.NestedAttributeObject{
			Attributes: map[string]datasourceschema.Attribute{
				"name": text("Name of the option, such as `routers`. Null when the server has none for it."),
				"code": datasourceschema.Int64Attribute{
					MarkdownDescription: "Code of the option.",
					Computed:            true,
				},
				"space":       text("Option space, where `dhcp4` is that of the standard options."),
				"data":        text("Value of the option. Null when it has none."),
				"csv_format":  flag("Whether `data` is written as the option's type rather than in hexadecimal."),
				"always_send": flag("Whether the option is sent to clients that don't ask for it."),
				"never_send":  flag("Whether the option is withheld from clients."),
			},
		},
	}
}

// The options the server had at the last refresh, which planning compares with.
const optionsKey = "options"

func recordOptions(ctx context.Context, private privateWriter, options []client.DHCPOption) diag.Diagnostics {
	encoded, err := json.Marshal(options)
	if err != nil {
		return diag.Diagnostics{diag.NewErrorDiagnostic("Options not recorded", err.Error())}
	}

	return private.SetKey(ctx, optionsKey, encoded)
}

// readOptions returns none when nothing was recorded since the last change.
func readOptions(ctx context.Context, private privateReader) ([]client.DHCPOption, diag.Diagnostics) {
	encoded, diags := private.GetKey(ctx, optionsKey)
	if encoded == nil {
		return nil, diags
	}

	var options []client.DHCPOption
	if err := json.Unmarshal(encoded, &options); err != nil {
		diags.AddError("Recorded options not read", err.Error())
	}

	return options, diags
}

// dhcpOptionValidator refuses the combinations of settings the server refuses.
type dhcpOptionValidator struct{}

func (dhcpOptionValidator) Description(context.Context) string {
	return "Checks the code and the data of the option."
}

func (v dhcpOptionValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (dhcpOptionValidator) ValidateObject(
	ctx context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse,
) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	var option dhcpOptionModel

	resp.Diagnostics.Append(req.ConfigValue.As(ctx, &option, basetypes.ObjectAsOptions{})...)

	standard := option.Space.IsNull() || option.Space.ValueString() == "dhcp4"
	code := option.Code.ValueInt64()

	if standard && !option.Space.IsUnknown() && !option.Code.IsNull() && !option.Code.IsUnknown() &&
		(code == 0 || code == 255) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid option code",
			fmt.Sprintf("Code %d is reserved in the dhcp4 space.", code))
	}

	hexadecimal := !option.CSVFormat.IsNull() && !option.CSVFormat.IsUnknown() && !option.CSVFormat.ValueBool()
	data := option.Data.ValueString()

	if hexadecimal && data != "" && !client.IsHexData(data) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid option data",
			fmt.Sprintf("%q is not hexadecimal, which data is when csv_format is false.", data))
	}
}

func dhcpOptions(ctx context.Context, set types.Set) ([]client.DHCPOption, diag.Diagnostics) {
	var models []dhcpOptionModel

	diags := set.ElementsAs(ctx, &models, false)

	options := make([]client.DHCPOption, len(models))
	for i, model := range models {
		options[i] = model.option()
	}

	return options, diags
}

func (m dhcpOptionModel) option() client.DHCPOption {
	option := client.DHCPOption{
		Name:       m.Name.ValueString(),
		Space:      m.Space.ValueString(),
		Data:       m.Data.ValueString(),
		CSVFormat:  m.CSVFormat.ValueBoolPointer(),
		AlwaysSend: m.AlwaysSend.ValueBool(),
		NeverSend:  m.NeverSend.ValueBool(),
	}
	if !m.Code.IsNull() {
		option.Code = new(uint8(m.Code.ValueInt64())) //nolint:gosec // bounded by the code validator
	}

	return option
}

// newDHCPOptionsSet writes each option the way the previous state does, so that
// the server's defaults and the name or code it adds don't show up as changes.
func newDHCPOptionsSet(
	ctx context.Context, found []client.DHCPOption, previous types.Set,
) (types.Set, diag.Diagnostics) {
	var (
		models []dhcpOptionModel
		diags  diag.Diagnostics
	)

	if !previous.IsNull() {
		diags = previous.ElementsAs(ctx, &models, false)
	}

	written := make([]client.DHCPOption, len(models))
	for i, model := range models {
		written[i] = model.option()
	}

	before := make(map[int]dhcpOptionModel, len(models))

	for i, j := range client.PairDHCPOptions(written, found) {
		if j >= 0 {
			before[j] = models[i]
		}
	}

	options := make([]dhcpOptionModel, len(found))
	seen := make(map[dhcpOptionModel]bool, len(found))

	for i, option := range found {
		model, ok := before[i]
		if !ok {
			model = newDHCPOptionIdentifier(option)
		}

		options[i] = newDHCPOptionModel(option, model)
		if seen[options[i]] {
			diags.AddAttributeError(path.Root("options"), "Options can't be told apart", fmt.Sprintf(
				"The server has the option with code %d more than once, differing only in settings Terraform "+
					"doesn't manage, such as client classes. Remove all but one of them on the server.", *option.Code))

			return types.SetUnknown(dhcpOptionObjectType), diags
		}

		seen[options[i]] = true
	}

	set, setDiags := types.SetValueFrom(ctx, dhcpOptionObjectType, options)
	diags.Append(setDiags...)

	return set, diags
}

// newServerDHCPOptionsSet writes every setting of each option as the server
// reports it. Options that differ only in other settings become one element.
func newServerDHCPOptionsSet(ctx context.Context, found []client.DHCPOption) (types.Set, diag.Diagnostics) {
	options := make([]dhcpOptionModel, 0, len(found))
	seen := make(map[dhcpOptionModel]bool, len(found))

	for _, option := range found {
		model := dhcpOptionModel{
			Name:       stringOrNull(option.Name),
			Code:       types.Int64Value(int64(*option.Code)),
			Space:      types.StringValue(option.Space),
			Data:       stringOrNull(option.Data),
			CSVFormat:  types.BoolPointerValue(option.CSVFormat),
			AlwaysSend: types.BoolValue(option.AlwaysSend),
			NeverSend:  types.BoolValue(option.NeverSend),
		}

		// A set can't hold two equal elements.
		if !seen[model] {
			options = append(options, model)
			seen[model] = true
		}
	}

	return types.SetValueFrom(ctx, dhcpOptionObjectType, options)
}

func newDHCPOptionIdentifier(found client.DHCPOption) dhcpOptionModel {
	if found.Name != "" {
		return dhcpOptionModel{Name: types.StringValue(found.Name)}
	}

	return dhcpOptionModel{Code: types.Int64Value(int64(*found.Code))}
}

// newDHCPOptionModel leaves out what previous leaves out, unless the server has
// another value than the default.
func newDHCPOptionModel(found client.DHCPOption, previous dhcpOptionModel) dhcpOptionModel {
	var model dhcpOptionModel

	if !previous.Name.IsNull() {
		model.Name = types.StringValue(found.Name)
	}

	if !previous.Code.IsNull() {
		model.Code = types.Int64Value(int64(*found.Code))
	}

	if !previous.Space.IsNull() || found.Space != "dhcp4" {
		model.Space = types.StringValue(found.Space)
	}

	switch {
	case !previous.Data.IsNull() && previous.option().HasData(found):
		model.Data = previous.Data
	case !previous.Data.IsNull() || found.Data != "":
		model.Data = types.StringValue(found.Data)
	}

	switch {
	// The format means nothing without data.
	case found.Data == "" || found.CSVFormat == nil:
		model.CSVFormat = previous.CSVFormat
	case !previous.CSVFormat.IsNull() || *found.CSVFormat != found.DefaultCSVFormat():
		model.CSVFormat = types.BoolValue(*found.CSVFormat)
	}

	if !previous.AlwaysSend.IsNull() || found.AlwaysSend {
		model.AlwaysSend = types.BoolValue(found.AlwaysSend)
	}

	if !previous.NeverSend.IsNull() || found.NeverSend {
		model.NeverSend = types.BoolValue(found.NeverSend)
	}

	return model
}
