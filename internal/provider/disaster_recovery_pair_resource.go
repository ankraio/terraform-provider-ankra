// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/url"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

// disasterRecoveryUUIDPattern is a UUID as the platform answers it. Another
// spelling would never match the stored pair.
var disasterRecoveryUUIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// disasterRecoveryStackNamePattern asks for a name and nothing more: the
// platform takes the name of any stack the primary cluster runs.
var disasterRecoveryStackNamePattern = regexp.MustCompile(`\S`)

// disasterRecoveryStandbySide is the active side of a pair that failed over.
const disasterRecoveryStandbySide = "standby"

var (
	_ resource.Resource                   = (*disasterRecoveryPairResource)(nil)
	_ resource.ResourceWithConfigure      = (*disasterRecoveryPairResource)(nil)
	_ resource.ResourceWithImportState    = (*disasterRecoveryPairResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*disasterRecoveryPairResource)(nil)
	_ resource.ResourceWithValidateConfig = (*disasterRecoveryPairResource)(nil)
)

type disasterRecoveryPairResource struct {
	configuredClient
}

type disasterRecoveryPairModel struct {
	ID                          types.String `tfsdk:"id"`
	PrimaryClusterID            types.String `tfsdk:"primary_cluster_id"`
	StandbyClusterID            types.String `tfsdk:"standby_cluster_id"`
	StackName                   types.String `tfsdk:"stack_name"`
	DNSRecordID                 types.String `tfsdk:"dns_record_id"`
	StandbyDNSTarget            types.String `tfsdk:"standby_dns_target"`
	HealthCheckURL              types.String `tfsdk:"health_check_url"`
	HealthCheckFailureThreshold types.Int64  `tfsdk:"health_check_failure_threshold"`
	AllowReplacement            types.Bool   `tfsdk:"allow_replacement"`
	PrimaryDNSTarget            types.String `tfsdk:"primary_dns_target"`
	ActiveSide                  types.String `tfsdk:"active_side"`
}

// NewDisasterRecoveryPairResource returns the ankra_disaster_recovery_pair
// resource, the counterpart of `ankra backup dr create` and `delete`.
func NewDisasterRecoveryPairResource() resource.Resource {
	return &disasterRecoveryPairResource{}
}

func (pairResource *disasterRecoveryPairResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_disaster_recovery_pair"
}

func (pairResource *disasterRecoveryPairResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	response.Schema = schema.Schema{
		MarkdownDescription: "Links a stack on a primary cluster to a warm standby of it on a second cluster. **Creating the pair moves no data**: the " +
			"standby is empty until `ankra backup dr sync <pair_id>` seeds it from the latest restore point, and until then a failover is " +
			"refused. Syncing and failing over are actions a person takes, with the CLI or in Ankra, so Terraform does neither. Read the " +
			"pair's readiness with the `ankra_disaster_recovery_pair` data source.\n\n" +
			"**What destroy does to the standby: nothing.** Destroying or replacing the resource retires the pair and stops the platform acting " +
			"on it. The standby stack keeps running on the standby cluster with the data it holds, and costs what it costs; delete that stack " +
			"yourself when you no longer need it. The DNS record keeps pointing where it points: after a failover that is the standby. Nothing " +
			"on the primary cluster changes.\n\n" +
			"~> **The platform cannot change a pair, so every change needs a replacement, and a replacement costs you your failover.** The new pair " +
			"counts as never synced, so the platform refuses a failover. It also refuses to sync the new pair while the standby cluster still " +
			"holds the stack. To be ready again you delete the standby stack, sync the new pair and wait for the data. So a plan that replaces " +
			"the pair, even to edit `health_check_url`, is refused unless `allow_replacement = true`.\n\n" +
			"After a failover the plan refuses every replacement, whatever `allow_replacement` says: a new pair would name the wrong side as " +
			"active while the standby serves. Terraform cannot recognise `terraform apply -replace` or a tainted pair, so do not use those.\n\n" +
			"It needs `backups.manage`, and a pair with a `dns_record_id` needs `organisation.manage`. Disaster recovery is switched on per " +
			"organisation; while it is off for yours, the platform refuses this resource.",
		Attributes: map[string]schema.Attribute{
			"id": clusterSettingsIDAttribute("Identifier of the pair."),
			"primary_cluster_id": schema.StringAttribute{
				MarkdownDescription: "Cluster the stack runs on. A lower-case UUID. Changing it needs a replacement.",
				Required:            true,
				PlanModifiers:       replace,
				Validators:          []validator.String{deployPatternValidator{subject: "primary_cluster_id", pattern: disasterRecoveryUUIDPattern}},
			},
			"standby_cluster_id": schema.StringAttribute{
				MarkdownDescription: "Cluster that holds the standby. A lower-case UUID. Changing it needs a replacement.",
				Required:            true,
				PlanModifiers:       replace,
				Validators:          []validator.String{deployPatternValidator{subject: "standby_cluster_id", pattern: disasterRecoveryUUIDPattern}},
			},
			"stack_name": schema.StringAttribute{
				MarkdownDescription: "Name of the stack on the primary cluster. A stack has at most one pair. Changing it needs a replacement.",
				Required:            true,
				PlanModifiers:       replace,
				Validators:          []validator.String{alertDNSTrimmedValidator{}, deployPatternValidator{subject: "stack_name", pattern: disasterRecoveryStackNamePattern}},
			},
			"dns_record_id": schema.StringAttribute{
				MarkdownDescription: "Record of the organisation's DNS zone that a failover points at the standby (`ankra_organisation_dns_record`). " +
					"Needs `standby_dns_target`. Unset moves no record. Changing it needs a replacement.",
				Optional:      true,
				PlanModifiers: replace,
				Validators:    []validator.String{deployPatternValidator{subject: "dns_record_id", pattern: disasterRecoveryUUIDPattern}},
			},
			"standby_dns_target": schema.StringAttribute{
				MarkdownDescription: "What the record points at after a failover. Needs `dns_record_id`. Changing it needs a replacement.",
				Optional:            true,
				PlanModifiers:       replace,
				Validators:          []validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 255}},
			},
			"health_check_url": schema.StringAttribute{
				MarkdownDescription: "An `https` address that answers while the primary is well. Changing it needs a replacement.",
				Optional:            true,
				PlanModifiers:       replace,
				Validators:          []validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 2048}},
			},
			"health_check_failure_threshold": schema.Int64Attribute{
				MarkdownDescription: "How many failed health checks in a row count as down, 1 to 60. Defaults to 3. Changing it needs a replacement.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(3),
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
				Validators:          []validator.Int64{alertDNSRangeValidator{minimum: 1, maximum: 60}},
			},
			"allow_replacement": schema.BoolAttribute{
				MarkdownDescription: "Set to `true` to let a change replace the pair, which leaves the stack without a failover until the standby stack is " +
					"deleted and the new pair is synced. It never allows a replacement after a failover. Remove it once the replacement is done.",
				Optional: true,
			},
			"primary_dns_target": schema.StringAttribute{
				MarkdownDescription: "What the record pointed at when the pair was created.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"active_side": schema.StringAttribute{
				MarkdownDescription: "The side that serves: `primary`, or `standby` after a failover.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (pairResource *disasterRecoveryPairResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var config disasterRecoveryPairModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	if !config.PrimaryClusterID.IsUnknown() && !config.PrimaryClusterID.IsNull() && config.PrimaryClusterID.Equal(config.StandbyClusterID) {
		response.Diagnostics.AddAttributeError(path.Root("standby_cluster_id"), "Standby on the primary cluster",
			"The standby must be on a different cluster from the primary.")
	}
	if config.DNSRecordID.IsNull() != config.StandbyDNSTarget.IsNull() {
		response.Diagnostics.AddAttributeError(path.Root("dns_record_id"), "Incomplete DNS settings",
			"Set dns_record_id and standby_dns_target together: the record, and what it points at after a failover.")
	}
	if !config.HealthCheckURL.IsNull() && !config.HealthCheckURL.IsUnknown() {
		address, parseError := url.Parse(config.HealthCheckURL.ValueString())
		if parseError != nil || address.Scheme != "https" || address.Host == "" {
			response.Diagnostics.AddAttributeError(path.Root("health_check_url"), "Invalid health check", "The health check must be an https URL.")
		}
	}
}

// ModifyPlan refuses a plan that would replace the pair, unless it is allowed
// and the primary still serves, and warns when a pair whose standby serves is
// about to go.
func (pairResource *disasterRecoveryPairResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.State.Raw.IsNull() {
		return
	}
	var state, plan disasterRecoveryPairModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	isDestroyed := request.Plan.Raw.IsNull()
	if !isDestroyed {
		response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	}
	if response.Diagnostics.HasError() || (!isDestroyed && !disasterRecoveryPairIsReplaced(state, plan)) {
		return
	}
	apiClient := pairResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	stored, readError := apiClient.GetDisasterRecoveryPair(ctx, state.ID.ValueString())
	if client.IsNotFound(readError) && !isFeatureNotEnabled(readError) {
		return
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read which side of the disaster recovery pair serves", cloudDNSAccessErrorText(readError))
		return
	}
	isStandbyServing := stored.ActiveSide == disasterRecoveryStandbySide
	switch {
	case isDestroyed && isStandbyServing:
		response.Diagnostics.AddWarning("The standby of stack "+stored.StackName+" is serving",
			"This pair failed over to cluster "+stored.StandbyClusterID+". Retiring it moves nothing back: the standby stack keeps "+
				"running and the DNS record keeps pointing at it. Do not delete the standby stack.")
	case isDestroyed:
	case isStandbyServing:
		response.Diagnostics.AddError("The standby of stack "+stored.StackName+" is serving, so the pair cannot be replaced",
			"This pair failed over to cluster "+stored.StandbyClusterID+". A new pair would name the primary as the serving side, and the platform "+
				"refuses to create one while its DNS record already points at the standby. allow_replacement does not change this. Put the "+
				"arguments back as they were. Do not delete the standby stack.")
	case !plan.AllowReplacement.ValueBool():
		response.Diagnostics.AddError("This change replaces the disaster recovery pair of stack "+stored.StackName,
			"The platform cannot change a pair. The new pair counts as never synced, so a failover is refused. A sync is refused too while cluster "+
				stored.StandbyClusterID+" still holds the standby stack: you would delete that stack, sync again and wait for the data. "+
				"To accept that, set allow_replacement = true.")
	}
}

// disasterRecoveryPairIsReplaced reports a change of an argument that the
// platform only takes at creation. A value not known yet counts as one.
func disasterRecoveryPairIsReplaced(state, plan disasterRecoveryPairModel) bool {
	return !plan.PrimaryClusterID.Equal(state.PrimaryClusterID) || !plan.StandbyClusterID.Equal(state.StandbyClusterID) ||
		!plan.StackName.Equal(state.StackName) || !plan.DNSRecordID.Equal(state.DNSRecordID) || !plan.StandbyDNSTarget.Equal(state.StandbyDNSTarget) ||
		!plan.HealthCheckURL.Equal(state.HealthCheckURL) || !plan.HealthCheckFailureThreshold.Equal(state.HealthCheckFailureThreshold)
}

func (pairResource *disasterRecoveryPairResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := pairResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan disasterRecoveryPairModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	created, createError := apiClient.CreateDisasterRecoveryPair(ctx, client.DisasterRecoveryPairCreate{
		PrimaryClusterID: plan.PrimaryClusterID.ValueString(), StandbyClusterID: plan.StandbyClusterID.ValueString(),
		StackName: plan.StackName.ValueString(), DNSRecordID: stringPointer(plan.DNSRecordID), StandbyDNSTarget: plan.StandbyDNSTarget.ValueString(),
		HealthCheckURL: plan.HealthCheckURL.ValueString(), HealthCheckFailureThreshold: int64Pointer(plan.HealthCheckFailureThreshold),
	})
	if createError != nil {
		detail := cloudDNSAccessErrorText(createError)
		if clusterSettingsIsConflict(createError) {
			detail += " To manage it here, import it: terraform import <address> <pair_id>"
		}
		response.Diagnostics.AddError("Unable to create the disaster recovery pair", detail)
		return
	}
	disasterRecoveryPairApply(&plan, created)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (pairResource *disasterRecoveryPairResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := pairResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state disasterRecoveryPairModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetDisasterRecoveryPair(ctx, state.ID.ValueString())
	if readError != nil {
		if !isFeatureNotEnabled(readError) && removeWhenNotFound(ctx, readError, apiClient, response) {
			return
		}
		response.Diagnostics.AddError("Unable to read the disaster recovery pair", cloudDNSAccessErrorText(readError))
		return
	}
	disasterRecoveryPairApply(&state, stored)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Update only records allow_replacement: every other argument replaces the
// pair.
func (pairResource *disasterRecoveryPairResource) Update(_ context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	response.State.Raw = request.Plan.Raw
}

// Delete retires the pair. The standby stack, its data and the DNS record
// stay as they are.
func (pairResource *disasterRecoveryPairResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := pairResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state disasterRecoveryPairModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	deleteError := apiClient.DeleteDisasterRecoveryPair(ctx, state.ID.ValueString())
	if deleteError == nil {
		return
	}
	if !isFeatureNotEnabled(deleteError) &&
		(deletedWhenNotFound(ctx, deleteError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError()) {
		return
	}
	response.Diagnostics.AddError("Unable to retire the disaster recovery pair", cloudDNSAccessErrorText(deleteError))
}

// ImportState imports by pair id.
func (pairResource *disasterRecoveryPairResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), request, response)
}

func disasterRecoveryPairApply(model *disasterRecoveryPairModel, stored *client.DisasterRecoveryPair) {
	model.ID = types.StringValue(stored.ID)
	model.PrimaryClusterID = types.StringValue(stored.PrimaryClusterID)
	model.StandbyClusterID = types.StringValue(stored.StandbyClusterID)
	model.StackName = types.StringValue(stored.StackName)
	model.DNSRecordID = types.StringPointerValue(stored.DNSRecordID)
	model.StandbyDNSTarget = optionalString(stored.StandbyDNSTarget)
	model.HealthCheckURL = optionalString(stored.HealthCheckURL)
	model.HealthCheckFailureThreshold = types.Int64Value(stored.HealthCheckFailureThreshold)
	model.PrimaryDNSTarget = optionalString(stored.PrimaryDNSTarget)
	model.ActiveSide = types.StringValue(stored.ActiveSide)
}
