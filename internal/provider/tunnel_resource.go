// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ resource.Resource                = (*tunnelResource)(nil)
	_ resource.ResourceWithConfigure   = (*tunnelResource)(nil)
	_ resource.ResourceWithImportState = (*tunnelResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*tunnelResource)(nil)
)

type tunnelResource struct {
	configuredClient
}

type tunnelModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	Hostnames        types.Map    `tfsdk:"hostnames"`
	RotationTriggers types.Map    `tfsdk:"rotation_triggers"`
	Status           types.String `tfsdk:"status"`
	RelayAddress     types.String `tfsdk:"relay_address"`
	ConnectorImage   types.String `tfsdk:"connector_image"`
	Token            types.String `tfsdk:"token"`
}

// NewTunnelResource returns the ankra_tunnel resource, the counterpart of
// `ankra tunnel`.
func NewTunnelResource() resource.Resource {
	return &tunnelResource{}
}

func (tunnel *tunnelResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_tunnel"
}

func (tunnel *tunnelResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "An Ankra Tunnel (`ankra tunnel`): publishes a service that has no public address, such as one behind NAT or in a " +
			"private network, on a hostname in one of the organisation's Ankra Cloud DNS zones. Run a connector next to the service with " +
			"`connector_image`, `relay_address` and `token`; it dials out, and requests to the hostname reach the service through it.\n\n" +
			tunnelTokenNotReadable + ", so `token` is set at create, kept in state (marked sensitive) and null after an import. Change any " +
			"value in `rotation_triggers` to replace it in place: the tunnel and its hostnames stay, and the old token stops working within " +
			"seconds, so its connectors are disconnected until they run with the new one. State holds the token in plain text, so protect the state.\n\n" +
			"Changing the name or the hostnames updates the tunnel in place, and its connectors need no restart. Destroy deletes the tunnel: " +
			"its hostnames stop reaching the service. A tunnel Ankra runs for a cluster can be read and not changed. Writes need a token of an organisation admin.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the tunnel.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name of the tunnel, unique in the organisation: 1 to 63 lower-case letters, digits and hyphens.",
				Required:            true,
				Validators:          []validator.String{tunnelNameValidator{}},
			},
			"hostnames": schema.MapAttribute{
				MarkdownDescription: "The complete set of public hostnames, each with the `http` or `https` URL its requests go to as the connector reaches it, " +
					"such as `\"app.example.com\" = \"http://localhost:3000\"`. A hostname must be in a verified Ankra Cloud DNS zone of the organisation and have no " +
					"`A`, `AAAA` or `CNAME` record. A hostname added outside Terraform is removed. Unset publishes nothing.",
				Optional:    true,
				ElementType: types.StringType,
				Validators:  []validator.Map{tunnelHostnamesValidator{}},
			},
			"rotation_triggers": schema.MapAttribute{
				MarkdownDescription: "Arbitrary values; changing any of them replaces the token in place. Adding them to an imported tunnel replaces its token too, " +
					"which is how Terraform gets one for it.",
				Optional:    true,
				ElementType: types.StringType,
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "`connected`, `disconnected` or `inactive` (no connector has connected yet), as last read.",
				Computed:            true,
			},
			"relay_address": schema.StringAttribute{
				MarkdownDescription: "Address the connector dials: its `ANKRA_TUNNEL_RELAY`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"connector_image": schema.StringAttribute{
				MarkdownDescription: "Container image of the connector. Null while none is published.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"token": schema.StringAttribute{
				MarkdownDescription: "The connector's token: its `ANKRA_TUNNEL_TOKEN`. " + tunnelTokenNotReadable + ", so it is null after an import until `rotation_triggers` replaces it.",
				Computed:            true,
				Sensitive:           true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

// ModifyPlan marks the token unknown when rotation_triggers changes, because
// the update replaces it.
func (tunnel *tunnelResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.State.Raw.IsNull() || request.Plan.Raw.IsNull() {
		return
	}
	var plan, state tunnelModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() || registryRotationTriggersEqual(plan.RotationTriggers, state.RotationTriggers) {
		return
	}
	response.Diagnostics.Append(response.Plan.SetAttribute(ctx, path.Root("token"), types.StringUnknown())...)
	response.Diagnostics.AddWarning("The token of tunnel "+state.Name.ValueString()+" will be replaced",
		"The current token stops working within seconds, so the tunnel's hostnames do not reach the service until a connector runs with the new one.")
}

func (tunnel *tunnelResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := tunnel.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan tunnelModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	origins := applicationStringMap(ctx, plan.Hostnames, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	minted, createError := apiClient.CreateTunnel(ctx, client.TunnelCreate{Name: plan.Name.ValueString(), Hostnames: tunnelHostnamesFromMap(origins)})
	if createError != nil {
		detail := tunnelErrorText(createError)
		if tunnelReason(createError) == tunnelReasonNameTaken {
			detail += " To manage that tunnel with Terraform, import it: terraform import <address> " + plan.Name.ValueString()
		}
		response.Diagnostics.AddError("Unable to create the tunnel", detail)
		return
	}
	tunnelToState(&minted.Tunnel, &plan)
	plan.Token = types.StringValue(minted.Token)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (tunnel *tunnelResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := tunnel.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state tunnelModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetTunnel(ctx, state.ID.ValueString())
	if isTunnelNotFound(readError) && removeWhenNotFound(ctx, readError, apiClient, response) {
		return
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the tunnel", tunnelErrorText(readError))
		return
	}
	tunnelToState(stored, &state)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Update changes the name and hostnames first and replaces the token last. When
// only the replacement fails, state keeps the old rotation_triggers, so the next
// apply replaces it again.
func (tunnel *tunnelResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := tunnel.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state tunnelModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	planned := applicationStringMap(ctx, plan.Hostnames, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	tunnelID := state.ID.ValueString()
	update := client.TunnelUpdate{}
	if !plan.Name.Equal(state.Name) {
		update.Name = stringPointer(plan.Name)
	}
	if !registryRotationTriggersEqual(plan.Hostnames, state.Hostnames) {
		hostnames := tunnelHostnamesFromMap(planned)
		update.Hostnames = &hostnames
	}
	next := plan
	next.Token = state.Token
	next.Status = state.Status
	next.RelayAddress = state.RelayAddress
	next.ConnectorImage = state.ConnectorImage
	next.RotationTriggers = state.RotationTriggers
	if update.Name != nil || update.Hostnames != nil {
		updated, updateError := apiClient.UpdateTunnel(ctx, tunnelID, update)
		if updateError != nil {
			response.Diagnostics.AddError("Unable to change the tunnel", tunnelErrorText(updateError))
			return
		}
		tunnelToState(updated, &next)
	}
	if !registryRotationTriggersEqual(plan.RotationTriggers, state.RotationTriggers) {
		minted, rotateError := apiClient.RotateTunnelToken(ctx, tunnelID)
		if rotateError != nil {
			tunnelKeepPlannedInstall(&next, &plan)
			response.Diagnostics.Append(response.State.Set(ctx, &next)...)
			response.Diagnostics.AddError("Unable to replace the tunnel's token",
				tunnelErrorText(rotateError)+" The next apply tries again. If the platform did replace it, the token in state no longer works until then.")
			return
		}
		tunnelToState(&minted.Tunnel, &next)
		next.Token = types.StringValue(minted.Token)
	}
	next.RotationTriggers = plan.RotationTriggers
	tunnelKeepPlannedInstall(&next, &plan)
	response.Diagnostics.Append(response.State.Set(ctx, &next)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (tunnel *tunnelResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := tunnel.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state tunnelModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	deleteError := apiClient.DeleteTunnel(ctx, state.ID.ValueString())
	if deleteError == nil || (isTunnelNotFound(deleteError) &&
		(deletedWhenNotFound(ctx, deleteError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError())) {
		return
	}
	response.Diagnostics.AddError("Unable to delete the tunnel", tunnelErrorText(deleteError))
}

// ImportState imports by id or name. The token cannot be read back.
func (tunnel *tunnelResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	if securityUUIDPattern.MatchString(request.ID) {
		resource.ImportStatePassthroughID(ctx, path.Root("id"), request, response)
		return
	}
	apiClient := tunnel.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	tunnels, listError := apiClient.ListTunnels(ctx)
	if listError != nil {
		response.Diagnostics.AddError("Unable to read the tunnels", tunnelErrorText(listError))
		return
	}
	stored := tunnelByName(tunnels, request.ID)
	if stored == nil {
		response.Diagnostics.AddError("Tunnel not found", "This organisation has no tunnel named "+request.ID+".")
		return
	}
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), stored.ID)...)
}

// tunnelToState copies what the platform reports into state. The token and
// rotation_triggers are not reported and are left as they are, as is an empty
// hostnames map, which publishes the same as none.
func tunnelToState(tunnel *client.Tunnel, state *tunnelModel) {
	state.ID = types.StringValue(tunnel.ID)
	state.Name = types.StringValue(tunnel.Name)
	state.Status = types.StringValue(tunnel.Status)
	state.RelayAddress = optionalString(tunnel.Install.RelayAddress)
	state.ConnectorImage = optionalStringFromPointer(tunnel.Install.Image)
	if len(tunnel.Hostnames) > 0 || len(state.Hostnames.Elements()) > 0 {
		state.Hostnames = applicationMapValue(tunnelHostnamesToMap(tunnel.Hostnames))
	}
}

// tunnelKeepPlannedInstall puts back the values the plan promised for a tunnel
// that already had them: an update may not change them, and the next read does.
func tunnelKeepPlannedInstall(next *tunnelModel, plan *tunnelModel) {
	if !plan.RelayAddress.IsUnknown() {
		next.RelayAddress = plan.RelayAddress
	}
	if !plan.ConnectorImage.IsUnknown() {
		next.ConnectorImage = plan.ConnectorImage
	}
}
