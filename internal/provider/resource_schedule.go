// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/runcrateai/terraform-provider-runcrate/internal/client"
)

var (
	_ resource.Resource                = &ScheduleResource{}
	_ resource.ResourceWithImportState = &ScheduleResource{}
)

func NewScheduleResource() resource.Resource { return &ScheduleResource{} }

// ScheduleResource manages a schedule that starts an instance or a job later.
type ScheduleResource struct{ client *client.Client }

type scheduleModel struct {
	ID                types.String         `tfsdk:"id"`
	Name              types.String         `tfsdk:"name"`
	Kind              types.String         `tfsdk:"kind"`
	Spec              jsontypes.Normalized `tfsdk:"spec"`
	RunAt             types.String         `tfsdk:"run_at"`
	Cron              types.String         `tfsdk:"cron"`
	Timezone          types.String         `tfsdk:"timezone"`
	Overlap           types.String         `tfsdk:"overlap"`
	Enabled           types.Bool           `tfsdk:"enabled"`
	EnvironmentID     types.String         `tfsdk:"environment_id"`
	MaxRuntimeMinutes types.Int64          `tfsdk:"max_runtime_minutes"`
	NextRunAt         types.String         `tfsdk:"next_run_at"`
	LastRunAt         types.String         `tfsdk:"last_run_at"`
	LastStatus        types.String         `tfsdk:"last_status"`
	LastError         types.String         `tfsdk:"last_error"`
	RunCount          types.Int64          `tfsdk:"run_count"`
	CreatedAt         types.String         `tfsdk:"created_at"`
}

func (r *ScheduleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_schedule"
}

func (r *ScheduleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	computed := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Starts an instance or a job later: once at `run_at`, or repeating on a `cron` in a `timezone`. " +
			"Each run launches `spec`, the body you would send to create an instance or a job, and must set `max_runtime_minutes` " +
			"so nobody pays for a machine left running. Recurring runs are at least 15 minutes apart. Everything but `kind` changes in place.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The schedule ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The schedule name. Defaults to the name in `spec`.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"kind": schema.StringAttribute{
				MarkdownDescription: "`instance` or `job`. Changing it replaces the schedule.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.OneOf("instance", "job")},
			},
			"spec": schema.StringAttribute{
				MarkdownDescription: "What each run launches, as JSON (use `jsonencode`): for `instance` the arguments of an instance, such as " +
					"`name`, `gpu_type` or `instance_type_id`, `ssh_key_id` and `max_runtime_minutes` (required, 5 to 10080). " +
					"Values in `env_vars` are stored in Terraform state; keep credentials in the environment's secrets instead. " +
					"The API does not return env values, so `spec` is not refreshed from the API after creation.",
				Required:   true,
				CustomType: jsontypes.NormalizedType{},
			},
			"run_at": schema.StringAttribute{
				MarkdownDescription: "Run once at this time: RFC 3339 with an offset, such as `2026-12-01T02:00:00Z`, in the future and within the API's limit. Exactly one of `run_at` and `cron` is required.",
				Optional:            true,
				Validators: []validator.String{stringvalidator.ExactlyOneOf(
					path.MatchRoot("run_at"), path.MatchRoot("cron"))},
			},
			"cron": schema.StringAttribute{
				MarkdownDescription: "Run repeatedly on this 5-field cron, such as `0 2 * * *`, read in `timezone`.",
				Optional:            true,
			},
			"timezone": schema.StringAttribute{
				MarkdownDescription: "The IANA timezone `cron` is read in, such as `Europe/London`. Defaults to `UTC`.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("UTC"),
			},
			"overlap": schema.StringAttribute{
				MarkdownDescription: "`skip` (the default) skips a recurring run while the previous one is still live; `allow` starts it anyway.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("skip"),
				Validators:          []validator.String{stringvalidator.OneOf("skip", "allow")},
			},
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Set `false` to pause the schedule. Defaults to `true`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"environment_id": schema.StringAttribute{
				MarkdownDescription: "The environment the schedule launches in.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"max_runtime_minutes": schema.Int64Attribute{
				MarkdownDescription: "The run limit from `spec`.",
				Computed:            true,
			},
			"next_run_at": computed("When it runs next; unset while paused."),
			"last_run_at": computed("When it last ran."),
			"last_status": computed("How the last run went."),
			"last_error":  computed("Why the last run failed, if it did."),
			"run_count": schema.Int64Attribute{
				MarkdownDescription: "How many times it has run.",
				Computed:            true,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the schedule was created.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *ScheduleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *ScheduleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan scheduleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	enabled := plan.Enabled.ValueBool()
	s, err := r.client.CreateSchedule(ctx, client.ScheduleInput{
		Kind:     plan.Kind.ValueString(),
		Name:     strPtr(plan.Name),
		Spec:     json.RawMessage(plan.Spec.ValueString()),
		RunAt:    strPtr(plan.RunAt),
		Cron:     strPtr(plan.Cron),
		Timezone: strPtr(plan.Timezone),
		Overlap:  strPtr(plan.Overlap),
		Enabled:  &enabled,
	})
	if err != nil {
		apiError(&resp.Diagnostics, "create the schedule", err)
		return
	}
	setSchedule(&plan, s)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *ScheduleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state scheduleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	s, err := r.client.GetSchedule(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "read the schedule", err)
		return
	}
	setSchedule(&state, s)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *ScheduleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state scheduleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var patch client.ScheduleInput
	if !plan.Name.IsUnknown() && !plan.Name.Equal(state.Name) {
		patch.Name = strPtr(plan.Name)
	}
	if equal, d := plan.Spec.StringSemanticEquals(ctx, state.Spec); d.HasError() || !equal {
		resp.Diagnostics.Append(d...)
		patch.Spec = json.RawMessage(plan.Spec.ValueString())
	}
	// A new run_at or cron retimes it (and switches between once and repeating); a new timezone
	// alone retimes the cron.
	if !plan.RunAt.IsNull() && (!plan.RunAt.Equal(state.RunAt) || !state.Cron.IsNull()) {
		patch.RunAt = strPtr(plan.RunAt)
	}
	if !plan.Cron.IsNull() && (!plan.Cron.Equal(state.Cron) || !state.RunAt.IsNull()) {
		patch.Cron = strPtr(plan.Cron)
	}
	if !plan.Timezone.Equal(state.Timezone) {
		patch.Timezone = strPtr(plan.Timezone)
	}
	if !plan.Overlap.Equal(state.Overlap) {
		patch.Overlap = strPtr(plan.Overlap)
	}
	if !plan.Enabled.Equal(state.Enabled) {
		enabled := plan.Enabled.ValueBool()
		patch.Enabled = &enabled
	}

	var s *client.Schedule
	var err error
	if patch.Name == nil && patch.Spec == nil && patch.RunAt == nil && patch.Cron == nil &&
		patch.Timezone == nil && patch.Overlap == nil && patch.Enabled == nil {
		s, err = r.client.GetSchedule(ctx, state.ID.ValueString())
	} else {
		s, err = r.client.UpdateSchedule(ctx, state.ID.ValueString(), patch)
	}
	if err != nil {
		apiError(&resp.Diagnostics, "update the schedule", err)
		return
	}
	setSchedule(&plan, s)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *ScheduleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state scheduleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteSchedule(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "delete the schedule", err)
	}
}

func (r *ScheduleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// setSchedule copies a schedule into m. run_at and cron keep their configured spelling while
// they mean the same as the API's (it stores run_at in UTC and collapses spaces in a cron).
// spec is kept as configured, since the API returns env names but not values; after an import
// it is filled from the API.
func setSchedule(m *scheduleModel, s *client.Schedule) {
	m.ID = types.StringValue(s.ID)
	m.Name = types.StringValue(s.Name)
	m.Kind = types.StringValue(s.Kind)
	if m.Spec.IsNull() || m.Spec.IsUnknown() {
		m.Spec = jsontypes.NewNormalizedValue(specWithoutEnvKeys(s.Spec))
	}
	switch {
	case s.RunAt == nil:
		m.RunAt = types.StringNull()
	case m.RunAt.IsNull() || m.RunAt.IsUnknown() || !sameInstant(m.RunAt.ValueString(), *s.RunAt):
		m.RunAt = types.StringValue(*s.RunAt)
	}
	switch {
	case s.Cron == nil:
		m.Cron = types.StringNull()
	case m.Cron.IsNull() || m.Cron.IsUnknown() || strings.Join(strings.Fields(m.Cron.ValueString()), " ") != *s.Cron:
		m.Cron = types.StringValue(*s.Cron)
	}
	m.Timezone = types.StringValue(s.Timezone)
	m.Overlap = types.StringValue(s.Overlap)
	m.Enabled = types.BoolValue(s.Enabled)
	m.EnvironmentID = types.StringValue(s.EnvironmentID)
	m.MaxRuntimeMinutes = types.Int64Value(s.MaxRuntimeMinutes)
	m.NextRunAt = strValue(s.NextRunAt)
	m.LastRunAt = strValue(s.LastRunAt)
	m.LastStatus = strValue(s.LastStatus)
	m.LastError = strValue(s.LastError)
	m.RunCount = types.Int64Value(s.RunCount)
	m.CreatedAt = types.StringValue(s.CreatedAt)
}

// specWithoutEnvKeys is the API's spec without env_keys, the names it reports in place of env values.
func specWithoutEnvKeys(raw json.RawMessage) string {
	var spec map[string]any
	if json.Unmarshal(raw, &spec) != nil {
		return string(raw)
	}
	delete(spec, "env_keys")
	out, err := json.Marshal(spec)
	if err != nil {
		return string(raw)
	}
	return string(out)
}
