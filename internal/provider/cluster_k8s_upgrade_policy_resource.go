// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ resource.Resource                   = (*clusterK8sUpgradePolicyResource)(nil)
	_ resource.ResourceWithConfigure      = (*clusterK8sUpgradePolicyResource)(nil)
	_ resource.ResourceWithImportState    = (*clusterK8sUpgradePolicyResource)(nil)
	_ resource.ResourceWithValidateConfig = (*clusterK8sUpgradePolicyResource)(nil)
)

// clusterK8sUpgradePolicyWrittenKey is the private state key holding which
// halves of the policy Terraform wrote or adopted, so destroy resets those
// and leaves a half it only reported.
const clusterK8sUpgradePolicyWrittenKey = "written_settings"

type clusterK8sUpgradePolicyWritten struct {
	Window    bool `json:"window"`
	Automatic bool `json:"automatic"`
}

type clusterK8sUpgradePolicyResource struct {
	configuredClient
}

type clusterK8sUpgradePolicyModel struct {
	ID                     types.String `tfsdk:"id"`
	ClusterID              types.String `tfsdk:"cluster_id"`
	ClusterKind            types.String `tfsdk:"cluster_kind"`
	WindowDays             types.Set    `tfsdk:"window_days"`
	WindowStartHourUTC     types.Int64  `tfsdk:"window_start_hour_utc"`
	WindowDurationHours    types.Int64  `tfsdk:"window_duration_hours"`
	AutomaticPatchUpgrades types.Bool   `tfsdk:"automatic_patch_upgrades"`
	WindowDescription      types.String `tfsdk:"window_description"`
}

// NewClusterK8sUpgradePolicyResource returns the
// ankra_cluster_k8s_upgrade_policy resource.
func NewClusterK8sUpgradePolicyResource() resource.Resource {
	return &clusterK8sUpgradePolicyResource{}
}

func (policyResource *clusterK8sUpgradePolicyResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_cluster_k8s_upgrade_policy"
}

func (policyResource *clusterK8sUpgradePolicyResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "When Ankra may upgrade Kubernetes on a cluster it provisioned, and whether it installs patch releases on its own: " +
			"a weekly maintenance window in UTC and `automatic_patch_upgrades`. A cluster nobody configured has the platform's window, " +
			"Monday to Thursday from 02:00 UTC for 4 hours, and no automatic upgrades.\n\n" +
			"Only what the configuration sets is written; an unset argument keeps the stored value and reports it. The three window " +
			"arguments are set together. Creating the resource over a policy somebody already changed is refused when it differs from the " +
			"configuration, so import it first. Destroying the resource returns what the configuration set to the platform's default, which " +
			"turns automatic upgrades off.\n\n" +
			"Upgrade policies are switched on per organisation. While they are off for yours, the platform refuses this resource and " +
			"Terraform says so.",
		Attributes: map[string]schema.Attribute{
			"id":         clusterSettingsIDAttribute("The cluster id."),
			"cluster_id": clusterSettingsClusterIDAttribute(),
			"cluster_kind": schema.StringAttribute{
				MarkdownDescription: "Kind of the cluster, as the platform reports it.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"window_days": schema.SetAttribute{
				MarkdownDescription: "Days the window opens on: `mon`, `tue`, `wed`, `thu`, `fri`, `sat` or `sun`. A window that runs past midnight belongs to the day it opened on.",
				Optional:            true,
				Computed:            true,
				ElementType:         types.StringType,
				Validators:          []validator.Set{osPatchWindowDaysValidator{}},
				PlanModifiers:       []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"window_start_hour_utc": schema.Int64Attribute{
				MarkdownDescription: "Hour the window opens at, in UTC, 0 to 23.",
				Optional:            true,
				Computed:            true,
				Validators:          []validator.Int64{alertDNSRangeValidator{minimum: 0, maximum: 23}},
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"window_duration_hours": schema.Int64Attribute{
				MarkdownDescription: "How long the window stays open, 1 to 12 hours.",
				Optional:            true,
				Computed:            true,
				Validators:          []validator.Int64{alertDNSRangeValidator{minimum: 1, maximum: 12}},
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"automatic_patch_upgrades": schema.BoolAttribute{
				MarkdownDescription: "Whether Ankra installs a new patch release of the cluster's Kubernetes version on its own, inside the window. " +
					"An upgrade restarts the nodes' Kubernetes components one node at a time.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"window_description": schema.StringAttribute{
				MarkdownDescription: "The window in words, as the platform describes it.",
				Computed:            true,
			},
		},
	}
}

// ValidateConfig requires the window arguments together, because the platform
// stores a window only as a whole, and at least one setting.
func (policyResource *clusterK8sUpgradePolicyResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var config clusterK8sUpgradePolicyModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	unset := map[string]bool{
		"window_days":           config.WindowDays.IsNull(),
		"window_start_hour_utc": config.WindowStartHourUTC.IsNull(),
		"window_duration_hours": config.WindowDurationHours.IsNull(),
	}
	var missing []string
	for _, name := range []string{"window_days", "window_start_hour_utc", "window_duration_hours"} {
		if unset[name] {
			missing = append(missing, name)
		}
	}
	switch {
	case len(missing) == len(unset) && config.AutomaticPatchUpgrades.IsNull():
		response.Diagnostics.AddError("Nothing to manage", "Set the window arguments, automatic_patch_upgrades or both.")
	case len(missing) > 0 && len(missing) < len(unset):
		response.Diagnostics.AddAttributeError(path.Root(missing[0]), "Incomplete window",
			"The window is stored as a whole: set "+strings.Join(missing, " and ")+" too.")
	}
}

func (policyResource *clusterK8sUpgradePolicyResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := policyResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, config clusterK8sUpgradePolicyModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := plan.ClusterID.ValueString()
	lane, ok := resolveProvisionedLane(ctx, apiClient, clusterID, client.ProvisionedClusterLanes, "The Kubernetes upgrade policy", &response.Diagnostics)
	if !ok {
		return
	}
	stored, readError := apiClient.GetClusterUpgradePolicy(ctx, lane, clusterID)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the Kubernetes upgrade policy", clusterK8sUpgradePolicyErrorText(readError))
		return
	}
	update := clusterK8sUpgradePolicyConfigured(ctx, config, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	var changes storedSettingChanges
	if update.IsWindowSet {
		if stored.WindowSource != client.ClusterUpgradeWindowDefault {
			changes.add("window", clusterK8sUpgradeWindowText(&stored.Window), clusterK8sUpgradeWindowText(update.Window))
		}
	}
	if update.IsAutomaticSet && stored.AutomaticPatchUpgrades {
		changes.add("automatic_patch_upgrades", strconv.FormatBool(stored.AutomaticPatchUpgrades), strconv.FormatBool(*update.AutomaticPatchUpgrades))
	}
	if refuseCreateOverStoredSettings(&response.Diagnostics, "a Kubernetes upgrade policy for cluster "+clusterID,
		"terraform import <address> "+clusterID, changes) {
		return
	}
	written := clusterK8sUpgradePolicyWritten{Window: update.IsWindowSet, Automatic: update.IsAutomaticSet}
	isWindowStored := !update.IsWindowSet || (stored.WindowSource != client.ClusterUpgradeWindowDefault &&
		clusterK8sUpgradeWindowText(&stored.Window) == clusterK8sUpgradeWindowText(update.Window))
	isAutomaticStored := !update.IsAutomaticSet || stored.AutomaticPatchUpgrades == *update.AutomaticPatchUpgrades
	if !isWindowStored || !isAutomaticStored {
		if stored, ok = policyResource.write(ctx, apiClient, lane, clusterID, update, &response.Diagnostics); !ok {
			return
		}
	}
	plan.ID, plan.ClusterKind = plan.ClusterID, types.StringValue(lane)
	clusterK8sUpgradePolicyApply(&plan, stored)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(clusterK8sUpgradePolicyRecord(ctx, response.Private, written)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (policyResource *clusterK8sUpgradePolicyResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := policyResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state, config clusterK8sUpgradePolicyModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	written := clusterK8sUpgradePolicyRecorded(ctx, request.Private, &response.Diagnostics)
	update := clusterK8sUpgradePolicyConfigured(ctx, config, &response.Diagnostics)
	inState := clusterK8sUpgradePolicyConfigured(ctx, state, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	lane, clusterID := state.ClusterKind.ValueString(), plan.ClusterID.ValueString()
	stored, readError := apiClient.GetClusterUpgradePolicy(ctx, lane, clusterID)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the Kubernetes upgrade policy", clusterK8sUpgradePolicyErrorText(readError))
		return
	}
	var changes storedSettingChanges
	if update.IsWindowSet && inState.IsWindowSet {
		changes.add("window", clusterK8sUpgradeWindowText(&stored.Window), clusterK8sUpgradeWindowText(inState.Window))
	}
	if update.IsAutomaticSet && inState.IsAutomaticSet {
		changes.add("automatic_patch_upgrades", strconv.FormatBool(stored.AutomaticPatchUpgrades), strconv.FormatBool(*inState.AutomaticPatchUpgrades))
	}
	if refuseUpdateOverChangedSettings(&response.Diagnostics, "the Kubernetes upgrade policy of cluster "+clusterID, changes) {
		return
	}
	stored, ok := policyResource.write(ctx, apiClient, lane, clusterID, update, &response.Diagnostics)
	if !ok {
		return
	}
	plan.ID, plan.ClusterKind = plan.ClusterID, state.ClusterKind
	clusterK8sUpgradePolicyApply(&plan, stored)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	written.Window = written.Window || update.IsWindowSet
	written.Automatic = written.Automatic || update.IsAutomaticSet
	response.Diagnostics.Append(clusterK8sUpgradePolicyRecord(ctx, response.Private, written)...)
}

func (policyResource *clusterK8sUpgradePolicyResource) write(ctx context.Context, apiClient *client.Client, lane, clusterID string,
	update client.ClusterUpgradePolicyUpdate, diagnostics *diag.Diagnostics) (*client.ClusterUpgradePolicy, bool) {
	stored, writeError := apiClient.SetClusterUpgradePolicy(ctx, lane, clusterID, update)
	if writeError != nil {
		diagnostics.AddError("Unable to set the Kubernetes upgrade policy", clusterK8sUpgradePolicyErrorText(writeError))
		return nil, false
	}
	return stored, true
}

func (policyResource *clusterK8sUpgradePolicyResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := policyResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterK8sUpgradePolicyModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := state.ClusterID.ValueString()
	lane := state.ClusterKind.ValueString()
	isImport := lane == ""
	if isImport {
		var ok bool
		if lane, ok = resolveProvisionedLane(ctx, apiClient, clusterID, client.ProvisionedClusterLanes, "The Kubernetes upgrade policy", &response.Diagnostics); !ok {
			return
		}
	}
	stored, readError := apiClient.GetClusterUpgradePolicy(ctx, lane, clusterID)
	if readError != nil {
		if !isFeatureNotEnabled(readError) && removeWhenNotFound(ctx, readError, apiClient, response) {
			return
		}
		response.Diagnostics.AddError("Unable to read the Kubernetes upgrade policy", clusterK8sUpgradePolicyErrorText(readError))
		return
	}
	state.ID, state.ClusterKind = state.ClusterID, types.StringValue(lane)
	clusterK8sUpgradePolicyApply(&state, stored)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	if isImport {
		response.Diagnostics.Append(clusterK8sUpgradePolicyRecord(ctx, response.Private, clusterK8sUpgradePolicyWritten{
			Window: stored.WindowSource != client.ClusterUpgradeWindowDefault, Automatic: stored.AutomaticPatchUpgrades})...)
	}
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Delete returns what Terraform wrote to the platform's default.
func (policyResource *clusterK8sUpgradePolicyResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := policyResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterK8sUpgradePolicyModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	written := clusterK8sUpgradePolicyRecorded(ctx, request.Private, &response.Diagnostics)
	if response.Diagnostics.HasError() || (!written.Window && !written.Automatic) {
		return
	}
	_, resetError := apiClient.SetClusterUpgradePolicy(ctx, state.ClusterKind.ValueString(), state.ClusterID.ValueString(),
		client.ClusterUpgradePolicyUpdate{IsWindowSet: written.Window, IsAutomaticSet: written.Automatic})
	if resetError == nil {
		return
	}
	if !isFeatureNotEnabled(resetError) &&
		(deletedWhenNotFound(ctx, resetError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError()) {
		return
	}
	response.Diagnostics.AddError("Unable to reset the Kubernetes upgrade policy", clusterK8sUpgradePolicyErrorText(resetError))
}

// ImportState imports by cluster id; the read resolves the cluster's kind.
func (policyResource *clusterK8sUpgradePolicyResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	clusterSettingsImportClusterID(ctx, request, response)
}

// clusterK8sUpgradePolicyConfigured is the write for what model sets.
func clusterK8sUpgradePolicyConfigured(ctx context.Context, model clusterK8sUpgradePolicyModel, diagnostics *diag.Diagnostics) client.ClusterUpgradePolicyUpdate {
	update := client.ClusterUpgradePolicyUpdate{AutomaticPatchUpgrades: boolPointer(model.AutomaticPatchUpgrades)}
	update.IsAutomaticSet = update.AutomaticPatchUpgrades != nil
	if !model.WindowDays.IsNull() && !model.WindowDays.IsUnknown() {
		update.IsWindowSet = true
		update.Window = &client.ClusterUpgradeWindow{
			Days: clusterSettingsStringsFromSet(ctx, model.WindowDays, diagnostics), StartHourUTC: model.WindowStartHourUTC.ValueInt64(),
			DurationHours: model.WindowDurationHours.ValueInt64(),
		}
		slices.SortFunc(update.Window.Days, func(first, second string) int {
			return slices.Index(osPatchWindowDays, first) - slices.Index(osPatchWindowDays, second)
		})
	}
	return update
}

func clusterK8sUpgradeWindowText(window *client.ClusterUpgradeWindow) string {
	return fmt.Sprintf("%s from %02d:00 UTC for %dh", strings.Join(window.Days, ","), window.StartHourUTC, window.DurationHours)
}

func clusterK8sUpgradePolicyApply(model *clusterK8sUpgradePolicyModel, stored *client.ClusterUpgradePolicy) {
	model.WindowDays = clusterSettingsSetFromStrings(stored.Window.Days)
	model.WindowStartHourUTC = types.Int64Value(stored.Window.StartHourUTC)
	model.WindowDurationHours = types.Int64Value(stored.Window.DurationHours)
	model.AutomaticPatchUpgrades = types.BoolValue(stored.AutomaticPatchUpgrades)
	model.WindowDescription = optionalString(stored.WindowDescription)
}

func clusterK8sUpgradePolicyRecord(ctx context.Context, private clusterPrivateWriter, written clusterK8sUpgradePolicyWritten) diag.Diagnostics {
	encoded, _ := json.Marshal(written)
	return private.SetKey(ctx, clusterK8sUpgradePolicyWrittenKey, encoded)
}

func clusterK8sUpgradePolicyRecorded(ctx context.Context, private clusterPrivateReader, diagnostics *diag.Diagnostics) clusterK8sUpgradePolicyWritten {
	var written clusterK8sUpgradePolicyWritten
	encoded, readDiagnostics := private.GetKey(ctx, clusterK8sUpgradePolicyWrittenKey)
	diagnostics.Append(readDiagnostics...)
	if len(encoded) > 0 {
		_ = json.Unmarshal(encoded, &written)
	}
	return written
}

func clusterK8sUpgradePolicyErrorText(requestError error) string {
	if isFeatureNotEnabled(requestError) {
		return "Kubernetes upgrade policies are not switched on for this organisation, or the platform does not serve them yet. Nothing was changed."
	}
	return cloudDNSAccessErrorText(requestError)
}
