// Package provider implements the Terraform provider for Kea.
package provider

import (
	"context"
	"fmt"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/gringolito/terraform-provider-kea/client"
)

type keaProvider struct {
	version string
}

type providerModel struct {
	DHCP4 *daemonModel `tfsdk:"dhcp4"`
}

type daemonModel struct {
	Address  types.String `tfsdk:"address"`
	Username types.String `tfsdk:"username"`
	Password types.String `tfsdk:"password"`
}

// providerData is what resources receive. A daemon that isn't configured has a nil client.
type providerData struct {
	dhcp4 *client.Client
}

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &keaProvider{version: version}
	}
}

func (p *keaProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "kea"
	resp.Version = p.version
}

func (p *keaProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the configuration of [ISC Kea](https://www.isc.org/kea/) servers.",
		Blocks: map[string]schema.Block{
			"dhcp4": schema.SingleNestedBlock{
				MarkdownDescription: "Connection to the DHCPv4 server. Required by the `kea_dhcp4_*` resources " +
					"and data sources, unless the `KEA_DHCP4_*` environment variables are set.",
				Attributes: map[string]schema.Attribute{
					"address": schema.StringAttribute{
						MarkdownDescription: "Address of the HTTP control socket, such as `http://kea.example.com:8000`. " +
							"Defaults to the `KEA_DHCP4_ADDRESS` environment variable.",
						Optional: true,
					},
					"username": schema.StringAttribute{
						MarkdownDescription: "User name for basic authentication. Set it together with `password`. " +
							"Defaults to the `KEA_DHCP4_USERNAME` environment variable.",
						Optional: true,
					},
					"password": schema.StringAttribute{
						MarkdownDescription: "Password for basic authentication. " +
							"Defaults to the `KEA_DHCP4_PASSWORD` environment variable.",
						Optional:  true,
						Sensitive: true,
					},
				},
			},
		},
	}
}

func (p *keaProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config providerModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	if resp.Diagnostics.HasError() {
		return
	}

	dhcp4, diags := configureDaemon(config.DHCP4, path.Root("dhcp4"), "KEA_DHCP4")
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}

	data := &providerData{dhcp4: dhcp4}
	resp.ResourceData = data
	resp.DataSourceData = data
}

func dhcp4Client(configured any) (*client.Client, diag.Diagnostics) {
	var diags diag.Diagnostics

	// Terraform validates a configuration before it configures the provider.
	if configured == nil {
		return nil, diags
	}

	data, ok := configured.(*providerData)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("Got %T.", configured))

		return nil, diags
	}

	if data.dhcp4 == nil {
		diags.AddError("DHCPv4 server not configured",
			"Add a `dhcp4` block to the provider configuration, or set the KEA_DHCP4_ADDRESS environment variable.")
	}

	return data.dhcp4, diags
}

func stringOrNull(value string) types.String {
	if value == "" {
		return types.StringNull()
	}

	return types.StringValue(value)
}

// configureDaemon returns nil without diagnostics when the daemon isn't configured at all.
func configureDaemon(model *daemonModel, block path.Path, envPrefix string) (*client.Client, diag.Diagnostics) {
	var diags diag.Diagnostics

	configured := model != nil
	if !configured {
		model = &daemonModel{}
	}

	for _, setting := range []struct {
		name  string
		value types.String
	}{{"address", model.Address}, {"username", model.Username}, {"password", model.Password}} {
		if setting.value.IsUnknown() {
			diags.AddAttributeError(block.AtName(setting.name), "Unknown connection setting",
				"The provider can't connect with a value that is only known after apply. "+
					"Use a value that is known when planning.")
		}
	}

	if diags.HasError() {
		return nil, diags
	}

	address := valueOrEnv(model.Address, envPrefix+"_ADDRESS")
	username := valueOrEnv(model.Username, envPrefix+"_USERNAME")
	password := valueOrEnv(model.Password, envPrefix+"_PASSWORD")

	if address == "" {
		if configured {
			diags.AddAttributeError(block.AtName("address"), "Missing server address",
				"Set `address` or the "+envPrefix+"_ADDRESS environment variable.")
		}

		return nil, diags
	}

	if (username == "") != (password == "") {
		diags.AddAttributeError(block, "Incomplete basic authentication",
			"Set both `username` and `password`, or neither.")

		return nil, diags
	}

	var opts []client.Option
	if username != "" {
		opts = append(opts, client.WithBasicAuth(username, password))
	}

	daemon, err := client.New(address, opts...)
	if err != nil {
		diags.AddAttributeError(block.AtName("address"), "Invalid server address", err.Error())

		return nil, diags
	}

	return daemon, diags
}

// valueOrEnv reads the environment only for a setting left out, so that "" opts out of it.
func valueOrEnv(value types.String, env string) string {
	if value.IsNull() {
		return os.Getenv(env)
	}

	return value.ValueString()
}

func (p *keaProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newDHCP4ReservationResource,
	}
}

func (p *keaProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newDHCP4LeasesDataSource,
	}
}
