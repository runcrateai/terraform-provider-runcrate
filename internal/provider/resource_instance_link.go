// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/runcrateai/terraform-provider-runcrate/internal/client"
)

var (
	_ resource.Resource                   = &InstanceLinkResource{}
	_ resource.ResourceWithImportState    = &InstanceLinkResource{}
	_ resource.ResourceWithValidateConfig = &InstanceLinkResource{}
)

func NewInstanceLinkResource() resource.Resource { return &InstanceLinkResource{} }

// InstanceLinkResource manages an HTTPS link to a port of an instance.
type InstanceLinkResource struct{ client *client.Client }

type instanceLinkModel struct {
	ID         types.String `tfsdk:"id"`
	InstanceID types.String `tfsdk:"instance_id"`
	Port       types.Int64  `tfsdk:"port"`
	Access     types.String `tfsdk:"access"`
	Sources    types.Set    `tfsdk:"sources"`
	URL        types.String `tfsdk:"url"`
	Warning    types.String `tfsdk:"warning"`
	CreatedAt  types.String `tfsdk:"created_at"`
}

func (r *InstanceLinkResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_instance_link"
}

func (r *InstanceLinkResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An HTTPS link to a port of a running instance, such as a notebook, a model server or a web app on port 8080. " +
			"Runcrate serves it on its own address with a certificate, so the port needs no firewall rule. " +
			"An instance has at most 10 links, one per port. Changing the port or the instance replaces the link; `access` and `sources` change in place.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The link ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"instance_id": schema.StringAttribute{
				MarkdownDescription: "The `id` of the `runcrate_instance`.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"port": schema.Int64Attribute{
				MarkdownDescription: "The port on the machine, 1 to 65535. Not 22 (SSH), 7681, 10010 or 10011 (used by Runcrate).",
				Required:            true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
				Validators: []validator.Int64{
					int64validator.Between(1, 65535),
					int64validator.NoneOf(22, 7681, 10010, 10011),
				},
			},
			"access": schema.StringAttribute{
				MarkdownDescription: "Who can open the link: `workspace` (members of the workspace, signed in; the default), `public` (anyone with the link) or `ips` (only `sources`).",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("workspace"),
				Validators:          []validator.String{stringvalidator.OneOf("workspace", "public", "ips")},
			},
			"sources": schema.SetAttribute{
				MarkdownDescription: "For `access = \"ips\"`: the IP addresses or CIDRs allowed, IPv4 or IPv6. Required then, and not allowed otherwise.",
				Optional:            true,
				ElementType:         types.StringType,
			},
			"url": schema.StringAttribute{
				MarkdownDescription: "The HTTPS URL of the link.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"warning": schema.StringAttribute{
				MarkdownDescription: "Why the link's access is not the whole story, when it isn't: a firewall rule also opens the port on the machine's address, or the machine's firewall is not enforced.",
				Computed:            true,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the link was added.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *InstanceLinkResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg instanceLinkModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() || cfg.Access.IsUnknown() || cfg.Sources.IsUnknown() {
		return
	}
	access := cfg.Access.ValueString()
	if cfg.Access.IsNull() {
		access = "workspace"
	}
	hasSources := !cfg.Sources.IsNull() && len(cfg.Sources.Elements()) > 0
	switch {
	case access == "ips" && !hasSources:
		resp.Diagnostics.AddAttributeError(path.Root("sources"), "Missing sources", `access "ips" needs sources: IP addresses or CIDRs.`)
	case access != "ips" && hasSources:
		resp.Diagnostics.AddAttributeError(path.Root("sources"), "Unexpected sources", `sources apply only to access "ips".`)
	case access == "ips":
		var sources []types.String
		resp.Diagnostics.Append(cfg.Sources.ElementsAs(ctx, &sources, false)...)
		for _, s := range sources {
			if s.IsUnknown() {
				return
			}
			if s.ValueString() == "anywhere" || s.ValueString() == "*" {
				resp.Diagnostics.AddAttributeError(path.Root("sources"), "Invalid source", `For everyone, use access "public".`)
				continue
			}
			if _, err := normalizeCIDR(s.ValueString()); err != nil {
				resp.Diagnostics.AddAttributeError(path.Root("sources"), "Invalid source", err.Error())
			}
		}
	}
}

func (r *InstanceLinkResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func linkInput(ctx context.Context, m instanceLinkModel, diags *diag.Diagnostics) client.InstanceLinkInput {
	in := client.InstanceLinkInput{Port: m.Port.ValueInt64(), Access: m.Access.ValueString(), Sources: []string{}}
	if !m.Sources.IsNull() && !m.Sources.IsUnknown() {
		diags.Append(m.Sources.ElementsAs(ctx, &in.Sources, false)...)
	}
	return in
}

func (r *InstanceLinkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan instanceLinkModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := linkInput(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	link, meta, err := r.client.CreateInstanceLink(ctx, plan.InstanceID.ValueString(), in)
	if err != nil {
		apiError(&resp.Diagnostics, "add the HTTPS link", err)
		return
	}
	warnLink(&resp.Diagnostics, meta)
	resp.Diagnostics.Append(setInstanceLink(ctx, &plan, link)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *InstanceLinkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state instanceLinkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	link, err := r.client.GetInstanceLink(ctx, state.InstanceID.ValueString(), state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "read the HTTPS link", err)
		return
	}
	resp.Diagnostics.Append(setInstanceLink(ctx, &state, link)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *InstanceLinkResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state instanceLinkModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := linkInput(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	link, meta, err := r.client.UpdateInstanceLink(ctx, state.InstanceID.ValueString(), state.ID.ValueString(), in)
	if err != nil {
		apiError(&resp.Diagnostics, "change the HTTPS link", err)
		return
	}
	warnLink(&resp.Diagnostics, meta)
	resp.Diagnostics.Append(setInstanceLink(ctx, &plan, link)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *InstanceLinkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state instanceLinkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteInstanceLink(ctx, state.InstanceID.ValueString(), state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "remove the HTTPS link", err)
	}
}

func (r *InstanceLinkResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	instanceID, linkID, err := splitID(req.ID, "<instance_id>/<link_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("instance_id"), instanceID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), linkID)...)
}

func warnLink(diags *diag.Diagnostics, meta *client.Meta) {
	if meta != nil && meta.Warning != "" {
		diags.AddWarning("HTTPS link saved with a warning", fmt.Sprintf("Runcrate saved the link but reports: %s", meta.Warning))
	}
}

func setInstanceLink(ctx context.Context, m *instanceLinkModel, l *client.InstanceLink) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(l.ID)
	m.Port = types.Int64Value(l.Port)
	m.Access = types.StringValue(l.Access)
	m.URL = types.StringValue(l.URL)
	m.Warning = strValue(l.Warning)
	m.CreatedAt = types.StringValue(l.CreatedAt)

	var prior []string
	if !m.Sources.IsNull() && !m.Sources.IsUnknown() {
		diags.Append(m.Sources.ElementsAs(ctx, &prior, false)...)
	}
	switch {
	case len(l.Sources) == 0 && len(prior) == 0:
		// No sources: keep the configured null (or empty set) as it is.
		if m.Sources.IsUnknown() {
			m.Sources = types.SetNull(types.StringType)
		}
	case !sameSources(prior, l.Sources):
		set, d := types.SetValueFrom(ctx, types.StringType, l.Sources)
		diags.Append(d...)
		m.Sources = set
	}
	return diags
}
