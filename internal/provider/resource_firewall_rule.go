// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/aeonmindai/terraform-provider-runcrate/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = &FirewallRuleResource{}
	_ resource.ResourceWithImportState    = &FirewallRuleResource{}
	_ resource.ResourceWithValidateConfig = &FirewallRuleResource{}
	_ resource.ResourceWithModifyPlan     = &FirewallRuleResource{}
)

func NewFirewallRuleResource() resource.Resource { return &FirewallRuleResource{} }

// FirewallRuleResource manages one rule of an environment's firewall.
type FirewallRuleResource struct{ client *client.Client }

type firewallRuleModel struct {
	ID            types.String `tfsdk:"id"`
	EnvironmentID types.String `tfsdk:"environment_id"`
	Protocol      types.String `tfsdk:"protocol"`
	PortFrom      types.Int64  `tfsdk:"port_from"`
	PortTo        types.Int64  `tfsdk:"port_to"`
	Sources       types.Set    `tfsdk:"sources"`
	Description   types.String `tfsdk:"description"`
	CreatedAt     types.String `tfsdk:"created_at"`
}

// reservedPorts are used by Runcrate's own services on the machine; a rule can't open one alone.
var reservedPorts = map[int64]string{7681: "the web terminal", 10010: "the code editor", 10011: "volume sync status"}

func (r *FirewallRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_firewall_rule"
}

func (r *FirewallRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A rule of an environment's firewall: it opens a TCP or UDP port, or a range, on every machine of the environment " +
			"to the addresses in `sources`. Machines apply a change within about 30 seconds. An environment has at most 50 rules. " +
			"Rules are managed in the API key's environment: an API key manages one environment, and environments are created in the dashboard. " +
			"To serve a web app over HTTPS, use `runcrate_instance_link` instead.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The rule ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"environment_id": schema.StringAttribute{
				MarkdownDescription: "The environment of the rule: the API key's environment, which is also the default. " +
					"Setting another environment fails at plan time, since an API key manages only its own.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplaceIfConfigured()},
			},
			"protocol": schema.StringAttribute{
				MarkdownDescription: "`tcp` or `udp`.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf("tcp", "udp")},
			},
			"port_from": schema.Int64Attribute{
				MarkdownDescription: "The port, or the first port of the range, 1 to 65535.",
				Required:            true,
				Validators:          []validator.Int64{int64validator.Between(1, 65535)},
			},
			"port_to": schema.Int64Attribute{
				MarkdownDescription: "The last port of the range. Defaults to `port_from`, a single port.",
				Optional:            true,
				Computed:            true,
				Validators:          []validator.Int64{int64validator.Between(1, 65535)},
				PlanModifiers:       []planmodifier.Int64{portToDefault{}},
			},
			"sources": schema.SetAttribute{
				MarkdownDescription: "Who may connect: IP addresses or CIDRs, IPv4 or IPv6, or `anywhere` for every address. At most 20.",
				Required:            true,
				ElementType:         types.StringType,
				Validators:          []validator.Set{setvalidator.SizeBetween(1, 20)},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "A note, one line of at most 100 characters.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 100)},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the rule was added.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

// portToDefault plans port_to as port_from when it is not configured.
type portToDefault struct{}

func (portToDefault) Description(context.Context) string {
	return "Defaults to port_from."
}
func (m portToDefault) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }
func (portToDefault) PlanModifyInt64(ctx context.Context, req planmodifier.Int64Request, resp *planmodifier.Int64Response) {
	if !req.ConfigValue.IsNull() {
		return
	}
	var from types.Int64
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("port_from"), &from)...)
	resp.PlanValue = from
}

func (r *FirewallRuleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg firewallRuleModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !cfg.PortFrom.IsNull() && !cfg.PortFrom.IsUnknown() && !cfg.PortTo.IsNull() && !cfg.PortTo.IsUnknown() &&
		cfg.PortTo.ValueInt64() < cfg.PortFrom.ValueInt64() {
		resp.Diagnostics.AddAttributeError(path.Root("port_to"), "Invalid port range", "port_to must be at least port_from.")
	}
	if !cfg.PortFrom.IsNull() && !cfg.PortFrom.IsUnknown() && (cfg.PortTo.IsNull() || cfg.PortTo.ValueInt64() == cfg.PortFrom.ValueInt64()) {
		if label, ok := reservedPorts[cfg.PortFrom.ValueInt64()]; ok {
			resp.Diagnostics.AddAttributeError(path.Root("port_from"), "Reserved port",
				fmt.Sprintf("Port %d is used by %s and can't be opened.", cfg.PortFrom.ValueInt64(), label))
		}
	}
	if !cfg.Sources.IsUnknown() && !cfg.Sources.IsNull() {
		var sources []types.String
		resp.Diagnostics.Append(cfg.Sources.ElementsAs(ctx, &sources, false)...)
		for _, s := range sources {
			if s.IsUnknown() {
				continue
			}
			if _, err := normalizeSources([]string{s.ValueString()}); err != nil {
				resp.Diagnostics.AddAttributeError(path.Root("sources"), "Invalid source", err.Error())
			}
		}
	}
	if !cfg.Description.IsNull() && !cfg.Description.IsUnknown() && strings.ContainsAny(cfg.Description.ValueString(), "\n\r\t") {
		resp.Diagnostics.AddAttributeError(path.Root("description"), "Invalid description", "description must be a single line.")
	}
}

// ModifyPlan plans the rule in the API key's environment and refuses any other.
func (r *FirewallRuleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.client == nil {
		return // A destroy, or the provider is not configured yet.
	}
	var configured types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("environment_id"), &configured)...)
	if resp.Diagnostics.HasError() || configured.IsUnknown() {
		return
	}
	env, err := r.client.CurrentEnvironment(ctx)
	if err != nil {
		apiError(&resp.Diagnostics, "read the API key's environment", err)
		return
	}
	if configured.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("environment_id"), env.ID)...)
		return
	}
	if configured.ValueString() != env.ID {
		resp.Diagnostics.AddAttributeError(path.Root("environment_id"), "Not the API key's environment",
			fmt.Sprintf("This API key manages environment %q (%s), so its firewall rules can only be managed there. "+
				"An API key manages one environment: to manage rules in %s, configure a provider alias with that environment's API key. "+
				"Environments are created in the dashboard.", env.Name, env.ID, configured.ValueString()))
	}
}

func (r *FirewallRuleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *FirewallRuleResource) input(ctx context.Context, m firewallRuleModel, diags *diag.Diagnostics) client.FirewallRuleInput {
	var sources []string
	diags.Append(m.Sources.ElementsAs(ctx, &sources, false)...)
	in := client.FirewallRuleInput{
		Protocol:    m.Protocol.ValueString(),
		PortFrom:    m.PortFrom.ValueInt64(),
		PortTo:      m.PortFrom.ValueInt64(),
		Sources:     sources,
		Description: strPtr(m.Description),
	}
	if !m.PortTo.IsNull() && !m.PortTo.IsUnknown() {
		in.PortTo = m.PortTo.ValueInt64()
	}
	return in
}

func (r *FirewallRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan firewallRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := r.input(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	rule, err := r.client.CreateFirewallRule(ctx, plan.EnvironmentID.ValueString(), in)
	if err != nil {
		apiError(&resp.Diagnostics, "create the firewall rule", err)
		return
	}
	resp.Diagnostics.Append(setFirewallRule(ctx, &plan, rule)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *FirewallRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state firewallRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rule, err := r.client.GetFirewallRule(ctx, state.EnvironmentID.ValueString(), state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "read the firewall rule", err)
		return
	}
	resp.Diagnostics.Append(setFirewallRule(ctx, &state, rule)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *FirewallRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state firewallRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := r.input(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	rule, err := r.client.UpdateFirewallRule(ctx, state.EnvironmentID.ValueString(), state.ID.ValueString(), in)
	if err != nil {
		apiError(&resp.Diagnostics, "update the firewall rule", err)
		return
	}
	resp.Diagnostics.Append(setFirewallRule(ctx, &plan, rule)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *FirewallRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state firewallRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteFirewallRule(ctx, state.EnvironmentID.ValueString(), state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "delete the firewall rule", err)
	}
}

func (r *FirewallRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// "<rule_id>" in the API key's environment, or "<environment_id>/<rule_id>".
	ruleID, envID := req.ID, ""
	if strings.Contains(req.ID, "/") {
		var err error
		if envID, ruleID, err = splitID(req.ID, "<rule_id> or <environment_id>/<rule_id>"); err != nil {
			resp.Diagnostics.AddError("Invalid import ID", err.Error())
			return
		}
	}
	env, err := r.client.CurrentEnvironment(ctx)
	if err != nil {
		apiError(&resp.Diagnostics, "read the API key's environment", err)
		return
	}
	if envID != "" && envID != env.ID {
		resp.Diagnostics.AddError("Not the API key's environment",
			fmt.Sprintf("This API key manages environment %q (%s) and can't import rules of %s.", env.Name, env.ID, envID))
		return
	}
	envID = env.ID
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("environment_id"), envID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), ruleID)...)
}

// setFirewallRule copies a rule into m. Sources keep their configured spelling while they mean
// the same addresses as the API's (it stores "anywhere" and bare IPs as CIDRs).
func setFirewallRule(ctx context.Context, m *firewallRuleModel, rule *client.FirewallRule) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(rule.ID)
	m.Protocol = types.StringValue(rule.Protocol)
	m.PortFrom = types.Int64Value(rule.PortFrom)
	m.PortTo = types.Int64Value(rule.PortTo)
	m.Description = strValue(rule.Description)
	m.CreatedAt = types.StringValue(rule.CreatedAt)

	var prior []string
	if !m.Sources.IsNull() && !m.Sources.IsUnknown() {
		diags.Append(m.Sources.ElementsAs(ctx, &prior, false)...)
	}
	if prior == nil || !sameSources(prior, rule.Sources) {
		set, d := types.SetValueFrom(ctx, types.StringType, rule.Sources)
		diags.Append(d...)
		m.Sources = set
	}
	return diags
}
