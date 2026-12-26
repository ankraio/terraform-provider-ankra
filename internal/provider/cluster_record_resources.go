// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ resource.Resource                = (*clusterDescriptionResource)(nil)
	_ resource.ResourceWithConfigure   = (*clusterDescriptionResource)(nil)
	_ resource.ResourceWithImportState = (*clusterDescriptionResource)(nil)
	_ resource.Resource                = (*clusterArchiveResource)(nil)
	_ resource.ResourceWithConfigure   = (*clusterArchiveResource)(nil)
	_ resource.ResourceWithImportState = (*clusterArchiveResource)(nil)
	_ resource.Resource                = (*clusterAIInsightsSettingsResource)(nil)
	_ resource.ResourceWithConfigure   = (*clusterAIInsightsSettingsResource)(nil)
	_ resource.ResourceWithImportState = (*clusterAIInsightsSettingsResource)(nil)
)

// importedClusterDescription is the description ankra_cluster sends when it
// registers a cluster. Nobody chose it, so it counts as no description.
const importedClusterDescription = "Managed by Terraform"

// requireVisibleCluster reads the cluster an apply works on and reports one
// the token does not see as an error.
func requireVisibleCluster(ctx context.Context, apiClient *client.Client, clusterID string, diagnostics *diag.Diagnostics) *client.Cluster {
	cluster, readError := apiClient.GetClusterByID(ctx, clusterID)
	if readError != nil {
		diagnostics.AddError("Unable to read cluster", readError.Error())
		return nil
	}
	if cluster == nil {
		diagnostics.AddError("Cluster not found", fmt.Sprintf("No cluster %s is visible to this token.", clusterID))
	}
	return cluster
}

// readClusterRecord reads the cluster a refresh works on: nil once it has
// reported an error or removed the resource because the cluster is gone.
func readClusterRecord(ctx context.Context, apiClient *client.Client, clusterID string, response *resource.ReadResponse) *client.Cluster {
	cluster, readError := apiClient.GetClusterByID(ctx, clusterID)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read cluster", readError.Error())
		return nil
	}
	if cluster == nil {
		removeMissingCluster(ctx, apiClient, response)
	}
	return cluster
}

type clusterDescriptionResource struct {
	configuredClient
}

type clusterDescriptionModel struct {
	ID          types.String `tfsdk:"id"`
	ClusterID   types.String `tfsdk:"cluster_id"`
	Description types.String `tfsdk:"description"`
}

// NewClusterDescriptionResource returns the ankra_cluster_description
// resource, the counterpart of `ankra cluster update --description`.
func NewClusterDescriptionResource() resource.Resource {
	return &clusterDescriptionResource{}
}

func (description *clusterDescriptionResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_cluster_description"
}

func (description *clusterDescriptionResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "The free-text description of a cluster, of any kind. It changes in place and never touches the cluster itself. " +
			"Use it for a cluster registered with `ankra_cluster` or created outside Terraform; a cluster resource that has a " +
			"`description` argument of its own manages the same text, so set only one of the two.\n\n" +
			"Creating the resource over a cluster that already has another description is refused, so import it first; the " +
			"`" + importedClusterDescription + "` that `ankra_cluster` writes counts as no description. Destroying the resource clears the " +
			"description; the cluster stays as it is.",
		Attributes: map[string]schema.Attribute{
			"id":         clusterSettingsIDAttribute("The cluster id."),
			"cluster_id": clusterSettingsClusterIDAttribute(),
			"description": schema.StringAttribute{
				MarkdownDescription: "The description, 1 to 1000 characters, without leading or trailing whitespace.",
				Required:            true,
				Validators:          []validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 1000}},
			},
		},
	}
}

func (description *clusterDescriptionResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := description.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan clusterDescriptionModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := plan.ClusterID.ValueString()
	cluster := requireVisibleCluster(ctx, apiClient, clusterID, &response.Diagnostics)
	if cluster == nil {
		return
	}
	stored := clusterSettingsValueOr(cluster.Description, "")
	if stored != "" && stored != importedClusterDescription {
		var changes storedSettingChanges
		changes.add("description", strconv.Quote(stored), knownStringSetting(plan.Description))
		if refuseCreateOverStoredSettings(&response.Diagnostics, "a description for cluster "+clusterID, "terraform import <address> "+clusterID, changes) {
			return
		}
	} else if !description.write(ctx, apiClient, &plan, &response.Diagnostics) {
		return
	}
	plan.ID = plan.ClusterID
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (description *clusterDescriptionResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := description.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state clusterDescriptionModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := plan.ClusterID.ValueString()
	cluster := requireVisibleCluster(ctx, apiClient, clusterID, &response.Diagnostics)
	if cluster == nil {
		return
	}
	var changes storedSettingChanges
	changes.add("description", strconv.Quote(clusterSettingsValueOr(cluster.Description, "")), knownStringSetting(state.Description))
	if refuseUpdateOverChangedSettings(&response.Diagnostics, "the description of cluster "+clusterID, changes) ||
		!description.write(ctx, apiClient, &plan, &response.Diagnostics) {
		return
	}
	plan.ID = plan.ClusterID
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

func (description *clusterDescriptionResource) write(ctx context.Context, apiClient *client.Client, plan *clusterDescriptionModel, diagnostics *diag.Diagnostics) bool {
	if _, writeError := apiClient.SetClusterDescription(ctx, plan.ClusterID.ValueString(), plan.Description.ValueString()); writeError != nil {
		diagnostics.AddError("Unable to set the cluster's description", cloudDNSAccessErrorText(writeError))
		return false
	}
	return true
}

func (description *clusterDescriptionResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := description.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterDescriptionModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	cluster := readClusterRecord(ctx, apiClient, state.ClusterID.ValueString(), response)
	if cluster == nil {
		return
	}
	if clusterSettingsValueOr(cluster.Description, "") == "" {
		response.State.RemoveResource(ctx)
		return
	}
	state.ID = state.ClusterID
	state.Description = types.StringPointerValue(cluster.Description)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Delete clears the description.
func (description *clusterDescriptionResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := description.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterDescriptionModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	_, clearError := apiClient.SetClusterDescription(ctx, state.ClusterID.ValueString(), "")
	if clearError == nil || deletedWhenNotFound(ctx, clearError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.AddError("Unable to clear the cluster's description", cloudDNSAccessErrorText(clearError))
}

// ImportState imports by cluster id.
func (description *clusterDescriptionResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	clusterSettingsImportClusterID(ctx, request, response)
}

type clusterArchiveResource struct {
	configuredClient
}

type clusterArchiveModel struct {
	ID         types.String `tfsdk:"id"`
	ClusterID  types.String `tfsdk:"cluster_id"`
	ArchivedAt types.String `tfsdk:"archived_at"`
}

// NewClusterArchiveResource returns the ankra_cluster_archive resource, the
// counterpart of Archive cluster in the cluster's settings.
func NewClusterArchiveResource() resource.Resource {
	return &clusterArchiveResource{}
}

func (archive *clusterArchiveResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_cluster_archive"
}

func (archive *clusterArchiveResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "Archives a cluster while the resource exists. Archiving is for a cluster you expect to be offline: it stops " +
			"the offline notifications and alerts and leaves the cluster out of fleet health. It deletes and stops nothing, so the cluster " +
			"stays connected and its nodes keep running. Destroying the resource unarchives the cluster. A cluster someone unarchives " +
			"outside Terraform is archived again by the next apply.\n\n" +
			"The platform refuses to archive a cluster that is being created or deprovisioned, and a sandbox cluster.",
		Attributes: map[string]schema.Attribute{
			"id":         clusterSettingsIDAttribute("The cluster id."),
			"cluster_id": clusterSettingsClusterIDAttribute(),
			"archived_at": schema.StringAttribute{
				MarkdownDescription: "When the cluster was archived.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (archive *clusterArchiveResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := archive.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan clusterArchiveModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	archivedAt, archiveError := apiClient.SetClusterArchived(ctx, plan.ClusterID.ValueString(), true)
	if archiveError != nil {
		response.Diagnostics.AddError("Unable to archive the cluster", cloudDNSAccessErrorText(archiveError))
		return
	}
	plan.ID = plan.ClusterID
	plan.ArchivedAt = types.StringPointerValue(archivedAt)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (archive *clusterArchiveResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := archive.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterArchiveModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	cluster := readClusterRecord(ctx, apiClient, state.ClusterID.ValueString(), response)
	if cluster == nil {
		return
	}
	if cluster.ArchivedAt == nil {
		response.State.RemoveResource(ctx)
		return
	}
	state.ID = state.ClusterID
	state.ArchivedAt = clusterSettingsTimestamp(state.ArchivedAt, cluster.ArchivedAt)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Update has nothing to change: cluster_id replaces the resource.
func (archive *clusterArchiveResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	response.State.Raw = request.Plan.Raw
}

// Delete brings the cluster back.
func (archive *clusterArchiveResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := archive.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterArchiveModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	_, unarchiveError := apiClient.SetClusterArchived(ctx, state.ClusterID.ValueString(), false)
	if unarchiveError == nil || deletedWhenNotFound(ctx, unarchiveError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.AddError("Unable to unarchive the cluster", cloudDNSAccessErrorText(unarchiveError))
}

// ImportState imports by cluster id.
func (archive *clusterArchiveResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	clusterSettingsImportClusterID(ctx, request, response)
}

type clusterAIInsightsSettingsResource struct {
	configuredClient
}

type clusterAIInsightsSettingsModel struct {
	ID          types.String `tfsdk:"id"`
	ClusterID   types.String `tfsdk:"cluster_id"`
	Enabled     types.Bool   `tfsdk:"enabled"`
	PausedUntil types.String `tfsdk:"paused_until"`
}

// NewClusterAIInsightsSettingsResource returns the
// ankra_cluster_ai_insights_settings resource.
func NewClusterAIInsightsSettingsResource() resource.Resource {
	return &clusterAIInsightsSettingsResource{}
}

func (settings *clusterAIInsightsSettingsResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_cluster_ai_insights_settings"
}

func (settings *clusterAIInsightsSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "Whether Ankra's AI looks for problems on a cluster on its own, and until when that is paused. A cluster nobody " +
			"configured has the insights on. Turning them off or pausing them leaves the insights that are already open as they are.\n\n" +
			"Creating the resource over settings somebody already changed is refused when they differ from the configuration, so import it " +
			"first. **Destroying the resource leaves the settings as they are**: insights that were turned off stay off. To turn them " +
			"back on, apply `enabled = true` before removing the resource.",
		Attributes: map[string]schema.Attribute{
			"id":         clusterSettingsIDAttribute("The cluster id."),
			"cluster_id": clusterSettingsClusterIDAttribute(),
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the insights are on.",
				Required:            true,
			},
			"paused_until": schema.StringAttribute{
				MarkdownDescription: "Pause the insights until this time, in RFC 3339, at most 90 days ahead. Once it has passed the insights " +
					"run again and the argument has no effect, so it can stay in the configuration. Unset ends a pause.",
				Optional:   true,
				Validators: []validator.String{clusterSettingsRFC3339Validator{}},
			},
		},
	}
}

func (settings *clusterAIInsightsSettingsResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := settings.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan clusterAIInsightsSettingsModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := plan.ClusterID.ValueString()
	cluster := requireVisibleCluster(ctx, apiClient, clusterID, &response.Diagnostics)
	if cluster == nil {
		return
	}
	stored, ok := clusterAIInsightsStored(cluster, &response.Diagnostics)
	if !ok {
		return
	}
	configured := clusterAIInsightsConfigured(plan)
	if changes := clusterAIInsightsChanges(stored, configured); len(changes) > 0 {
		isDefault := stored.Enabled && stored.PausedUntil == nil
		if !isDefault && refuseCreateOverStoredSettings(&response.Diagnostics, "AI insights settings for cluster "+clusterID,
			"terraform import <address> "+clusterID, changes) {
			return
		}
		if !settings.write(ctx, apiClient, clusterID, configured, &response.Diagnostics) {
			return
		}
	}
	plan.ID = plan.ClusterID
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (settings *clusterAIInsightsSettingsResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := settings.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state clusterAIInsightsSettingsModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := plan.ClusterID.ValueString()
	cluster := requireVisibleCluster(ctx, apiClient, clusterID, &response.Diagnostics)
	if cluster == nil {
		return
	}
	stored, ok := clusterAIInsightsStored(cluster, &response.Diagnostics)
	if !ok || refuseUpdateOverChangedSettings(&response.Diagnostics, "the AI insights settings of cluster "+clusterID,
		clusterAIInsightsChanges(stored, clusterAIInsightsConfigured(state))) {
		return
	}
	configured := clusterAIInsightsConfigured(plan)
	if len(clusterAIInsightsChanges(stored, configured)) > 0 && !settings.write(ctx, apiClient, clusterID, configured, &response.Diagnostics) {
		return
	}
	plan.ID = plan.ClusterID
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

func (settings *clusterAIInsightsSettingsResource) write(ctx context.Context, apiClient *client.Client, clusterID string,
	configured client.ClusterAIInsightsSettings, diagnostics *diag.Diagnostics) bool {
	if _, writeError := apiClient.SetClusterAIInsightsSettings(ctx, clusterID, configured); writeError != nil {
		diagnostics.AddError("Unable to set the cluster's AI insights settings", cloudDNSAccessErrorText(writeError))
		return false
	}
	return true
}

func (settings *clusterAIInsightsSettingsResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := settings.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterAIInsightsSettingsModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	cluster := readClusterRecord(ctx, apiClient, state.ClusterID.ValueString(), response)
	if cluster == nil {
		return
	}
	stored, ok := clusterAIInsightsStored(cluster, &response.Diagnostics)
	if !ok {
		return
	}
	state.ID = state.ClusterID
	state.Enabled = types.BoolValue(stored.Enabled)
	hasPassedPause := !state.PausedUntil.IsNull() && clusterAIInsightsPause(state.PausedUntil.ValueStringPointer()) == nil
	if stored.PausedUntil != nil || !hasPassedPause {
		state.PausedUntil = clusterSettingsTimestamp(state.PausedUntil, stored.PausedUntil)
	}
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Delete leaves the settings as they are: writing the default would turn the
// AI back on for a cluster somebody turned it off for.
func (settings *clusterAIInsightsSettingsResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

// ImportState imports by cluster id.
func (settings *clusterAIInsightsSettingsResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	clusterSettingsImportClusterID(ctx, request, response)
}

// clusterAIInsightsStored reads the settings off the cluster's row.
func clusterAIInsightsStored(cluster *client.Cluster, diagnostics *diag.Diagnostics) (client.ClusterAIInsightsSettings, bool) {
	if cluster.AIInsightsEnabled == nil {
		diagnostics.AddError("AI insights settings not reported",
			fmt.Sprintf("The platform does not report the AI insights settings of cluster %s.", cluster.ID))
		return client.ClusterAIInsightsSettings{}, false
	}
	return client.ClusterAIInsightsSettings{
		Enabled: *cluster.AIInsightsEnabled, PausedUntil: clusterAIInsightsPause(cluster.AIInsightsPausedUntil),
	}, true
}

func clusterAIInsightsConfigured(model clusterAIInsightsSettingsModel) client.ClusterAIInsightsSettings {
	return client.ClusterAIInsightsSettings{
		Enabled: model.Enabled.ValueBool(), PausedUntil: clusterAIInsightsPause(stringPointer(model.PausedUntil)),
	}
}

// clusterAIInsightsPause drops a pause that has passed: the insights run, and
// the platform refuses to store a time in the past.
func clusterAIInsightsPause(pausedUntil *string) *string {
	if pausedUntil == nil || strings.TrimSpace(*pausedUntil) == "" {
		return nil
	}
	if clusterSettingsIsPast(*pausedUntil) {
		return nil
	}
	return pausedUntil
}

func clusterAIInsightsChanges(stored, configured client.ClusterAIInsightsSettings) storedSettingChanges {
	var changes storedSettingChanges
	changes.add("enabled", strconv.FormatBool(stored.Enabled), strconv.FormatBool(configured.Enabled))
	if clusterSettingsTimestamp(types.StringPointerValue(configured.PausedUntil), stored.PausedUntil) != types.StringPointerValue(configured.PausedUntil) {
		changes.add("paused_until", quotedSetting(stored.PausedUntil), quotedSetting(configured.PausedUntil))
	}
	return changes
}
