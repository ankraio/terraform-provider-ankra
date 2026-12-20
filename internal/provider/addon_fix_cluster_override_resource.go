// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"strconv"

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
	_ resource.Resource                = (*addonFixClusterOverrideResource)(nil)
	_ resource.ResourceWithConfigure   = (*addonFixClusterOverrideResource)(nil)
	_ resource.ResourceWithImportState = (*addonFixClusterOverrideResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*addonFixClusterOverrideResource)(nil)
)

type addonFixClusterOverrideResource struct {
	configuredClient
}

type addonFixClusterOverrideModel struct {
	ID                types.String `tfsdk:"id"`
	ClusterID         types.String `tfsdk:"cluster_id"`
	Level             types.String `tfsdk:"level"`
	Reason            types.String `tfsdk:"reason"`
	RemovalReason     types.String `tfsdk:"removal_reason"`
	EffectiveLevel    types.String `tfsdk:"effective_level"`
	Rule              types.String `tfsdk:"rule"`
	Class             types.String `tfsdk:"class"`
	Purpose           types.String `tfsdk:"purpose"`
	ClassLevel        types.String `tfsdk:"class_level"`
	IsOverrideClamped types.Bool   `tfsdk:"is_override_clamped"`
	UpdatedAt         types.String `tfsdk:"updated_at"`
	UpdatedBy         types.String `tfsdk:"updated_by"`
}

// addonFixRemovalReasonAttribute is the reason a removal sends: required,
// one line, sent only when Terraform removes the object.
func addonFixRemovalReasonAttribute(subject string) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "Why " + subject + " is removed, in one line of at most 500 characters, sent only when Terraform " +
			"removes it (destroy, or a replacement) and kept in the organisation's audit log. The platform refuses a removal " +
			"without one. Changing it writes nothing; it only changes what a later removal sends. After an import, apply once " +
			"so the configured value is recorded before a destroy.",
		Required:   true,
		Validators: []validator.String{addonFixReasonValidator{maximum: client.AddonFixMaxReasonLength, isOneLine: true}},
	}
}

// NewAddonFixClusterOverrideResource returns the
// ankra_addon_fix_cluster_override resource, the counterpart of
// `ankra security addon-fixes cluster set|remove`.
func NewAddonFixClusterOverrideResource() resource.Resource {
	return &addonFixClusterOverrideResource{}
}

func (overrideResource *addonFixClusterOverrideResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_addon_fix_cluster_override"
}

func (overrideResource *addonFixClusterOverrideResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	computedString := func(description string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: description, Computed: true}
	}
	response.Schema = schema.Schema{
		MarkdownDescription: "A cluster's own level in the organisation's **Security fixes for add-ons** setting (`ankra security " +
			"addon-fixes cluster`). A cluster's own level can only make it stricter than its column of `ankra_addon_fix_policy`: " +
			"one that asks for more is stored as asked and the column's level applies, which `is_override_clamped` shows. " +
			"`level` reads back as stored, so a change made elsewhere shows as drift, and an own level removed outside " +
			"Terraform is planned to be set again.\n\n" +
			"Setting `level` to `ankra_runs_it` needs `reason` unless the cluster's own level already is `ankra_runs_it`: the " +
			"platform requires one, and an organisation owner or admin, whenever the change leaves the cluster at " +
			"`ankra_runs_it` where it was not. A level must be known when planning.\n\n" +
			"Destroy removes the cluster's own level, so it follows its column again, and sends `removal_reason`. While the " +
			"cluster would then be at `ankra_runs_it`, only an organisation owner or admin can remove it, and a plan that " +
			"removes it, by a destroy or by `cluster_id` moving to another cluster, warns that the cluster is then left " +
			"there.\n\n" +
			"Creating it over an own level stored outside Terraform with a different level is refused: import it instead. " +
			"The cluster must be in the provider's project. Reading needs `security.read`; writing needs `security.manage`.",
		Attributes: map[string]schema.Attribute{
			"id": clusterSettingsIDAttribute("The cluster id."),
			"cluster_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the cluster. Changing it replaces the resource.",
				Required:            true,
				Validators:          []validator.String{securityUUIDValidator{}},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"level": schema.StringAttribute{
				MarkdownDescription: "The cluster's own level: " + addonFixLevelDescription + ".",
				Required:            true,
				Validators:          []validator.String{securityOneOf(client.AddonFixLevels...)},
			},
			"reason": schema.StringAttribute{
				MarkdownDescription: "Why, in one line of at most 500 characters, sent with every change of `level` and kept in the " +
					"organisation's audit log. Required when `level` changes to `ankra_runs_it`. The platform does not return it, " +
					"so changing only the reason writes nothing.",
				Optional:   true,
				Validators: []validator.String{addonFixReasonValidator{maximum: client.AddonFixMaxReasonLength, isOneLine: true}},
			},
			"removal_reason":  addonFixRemovalReasonAttribute("the cluster's own level"),
			"effective_level": computedString("The level the cluster's add-ons get before holds."),
			"rule": computedString("What decided `effective_level`: `organisation_default`, `organisation_class_level` or " +
				"`cluster_override`."),
			"class": computedString("The column the cluster reads: `production` or `non_production`."),
			"purpose": computedString("What the cluster's purpose was read as: `production`, `unconfirmed` (which counts as " +
				"production) or `confirmed_non_production`."),
			"class_level": computedString("The level the cluster's column gives."),
			"is_override_clamped": schema.BoolAttribute{
				MarkdownDescription: "Whether `level` asks for more than the column gives, so the column's level applies instead.",
				Computed:            true,
			},
			"updated_at": computedString("When the cluster's own level was last set (RFC 3339)."),
			"updated_by": computedString("Who last set the cluster's own level."),
		},
	}
}

// ModifyPlan refuses at plan time a change to ankra_runs_it without a
// reason, and keeps the computed attributes when the level does not change,
// which writes nothing.
func (overrideResource *addonFixClusterOverrideResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	var state *addonFixClusterOverrideModel
	if !request.State.Raw.IsNull() {
		state = &addonFixClusterOverrideModel{}
		response.Diagnostics.Append(request.State.Get(ctx, state)...)
	}
	if request.Plan.Raw.IsNull() {
		if state != nil {
			addonFixWarnOverrideRemoval(state, &response.Diagnostics)
		}
		return
	}
	var plan addonFixClusterOverrideModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	if state != nil && !plan.ClusterID.Equal(state.ClusterID) {
		// Another cluster replaces the resource, which removes this
		// cluster's own level.
		addonFixWarnOverrideRemoval(state, &response.Diagnostics)
	}
	if plan.Level.IsUnknown() {
		response.Diagnostics.AddAttributeError(path.Root("level"), "Level not known when planning",
			"The level must be known when planning, so the plan shows whether it lets Ankra upgrade on its own. Set level "+
				"from a value known before apply.")
		return
	}
	if plan.Level.ValueString() == client.AddonFixLevelAnkraRunsIt && plan.Reason.IsNull() &&
		overrideResource.priorLevel(ctx, state, plan.ClusterID) != client.AddonFixLevelAnkraRunsIt {
		response.Diagnostics.AddAttributeError(path.Root("reason"), "Reason required to let Ankra run add-on fixes",
			"level = \"ankra_runs_it\" can mean Ankra is to upgrade this cluster's add-ons on its own ("+addonFixTrialToday+"). "+
				"When it does, the platform needs an organisation owner or admin and a one-line reason, kept in the audit log: set "+
				"reason (at most 500 characters).")
	}
	if state == nil || !plan.Level.Equal(state.Level) || !plan.ClusterID.Equal(state.ClusterID) {
		return
	}
	plan.EffectiveLevel, plan.Rule, plan.Class, plan.Purpose = state.EffectiveLevel, state.Rule, state.Class, state.Purpose
	plan.ClassLevel, plan.IsOverrideClamped = state.ClassLevel, state.IsOverrideClamped
	plan.UpdatedAt, plan.UpdatedBy = state.UpdatedAt, state.UpdatedBy
	response.Diagnostics.Append(response.Plan.Set(ctx, &plan)...)
}

// priorLevel is the cluster's own level before this change: the refreshed
// state, or on create the level the platform stores, so adopting an own
// level of ankra_runs_it set elsewhere raises nothing. It is empty when there
// is none or it cannot be read.
func (overrideResource *addonFixClusterOverrideResource) priorLevel(ctx context.Context, state *addonFixClusterOverrideModel,
	clusterID types.String) string {
	if state != nil {
		return state.Level.ValueString()
	}
	if clusterID.IsUnknown() || clusterID.IsNull() {
		return ""
	}
	var lookup diag.Diagnostics
	apiClient := overrideResource.requireClient(&lookup)
	if apiClient == nil {
		return ""
	}
	current, readError := apiClient.GetAddonFixCluster(ctx, clusterID.ValueString())
	if readError != nil || current.Override == nil {
		return ""
	}
	return current.Override.Level
}

// addonFixWarnOverrideRemoval warns, when a plan removes a cluster's own
// level that is stricter than a column at ankra_runs_it (a destroy, or
// cluster_id moving to another cluster), that the cluster then follows that
// column: the plan shows only a destroy or a replacement.
func addonFixWarnOverrideRemoval(state *addonFixClusterOverrideModel, diagnostics *diag.Diagnostics) {
	if state.ClassLevel.ValueString() != client.AddonFixLevelAnkraRunsIt || state.Level.ValueString() == client.AddonFixLevelAnkraRunsIt {
		return
	}
	diagnostics.AddWarning("Removing this own level leaves the cluster at ankra_runs_it",
		"This plan removes the own level ("+state.Level.ValueString()+") of cluster "+state.ClusterID.ValueString()+" (a "+
			"destroy, or cluster_id moving to another cluster), so that cluster follows its column again, which is "+
			"ankra_runs_it: Ankra is to upgrade "+
			"its add-ons on its own ("+addonFixTrialToday+"). Only an organisation owner or admin can remove it, and "+
			"removal_reason is kept in the audit log.")
}

func (overrideResource *addonFixClusterOverrideResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := overrideResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan addonFixClusterOverrideModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := plan.ClusterID.ValueString()
	current, readError := apiClient.GetAddonFixCluster(ctx, clusterID)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the cluster's add-on security fix level", addonFixErrorText(readError, clusterID))
		return
	}
	written := current
	if current.Override != nil {
		var changes storedSettingChanges
		changes.add("level", strconv.Quote(current.Override.Level), strconv.Quote(plan.Level.ValueString()))
		if refuseCreateOverStoredSettings(&response.Diagnostics, "an own add-on security fix level for cluster "+clusterID,
			"terraform import <address> "+clusterID, changes) {
			return
		}
	} else {
		var writeError error
		written, writeError = apiClient.SetAddonFixClusterOverride(ctx, clusterID, client.AddonFixOverrideUpdate{
			Level: plan.Level.ValueString(), Reason: stringPointer(plan.Reason),
		})
		if writeError != nil {
			response.Diagnostics.AddError("Unable to set the cluster's add-on security fix level", addonFixErrorText(writeError, clusterID))
			return
		}
	}
	addonFixApplyCluster(&plan, written)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (overrideResource *addonFixClusterOverrideResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := overrideResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state addonFixClusterOverrideModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := state.ClusterID.ValueString()
	current, readError := apiClient.GetAddonFixCluster(ctx, clusterID)
	if readError != nil {
		// No 404 here means the own level is gone (that reads as an
		// override of null): it is a cluster outside the provider's scope,
		// or deleted, and the error says which to do.
		response.Diagnostics.AddError("Unable to read the cluster's add-on security fix level", addonFixErrorText(readError, clusterID))
		return
	}
	if current.Override == nil {
		response.State.RemoveResource(ctx)
		return
	}
	state.ID = state.ClusterID
	state.Level = types.StringValue(current.Override.Level)
	addonFixApplyCluster(&state, current)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Update sets the new level; a change of a reason alone writes nothing.
func (overrideResource *addonFixClusterOverrideResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := overrideResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state addonFixClusterOverrideModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	plan.ID = plan.ClusterID
	if plan.Level.Equal(state.Level) {
		response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
		return
	}
	clusterID := plan.ClusterID.ValueString()
	written, writeError := apiClient.SetAddonFixClusterOverride(ctx, clusterID, client.AddonFixOverrideUpdate{
		Level: plan.Level.ValueString(), Reason: stringPointer(plan.Reason),
	})
	if writeError != nil {
		response.Diagnostics.AddError("Unable to set the cluster's add-on security fix level", addonFixErrorText(writeError, clusterID))
		return
	}
	addonFixApplyCluster(&plan, written)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete removes the cluster's own level with the recorded removal reason.
func (overrideResource *addonFixClusterOverrideResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := overrideResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state addonFixClusterOverrideModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := state.ClusterID.ValueString()
	reason, hasReason := addonFixRecordedRemovalReason(state.RemovalReason, "the cluster's own level", &response.Diagnostics)
	if !hasReason {
		return
	}
	// Removing an own level the cluster no longer has answers 200, so any
	// error, a 404 included, means nothing was removed.
	if _, removeError := apiClient.RemoveAddonFixClusterOverride(ctx, clusterID, reason); removeError != nil {
		response.Diagnostics.AddError("Unable to remove the cluster's add-on security fix level", addonFixErrorText(removeError, clusterID))
	}
}

// ImportState imports by cluster id.
func (overrideResource *addonFixClusterOverrideResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	clusterSettingsImportClusterID(ctx, request, response)
}

// addonFixRecordedRemovalReason reads the removal reason from state, and
// explains why there is none: an import records none until the next apply.
func addonFixRecordedRemovalReason(recorded types.String, subject string, diagnostics *diag.Diagnostics) (string, bool) {
	if recorded.IsNull() || recorded.IsUnknown() || recorded.ValueString() == "" {
		diagnostics.AddAttributeError(path.Root("removal_reason"), "No removal reason recorded",
			"Removing "+subject+" needs the configured removal_reason, which Terraform records on apply; an imported resource has "+
				"none until then. Run terraform apply once, then destroy. Nothing was removed.")
		return "", false
	}
	return recorded.ValueString(), true
}

// addonFixApplyCluster copies the platform's answer for a cluster onto the
// model.
func addonFixApplyCluster(model *addonFixClusterOverrideModel, cluster *client.AddonFixCluster) {
	model.ID = model.ClusterID
	decision := cluster.Effective
	model.EffectiveLevel = types.StringValue(decision.Level)
	model.Rule = types.StringValue(decision.Rule)
	model.Class = types.StringValue(decision.Class)
	model.Purpose = types.StringValue(decision.Purpose)
	model.ClassLevel = types.StringValue(decision.ClassLevel)
	model.IsOverrideClamped = types.BoolValue(decision.IsOverrideClamped)
	model.UpdatedAt = types.StringNull()
	model.UpdatedBy = types.StringNull()
	if cluster.Override != nil {
		model.UpdatedAt = optionalString(cluster.Override.UpdatedAt)
		model.UpdatedBy = types.StringPointerValue(cluster.Override.UpdatedBy)
	}
}
