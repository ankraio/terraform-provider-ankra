// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

const (
	serviceAlertSignalDiskAbove = "disk_above"

	serviceAlertThresholdMinimum = 50
	serviceAlertThresholdMaximum = 99
)

// serviceAlertSignals are the signals a service alert can watch.
var serviceAlertSignals = []string{"not_answering", "copy_not_ready", serviceAlertSignalDiskAbove, "backup_failed"}

var (
	_ resource.Resource                   = (*serviceAlertResource)(nil)
	_ resource.ResourceWithConfigure      = (*serviceAlertResource)(nil)
	_ resource.ResourceWithImportState    = (*serviceAlertResource)(nil)
	_ resource.ResourceWithValidateConfig = (*serviceAlertResource)(nil)
)

type serviceAlertResource struct {
	configuredClient
}

type serviceAlertModel struct {
	ID         types.String                `tfsdk:"id"`
	InstanceID types.String                `tfsdk:"instance_id"`
	Name       types.String                `tfsdk:"name"`
	Condition  *serviceAlertConditionModel `tfsdk:"condition"`
	SendTo     types.Set                   `tfsdk:"send_to"`
	Severity   types.String                `tfsdk:"severity"`
	RuleID     types.String                `tfsdk:"rule_id"`
	Enabled    types.Bool                  `tfsdk:"enabled"`
}

type serviceAlertConditionModel struct {
	Signal           types.String `tfsdk:"signal"`
	HoldMinutes      types.Int64  `tfsdk:"hold_minutes"`
	ThresholdPercent types.Int64  `tfsdk:"threshold_percent"`
}

// NewServiceAlertResource returns the ankra_service_alert resource, an alert
// of one managed service.
func NewServiceAlertResource() resource.Resource {
	return &serviceAlertResource{}
}

func (alertResource *serviceAlertResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_service_alert"
}

func (alertResource *serviceAlertResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "An alert of one managed service (`ankra_managed_service`): it fires when the service stops answering, a copy is not " +
			"ready, its disk fills up or its backup fails, and notifies 1 to 5 alert destinations. It also shows under Alerts, where it can be " +
			"muted; `enabled` reports that. Every attribute but `instance_id` changes in place. `severity` is `warning` when the alert is " +
			"created without one, and leaving it out later keeps the stored severity. Destroy deletes the alert and its rule. A service " +
			"holds at most 50 alerts.\n\nThe organisation needs the new Services page switched on: while it is off the platform answers " +
			"404 for every service alert, the provider reports that and keeps the alert in state.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the alert.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"instance_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the managed service. Changing it replaces the alert.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{applicationAlertUUIDValidator{refusal: "instance_id must be the id of a managed service"}},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: fmt.Sprintf("Name of the alert, 1 to %d characters, unique for the service.", applicationAlertNameMaximum),
				Required:            true,
				Validators:          []validator.String{applicationAlertNameValidator{}},
			},
			"condition": schema.SingleNestedAttribute{
				MarkdownDescription: "When the alert fires: `signal` holds for `hold_minutes` in a row.",
				Required:            true,
				Attributes: map[string]schema.Attribute{
					"signal": schema.StringAttribute{
						MarkdownDescription: "`not_answering` (the service does not answer), `copy_not_ready` (one of its copies is not ready), " +
							"`disk_above` (its disk is fuller than `threshold_percent`) or `backup_failed` (its last backup failed).",
						Required:   true,
						Validators: []validator.String{organisationStringOneOf{values: serviceAlertSignals}},
					},
					"hold_minutes": schema.Int64Attribute{
						MarkdownDescription: fmt.Sprintf("How many minutes the signal holds before the alert fires, %d to %d.",
							applicationAlertHoldMinutesMinimum, applicationAlertHoldMinutesMaximum),
						Required: true,
						Validators: []validator.Int64{alertDNSRangeValidator{
							minimum: applicationAlertHoldMinutesMinimum, maximum: applicationAlertHoldMinutesMaximum}},
					},
					"threshold_percent": schema.Int64Attribute{
						MarkdownDescription: fmt.Sprintf("How full the disk must be, %d to %d percent. Required with `disk_above`, not allowed with another signal.",
							serviceAlertThresholdMinimum, serviceAlertThresholdMaximum),
						Optional:   true,
						Validators: []validator.Int64{alertDNSRangeValidator{minimum: serviceAlertThresholdMinimum, maximum: serviceAlertThresholdMaximum}},
					},
				},
			},
			"send_to": schema.SetAttribute{
				MarkdownDescription: fmt.Sprintf("Identifiers of the alert destinations (`ankra_alert_destination`) the alert notifies, 1 to %d.",
					applicationAlertDestinationsMaximum),
				Required:    true,
				ElementType: types.StringType,
				Validators:  []validator.Set{applicationAlertSendToValidator{}},
			},
			"severity": schema.StringAttribute{
				MarkdownDescription: "`critical`, `warning` or `info`. Unset on create, the platform stores `warning`; unset later, it keeps the stored severity.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Validators:          []validator.String{organisationStringOneOf{values: alertRuleSeverities}},
			},
			"rule_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the alert's one rule.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the alert and its rule are both on. It is `false` while the alert is muted under Alerts.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

// ValidateConfig ties threshold_percent to the disk_above signal.
func (alertResource *serviceAlertResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var signal types.String
	var threshold types.Int64
	thresholdPath := path.Root("condition").AtName("threshold_percent")
	response.Diagnostics.Append(request.Config.GetAttribute(ctx, path.Root("condition").AtName("signal"), &signal)...)
	response.Diagnostics.Append(request.Config.GetAttribute(ctx, thresholdPath, &threshold)...)
	if response.Diagnostics.HasError() || signal.IsNull() || signal.IsUnknown() {
		return
	}
	isDiskAbove := signal.ValueString() == serviceAlertSignalDiskAbove
	if isDiskAbove && threshold.IsNull() {
		response.Diagnostics.AddAttributeError(thresholdPath, "disk_above needs threshold_percent",
			fmt.Sprintf("Say how full the disk must be, %d to %d percent.", serviceAlertThresholdMinimum, serviceAlertThresholdMaximum))
	}
	if !isDiskAbove && !threshold.IsNull() {
		response.Diagnostics.AddAttributeError(thresholdPath, "threshold_percent needs signal disk_above",
			fmt.Sprintf("%s has no threshold: remove threshold_percent.", signal.ValueString()))
	}
}

func (alertResource *serviceAlertResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := alertResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan serviceAlertModel
	var configuredSeverity types.String
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.Config.GetAttribute(ctx, path.Root("severity"), &configuredSeverity)...)
	write := serviceAlertWriteFromPlan(ctx, plan, configuredSeverity, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	alert, createError := apiClient.CreateServiceAlert(ctx, plan.InstanceID.ValueString(), write)
	if createError != nil {
		response.Diagnostics.AddError("Unable to create service alert", serviceAlertErrorText(createError))
		return
	}
	serviceAlertApply(&plan, alert)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (alertResource *serviceAlertResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := alertResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state serviceAlertModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	alert, readError := apiClient.GetServiceAlert(ctx, state.InstanceID.ValueString(), state.ID.ValueString())
	if !isFeatureNotEnabled(readError) && removeWhenNotFound(ctx, readError, apiClient, response) {
		return
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read service alert", serviceAlertErrorText(readError))
		return
	}
	serviceAlertApply(&state, alert)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (alertResource *serviceAlertResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := alertResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan serviceAlertModel
	var configuredSeverity types.String
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.Config.GetAttribute(ctx, path.Root("severity"), &configuredSeverity)...)
	write := serviceAlertWriteFromPlan(ctx, plan, configuredSeverity, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	alert, updateError := apiClient.UpdateServiceAlert(ctx, plan.InstanceID.ValueString(), plan.ID.ValueString(), write)
	if updateError != nil {
		response.Diagnostics.AddError("Unable to update service alert", serviceAlertErrorText(updateError))
		return
	}
	serviceAlertApply(&plan, alert)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

func (alertResource *serviceAlertResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := alertResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state serviceAlertModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	deleteError := apiClient.DeleteServiceAlert(ctx, state.InstanceID.ValueString(), state.ID.ValueString())
	if deleteError == nil || (!isFeatureNotEnabled(deleteError) && deletedWhenNotFound(ctx, deleteError, apiClient, request.Private, &response.Diagnostics)) {
		return
	}
	if !response.Diagnostics.HasError() {
		response.Diagnostics.AddError("Unable to delete service alert", serviceAlertErrorText(deleteError))
	}
}

// ImportState imports by `<instance_id>/<alert_id>`.
func (alertResource *serviceAlertResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	parts, splitError := applicationSplitImportID(request.ID, "instance_id", "alert_id")
	if splitError != nil {
		response.Diagnostics.AddError("Invalid import id", splitError.Error())
		return
	}
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("instance_id"), parts[0])...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

// serviceAlertErrorText is the platform's detail, explaining the 404 it
// answers while the feature is off.
func serviceAlertErrorText(requestError error) string {
	text := cloudDNSAccessErrorText(requestError)
	if isFeatureNotEnabled(requestError) {
		text += ". Service alerts are off for this organisation: they need the new Services page switched on. Nothing was changed, in Ankra or in Terraform's state."
	}
	return text
}

// serviceAlertWriteFromPlan maps the plan to the create or update body. The
// severity is sent only when the configuration sets it.
func serviceAlertWriteFromPlan(ctx context.Context, plan serviceAlertModel, configuredSeverity types.String, diagnostics *diag.Diagnostics) client.ServiceAlertWrite {
	write := client.ServiceAlertWrite{
		Name:     plan.Name.ValueString(),
		SendTo:   clusterSettingsStringsFromSet(ctx, plan.SendTo, diagnostics),
		Severity: stringPointer(configuredSeverity),
	}
	if plan.Condition != nil {
		write.Condition = client.ServiceAlertCondition{
			Signal:           plan.Condition.Signal.ValueString(),
			HoldMinutes:      plan.Condition.HoldMinutes.ValueInt64(),
			ThresholdPercent: int64Pointer(plan.Condition.ThresholdPercent),
		}
	}
	return write
}

func serviceAlertApply(model *serviceAlertModel, alert *client.ServiceAlert) {
	model.ID = types.StringValue(alert.AlertID)
	model.Name = types.StringValue(alert.Name)
	if alert.Condition != nil {
		model.Condition = &serviceAlertConditionModel{
			Signal:           types.StringValue(alert.Condition.Signal),
			HoldMinutes:      types.Int64Value(alert.Condition.HoldMinutes),
			ThresholdPercent: types.Int64PointerValue(alert.Condition.ThresholdPercent),
		}
	}
	destinationIDs := make([]string, 0, len(alert.SendTo))
	for _, destination := range alert.SendTo {
		destinationIDs = append(destinationIDs, destination.IntegrationID)
	}
	model.SendTo = clusterSettingsSetFromStrings(destinationIDs)
	model.Severity = types.StringValue(alert.Severity)
	model.RuleID = optionalString(alert.RuleID)
	model.Enabled = types.BoolValue(alert.Enabled)
}
