// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strconv"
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

const (
	alertStopQuietMinutesMinimum = 5
	alertStopQuietMinutesMaximum = 1440

	alertStopOrganisationID    = "organisation"
	alertStopEnvironmentPrefix = "environment/"
	alertStopClusterPrefix     = "cluster/"
)

var (
	_ resource.Resource                   = (*alertStopSettingResource)(nil)
	_ resource.ResourceWithConfigure      = (*alertStopSettingResource)(nil)
	_ resource.ResourceWithImportState    = (*alertStopSettingResource)(nil)
	_ resource.ResourceWithValidateConfig = (*alertStopSettingResource)(nil)
)

type alertStopSettingResource struct {
	configuredClient
}

type alertStopSettingModel struct {
	ID           types.String `tfsdk:"id"`
	Environment  types.String `tfsdk:"environment"`
	ClusterID    types.String `tfsdk:"cluster_id"`
	OnStop       types.String `tfsdk:"on_stop"`
	QuietMinutes types.Int64  `tfsdk:"quiet_minutes"`
}

// NewAlertStopSettingResource returns the ankra_alert_stop_setting resource,
// what happens to an alert's ticket once the alert stops firing.
func NewAlertStopSettingResource() resource.Resource {
	return &alertStopSettingResource{}
}

func (stopSetting *alertStopSettingResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_alert_stop_setting"
}

func (stopSetting *alertStopSettingResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "What happens to an alert's ticket once the alert stops firing: it closes after the alert has stayed quiet for a " +
			"number of minutes, or it stays open for a person. One resource holds the setting of one scope: the organisation, the clusters " +
			"with one environment label (`environment`), or one cluster (`cluster_id`). A cluster follows its own setting, then its " +
			"environment's, then the organisation's; with none, Ankra closes the ticket after 15 quiet minutes.\n\n" +
			"Creating the resource adopts a setting the scope already stores when it matches the configuration, and is refused when it " +
			"differs: import it first. Destroying an environment's or a cluster's setting removes it, so the wider one applies again. The " +
			"platform cannot remove the organisation's own setting, so destroying that one writes the default back (`close` after 15 " +
			"minutes). The organisation's and the environments' settings need a grant for the whole organisation, not only a project.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "`organisation`, `environment/<label>` or `cluster/<cluster id>`, as an import takes it.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"environment": schema.StringAttribute{
				MarkdownDescription: "Environment label the setting is for, such as `production`; upper and lower case read the same. Conflicts with " +
					"`cluster_id`. Changing it replaces the resource.",
				Optional:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{costStringLengthValidator{minimum: 1, maximum: 50}, alertDNSTrimmedValidator{}},
			},
			"cluster_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the cluster the setting is for. Conflicts with `environment`. With neither, the setting is the " +
					"organisation's own. Changing it replaces the resource.",
				Optional:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{applicationAlertUUIDValidator{refusal: "cluster_id must be the id of a cluster"}},
			},
			"on_stop": schema.StringAttribute{
				MarkdownDescription: "`close` closes the ticket once the alert has been quiet for `quiet_minutes`; `keep_open` leaves it for a person.",
				Required:            true,
				Validators:          []validator.String{organisationStringOneOf{values: []string{client.AlertStopClose, client.AlertStopKeepOpen}}},
			},
			"quiet_minutes": schema.Int64Attribute{
				MarkdownDescription: fmt.Sprintf("How long the alert stays quiet before its ticket closes, %d to %d minutes. Required with `close`, not "+
					"allowed with `keep_open`.", alertStopQuietMinutesMinimum, alertStopQuietMinutesMaximum),
				Optional:   true,
				Validators: []validator.Int64{alertDNSRangeValidator{minimum: alertStopQuietMinutesMinimum, maximum: alertStopQuietMinutesMaximum}},
			},
		},
	}
}

func (stopSetting *alertStopSettingResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var config alertStopSettingModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	if !config.Environment.IsNull() && !config.ClusterID.IsNull() {
		response.Diagnostics.AddAttributeError(path.Root("cluster_id"), "environment conflicts with cluster_id",
			"A setting is for one environment label or for one cluster. Leave both out for the organisation's own setting.")
	}
	switch {
	case config.OnStop.ValueString() == client.AlertStopClose && config.QuietMinutes.IsNull():
		response.Diagnostics.AddAttributeError(path.Root("quiet_minutes"), "close needs quiet_minutes",
			fmt.Sprintf("Say how long the alert stays quiet before its ticket closes, %d to %d minutes.", alertStopQuietMinutesMinimum, alertStopQuietMinutesMaximum))
	case config.OnStop.ValueString() == client.AlertStopKeepOpen && !config.QuietMinutes.IsNull():
		response.Diagnostics.AddAttributeError(path.Root("quiet_minutes"), "quiet_minutes needs on_stop close",
			"A ticket that stays open has no quiet period: remove quiet_minutes.")
	}
}

// subject names the scope in an error.
func (model alertStopSettingModel) subject() string {
	switch {
	case !model.ClusterID.IsNull():
		return "an alert stop setting for cluster " + model.ClusterID.ValueString()
	case !model.Environment.IsNull():
		return "an alert stop setting for environment " + model.Environment.ValueString()
	default:
		return "an alert stop setting for the organisation"
	}
}

func (model alertStopSettingModel) identifier() string {
	switch {
	case !model.ClusterID.IsNull():
		return alertStopClusterPrefix + model.ClusterID.ValueString()
	case !model.Environment.IsNull():
		return alertStopEnvironmentPrefix + model.Environment.ValueString()
	default:
		return alertStopOrganisationID
	}
}

func (model alertStopSettingModel) setting() client.AlertStopSetting {
	return client.AlertStopSetting{OnStop: model.OnStop.ValueString(), QuietMinutes: int64Pointer(model.QuietMinutes)}
}

func (model alertStopSettingModel) isOrganisation() bool {
	return model.ClusterID.IsNull() && model.Environment.IsNull()
}

// alertStopStored reads the setting stored at exactly the model's scope; nil
// when the scope stores none and follows a wider one. isDefault reports a
// stored setting equal to the platform's default.
func alertStopStored(ctx context.Context, apiClient *client.Client, model alertStopSettingModel) (stored *client.AlertStopSetting, isDefault bool, readError error) {
	if !model.ClusterID.IsNull() {
		effective, clusterError := apiClient.GetClusterAlertStop(ctx, model.ClusterID.ValueString())
		if clusterError != nil || effective.Source != client.AlertStopSourceCluster {
			return nil, false, clusterError
		}
		return &effective.AlertStopSetting, false, nil
	}
	policy, policyError := apiClient.GetAlertStopPolicy(ctx)
	if policyError != nil {
		return nil, false, policyError
	}
	if model.Environment.IsNull() {
		if policy.Organisation.Source == client.AlertStopSourceDefault {
			return nil, false, nil
		}
		return &policy.Organisation.AlertStopSetting, alertStopText(policy.Organisation.AlertStopSetting) == alertStopText(policy.Default.AlertStopSetting), nil
	}
	for index := range policy.Environments {
		if strings.EqualFold(policy.Environments[index].Environment, model.Environment.ValueString()) {
			return &policy.Environments[index].AlertStopSetting, false, nil
		}
	}
	return nil, false, nil
}

func alertStopText(setting client.AlertStopSetting) string {
	if setting.QuietMinutes == nil {
		return setting.OnStop
	}
	return setting.OnStop + " after " + strconv.FormatInt(*setting.QuietMinutes, 10) + " quiet minutes"
}

func alertStopWrite(ctx context.Context, apiClient *client.Client, model alertStopSettingModel, setting client.AlertStopSetting) error {
	switch {
	case !model.ClusterID.IsNull():
		return apiClient.SetClusterAlertStop(ctx, model.ClusterID.ValueString(), setting)
	case !model.Environment.IsNull():
		return apiClient.SetEnvironmentAlertStop(ctx, model.Environment.ValueString(), setting)
	default:
		return apiClient.SetOrganisationAlertStop(ctx, setting)
	}
}

func (stopSetting *alertStopSettingResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := stopSetting.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan alertStopSettingModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, isDefault, readError := alertStopStored(ctx, apiClient, plan)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the alert stop setting", cloudDNSAccessErrorText(readError))
		return
	}
	var changes storedSettingChanges
	if stored != nil {
		changes.add("on_stop", alertStopText(*stored), alertStopText(plan.setting()))
	}
	if !isDefault && refuseCreateOverStoredSettings(&response.Diagnostics, plan.subject(), "terraform import <address> "+plan.identifier(), changes) {
		return
	}
	if stored == nil || len(changes) > 0 {
		if writeError := alertStopWrite(ctx, apiClient, plan, plan.setting()); writeError != nil {
			response.Diagnostics.AddError("Unable to set the alert stop setting", cloudDNSAccessErrorText(writeError))
			return
		}
	}
	plan.ID = types.StringValue(plan.identifier())
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (stopSetting *alertStopSettingResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := stopSetting.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state alertStopSettingModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, _, readError := alertStopStored(ctx, apiClient, state)
	if removeWhenNotFound(ctx, readError, apiClient, response) {
		return
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the alert stop setting", cloudDNSAccessErrorText(readError))
		return
	}
	if stored == nil {
		removeWhenTargetChanged(ctx, apiClient, response)
		return
	}
	state.ID = types.StringValue(state.identifier())
	state.OnStop = types.StringValue(stored.OnStop)
	state.QuietMinutes = types.Int64PointerValue(stored.QuietMinutes)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (stopSetting *alertStopSettingResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := stopSetting.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state alertStopSettingModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, _, readError := alertStopStored(ctx, apiClient, plan)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the alert stop setting", cloudDNSAccessErrorText(readError))
		return
	}
	storedText := storedSettingNotSet
	if stored != nil {
		storedText = alertStopText(*stored)
	}
	var changed storedSettingChanges
	changed.add("on_stop", storedText, alertStopText(state.setting()))
	if refuseUpdateOverChangedSettings(&response.Diagnostics, plan.subject(), changed) {
		return
	}
	if writeError := alertStopWrite(ctx, apiClient, plan, plan.setting()); writeError != nil {
		response.Diagnostics.AddError("Unable to set the alert stop setting", cloudDNSAccessErrorText(writeError))
		return
	}
	plan.ID = types.StringValue(plan.identifier())
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete removes the setting of an environment or a cluster, and writes the
// platform's default over the organisation's own, which has no removal.
func (stopSetting *alertStopSettingResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := stopSetting.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state alertStopSettingModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	var deleteError error
	switch {
	case state.isOrganisation():
		deleteError = alertStopResetOrganisation(ctx, apiClient)
	case !state.ClusterID.IsNull():
		deleteError = apiClient.RemoveClusterAlertStop(ctx, state.ClusterID.ValueString())
	default:
		deleteError = apiClient.RemoveEnvironmentAlertStop(ctx, state.Environment.ValueString())
	}
	if deleteError == nil || deletedWhenNotFound(ctx, deleteError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.AddError("Unable to remove the alert stop setting", cloudDNSAccessErrorText(deleteError))
}

func alertStopResetOrganisation(ctx context.Context, apiClient *client.Client) error {
	policy, readError := apiClient.GetAlertStopPolicy(ctx)
	if readError != nil {
		return readError
	}
	return apiClient.SetOrganisationAlertStop(ctx, policy.Default.AlertStopSetting)
}

// ImportState imports by `organisation`, `environment/<label>` or
// `cluster/<cluster id>`.
func (stopSetting *alertStopSettingResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), request.ID)...)
	if clusterID, isCluster := strings.CutPrefix(request.ID, alertStopClusterPrefix); isCluster && securityUUIDPattern.MatchString(clusterID) {
		response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("cluster_id"), clusterID)...)
		return
	}
	if environment, isEnvironment := strings.CutPrefix(request.ID, alertStopEnvironmentPrefix); isEnvironment && environment != "" {
		response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("environment"), environment)...)
		return
	}
	if request.ID != alertStopOrganisationID {
		response.Diagnostics.Append(diag.NewErrorDiagnostic("Invalid import id",
			fmt.Sprintf("%q is not accepted: import by organisation, environment/<label> or cluster/<cluster id>.", request.ID)))
	}
}
