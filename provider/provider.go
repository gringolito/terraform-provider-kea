// Package provider implements the Terraform provider for Kea.
package provider

import (
	"context"
	"fmt"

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
			"dhcp4": daemonBlock("Connection to the DHCPv4 server. Required by the `kea_dhcp4_*` resources "+
				"and data sources, unless the `KEA_DHCP4_*` environment variables are set.", "KEA_DHCP4"),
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

func stringOrNull(value string) types.String {
	if value == "" {
		return types.StringNull()
	}

	return types.StringValue(value)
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

func (p *keaProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newDHCP4ReservationResource,
		newDHCP4SubnetResource,
	}
}

func (p *keaProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newDHCP4LeasesDataSource,
		newDHCP4SubnetDataSource,
	}
}
