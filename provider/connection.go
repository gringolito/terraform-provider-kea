package provider

import (
	"crypto/tls"
	"crypto/x509"
	"net/url"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/gringolito/terraform-provider-kea/client"
)

// daemonModel is the connection to one Kea daemon.
type daemonModel struct {
	Address    types.String `tfsdk:"address"`
	Username   types.String `tfsdk:"username"`
	Password   types.String `tfsdk:"password"`
	CACert     types.String `tfsdk:"ca_cert"`
	ClientCert types.String `tfsdk:"client_cert"`
	ClientKey  types.String `tfsdk:"client_key"`
}

func daemonBlock(description, envPrefix string) schema.Block {
	fromEnv := func(suffix string) string {
		return " Defaults to the `" + envPrefix + suffix + "` environment variable."
	}

	return schema.SingleNestedBlock{
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"address": schema.StringAttribute{
				MarkdownDescription: "Address of the control socket: `http://host:port`, `https://host:port`, " +
					"or `unix:///path/to/socket` for a UNIX socket on the machine that runs Terraform." +
					fromEnv("_ADDRESS"),
				Optional: true,
			},
			"username": schema.StringAttribute{
				MarkdownDescription: "User name for basic authentication over HTTP or HTTPS. " +
					"Set it together with `password`." + fromEnv("_USERNAME"),
				Optional: true,
			},
			"password": schema.StringAttribute{
				MarkdownDescription: "Password for basic authentication." + fromEnv("_PASSWORD"),
				Optional:            true,
				Sensitive:           true,
			},
			"ca_cert": schema.StringAttribute{
				MarkdownDescription: "Certificates in PEM format of the authorities that may sign the server " +
					"certificate, for an `https://` address. Without it, the system's authorities are trusted." +
					fromEnv("_CA_CERT"),
				Optional: true,
			},
			"client_cert": schema.StringAttribute{
				MarkdownDescription: "Client certificate in PEM format, followed by any intermediate " +
					"certificates, for an `https://` address. Set it together with `client_key`." +
					fromEnv("_CLIENT_CERT"),
				Optional: true,
			},
			"client_key": schema.StringAttribute{
				MarkdownDescription: "Private key of the client certificate, in PEM format and not encrypted." +
					fromEnv("_CLIENT_KEY"),
				Optional:  true,
				Sensitive: true,
			},
		},
	}
}

// connection holds the settings of one daemon, after the environment filled in those left out.
type connection struct {
	address, username, password, caCert, clientCert, clientKey string
}

// configureDaemon returns nil without diagnostics when the daemon isn't configured at all.
func configureDaemon(model *daemonModel, block path.Path, envPrefix string) (*client.Client, diag.Diagnostics) {
	var diags diag.Diagnostics

	configured := model != nil
	if !configured {
		model = &daemonModel{}
	}

	var settings connection

	for _, setting := range []struct {
		name, env string
		value     types.String
		into      *string
	}{
		{"address", "_ADDRESS", model.Address, &settings.address},
		{"username", "_USERNAME", model.Username, &settings.username},
		{"password", "_PASSWORD", model.Password, &settings.password},
		{"ca_cert", "_CA_CERT", model.CACert, &settings.caCert},
		{"client_cert", "_CLIENT_CERT", model.ClientCert, &settings.clientCert},
		{"client_key", "_CLIENT_KEY", model.ClientKey, &settings.clientKey},
	} {
		if setting.value.IsUnknown() {
			diags.AddAttributeError(block.AtName(setting.name), "Unknown connection setting",
				"The provider can't connect with a value that is only known after apply. "+
					"Use a value that is known when planning.")
		}

		*setting.into = valueOrEnv(setting.value, envPrefix+setting.env)
	}

	if diags.HasError() {
		return nil, diags
	}

	if settings.address == "" {
		if configured {
			diags.AddAttributeError(block.AtName("address"), "Missing server address",
				"Set `address` or the "+envPrefix+"_ADDRESS environment variable.")
		}

		return nil, diags
	}

	diags.Append(settings.check(block, envPrefix)...)

	if diags.HasError() {
		return nil, diags
	}

	opts, optionDiags := settings.options(block)
	diags.Append(optionDiags...)

	if diags.HasError() {
		return nil, diags
	}

	daemon, err := client.New(settings.address, opts...)
	if err != nil {
		diags.AddAttributeError(block.AtName("address"), "Invalid server address", err.Error())

		return nil, diags
	}

	return daemon, diags
}

// check reports the settings that don't go together.
func (c connection) check(block path.Path, envPrefix string) diag.Diagnostics {
	var diags diag.Diagnostics

	// An address of no known kind is left for the client to reject.
	var scheme string
	if parsed, err := url.Parse(c.address); err == nil {
		scheme = parsed.Scheme
	}

	unused := func(summary, applies string, settings ...[3]string) {
		for _, setting := range settings {
			name, env, value := setting[0], setting[1], setting[2]
			if value != "" {
				diags.AddAttributeError(block.AtName(name), summary,
					"`"+name+"` applies only to "+applies+". Remove it, or set it to \"\" to ignore "+
						envPrefix+env+".")
			}
		}
	}

	if scheme == "http" || scheme == "unix" {
		unused("TLS setting without HTTPS", "an https:// address",
			[3]string{"ca_cert", "_CA_CERT", c.caCert},
			[3]string{"client_cert", "_CLIENT_CERT", c.clientCert},
			[3]string{"client_key", "_CLIENT_KEY", c.clientKey})
	}

	if scheme == "unix" {
		unused("Basic authentication over a UNIX socket", "an http:// or https:// address",
			[3]string{"username", "_USERNAME", c.username},
			[3]string{"password", "_PASSWORD", c.password})
	}

	if diags.HasError() {
		return diags
	}

	if (c.username == "") != (c.password == "") {
		diags.AddAttributeError(block, "Incomplete basic authentication",
			"Set both `username` and `password`, or neither.")
	}

	if (c.clientCert == "") != (c.clientKey == "") {
		diags.AddAttributeError(block, "Incomplete client certificate",
			"Set both `client_cert` and `client_key`, or neither.")
	}

	return diags
}

func (c connection) options(block path.Path) ([]client.Option, diag.Diagnostics) {
	var (
		opts  []client.Option
		diags diag.Diagnostics
	)

	if c.username != "" {
		opts = append(opts, client.WithBasicAuth(c.username, c.password))
	}

	if c.caCert == "" && c.clientCert == "" {
		return opts, diags
	}

	config := &tls.Config{MinVersion: tls.VersionTLS12}

	if c.caCert != "" {
		config.RootCAs = x509.NewCertPool()
		if !config.RootCAs.AppendCertsFromPEM([]byte(c.caCert)) {
			diags.AddAttributeError(block.AtName("ca_cert"), "Invalid CA certificate",
				"There is no certificate in PEM format in `ca_cert`. It takes the content of the file, not its path.")
		}
	}

	if c.clientCert != "" {
		certificate, err := tls.X509KeyPair([]byte(c.clientCert), []byte(c.clientKey))
		if err != nil {
			diags.AddAttributeError(block.AtName("client_cert"), "Invalid client certificate",
				err.Error()+". `client_cert` and `client_key` take the content of the files, not their paths.")
		}

		config.Certificates = []tls.Certificate{certificate}
	}

	return append(opts, client.WithTLSConfig(config)), diags
}

// valueOrEnv reads the environment only for a setting left out, so that "" opts out of it.
func valueOrEnv(value types.String, env string) string {
	if value.IsNull() {
		return os.Getenv(env)
	}

	return value.ValueString()
}
