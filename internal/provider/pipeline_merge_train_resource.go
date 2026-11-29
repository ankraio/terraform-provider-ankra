// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ resource.Resource                   = (*pipelineMergeTrainResource)(nil)
	_ resource.ResourceWithConfigure      = (*pipelineMergeTrainResource)(nil)
	_ resource.ResourceWithImportState    = (*pipelineMergeTrainResource)(nil)
	_ resource.ResourceWithValidateConfig = (*pipelineMergeTrainResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*pipelineMergeTrainResource)(nil)
)

// pipelineMergeTrainMaxCars mirrors the platform's cap (enginekit/mergetrain
// MaxCarsLimit).
const pipelineMergeTrainMaxCars = 8

// pipelineMergeTrainProvider is the only source-code provider the platform
// runs a merge train on.
const pipelineMergeTrainProvider = "github"

// pipelineMergeTrainAutoAdmitModes and pipelineMergeTrainAutoAdmitCriteria
// mirror PipelineMergeTrainSettings.auto_admit and auto_admit_criterion.
var (
	pipelineMergeTrainAutoAdmitModes    = []string{"off", "shadow", "on"}
	pipelineMergeTrainAutoAdmitCriteria = []string{"green", "ready_shadow", "ready"}
)

type pipelineMergeTrainResource struct {
	configuredClient
}

type pipelineMergeTrainModel struct {
	ApplicationID          types.String `tfsdk:"application_id"`
	RepositoryID           types.String `tfsdk:"repository_id"`
	Enabled                types.Bool   `tfsdk:"enabled"`
	MaxCars                types.Int64  `tfsdk:"max_cars"`
	AutoAdmit              types.String `tfsdk:"auto_admit"`
	AutoAdmitCriterion     types.String `tfsdk:"auto_admit_criterion"`
	InfrastructureRecovery types.Bool   `tfsdk:"infrastructure_recovery"`
	TrustedHeadRun         types.Bool   `tfsdk:"trusted_head_run"`
}

// NewPipelineMergeTrainResource returns the ankra_pipeline_merge_train
// resource, the counterpart of `ankra pipeline train enable|disable`.
func NewPipelineMergeTrainResource() resource.Resource {
	return &pipelineMergeTrainResource{}
}

func (trainResource *pipelineMergeTrainResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_pipeline_merge_train"
}

func (trainResource *pipelineMergeTrainResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	attributes := pipelineSelectorAttributes("the merge train belongs to")
	attributes["enabled"] = schema.BoolAttribute{
		MarkdownDescription: "Whether pull requests merge through the train.",
		Required:            true,
	}
	attributes["max_cars"] = schema.Int64Attribute{
		MarkdownDescription: "How many pull requests the train tests at once, 1 to 8. Unset keeps the platform's value.",
		Optional:            true,
		Computed:            true,
		PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
		Validators:          []validator.Int64{applicationIntegerBetween{minimum: 1, maximum: pipelineMergeTrainMaxCars}},
	}
	attributes["auto_admit"] = schema.StringAttribute{
		MarkdownDescription: "Whether the train puts green pull requests in itself: `off`, `shadow` (records what it would admit " +
			"and admits nothing) or `on`. Unset keeps the platform's value, `off` for a new train. Switching it on makes the " +
			"token's user the member every admitted pull request is requested by, and is refused for a service account token.",
		Optional:      true,
		Computed:      true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		Validators:    []validator.String{laneOneOf(pipelineMergeTrainAutoAdmitModes...)},
	}
	attributes["auto_admit_criterion"] = schema.StringAttribute{
		MarkdownDescription: "What auto-admit waits for: `green` (the pull request's newest run passed), `ready` (its newest run " +
			"has not failed and it merges cleanly) or `ready_shadow` (admits at green and records what `ready` would have " +
			"admitted). Unset keeps the platform's value, `green` for a new train. Moving it to `ready` is refused for a " +
			"service account token; try `ready_shadow` first.",
		Optional:      true,
		Computed:      true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		Validators:    []validator.String{laneOneOf(pipelineMergeTrainAutoAdmitCriteria...)},
	}
	attributes["infrastructure_recovery"] = schema.BoolAttribute{
		MarkdownDescription: "Whether the train recovers from infrastructure outcomes itself: a car whose pull request run " +
			"was cancelled, timed out or never reached a CI node is parked and re-run instead of taken out, and a car left " +
			"without a run is rebuilt. Unset keeps the platform's value, `false` for a new train.",
		Optional:      true,
		Computed:      true,
		PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
	}
	attributes["trusted_head_run"] = schema.BoolAttribute{
		MarkdownDescription: "Whether the first car may merge on its pull request's own passed run instead of a run of its " +
			"own, when its tree is exactly the pull request's head. Switch it on only for a repository whose pipeline runs " +
			"nothing on a merge train car that its pull request run does not. Unset keeps the platform's value, `false` for " +
			"a new train. Switching it on is refused for a service account token, and by a platform that does not offer it yet.",
		Optional:      true,
		Computed:      true,
		PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
	}
	response.Schema = schema.Schema{
		MarkdownDescription: "A repository's merge train settings: whether approved pull requests are tested together on top of each other " +
			"and merged in order, whether the train admits green pull requests itself, and its recovery opt-ins. The counterpart of `ankra pipeline train enable` and `disable`; it is available on GitHub repositories only, which the plan checks for a `repository_id` that already exists; queueing a pull request " +
			"(`ankra pipeline train add|remove`) is an operation, not configuration. Destroying it turns the train off.",
		Attributes: attributes,
	}
}

func (trainResource *pipelineMergeTrainResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var model pipelineMergeTrainModel
	response.Diagnostics.Append(request.Config.Get(ctx, &model)...)
	if response.Diagnostics.HasError() {
		return
	}
	pipelineValidateSelector(model.ApplicationID, model.RepositoryID, &response.Diagnostics)
}

// ModifyPlan refuses at plan time to turn the train on for a repository the
// platform cannot run one on: the merge train is GitHub-only. It can only
// check a repository addressed by repository_id that already exists; the
// platform refuses the rest at apply.
func (trainResource *pipelineMergeTrainResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.Plan.Raw.IsNull() || trainResource.client == nil || trainResource.client.Token == "" {
		return
	}
	var plan pipelineMergeTrainModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() || !plan.Enabled.ValueBool() || plan.RepositoryID.IsNull() || plan.RepositoryID.IsUnknown() {
		return
	}
	repository, err := trainResource.client.GetPipelineRepository(ctx, plan.RepositoryID.ValueString())
	if err != nil {
		return
	}
	if repository.Provider != pipelineMergeTrainProvider {
		response.Diagnostics.AddAttributeError(path.Root("enabled"), "Merge train not supported",
			fmt.Sprintf("The merge train supports GitHub repositories only; repository %s is on %s.", repository.ID, repository.Provider))
	}
}

// write sends the settings the plan sets: on a create every value the
// configuration names, on an update only the values that changed, so an
// unchanged auto_admit or trusted_head_run is never re-sent (a service
// account token may not switch either on). prior is nil on a create.
func (trainResource *pipelineMergeTrainResource) write(ctx context.Context, plan *pipelineMergeTrainModel, prior *pipelineMergeTrainModel) error {
	update := client.PipelineMergeTrainSettingsUpdate{Enabled: plan.Enabled.ValueBool(), MaxCars: int64Pointer(plan.MaxCars)}
	if prior == nil || !plan.AutoAdmit.Equal(prior.AutoAdmit) {
		update.AutoAdmit = optionalStringPointer(plan.AutoAdmit)
	}
	if prior == nil || !plan.AutoAdmitCriterion.Equal(prior.AutoAdmitCriterion) {
		update.AutoAdmitCriterion = optionalStringPointer(plan.AutoAdmitCriterion)
	}
	if prior == nil || !plan.InfrastructureRecovery.Equal(prior.InfrastructureRecovery) {
		update.InfrastructureRecovery = boolPointer(plan.InfrastructureRecovery)
	}
	if prior == nil || !plan.TrustedHeadRun.Equal(prior.TrustedHeadRun) {
		update.TrustedHeadRun = boolPointer(plan.TrustedHeadRun)
	}
	settings, writeError := trainResource.client.SetPipelineMergeTrainSettings(ctx, pipelineSelectorFrom(plan.ApplicationID, plan.RepositoryID), update)
	if writeError != nil {
		return writeError
	}
	if settings.TrustedHeadRun == nil && plan.TrustedHeadRun.ValueBool() {
		return fmt.Errorf("this Ankra platform does not offer trusted_head_run yet, so the train cannot merge on a pull " +
			"request's own run; remove trusted_head_run or set it to false")
	}
	applyMergeTrainSettings(plan, settings)
	return nil
}

// applyMergeTrainSettings records the platform's settings. A platform that
// does not report trusted_head_run leaves the recorded value, or settles an
// unknown one to null.
func applyMergeTrainSettings(model *pipelineMergeTrainModel, settings *client.PipelineMergeTrainSettings) {
	model.Enabled = types.BoolValue(settings.Enabled)
	model.MaxCars = types.Int64Value(settings.MaxCars)
	model.AutoAdmit = optionalString(settings.AutoAdmit)
	model.AutoAdmitCriterion = optionalString(settings.AutoAdmitCriterion)
	model.InfrastructureRecovery = types.BoolValue(settings.InfrastructureRecovery)
	switch {
	case settings.TrustedHeadRun != nil:
		model.TrustedHeadRun = types.BoolValue(*settings.TrustedHeadRun)
	case model.TrustedHeadRun.IsUnknown():
		model.TrustedHeadRun = types.BoolNull()
	}
}

func (trainResource *pipelineMergeTrainResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	if trainResource.requireClient(&response.Diagnostics) == nil {
		return
	}
	var plan pipelineMergeTrainModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	if err := trainResource.write(ctx, &plan, nil); err != nil {
		response.Diagnostics.AddError("Unable to set merge train", err.Error())
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, trainResource.client, response.Private)...)
}

func (trainResource *pipelineMergeTrainResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := trainResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pipelineMergeTrainModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	settings, err := apiClient.GetPipelineMergeTrainSettings(ctx, pipelineSelectorFrom(state.ApplicationID, state.RepositoryID))
	if removeWhenNotFound(ctx, err, trainResource.client, response) {
		return
	}
	if err != nil {
		response.Diagnostics.AddError("Unable to read merge train", err.Error())
		return
	}
	applyMergeTrainSettings(&state, settings)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, trainResource.client, response.Private)...)
}

func (trainResource *pipelineMergeTrainResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	if trainResource.requireClient(&response.Diagnostics) == nil {
		return
	}
	var plan, state pipelineMergeTrainModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	if err := trainResource.write(ctx, &plan, &state); err != nil {
		response.Diagnostics.AddError("Unable to update merge train", err.Error())
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

func (trainResource *pipelineMergeTrainResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := trainResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pipelineMergeTrainModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	_, err := apiClient.SetPipelineMergeTrainSettings(ctx, pipelineSelectorFrom(state.ApplicationID, state.RepositoryID),
		client.PipelineMergeTrainSettingsUpdate{Enabled: false})
	if err == nil || deletedWhenNotFound(ctx, err, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.AddError("Unable to turn merge train off", err.Error())
}

// ImportState imports by `application/<application_id>` or
// `repository/<repository_id>`.
func (trainResource *pipelineMergeTrainResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	parts, err := applicationSplitImportID(request.ID, "application|repository", "id")
	if err != nil {
		response.Diagnostics.AddError("Invalid import id", err.Error())
		return
	}
	pipelineSelectorImport(ctx, parts[0], parts[1], response)
}
