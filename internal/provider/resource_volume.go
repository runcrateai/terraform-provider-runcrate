// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/runcrateai/terraform-provider-runcrate/internal/client"
)

var (
	_ resource.Resource                = &VolumeResource{}
	_ resource.ResourceWithImportState = &VolumeResource{}
)

func NewVolumeResource() resource.Resource { return &VolumeResource{} }

// VolumeResource manages a storage volume.
type VolumeResource struct{ client *client.Client }

type volumeModel struct {
	ID                 types.String `tfsdk:"id"`
	Name               types.String `tfsdk:"name"`
	SizeGB             types.Int64  `tfsdk:"size_gb"`
	Region             types.String `tfsdk:"region"`
	Status             types.String `tfsdk:"status"`
	AttachedInstanceID types.String `tfsdk:"attached_instance_id"`
	CreatedAt          types.String `tfsdk:"created_at"`
}

func (r *VolumeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_volume"
}

func (r *VolumeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A storage volume that outlives instances: attach it to a `runcrate_instance` with `volume_id`. " +
			"Volumes are billed per GB per month, with the first week charged when the volume is created " +
			"(see [pricing](https://www.runcrate.ai/pricing" + utmQuery + ")). " +
			"A volume can grow in place; shrinking it, renaming it or moving it to another region replaces it, and its data is lost.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The volume ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The volume name. Changing it replaces the volume.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"size_gb": schema.Int64Attribute{
				MarkdownDescription: "The size in GB, 10 to 10000. Growing it resizes the volume in place; shrinking it replaces the volume.",
				Required:            true,
				Validators:          []validator.Int64{int64validator.Between(10, 10000)},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplaceIf(
					func(_ context.Context, req planmodifier.Int64Request, resp *int64planmodifier.RequiresReplaceIfFuncResponse) {
						resp.RequiresReplace = !req.StateValue.IsNull() && !req.PlanValue.IsUnknown() && req.PlanValue.ValueInt64() < req.StateValue.ValueInt64()
					},
					"Replaces the volume when it shrinks.",
					"Replaces the volume when it shrinks.",
				)},
			},
			"region": schema.StringAttribute{
				MarkdownDescription: "The region, by name or ID, from the `runcrate_storage_regions` data source. Changing it replaces the volume.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "The volume status, such as `active`.",
				Computed:            true,
			},
			"attached_instance_id": schema.StringAttribute{
				MarkdownDescription: "The instance the volume is attached to, if any.",
				Computed:            true,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the volume was created.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *VolumeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *VolumeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.CreateVolume(ctx, plan.Name.ValueString(), plan.SizeGB.ValueInt64(), plan.Region.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "create the volume", err)
		return
	}
	setVolume(&plan, v)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *VolumeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.GetVolume(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "read the volume", err)
		return
	}
	setVolume(&state, v)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *VolumeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.ResizeVolume(ctx, state.ID.ValueString(), plan.SizeGB.ValueInt64())
	if err != nil {
		apiError(&resp.Diagnostics, "resize the volume", err)
		return
	}
	setVolume(&plan, v)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *VolumeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteVolume(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "delete the volume", err)
	}
}

func (r *VolumeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func setVolume(m *volumeModel, v *client.Volume) {
	m.ID = types.StringValue(v.ID)
	m.Name = types.StringValue(v.Name)
	m.SizeGB = types.Int64Value(v.SizeGB)
	// The region keeps its configured spelling; the API stores it as given.
	if m.Region.IsNull() || m.Region.IsUnknown() || (v.Region != "" && !strings.EqualFold(m.Region.ValueString(), v.Region)) {
		m.Region = types.StringValue(v.Region)
	}
	m.Status = types.StringValue(v.Status)
	m.AttachedInstanceID = strValue(v.DeploymentID)
	m.CreatedAt = types.StringValue(v.CreatedAt)
}
