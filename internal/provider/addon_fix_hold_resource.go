// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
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
	_ resource.Resource                = (*addonFixHoldResource)(nil)
	_ resource.ResourceWithConfigure   = (*addonFixHoldResource)(nil)
	_ resource.ResourceWithImportState = (*addonFixHoldResource)(nil)
)

type addonFixHoldResource struct {
	configuredClient
}

type addonFixHoldModel struct {
	ID            types.String `tfsdk:"id"`
	ChartName     types.String `tfsdk:"chart_name"`
	ClusterID     types.String `tfsdk:"cluster_id"`
	Reason        types.String `tfsdk:"reason"`
	RemovalReason types.String `tfsdk:"removal_reason"`
	CreatedAt     types.String `tfsdk:"created_at"`
	CreatedBy     types.String `tfsdk:"created_by"`
}

// NewAddonFixHoldResource returns the ankra_addon_fix_hold resource, the
// counterpart of `ankra security addon-fixes holds add|remove`.
func NewAddonFixHoldResource() resource.Resource {
	return &addonFixHoldResource{}
}

func (holdResource *addonFixHoldResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_addon_fix_hold"
}

func (holdResource *addonFixHoldResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "A hold in the organisation's **Security fixes for add-ons** setting (`ankra security addon-fixes holds`): " +
			"a Helm chart Ankra never upgrades on its own, across the organisation or on one cluster, whatever the levels say. " +
			"The fix card still shows the upgrade.\n\n" +
			"The platform cannot change a hold, so a new `chart_name`, `cluster_id` or `reason` replaces it: the hold is removed " +
			"and created again. A hold removed outside Terraform is planned to be created again. Do not use " +
			"`create_before_destroy`: the platform answers a chart already held in the same scope with the hold already there.\n\n" +
			"Destroy removes the hold and sends `removal_reason`. While Ankra would then upgrade the chart on its own on a " +
			"cluster the hold covers (for an organisation-wide hold: while either column of `ankra_addon_fix_policy` is " +
			"`ankra_runs_it`), only an organisation owner or admin can remove it.\n\n" +
			"Creating it where the chart is already held in the same scope adopts that hold when its reason is the configured " +
			"one, and is refused otherwise: import it instead. An organisation-wide hold needs a token and member that are not " +
			"confined to one project; a cluster's hold needs the cluster in the provider's project. Reading needs " +
			"`security.read`; writing needs `security.manage`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the hold.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"chart_name": schema.StringAttribute{
				MarkdownDescription: "The Helm chart's name, in lower case: at most 250 characters of a-z, 0-9, `.`, `_` and `-`. " +
					"Changing it replaces the hold.",
				Required:      true,
				Validators:    []validator.String{addonFixChartNameValidator{}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"cluster_id": schema.StringAttribute{
				MarkdownDescription: "The cluster the hold is on. Unset, the chart is held across the organisation. Changing it " +
					"replaces the hold.",
				Optional:      true,
				Validators:    []validator.String{securityUUIDValidator{}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"reason": schema.StringAttribute{
				MarkdownDescription: "Why the chart is held, at most 1000 characters, shown with the hold. Changing it replaces the hold.",
				Optional:            true,
				Validators: []validator.String{addonFixReasonValidator{
					maximum: client.AddonFixMaxHoldReasonLength, isTrimmed: true,
				}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"removal_reason": addonFixRemovalReasonAttribute("the hold"),
			"created_at": schema.StringAttribute{
				MarkdownDescription: "When the hold was made (RFC 3339).",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_by": schema.StringAttribute{
				MarkdownDescription: "Who made the hold.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

// holdClient is the client for a hold: a cluster's hold reads and writes in
// the provider's project, so it needs project_id when the organisation has
// several; an organisation-wide hold does not.
func (holdResource *addonFixHoldResource) holdClient(clusterID types.String, diagnostics *diag.Diagnostics) *client.Client {
	if clusterID.IsNull() {
		return holdResource.requireOrganisationClient(diagnostics)
	}
	return holdResource.requireClient(diagnostics)
}

func (holdResource *addonFixHoldResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	var plan addonFixHoldModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	apiClient := holdResource.holdClient(plan.ClusterID, &response.Diagnostics)
	if apiClient == nil {
		return
	}
	hold, isCreated, createError := apiClient.CreateAddonFixHold(ctx, client.AddonFixHoldCreate{
		ChartName: plan.ChartName.ValueString(),
		ClusterID: stringPointer(plan.ClusterID),
		Reason:    stringPointer(plan.Reason),
	})
	if createError != nil {
		response.Diagnostics.AddError("Unable to hold the chart", addonFixErrorText(createError, plan.ClusterID.ValueString()))
		return
	}
	if !isCreated && !types.StringPointerValue(hold.Reason).Equal(plan.Reason) {
		response.Diagnostics.AddError("Chart already held",
			"The chart "+hold.ChartName+" is already held in this scope (hold "+hold.ID+") with reason "+
				quotedSetting(hold.Reason)+", not "+knownStringSetting(plan.Reason)+". The platform keeps one hold per chart and "+
				"scope and cannot change its reason. Import it (terraform import <address> "+hold.ID+") and replace it there, or "+
				"configure the reason it has. Nothing was changed.")
		return
	}
	addonFixApplyHold(&plan, hold)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Read finds the hold among those that cover its cluster, or among the
// organisation's and the provider's project's holds when it has no cluster
// (or was just imported). The platform has no read of one hold.
func (holdResource *addonFixHoldResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	var state addonFixHoldModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	apiClient := holdResource.holdClient(state.ClusterID, &response.Diagnostics)
	if apiClient == nil {
		return
	}
	clusterID := state.ClusterID.ValueString()
	holds, listError := apiClient.ListAddonFixHolds(ctx, clusterID)
	if listError != nil {
		response.Diagnostics.AddError("Unable to read the add-on holds", addonFixErrorText(listError, clusterID))
		return
	}
	for index := range holds {
		if holds[index].ID != state.ID.ValueString() {
			continue
		}
		addonFixApplyHold(&state, &holds[index])
		response.Diagnostics.Append(response.State.Set(ctx, &state)...)
		response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
		return
	}
	removeWhenTargetChanged(ctx, apiClient, response)
}

// Update records a new removal_reason; every other change replaces the hold.
func (holdResource *addonFixHoldResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	var plan addonFixHoldModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete removes the hold with the recorded removal reason; a hold already
// gone counts as removed.
func (holdResource *addonFixHoldResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	var state addonFixHoldModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	apiClient := holdResource.holdClient(state.ClusterID, &response.Diagnostics)
	if apiClient == nil {
		return
	}
	reason, hasReason := addonFixRecordedRemovalReason(state.RemovalReason, "the hold", &response.Diagnostics)
	if !hasReason {
		return
	}
	_, removeError := apiClient.RemoveAddonFixHold(ctx, state.ID.ValueString(), reason)
	if removeError == nil || deletedWhenNotFound(ctx, removeError, apiClient, request.Private, &response.Diagnostics) ||
		response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.AddError("Unable to remove the hold", addonFixErrorText(removeError, ""))
}

// ImportState imports by hold id. A hold on a cluster is found when the
// cluster is in the provider's project.
func (holdResource *addonFixHoldResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), request, response)
}

// addonFixApplyHold copies a hold the platform answered onto the model.
func addonFixApplyHold(model *addonFixHoldModel, hold *client.AddonFixHold) {
	model.ID = types.StringValue(hold.ID)
	model.ChartName = types.StringValue(hold.ChartName)
	// The platform answers a cluster id in lower case; a configured id in
	// another case is the same cluster and keeps its spelling.
	if hold.ClusterID == nil || model.ClusterID.IsNull() || model.ClusterID.IsUnknown() ||
		!strings.EqualFold(model.ClusterID.ValueString(), *hold.ClusterID) {
		model.ClusterID = types.StringPointerValue(hold.ClusterID)
	}
	model.Reason = types.StringPointerValue(hold.Reason)
	model.CreatedAt = optionalString(hold.CreatedAt)
	model.CreatedBy = types.StringPointerValue(hold.CreatedBy)
}
