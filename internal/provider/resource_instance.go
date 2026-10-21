// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/runcrateai/terraform-provider-runcrate/internal/client"
)

var (
	_ resource.Resource                = &InstanceResource{}
	_ resource.ResourceWithImportState = &InstanceResource{}
)

// instancePollInterval is how often a launch or a termination is checked; tests shorten it.
var instancePollInterval = 10 * time.Second

const (
	defaultInstanceCreateTimeout = 20 * time.Minute
	defaultInstanceDeleteTimeout = 10 * time.Minute
)

func NewInstanceResource() resource.Resource { return &InstanceResource{} }

// InstanceResource manages a GPU (or CPU) machine.
type InstanceResource struct{ client *client.Client }

type instanceModel struct {
	ID                  types.String   `tfsdk:"id"`
	Name                types.String   `tfsdk:"name"`
	InstanceTypeID      types.String   `tfsdk:"instance_type_id"`
	GPUType             types.String   `tfsdk:"gpu_type"`
	GPUCount            types.Int64    `tfsdk:"gpu_count"`
	CPUCores            types.Int64    `tfsdk:"cpu_cores"`
	Memory              types.Int64    `tfsdk:"memory"`
	Storage             types.Int64    `tfsdk:"storage"`
	Region              types.String   `tfsdk:"region"`
	Template            types.String   `tfsdk:"template"`
	SSHKeyID            types.String   `tfsdk:"ssh_key_id"`
	VolumeID            types.String   `tfsdk:"volume_id"`
	EnvVars             types.Map      `tfsdk:"env_vars"`
	StartupCommands     types.List     `tfsdk:"startup_commands"`
	LaunchScript        types.String   `tfsdk:"launch_script"`
	MaxRuntimeMinutes   types.Int64    `tfsdk:"max_runtime_minutes"`
	IdleShutdownMinutes types.Int64    `tfsdk:"idle_shutdown_minutes"`
	Status              types.String   `tfsdk:"status"`
	IP                  types.String   `tfsdk:"ip"`
	PricePerHour        types.Float64  `tfsdk:"price_per_hour"`
	OSImage             types.String   `tfsdk:"os_image"`
	CreatedAt           types.String   `tfsdk:"created_at"`
	DeployedAt          types.String   `tfsdk:"deployed_at"`
	AutoStopAt          types.String   `tfsdk:"auto_stop_at"`
	StopReason          types.String   `tfsdk:"stop_reason"`
	Timeouts            timeouts.Value `tfsdk:"timeouts"`
}

func (r *InstanceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_instance"
}

func (r *InstanceResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replaceIfSet := func() []planmodifier.String {
		return []planmodifier.String{stringplanmodifier.RequiresReplaceIfConfigured(), stringplanmodifier.UseStateForUnknown()}
	}
	replaceIfSetInt := func() []planmodifier.Int64 {
		return []planmodifier.Int64{int64planmodifier.RequiresReplaceIfConfigured(), int64planmodifier.UseStateForUnknown()}
	}
	computedString := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Runcrate machine, billed per hour while it runs. Pick the hardware either by `gpu_type` (Runcrate picks the " +
			"lowest-priced option that fits) or by `instance_type_id` from the `runcrate_instance_types` data source, which also lists the live " +
			"price per hour. Creating waits until the machine is running and fails with the API's reason when it can't start. " +
			"Only `max_runtime_minutes` and `idle_shutdown_minutes` change in place; any other change replaces the machine.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The instance ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The instance name.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"instance_type_id": schema.StringAttribute{
				MarkdownDescription: "An option `id` from the `runcrate_instance_types` data source. Exactly one of `instance_type_id` and `gpu_type` is required.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators: []validator.String{stringvalidator.ExactlyOneOf(
					path.MatchRoot("instance_type_id"), path.MatchRoot("gpu_type"))},
			},
			"gpu_type": schema.StringAttribute{
				MarkdownDescription: "The GPU model, such as `A4000` or `H100`, as `gpu_type` in `runcrate_instance_types`, or `CPU`. " +
					"With `instance_type_id`, the GPU of that option.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: replaceIfSet(),
			},
			"gpu_count": schema.Int64Attribute{
				MarkdownDescription: "The number of GPUs.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       replaceIfSetInt(),
				Validators:          []validator.Int64{int64validator.AtLeast(1)},
			},
			"cpu_cores": schema.Int64Attribute{
				MarkdownDescription: "The vCPUs wanted. The machine may have more.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       replaceIfSetInt(),
				Validators:          []validator.Int64{int64validator.AtLeast(1)},
			},
			"memory": schema.Int64Attribute{
				MarkdownDescription: "The memory wanted, in GB. The machine may have more.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       replaceIfSetInt(),
				Validators:          []validator.Int64{int64validator.AtLeast(1)},
			},
			"storage": schema.Int64Attribute{
				MarkdownDescription: "The boot disk wanted, in GB. The machine may have more.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       replaceIfSetInt(),
				Validators:          []validator.Int64{int64validator.AtLeast(1)},
			},
			"region": schema.StringAttribute{
				MarkdownDescription: "Launch only in this region, as `region` in `runcrate_instance_types`. Any region when not set; then the region the machine landed in.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       replaceIfSet(),
			},
			"template": schema.StringAttribute{
				MarkdownDescription: "A template ID from the `runcrate_templates` data source: a preset image and startup commands.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"ssh_key_id": schema.StringAttribute{
				MarkdownDescription: "The `id` of a `runcrate_ssh_key` to log in with.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"volume_id": schema.StringAttribute{
				MarkdownDescription: "The `id` of a `runcrate_volume` in the same environment to attach.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"env_vars": schema.MapAttribute{
				MarkdownDescription: "Environment variables for this machine, on top of the environment's secrets. Stored encrypted by Runcrate; " +
					"Terraform keeps them in its state, marked sensitive. Prefer environment secrets, set in the dashboard, for long-lived credentials.",
				Optional:      true,
				Sensitive:     true,
				ElementType:   types.StringType,
				PlanModifiers: []planmodifier.Map{mapplanmodifier.RequiresReplace()},
			},
			"startup_commands": schema.ListAttribute{
				MarkdownDescription: "Shell commands run once at boot, in order.",
				Optional:            true,
				ElementType:         types.StringType,
				PlanModifiers:       []planmodifier.List{listplanmodifier.RequiresReplace()},
			},
			"launch_script": schema.StringAttribute{
				MarkdownDescription: "A script run once at boot, after `startup_commands`.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"max_runtime_minutes": schema.Int64Attribute{
				MarkdownDescription: "Stop the machine this many minutes after it starts, 5 to 10080. No limit when not set. Changes in place.",
				Optional:            true,
				Validators:          []validator.Int64{int64validator.Between(5, 10080)},
			},
			"idle_shutdown_minutes": schema.Int64Attribute{
				MarkdownDescription: "Stop the machine after its GPUs have been idle this many minutes, 5 to 1440. No limit when not set. Changes in place.",
				Optional:            true,
				Validators:          []validator.Int64{int64validator.Between(5, 1440)},
			},
			"status": computedString("The status: `starting`, `deploying`, `running`, `error` or `terminated`."),
			"ip":     computedString("The public IP address."),
			"price_per_hour": schema.Float64Attribute{
				MarkdownDescription: "What the machine costs per hour, in US dollars.",
				Computed:            true,
			},
			"os_image":     computedString("The operating system image."),
			"created_at":   computedString("When the instance was created."),
			"deployed_at":  computedString("When the machine came up."),
			"auto_stop_at": computedString("When the machine stops on its own, from `max_runtime_minutes`."),
			"stop_reason":  computedString("Why the machine stopped, once it has: `user`, `max_runtime`, `idle`, `budget`, `low_balance`, `failed` or `system`."),
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Delete: true, CreateDescription: "How long to wait for the machine to run. Default 20m.", DeleteDescription: "How long to wait for the machine to terminate. Default 10m."}),
		},
	}
}

func (r *InstanceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *InstanceResource) createBody(ctx context.Context, m instanceModel, diags *diag.Diagnostics) client.InstanceCreate {
	in := client.InstanceCreate{
		Name:                m.Name.ValueString(),
		GPUType:             m.GPUType.ValueString(),
		InstanceTypeID:      m.InstanceTypeID.ValueString(),
		Region:              m.Region.ValueString(),
		GPUCount:            int64Ptr(m.GPUCount),
		CPUCores:            int64Ptr(m.CPUCores),
		Memory:              int64Ptr(m.Memory),
		Storage:             int64Ptr(m.Storage),
		Template:            m.Template.ValueString(),
		SSHKeyID:            m.SSHKeyID.ValueString(),
		StorageID:           m.VolumeID.ValueString(),
		LaunchScript:        m.LaunchScript.ValueString(),
		MaxRuntimeMinutes:   int64Ptr(m.MaxRuntimeMinutes),
		IdleShutdownMinutes: int64Ptr(m.IdleShutdownMinutes),
	}
	if !m.EnvVars.IsNull() && !m.EnvVars.IsUnknown() {
		env := map[string]string{}
		diags.Append(m.EnvVars.ElementsAs(ctx, &env, false)...)
		keys := make([]string, 0, len(env))
		for k := range env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			in.EnvVars = append(in.EnvVars, client.EnvVar{Key: k, Value: env[k]})
		}
	}
	if !m.StartupCommands.IsNull() && !m.StartupCommands.IsUnknown() {
		diags.Append(m.StartupCommands.ElementsAs(ctx, &in.StartupCommands, false)...)
	}
	return in
}

func (r *InstanceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan instanceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultInstanceCreateTimeout)
	resp.Diagnostics.Append(d...)
	body := r.createBody(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	created, err := r.client.CreateInstance(ctx, body)
	if err != nil {
		apiError(&resp.Diagnostics, "launch the instance", err)
		return
	}
	setInstance(&plan, created)
	// Saved now, so a launch that never comes up is tainted and replaced or destroyed later
	// rather than forgotten while it bills.
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	tflog.Info(ctx, "instance launched, waiting for it to run", map[string]any{"id": created.ID})

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	inst, err := r.waitRunning(waitCtx, created.ID)
	if err != nil {
		var failed *launchFailedError
		if errors.As(err, &failed) {
			// The machine ended without running: clean it up, then report why.
			if derr := r.client.DeleteInstance(ctx, created.ID); derr == nil || client.IsNotFound(derr) {
				resp.State.RemoveResource(ctx)
			}
			resp.Diagnostics.AddError("Instance failed to start", err.Error())
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			resp.Diagnostics.AddError("Instance did not start in time",
				fmt.Sprintf("Instance %s was not running after %s. It is kept in state as tainted: the next apply replaces it, and destroy terminates it. Raise timeouts.create to wait longer.", created.ID, timeout))
			return
		}
		apiError(&resp.Diagnostics, "check the instance's launch", err)
		return
	}
	setInstance(&plan, inst)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// launchFailedError is a launch that ended without running.
type launchFailedError struct {
	id, status, reason string
}

func (e *launchFailedError) Error() string {
	msg := fmt.Sprintf("instance %s ended with status %q before it was running", e.id, e.status)
	if e.reason != "" {
		msg += fmt.Sprintf(" (stop reason: %s)", e.reason)
	}
	return msg + ". It was terminated, so nothing is billed for it. Try another option from runcrate_instance_types, or another region."
}

// waitRunning polls until the instance runs, ends, or ctx expires.
func (r *InstanceResource) waitRunning(ctx context.Context, id string) (*client.Instance, error) {
	for {
		st, err := r.client.GetInstanceStatus(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		switch st.Status {
		case client.StatusRunning:
			return r.client.GetInstance(ctx, id)
		case client.StatusError, client.StatusTerminated:
			reason := ""
			if inst, gerr := r.client.GetInstance(ctx, id); gerr == nil && inst.StopReason != nil {
				reason = *inst.StopReason
			}
			return nil, &launchFailedError{id: id, status: st.Status, reason: reason}
		}
		tflog.Debug(ctx, "instance not running yet", map[string]any{"id": id, "status": st.Status})
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(instancePollInterval):
		}
	}
}

func (r *InstanceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state instanceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	inst, err := r.client.GetInstance(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "read the instance", err)
		return
	}
	if inst.Status == client.StatusTerminated {
		// A terminated machine is gone (stopped by its limits, its budget, or by hand).
		resp.State.RemoveResource(ctx)
		return
	}
	if inst.Status == client.StatusError {
		resp.Diagnostics.AddWarning("Instance is in error",
			fmt.Sprintf("Instance %s reports status error. Run terraform apply -replace=<address> to launch a new one.", inst.ID))
	}
	setInstance(&state, inst)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *InstanceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state instanceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	var inst *client.Instance
	var err error
	if !plan.MaxRuntimeMinutes.Equal(state.MaxRuntimeMinutes) || !plan.IdleShutdownMinutes.Equal(state.IdleShutdownMinutes) {
		inst, err = r.client.UpdateInstanceAutoStop(ctx, id, int64Ptr(plan.MaxRuntimeMinutes), int64Ptr(plan.IdleShutdownMinutes))
		if err != nil {
			apiError(&resp.Diagnostics, "change the instance's auto stop", err)
			return
		}
	} else if inst, err = r.client.GetInstance(ctx, id); err != nil {
		// Only the timeouts changed: nothing to send, but the computed values are re-read.
		apiError(&resp.Diagnostics, "read the instance", err)
		return
	}
	setInstance(&plan, inst)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *InstanceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state instanceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, defaultInstanceDeleteTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	id := state.ID.ValueString()
	if err := r.client.DeleteInstance(ctx, id); err != nil {
		if client.IsNotFound(err) {
			return
		}
		apiError(&resp.Diagnostics, "terminate the instance", err)
		return
	}
	for {
		inst, err := r.client.GetInstance(ctx, id)
		if client.IsNotFound(err) || (err == nil && inst.Status == client.StatusTerminated) {
			return
		}
		if err != nil && ctx.Err() == nil {
			apiError(&resp.Diagnostics, "check the instance's termination", err)
			return
		}
		select {
		case <-ctx.Done():
			resp.Diagnostics.AddError("Instance did not terminate in time",
				fmt.Sprintf("Instance %s was asked to terminate but was not terminated after %s. Check it in the dashboard.", id, timeout))
			return
		case <-time.After(instancePollInterval):
		}
	}
}

func (r *InstanceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// setInstance copies what the API reports into m. The hardware and region arguments keep their
// configured values (the API may report a launched option differently, such as a region's
// display name); they are filled from the API only when unset, as after an import.
func setInstance(m *instanceModel, in *client.Instance) {
	m.ID = types.StringValue(in.ID)
	if in.Name != "" {
		m.Name = types.StringValue(in.Name)
	}
	fillString := func(dst *types.String, v *string) {
		if dst.IsNull() || dst.IsUnknown() {
			*dst = strValue(v)
		}
	}
	fillInt := func(dst *types.Int64, v *int64) {
		if dst.IsNull() || dst.IsUnknown() {
			*dst = int64Value(v)
		}
	}
	fillString(&m.GPUType, in.GPUType)
	fillString(&m.Region, in.Region)
	fillInt(&m.GPUCount, in.GPUCount)
	fillInt(&m.CPUCores, in.CPUCores)
	fillInt(&m.Memory, in.Memory)
	fillInt(&m.Storage, in.Storage)
	m.MaxRuntimeMinutes = int64Value(in.MaxRuntimeMinutes)
	m.IdleShutdownMinutes = int64Value(in.IdleShutdownMinutes)
	m.Status = types.StringValue(in.Status)
	m.IP = strValue(in.IP)
	m.PricePerHour = float64Value(in.CostPerHour)
	m.OSImage = strValue(in.OSImage)
	m.CreatedAt = strValue(in.CreatedAt)
	m.DeployedAt = strValue(in.DeployedAt)
	m.AutoStopAt = strValue(in.AutoStopAt)
	m.StopReason = strValue(in.StopReason)
}
