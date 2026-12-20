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
	_ resource.ResourceWithModifyPlan  = (*addonFixHoldResource)(nil)
)

// addonFixHoldImportedKey marks, in private state, a hold just imported:
// its first read takes the platform's reason, and later reads keep the one
// in state.
const addonFixHoldImportedKey = "addon_fix_hold_imported"

// The warning a hold's reason that differs from the platform's gets: the
// platform keeps the reason given when the hold was created.
const (
	addonFixHoldReasonSummary = "The hold's reason changes in Terraform state only"
	addonFixHoldReasonDetail  = "The platform keeps the reason given when the hold was created; to record a new one, remove the " +
		"hold and add it again. The platform, the portal and the ankra_addon_fix_policy data source keep showing the reason " +
		"given at creation; the new reason is kept in Terraform state only, and nothing is sent."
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
			"The platform cannot change a hold. A new `chart_name` or `cluster_id` is another hold: the old one is removed, " +
			"with `removal_reason`, and the new one created. A new `reason` changes Terraform's state only, with a plan " +
			"warning: the platform keeps the reason given when the hold was created, and the platform, the portal and the " +
			"`ankra_addon_fix_policy` data source keep showing it; to record a new one, remove the hold and add it again. A hold " +
			"removed outside Terraform is planned to be created again.\n\n" +
			"Destroy removes the hold and sends `removal_reason`. While Ankra would then upgrade the chart on its own on a " +
			"cluster the hold covers (for an organisation-wide hold: while either column of `ankra_addon_fix_policy` is " +
			"`ankra_runs_it`), only an organisation owner or admin can remove it. A plan that removes the hold, by a destroy " +
			"or by another chart or cluster replacing it, warns when the chart is then left to Ankra, and warns that it could " +
			"not check when it cannot read the setting.\n\n" +
			"Creating it where the chart is already held in the same scope adopts that hold when its reason is the configured " +
			"one, and is refused otherwise, so a hold made elsewhere is never taken over: import it instead. Do not use " +
			"`create_before_destroy` with this resource: on " +
			"a forced replacement (`-replace` or a taint) the new copy's create is answered with the hold already there, so it " +
			"adopts the same hold id, and destroying the deposed copy then deletes that hold, leaving the chart not held " +
			"until the next apply holds it again.\n\n" +
			"An organisation-wide hold needs a token and member that are not confined to one project; a cluster's hold needs " +
			"the cluster in the provider's project. Reading needs `security.read`; writing needs `security.manage`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the hold.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"chart_name": schema.StringAttribute{
				MarkdownDescription: "The Helm chart's name, in lower case: at most 250 characters of a-z, 0-9, `.`, `_` and `-`. " +
					"Another chart is another hold: the old one is removed and the new one created.",
				Required:      true,
				Validators:    []validator.String{addonFixChartNameValidator{}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"cluster_id": schema.StringAttribute{
				MarkdownDescription: "The cluster the hold is on. Unset, the chart is held across the organisation. Another scope " +
					"is another hold: the old one is removed and the new one created.",
				Optional:      true,
				Validators:    []validator.String{securityUUIDValidator{}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"reason": schema.StringAttribute{
				MarkdownDescription: "Why the chart is held, at most 1000 characters, sent when the hold is created and shown " +
					"with it. The platform keeps the reason given when the hold was created and cannot change it: a new value " +
					"changes Terraform's state only, with a plan warning, and the platform, the portal and the " +
					"`ankra_addon_fix_policy` data source keep showing the reason given at creation. To record a new one, remove " +
					"the hold and add it again. After an import, it is the platform's.",
				Optional: true,
				Validators: []validator.String{addonFixReasonValidator{
					maximum: client.AddonFixMaxHoldReasonLength, isTrimmed: true,
				}},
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

// ModifyPlan warns that a new reason changes state only, and that removing
// a hold whose chart Ankra would then upgrade on its own leaves it to Ankra,
// whether a destroy or a replacement (another chart or cluster) removes it:
// the plan itself shows only an update, a destroy or a replacement.
func (holdResource *addonFixHoldResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.State.Raw.IsNull() {
		return
	}
	var state addonFixHoldModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	if request.Plan.Raw.IsNull() {
		holdResource.warnRemoval(ctx, &state, &response.Diagnostics)
		return
	}
	var plan addonFixHoldModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	if !plan.ChartName.Equal(state.ChartName) || !plan.ClusterID.Equal(state.ClusterID) {
		// Another chart or scope replaces the hold, which removes this one.
		holdResource.warnRemoval(ctx, &state, &response.Diagnostics)
		return
	}
	if !plan.Reason.IsUnknown() && !plan.Reason.Equal(state.Reason) {
		response.Diagnostics.AddAttributeWarning(path.Root("reason"), addonFixHoldReasonSummary, addonFixHoldReasonDetail)
	}
}

// warnRemoval warns when removing the hold leaves its chart to Ankra, by the
// platform's rule: a cluster's hold while that cluster's level is
// ankra_runs_it and no other hold of the chart covers it; an
// organisation-wide hold while either column is ankra_runs_it. When it
// cannot read what it needs, it warns that it could not check.
func (holdResource *addonFixHoldResource) warnRemoval(ctx context.Context, state *addonFixHoldModel, diagnostics *diag.Diagnostics) {
	chart := state.ChartName.ValueString()
	couldNotCheck := func(why string) {
		diagnostics.AddWarning("Could not check whether removing this hold leaves "+chart+" to Ankra",
			"This plan removes the hold on "+chart+" (a destroy, or another chart or cluster replacing it), and the provider "+
				"could not read whether Ankra would then upgrade "+chart+" on its own: "+why+" Only an organisation owner or admin "+
				"can remove a hold while Ankra would then upgrade the chart on its own ("+addonFixTrialToday+"); the platform "+
				"checks that when the hold is removed.")
	}
	var lookup diag.Diagnostics
	apiClient := holdResource.holdClient(state.ClusterID, &lookup)
	if apiClient == nil {
		couldNotCheck(addonFixDiagnosticsText(lookup))
		return
	}
	where := ""
	if state.ClusterID.IsNull() {
		setting, readError := apiClient.GetAddonFixSetting(ctx)
		if readError != nil {
			couldNotCheck(addonFixErrorText(readError, ""))
			return
		}
		if setting.ProductionLevel != client.AddonFixLevelAnkraRunsIt && setting.NonProductionLevel != client.AddonFixLevelAnkraRunsIt {
			return
		}
		where = "every cluster of a column at ankra_runs_it"
	} else {
		cluster, readError := apiClient.GetAddonFixCluster(ctx, state.ClusterID.ValueString())
		if readError != nil {
			couldNotCheck(addonFixErrorText(readError, state.ClusterID.ValueString()))
			return
		}
		if cluster.Effective.Level != client.AddonFixLevelAnkraRunsIt {
			return
		}
		for _, other := range cluster.Holds {
			if other.ID != state.ID.ValueString() && other.ChartName == chart {
				return
			}
		}
		where = "cluster " + state.ClusterID.ValueString()
	}
	diagnostics.AddWarning("Removing this hold leaves "+chart+" to Ankra",
		"This plan removes the hold on "+chart+" (a destroy, or another chart or cluster replacing it), and Ankra is then to "+
			"upgrade "+chart+" on its own on "+
			where+" ("+addonFixTrialToday+"). Only an organisation owner or admin can remove it, and removal_reason is kept "+
			"in the audit log.")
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
	// A hold already there is adopted only when its reason is the configured
	// one: one made elsewhere for another reason ("breaks payments, do not
	// upgrade") is never taken over, so a later destroy cannot remove it.
	if !isCreated && !types.StringPointerValue(hold.Reason).Equal(plan.Reason) {
		response.Diagnostics.AddError("Chart already held",
			"The chart "+hold.ChartName+" is already held in this scope (hold "+hold.ID+") with reason "+quotedSetting(hold.Reason)+
				", not "+knownStringSetting(plan.Reason)+". Terraform does not take over a hold made elsewhere for another reason. "+
				"Import it (terraform import <address> "+hold.ID+") so the plan shows the difference, or configure the reason it "+
				"has. Nothing was changed.")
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
	imported, importedDiagnostics := request.Private.GetKey(ctx, addonFixHoldImportedKey)
	response.Diagnostics.Append(importedDiagnostics...)
	for index := range holds {
		if holds[index].ID != state.ID.ValueString() {
			continue
		}
		addonFixApplyHold(&state, &holds[index])
		// The reason in state is the one Terraform was given; only an import
		// takes the platform's, which is the reason given at creation.
		if len(imported) > 0 {
			state.Reason = types.StringPointerValue(holds[index].Reason)
			response.Diagnostics.Append(response.Private.SetKey(ctx, addonFixHoldImportedKey, nil)...)
		}
		response.Diagnostics.Append(response.State.Set(ctx, &state)...)
		response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
		return
	}
	removeWhenTargetChanged(ctx, apiClient, response)
}

// Update records a new reason or removal_reason in state; the platform
// cannot change a hold, so nothing is sent. A new chart or scope replaces
// the hold.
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
	response.Diagnostics.Append(response.Private.SetKey(ctx, addonFixHoldImportedKey, []byte("true"))...)
}

// addonFixApplyHold copies a hold the platform answered onto the model,
// all but the reason, which state keeps as Terraform was given it.
func addonFixApplyHold(model *addonFixHoldModel, hold *client.AddonFixHold) {
	model.ID = types.StringValue(hold.ID)
	model.ChartName = types.StringValue(hold.ChartName)
	// The platform answers a cluster id in lower case; a configured id in
	// another case is the same cluster and keeps its spelling.
	if hold.ClusterID == nil || model.ClusterID.IsNull() || model.ClusterID.IsUnknown() ||
		!strings.EqualFold(model.ClusterID.ValueString(), *hold.ClusterID) {
		model.ClusterID = types.StringPointerValue(hold.ClusterID)
	}
	model.CreatedAt = optionalString(hold.CreatedAt)
	model.CreatedBy = types.StringPointerValue(hold.CreatedBy)
}
