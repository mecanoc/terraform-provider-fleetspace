// Package provider implements the fleetspace Terraform provider.
package provider

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mecanoc/terraform-provider-fleetspace/internal/client"
)

type fleetProvider struct{ version string }

type providerModel struct {
	Endpoint         types.String `tfsdk:"endpoint"`
	Token            types.String `tfsdk:"token"`
	Space            types.String `tfsdk:"space"`
	OperationTimeout types.String `tfsdk:"operation_timeout"`
	ShutdownTimeout  types.String `tfsdk:"shutdown_timeout"`
}

// providerData is what resources and data sources receive.
type providerData struct {
	client          *client.Client
	shutdownTimeout time.Duration
}

func New(version string) func() provider.Provider {
	return func() provider.Provider { return &fleetProvider{version: version} }
}

func (p *fleetProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "fleetspace"
	resp.Version = p.version
}

func (p *fleetProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Virtual machines and images in a space of Proxmox Fleet.",
		Attributes: map[string]schema.Attribute{
			"endpoint": schema.StringAttribute{
				Optional:    true,
				Description: "Base address of the API, ending in /api/v1/spaces. Or FLEETSPACE_ENDPOINT.",
			},
			"token": schema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "API token. Prefer FLEETSPACE_TOKEN, so that it never reaches a file.",
			},
			"space": schema.StringAttribute{
				Optional:    true,
				Description: "Id of the space. Or FLEETSPACE_SPACE.",
			},
			"operation_timeout": schema.StringAttribute{
				Optional:    true,
				Description: "Longest wait for one operation, such as \"45m\". Default: 30m.",
			},
			"shutdown_timeout": schema.StringAttribute{
				Optional:    true,
				Description: "How long a system may take to shut down. The power is never cut: past this time, the apply fails. Default: 5m.",
			},
		},
	}
}

func (p *fleetProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	str := func(name, env string, v types.String) string {
		if v.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown "+name, "The value must be known at plan time.")
			return ""
		}
		s := v.ValueString()
		if s == "" {
			s = os.Getenv(env)
		}
		if s == "" {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Missing "+name, "Set it in the provider block, or with "+env+".")
		}
		return s
	}
	endpoint := str("endpoint", "FLEETSPACE_ENDPOINT", cfg.Endpoint)
	token := str("token", "FLEETSPACE_TOKEN", cfg.Token)
	space := str("space", "FLEETSPACE_SPACE", cfg.Space)
	dur := func(name string, v types.String, def time.Duration) time.Duration {
		if v.IsNull() || v.IsUnknown() {
			return def
		}
		d, err := time.ParseDuration(v.ValueString())
		if err != nil || d <= 0 {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid duration", "Expected a value such as \"30m\".")
		}
		return d
	}
	opTimeout := dur("operation_timeout", cfg.OperationTimeout, 30*time.Minute)
	shutTimeout := dur("shutdown_timeout", cfg.ShutdownTimeout, 5*time.Minute)

	// The token must not travel in clear. Loopback is allowed for the tests.
	if endpoint != "" && !strings.HasPrefix(endpoint, "https://") && !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		resp.Diagnostics.AddAttributeError(path.Root("endpoint"), "Endpoint is not https", "The token would travel in clear.")
	}
	if resp.Diagnostics.HasError() {
		return
	}

	c := client.New(endpoint, token, space, "terraform-provider-fleetspace/"+p.version)
	c.Timeout = opTimeout
	if d, err := time.ParseDuration(os.Getenv("FLEETSPACE_POLL_INTERVAL")); err == nil && d > 0 {
		c.PollInterval = d
	}
	data := &providerData{client: c, shutdownTimeout: shutTimeout}
	resp.ResourceData = data
	resp.DataSourceData = data
}

func (p *fleetProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{newImageResource, newVMResource}
}

func (p *fleetProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{newSpaceDataSource}
}

func fromProviderData(raw any, diags *diag.Diagnostics) *providerData {
	if raw == nil {
		return nil // validation runs before the provider is configured
	}
	d, ok := raw.(*providerData)
	if !ok {
		diags.AddError("Unexpected provider data", "This is a bug in the provider.")
	}
	return d
}
