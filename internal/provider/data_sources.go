// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/aeonmindai/terraform-provider-runcrate/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSource = &InstanceTypesDataSource{}
	_ datasource.DataSource = &TemplatesDataSource{}
	_ datasource.DataSource = &StorageRegionsDataSource{}
	_ datasource.DataSource = &EnvironmentDataSource{}
	_ datasource.DataSource = &SecretsDataSource{}
)

// ─── runcrate_instance_types ────────────────────────────────────────────────

func NewInstanceTypesDataSource() datasource.DataSource { return &InstanceTypesDataSource{} }

// InstanceTypesDataSource lists the launchable options with their live prices.
type InstanceTypesDataSource struct{ client *client.Client }

type instanceTypesModel struct {
	GPUType       types.String        `tfsdk:"gpu_type"`
	Region        types.String        `tfsdk:"region"`
	GPUCount      types.Int64         `tfsdk:"gpu_count"`
	InstanceTypes []instanceTypeModel `tfsdk:"instance_types"`
}

type instanceTypeModel struct {
	ID             types.String  `tfsdk:"id"`
	GPUType        types.String  `tfsdk:"gpu_type"`
	GPUCount       types.Int64   `tfsdk:"gpu_count"`
	CPUCores       types.Int64   `tfsdk:"cpu_cores"`
	MemoryGB       types.Float64 `tfsdk:"memory_gb"`
	StorageGB      types.Float64 `tfsdk:"storage_gb"`
	Region         types.String  `tfsdk:"region"`
	DeploymentType types.String  `tfsdk:"deployment_type"`
	PricePerHour   types.Float64 `tfsdk:"price_per_hour"`
}

func (d *InstanceTypesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_instance_types"
}

func (d *InstanceTypesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The machines you can launch right now, each with its GPU, region and live price per hour, " +
			"lowest price first. Prices change with supply: read them here rather than hard-coding them. " +
			"See also [GPU pricing](https://www.runcrate.ai/pricing" + utmQuery + ").",
		Attributes: map[string]schema.Attribute{
			"gpu_type": schema.StringAttribute{
				MarkdownDescription: "Only this GPU model, such as `A4000` or `H100`.",
				Optional:            true,
			},
			"region": schema.StringAttribute{
				MarkdownDescription: "Only this region.",
				Optional:            true,
			},
			"gpu_count": schema.Int64Attribute{
				MarkdownDescription: "Only options with this many GPUs.",
				Optional:            true,
				Validators:          []validator.Int64{int64validator.AtLeast(1)},
			},
			"instance_types": schema.ListNestedAttribute{
				MarkdownDescription: "The options, lowest price per hour first. Options without a GPU have `gpu_type` `CPU` and `gpu_count` 0.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":              schema.StringAttribute{Computed: true, MarkdownDescription: "Pass as `instance_type_id` to `runcrate_instance`."},
						"gpu_type":        schema.StringAttribute{Computed: true, MarkdownDescription: "The GPU model, or `CPU`."},
						"gpu_count":       schema.Int64Attribute{Computed: true, MarkdownDescription: "The number of GPUs."},
						"cpu_cores":       schema.Int64Attribute{Computed: true, MarkdownDescription: "The vCPUs."},
						"memory_gb":       schema.Float64Attribute{Computed: true, MarkdownDescription: "The memory in GB."},
						"storage_gb":      schema.Float64Attribute{Computed: true, MarkdownDescription: "The boot disk in GB."},
						"region":          schema.StringAttribute{Computed: true, MarkdownDescription: "The region."},
						"deployment_type": schema.StringAttribute{Computed: true, MarkdownDescription: "How the machine runs, such as `vm`."},
						"price_per_hour":  schema.Float64Attribute{Computed: true, MarkdownDescription: "The live price per hour, in US dollars."},
					},
				},
			},
		},
	}
}

func (d *InstanceTypesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *InstanceTypesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m instanceTypesModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	list, err := d.client.ListInstanceTypes(ctx, client.InstanceTypeFilter{
		GPUType:  m.GPUType.ValueString(),
		Region:   m.Region.ValueString(),
		GPUCount: m.GPUCount.ValueInt64(),
	})
	if err != nil {
		apiError(&resp.Diagnostics, "list instance types", err)
		return
	}
	m.InstanceTypes = make([]instanceTypeModel, 0, len(list))
	for _, t := range list {
		m.InstanceTypes = append(m.InstanceTypes, instanceTypeModel{
			ID:             types.StringValue(t.ID),
			GPUType:        types.StringValue(t.GPUType),
			GPUCount:       types.Int64Value(t.GPUCount),
			CPUCores:       types.Int64Value(t.CPUCores),
			MemoryGB:       types.Float64Value(t.MemoryGB),
			StorageGB:      types.Float64Value(t.StorageGB),
			Region:         types.StringValue(t.Region),
			DeploymentType: types.StringValue(t.DeploymentType),
			PricePerHour:   types.Float64Value(t.HourlyRate),
		})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

// ─── runcrate_templates ─────────────────────────────────────────────────────

func NewTemplatesDataSource() datasource.DataSource { return &TemplatesDataSource{} }

// TemplatesDataSource lists the launch templates.
type TemplatesDataSource struct{ client *client.Client }

type templatesModel struct {
	Search    types.String    `tfsdk:"search"`
	Category  types.String    `tfsdk:"category"`
	Templates []templateModel `tfsdk:"templates"`
}

type templateModel struct {
	ID              types.String `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	Description     types.String `tfsdk:"description"`
	Category        types.String `tfsdk:"category"`
	Image           types.String `tfsdk:"image"`
	GPUType         types.String `tfsdk:"gpu_type"`
	GPUCount        types.Int64  `tfsdk:"gpu_count"`
	CPUCores        types.Int64  `tfsdk:"cpu_cores"`
	Memory          types.Int64  `tfsdk:"memory"`
	Storage         types.Int64  `tfsdk:"storage"`
	EnvVarKeys      types.List   `tfsdk:"env_var_keys"`
	StartupCommands types.List   `tfsdk:"startup_commands"`
}

func (d *TemplatesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_templates"
}

func (d *TemplatesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Launch templates: a ready image and startup commands for a model server, a notebook or a training stack. " +
			"Pass a template's `id` as `template` to `runcrate_instance`.",
		Attributes: map[string]schema.Attribute{
			"search":   schema.StringAttribute{Optional: true, MarkdownDescription: "Only templates whose name or description matches."},
			"category": schema.StringAttribute{Optional: true, MarkdownDescription: "Only this category, such as `Model Runners`."},
			"templates": schema.ListNestedAttribute{
				MarkdownDescription: "The templates, by name.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":               schema.StringAttribute{Computed: true, MarkdownDescription: "Pass as `template` to `runcrate_instance`."},
						"name":             schema.StringAttribute{Computed: true, MarkdownDescription: "The template name."},
						"description":      schema.StringAttribute{Computed: true, MarkdownDescription: "What it runs."},
						"category":         schema.StringAttribute{Computed: true, MarkdownDescription: "The category."},
						"image":            schema.StringAttribute{Computed: true, MarkdownDescription: "The container image."},
						"gpu_type":         schema.StringAttribute{Computed: true, MarkdownDescription: "The GPU it suggests."},
						"gpu_count":        schema.Int64Attribute{Computed: true, MarkdownDescription: "The GPUs it suggests."},
						"cpu_cores":        schema.Int64Attribute{Computed: true, MarkdownDescription: "The vCPUs it suggests."},
						"memory":           schema.Int64Attribute{Computed: true, MarkdownDescription: "The memory it suggests, in GB."},
						"storage":          schema.Int64Attribute{Computed: true, MarkdownDescription: "The disk it suggests, in GB."},
						"env_var_keys":     schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "The environment variables it reads."},
						"startup_commands": schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "The commands it runs at boot."},
					},
				},
			},
		},
	}
}

func (d *TemplatesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *TemplatesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m templatesModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	list, err := d.client.ListTemplates(ctx, m.Search.ValueString(), m.Category.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "list templates", err)
		return
	}
	m.Templates = make([]templateModel, 0, len(list))
	for _, t := range list {
		keys := make([]string, 0, len(t.EnvVars))
		for _, e := range t.EnvVars {
			keys = append(keys, e.Key)
		}
		envKeys, diags := types.ListValueFrom(ctx, types.StringType, keys)
		resp.Diagnostics.Append(diags...)
		cmds := t.StartupCommands
		if cmds == nil {
			cmds = []string{}
		}
		startup, diags := types.ListValueFrom(ctx, types.StringType, cmds)
		resp.Diagnostics.Append(diags...)
		m.Templates = append(m.Templates, templateModel{
			ID:              types.StringValue(t.ID),
			Name:            types.StringValue(t.Name),
			Description:     strValue(t.Description),
			Category:        strValue(t.Category),
			Image:           strValue(t.DockerImage),
			GPUType:         strValue(t.GPUType),
			GPUCount:        int64Value(t.GPUCount),
			CPUCores:        int64Value(t.CPUCores),
			Memory:          int64Value(t.Memory),
			Storage:         int64Value(t.Storage),
			EnvVarKeys:      envKeys,
			StartupCommands: startup,
		})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

// ─── runcrate_storage_regions ───────────────────────────────────────────────

func NewStorageRegionsDataSource() datasource.DataSource { return &StorageRegionsDataSource{} }

// StorageRegionsDataSource lists the regions a volume can be created in.
type StorageRegionsDataSource struct{ client *client.Client }

type storageRegionsModel struct {
	Regions []storageRegionModel `tfsdk:"regions"`
}

type storageRegionModel struct {
	ID   types.String `tfsdk:"id"`
	Name types.String `tfsdk:"name"`
}

func (d *StorageRegionsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_regions"
}

func (d *StorageRegionsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The regions a `runcrate_volume` can be created in.",
		Attributes: map[string]schema.Attribute{
			"regions": schema.ListNestedAttribute{
				MarkdownDescription: "The regions.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":   schema.StringAttribute{Computed: true, MarkdownDescription: "The region ID."},
						"name": schema.StringAttribute{Computed: true, MarkdownDescription: "The region name, such as `us-east-1`. Pass it (or the ID) as `region` to `runcrate_volume`."},
					},
				},
			},
		},
	}
}

func (d *StorageRegionsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *StorageRegionsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	list, err := d.client.ListStorageRegions(ctx)
	if err != nil {
		apiError(&resp.Diagnostics, "list storage regions", err)
		return
	}
	m := storageRegionsModel{Regions: make([]storageRegionModel, 0, len(list))}
	for _, r := range list {
		m.Regions = append(m.Regions, storageRegionModel{ID: types.StringValue(r.ID), Name: types.StringValue(r.Name)})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

// ─── runcrate_environment ───────────────────────────────────────────────────

func NewEnvironmentDataSource() datasource.DataSource { return &EnvironmentDataSource{} }

// EnvironmentDataSource reads the environment the API key belongs to.
type EnvironmentDataSource struct{ client *client.Client }

type environmentModel struct {
	ID                 types.String  `tfsdk:"id"`
	Name               types.String  `tfsdk:"name"`
	IsDefault          types.Bool    `tfsdk:"is_default"`
	MonthlyBudgetUSD   types.Float64 `tfsdk:"monthly_budget_usd"`
	MonthToDateUSD     types.Float64 `tfsdk:"month_to_date_usd"`
	BudgetRemainingUSD types.Float64 `tfsdk:"budget_remaining_usd"`
	CreatedAt          types.String  `tfsdk:"created_at"`
}

func (d *EnvironmentDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_environment"
}

func (d *EnvironmentDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The environment the API key belongs to: everything this provider manages lands there. " +
			"An API key manages one environment; create environments, set their budgets and make keys for them in the " +
			"[dashboard](https://www.runcrate.ai/dashboard" + utmQuery + ").",
		Attributes: map[string]schema.Attribute{
			"id":                   schema.StringAttribute{Computed: true, MarkdownDescription: "The environment ID."},
			"name":                 schema.StringAttribute{Computed: true, MarkdownDescription: "The environment name."},
			"is_default":           schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether it is the workspace's default environment."},
			"monthly_budget_usd":   schema.Float64Attribute{Computed: true, MarkdownDescription: "The monthly budget in US dollars, if one is set. Launches stop when it is reached."},
			"month_to_date_usd":    schema.Float64Attribute{Computed: true, MarkdownDescription: "What the environment has spent this month, in US dollars."},
			"budget_remaining_usd": schema.Float64Attribute{Computed: true, MarkdownDescription: "What is left of the monthly budget, in US dollars, if one is set."},
			"created_at":           schema.StringAttribute{Computed: true, MarkdownDescription: "When the environment was created."},
		},
	}
}

func (d *EnvironmentDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *EnvironmentDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	env, err := d.client.CurrentEnvironment(ctx)
	if err != nil {
		apiError(&resp.Diagnostics, "read the API key's environment", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, environmentModel{
		ID:                 types.StringValue(env.ID),
		Name:               types.StringValue(env.Name),
		IsDefault:          types.BoolValue(env.IsDefault),
		MonthlyBudgetUSD:   float64Value(env.MonthlyBudgetUSD),
		MonthToDateUSD:     float64Value(env.MonthToDateUSD),
		BudgetRemainingUSD: float64Value(env.BudgetRemainingUSD),
		CreatedAt:          types.StringValue(env.CreatedAt),
	})...)
}

// ─── runcrate_secrets ───────────────────────────────────────────────────────

func NewSecretsDataSource() datasource.DataSource { return &SecretsDataSource{} }

// SecretsDataSource lists the names of the secrets set in the API key's environment.
type SecretsDataSource struct{ client *client.Client }

type secretsModel struct {
	Names   types.List    `tfsdk:"names"`
	Secrets []secretModel `tfsdk:"secrets"`
}

type secretModel struct {
	Key       types.String `tfsdk:"key"`
	Sensitive types.Bool   `tfsdk:"sensitive"`
	UpdatedAt types.String `tfsdk:"updated_at"`
}

func (d *SecretsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_secrets"
}

func (d *SecretsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The names of the secrets set in the API key's environment. Every machine launched there gets them as " +
			"environment variables. Secret values are set in the [dashboard](https://www.runcrate.ai/dashboard" + utmQuery + ") " +
			"and never leave it, so they never reach Terraform or its state.",
		Attributes: map[string]schema.Attribute{
			"names": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "The secret names, in order.",
			},
			"secrets": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The secrets, by name.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"key":        schema.StringAttribute{Computed: true, MarkdownDescription: "The environment variable name."},
						"sensitive":  schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the dashboard hides the value once saved."},
						"updated_at": schema.StringAttribute{Computed: true, MarkdownDescription: "When the value last changed."},
					},
				},
			},
		},
	}
}

func (d *SecretsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *SecretsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	list, err := d.client.ListSecrets(ctx)
	if err != nil {
		apiError(&resp.Diagnostics, "list secrets", err)
		return
	}
	m := secretsModel{Secrets: make([]secretModel, 0, len(list))}
	names := make([]string, 0, len(list))
	for _, s := range list {
		names = append(names, s.Key)
		m.Secrets = append(m.Secrets, secretModel{Key: types.StringValue(s.Key), Sensitive: types.BoolValue(s.Sensitive), UpdatedAt: types.StringValue(s.UpdatedAt)})
	}
	namesList, diags := types.ListValueFrom(ctx, types.StringType, names)
	resp.Diagnostics.Append(diags...)
	m.Names = namesList
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}
