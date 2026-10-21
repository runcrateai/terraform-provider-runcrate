// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/aeonmindai/terraform-provider-runcrate/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Environment variables the provider reads when its arguments are not set.
const (
	EnvAPIKey      = "RUNCRATE_API_KEY"
	EnvBaseURL     = "RUNCRATE_BASE_URL"
	EnvProjectID   = "RUNCRATE_PROJECT_ID"
	EnvEnvironment = "RUNCRATE_ENVIRONMENT"
)

// utmQuery tags the runcrate.ai links in descriptions and docs.
const utmQuery = "?utm_source=terraform&utm_medium=directory&utm_campaign=gpu_pricing"

var _ provider.Provider = &RuncrateProvider{}

// RuncrateProvider is the Runcrate provider.
type RuncrateProvider struct {
	version string
}

// RuncrateProviderModel is the provider block.
type RuncrateProviderModel struct {
	APIKey      types.String `tfsdk:"api_key"`
	BaseURL     types.String `tfsdk:"base_url"`
	ProjectID   types.String `tfsdk:"project_id"`
	Environment types.String `tfsdk:"environment"`
}

// New returns the provider factory for version.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &RuncrateProvider{version: version}
	}
}

func (p *RuncrateProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "runcrate"
	resp.Version = p.version
}

func (p *RuncrateProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage Runcrate GPU instances, HTTPS links, SSH keys, firewall rules, volumes and schedules. " +
			"Create an API key at [runcrate.ai](https://www.runcrate.ai/dashboard/api-keys" + utmQuery + ").",
		Attributes: map[string]schema.Attribute{
			"api_key": schema.StringAttribute{
				MarkdownDescription: "A Runcrate API key (`rc_live_...`). Defaults to the `RUNCRATE_API_KEY` environment variable. " +
					"An API key belongs to one workspace and one environment, and everything the provider manages lands there.",
				Optional:  true,
				Sensitive: true,
			},
			"base_url": schema.StringAttribute{
				MarkdownDescription: "The API root. Defaults to the `RUNCRATE_BASE_URL` environment variable, then `" + client.DefaultBaseURL + "`.",
				Optional:            true,
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "The workspace ID, sent as the `X-Project-Id` header. Defaults to the `RUNCRATE_PROJECT_ID` environment variable. " +
					"Only needed with a session token from `runcrate login`; an API key already names its workspace.",
				Optional: true,
			},
			"environment": schema.StringAttribute{
				MarkdownDescription: "The environment to act in, by name, sent as the `X-Environment` header. Defaults to the `RUNCRATE_ENVIRONMENT` environment variable. " +
					"An API key acts only in its own environment, so this is only useful with a session token.",
				Optional: true,
			},
		},
	}
}

func (p *RuncrateProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg RuncrateProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for name, v := range map[string]types.String{"api_key": cfg.APIKey, "base_url": cfg.BaseURL, "project_id": cfg.ProjectID, "environment": cfg.Environment} {
		if v.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown provider argument",
				fmt.Sprintf("%s depends on a value not known until apply; set it to a known value or use its environment variable.", name))
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}

	apiKey := firstNonEmpty(cfg.APIKey.ValueString(), os.Getenv(EnvAPIKey))
	projectID := firstNonEmpty(cfg.ProjectID.ValueString(), os.Getenv(EnvProjectID))
	if apiKey == "" {
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "Missing Runcrate API key",
			"Set api_key in the provider block or the RUNCRATE_API_KEY environment variable. Create a key at https://www.runcrate.ai/dashboard/api-keys"+utmQuery)
		return
	}
	if !strings.HasPrefix(apiKey, "rc_live_") && projectID == "" {
		resp.Diagnostics.AddAttributeError(path.Root("project_id"), "Missing workspace ID",
			"api_key is not an API key (rc_live_...), so it is used as a session token, which needs project_id or RUNCRATE_PROJECT_ID.")
		return
	}

	c, err := client.New(client.Config{
		APIKey:      apiKey,
		BaseURL:     firstNonEmpty(cfg.BaseURL.ValueString(), os.Getenv(EnvBaseURL)),
		ProjectID:   projectID,
		Environment: firstNonEmpty(cfg.Environment.ValueString(), os.Getenv(EnvEnvironment)),
		UserAgent:   fmt.Sprintf("terraform-provider-runcrate/%s (+terraform %s)", p.version, req.TerraformVersion),
	})
	if err != nil {
		resp.Diagnostics.AddError("Invalid provider configuration", err.Error())
		return
	}
	resp.DataSourceData = c
	resp.ResourceData = c
}

func (p *RuncrateProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewSSHKeyResource,
		NewEnvironmentResource,
		NewFirewallRuleResource,
		NewVolumeResource,
		NewInstanceResource,
		NewInstanceLinkResource,
		NewScheduleResource,
	}
}

func (p *RuncrateProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewInstanceTypesDataSource,
		NewTemplatesDataSource,
		NewStorageRegionsDataSource,
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
