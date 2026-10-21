// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"strings"

	"github.com/aeonmindai/terraform-provider-runcrate/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &SSHKeyResource{}
	_ resource.ResourceWithImportState = &SSHKeyResource{}
)

func NewSSHKeyResource() resource.Resource { return &SSHKeyResource{} }

// SSHKeyResource manages an SSH public key of the workspace.
type SSHKeyResource struct{ client *client.Client }

type sshKeyModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	PublicKey   types.String `tfsdk:"public_key"`
	Type        types.String `tfsdk:"type"`
	Fingerprint types.String `tfsdk:"fingerprint"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

func (r *SSHKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ssh_key"
}

func (r *SSHKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An SSH public key of the workspace. Pass its `id` as `ssh_key_id` to `runcrate_instance` to log in to the machine. " +
			"The API can't change a key, so any change replaces it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The key ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "A name for the key, unique in the workspace.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"public_key": schema.StringAttribute{
				MarkdownDescription: "The public key in OpenSSH format, such as the contents of `~/.ssh/id_ed25519.pub`. " +
					"The API never returns it, so after `terraform import` the configured value is taken as is.",
				Required:      true,
				PlanModifiers: []planmodifier.String{publicKeyReplace()},
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "The key type, such as `ED25519` or `RSA`. Read from `public_key` when not set.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplaceIfConfigured(), stringplanmodifier.UseStateForUnknown()},
			},
			"fingerprint": schema.StringAttribute{
				MarkdownDescription: "The fingerprint the API records for the key.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the key was added.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

// publicKeyReplace replaces the key when public_key changes, except right after an import, when
// the state has no public key to compare with (the API never returns it).
func publicKeyReplace() planmodifier.String {
	return stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !req.StateValue.IsNull() && normalizePublicKey(req.StateValue.ValueString()) != normalizePublicKey(req.PlanValue.ValueString())
		},
		"Replaces the key when public_key changes.",
		"Replaces the key when `public_key` changes.",
	)
}

// normalizePublicKey collapses whitespace and newlines as the API does.
func normalizePublicKey(s string) string { return strings.Join(strings.Fields(s), " ") }

// keyTypeOf reads the key type from an OpenSSH public key.
func keyTypeOf(publicKey string) string {
	algo, _, _ := strings.Cut(strings.TrimSpace(publicKey), " ")
	switch {
	case strings.Contains(algo, "ed25519"):
		return "ED25519"
	case strings.HasPrefix(algo, "ecdsa"):
		return "ECDSA"
	case algo == "ssh-dss":
		return "DSA"
	default:
		return "RSA"
	}
}

func (r *SSHKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *SSHKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	keyType := plan.Type.ValueString()
	if plan.Type.IsUnknown() || plan.Type.IsNull() {
		keyType = keyTypeOf(plan.PublicKey.ValueString())
	}
	key, err := r.client.CreateSSHKey(ctx, client.SSHKeyCreate{
		Name:      plan.Name.ValueString(),
		PublicKey: plan.PublicKey.ValueString(),
		Type:      keyType,
	})
	if err != nil {
		apiError(&resp.Diagnostics, "create the SSH key", err)
		return
	}
	setSSHKey(&plan, key)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *SSHKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key, err := r.client.GetSSHKey(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "read the SSH key", err)
		return
	}
	setSSHKey(&state, key)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *SSHKeyResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Every argument replaces the key.
	resp.Diagnostics.AddError("SSH keys can't be changed", "Every change to runcrate_ssh_key replaces it; this is a provider bug.")
}

func (r *SSHKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteSSHKey(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "delete the SSH key", err)
	}
}

func (r *SSHKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func setSSHKey(m *sshKeyModel, k *client.SSHKey) {
	m.ID = types.StringValue(k.ID)
	m.Name = types.StringValue(k.Name)
	m.Type = types.StringValue(k.Type)
	m.Fingerprint = types.StringValue(k.Fingerprint)
	m.CreatedAt = types.StringValue(k.CreatedAt)
}
