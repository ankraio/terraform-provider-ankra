// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

// managedControlPlaneOptionKey is the ankracloud_k8s provider option naming
// the control-plane tier, the one provider option that changes in place.
const managedControlPlaneOptionKey = "control_plane"

// managedDevClusterOptionKey is the ankracloud_k8s provider option that makes
// the cluster a single-server dev cluster, which has no control-plane tier.
const managedDevClusterOptionKey = "dev_cluster"

// managedProviderOptionsObject decodes provider_options; null, unknown and
// empty read as an empty object.
func managedProviderOptionsObject(value types.String) map[string]any {
	options := map[string]any{}
	if value.IsNull() || value.IsUnknown() || value.ValueString() == "" {
		return options
	}
	if err := json.Unmarshal([]byte(value.ValueString()), &options); err != nil || options == nil {
		return map[string]any{}
	}
	return options
}

// managedControlPlaneTier is the tier the options ask for: the named one, or
// production, Ankra Cloud's default, when they name none. A dev cluster has
// no tier and reads as "".
func managedControlPlaneTier(options map[string]any) string {
	if isDevCluster, _ := options[managedDevClusterOptionKey].(bool); isDevCluster {
		return ""
	}
	if tier, ok := options[managedControlPlaneOptionKey].(string); ok && tier != "" {
		return tier
	}
	return client.ManagedControlPlaneProduction
}

// managedOptionsDifferOnlyInControlPlane reports whether two option objects
// are the same apart from control_plane.
func managedOptionsDifferOnlyInControlPlane(prior, planned map[string]any) bool {
	priorRest, plannedRest := maps.Clone(prior), maps.Clone(planned)
	delete(priorRest, managedControlPlaneOptionKey)
	delete(plannedRest, managedControlPlaneOptionKey)
	return reflect.DeepEqual(priorRest, plannedRest)
}

// isAvailabilityReduction reports whether a tier change lowers the control
// plane's availability: production's three replicas down to development's
// one.
func isAvailabilityReduction(priorTier, plannedTier string) bool {
	return priorTier == client.ManagedControlPlaneProduction && plannedTier == client.ManagedControlPlaneDevelopment
}

// managedProviderOptionsModifier forces replacement when provider_options
// changes, as every other creation argument does, with one exception: for an
// Ankra Cloud Kubernetes cluster a change to control_plane alone is applied
// in place by Update, and moving production to development warns at plan
// time. Right after an import the configured options are adopted.
type managedProviderOptionsModifier struct{}

func (managedProviderOptionsModifier) Description(_ context.Context) string {
	return "Changing provider_options replaces the cluster, except a change to control_plane alone on an ankracloud_k8s cluster, which is applied in place."
}

func (modifier managedProviderOptionsModifier) MarkdownDescription(ctx context.Context) string {
	return modifier.Description(ctx)
}

func (managedProviderOptionsModifier) PlanModifyString(ctx context.Context, request planmodifier.StringRequest, response *planmodifier.StringResponse) {
	if request.State.Raw.IsNull() || request.Plan.Raw.IsNull() || request.PlanValue.Equal(request.StateValue) {
		return
	}
	if !clusterRequiresReplace(ctx, request.StateValue.IsNull(), request.Private) {
		return
	}
	if request.PlanValue.IsUnknown() {
		response.RequiresReplace = true
		return
	}
	var provider types.String
	response.Diagnostics.Append(request.Plan.GetAttribute(ctx, path.Root("provider_name"), &provider)...)
	if response.Diagnostics.HasError() {
		return
	}
	prior, planned := managedProviderOptionsObject(request.StateValue), managedProviderOptionsObject(request.PlanValue)
	if provider.ValueString() != client.ManagedProviderAnkraCloudK8s || !managedOptionsDifferOnlyInControlPlane(prior, planned) {
		response.RequiresReplace = true
		return
	}
	priorTier, plannedTier := managedControlPlaneTier(prior), managedControlPlaneTier(planned)
	if isAvailabilityReduction(priorTier, plannedTier) {
		response.Diagnostics.AddAttributeWarning(request.Path, "Control plane availability will be reduced",
			"This apply moves the control plane from production to development in place: from three replicas with an "+
				"etcd quorum to one, so an upgrade or the loss of a host interrupts the cluster's API. The cluster is not "+
				"replaced and its workloads keep running. Development is not meant for production workloads.")
	}
}

// changeManagedControlPlane applies a control_plane change to an existing
// Ankra Cloud Kubernetes cluster and reports whether it did. A platform
// without the tier route answers 404, which is reported as such, never
// turned into a replacement.
func changeManagedControlPlane(ctx context.Context, apiClient *client.Client, provider, clusterID string, prior, planned jsontypes.Normalized, diagnostics *diag.Diagnostics) bool {
	if provider != client.ManagedProviderAnkraCloudK8s {
		return true
	}
	priorTier := managedControlPlaneTier(managedProviderOptionsObject(prior.StringValue))
	plannedTier := managedControlPlaneTier(managedProviderOptionsObject(planned.StringValue))
	if priorTier == plannedTier || plannedTier == "" {
		return true
	}
	changed, changeError := apiClient.ChangeManagedControlPlane(ctx, provider, clusterID, client.ManagedControlPlaneChange{
		Tier:                         plannedTier,
		ConfirmAvailabilityReduction: isAvailabilityReduction(priorTier, plannedTier),
	})
	if changeError != nil {
		diagnostics.AddError("Unable to change the control-plane tier", controlPlaneChangeFailure(ctx, apiClient, clusterID, changeError))
		return false
	}
	addManagedClusterWarnings(changed.Warnings, diagnostics)
	return true
}

// controlPlaneChangeFailure explains a refused tier change. A 404 or 405
// from a cluster that is still listed means the platform has no tier route
// yet.
func controlPlaneChangeFailure(ctx context.Context, apiClient *client.Client, clusterID string, changeError error) string {
	var apiError *client.APIError
	if !errors.As(changeError, &apiError) || (apiError.StatusCode != http.StatusNotFound && apiError.StatusCode != http.StatusMethodNotAllowed) {
		return changeError.Error()
	}
	cluster, readError := apiClient.GetClusterByID(ctx, clusterID)
	if readError == nil && cluster == nil {
		return fmt.Sprintf("Cluster %s no longer exists: %s", clusterID, changeError.Error())
	}
	return fmt.Sprintf("This Ankra platform cannot change a control-plane tier in place yet (POST .../control-plane answered %d). "+
		"Nothing was changed and the cluster was not replaced. Keep the current control_plane value until the platform "+
		"offers the change.", apiError.StatusCode)
}

// addManagedClusterWarnings turns the platform's create or tier-change
// warnings into diagnostics.
func addManagedClusterWarnings(warnings []client.ManagedClusterWarning, diagnostics *diag.Diagnostics) {
	for _, warning := range warnings {
		summary := "Ankra platform warning"
		if warning.Code != "" {
			summary += " (" + warning.Code + ")"
		}
		diagnostics.AddWarning(summary, warning.Message)
	}
}

// readManagedStatus reads an Ankra Cloud Kubernetes cluster's managed status
// into the model: the control plane's placement and the API firewall. Other
// providers have neither, so their placement is null and their API firewall
// is left as it is. The read is best-effort: a failed one keeps the recorded
// values, a platform that does not report placement yet reads as null, and
// one that does not report the API firewall keeps the recorded one.
func readManagedStatus(ctx context.Context, apiClient *client.Client, model *managedClusterModel) {
	if model.Provider.ValueString() != client.ManagedProviderAnkraCloudK8s {
		model.PlacementState, model.PlacementBillingNote = types.StringNull(), types.StringNull()
		return
	}
	status, statusError := apiClient.GetManagedClusterStatus(ctx, model.Provider.ValueString(), model.ClusterID.ValueString())
	if statusError != nil {
		return
	}
	model.PlacementState, model.PlacementBillingNote = types.StringNull(), types.StringNull()
	if status.Placement != nil {
		model.PlacementState = optionalString(status.Placement.State)
		if status.Placement.BillingNote != nil {
			model.PlacementBillingNote = optionalString(*status.Placement.BillingNote)
		}
	}
	if status.APIFirewall != nil {
		model.APIFirewall = managedAPIFirewallObject(refreshedManagedAPIFirewall(managedAPIFirewallFromObject(model.APIFirewall), status.APIFirewall))
	}
}

// settleManagedStatus fills, after an apply, the placement values and the
// API firewall the plan left unknown and keeps the ones it knew: an apply
// must produce what it planned, and the next read records any change. An API
// firewall is unknown only on a create whose configuration has no
// api_firewall, and then records what the platform reports.
func settleManagedStatus(ctx context.Context, apiClient *client.Client, model *managedClusterModel) {
	if !model.PlacementState.IsUnknown() && !model.PlacementBillingNote.IsUnknown() && !model.APIFirewall.IsUnknown() {
		return
	}
	refreshed := *model
	readManagedStatus(ctx, apiClient, &refreshed)
	if model.PlacementState.IsUnknown() {
		model.PlacementState = types.StringNull()
		if !refreshed.PlacementState.IsUnknown() {
			model.PlacementState = refreshed.PlacementState
		}
	}
	if model.PlacementBillingNote.IsUnknown() {
		model.PlacementBillingNote = types.StringNull()
		if !refreshed.PlacementBillingNote.IsUnknown() {
			model.PlacementBillingNote = refreshed.PlacementBillingNote
		}
	}
	if model.APIFirewall.IsUnknown() {
		model.APIFirewall = types.ObjectNull(managedAPIFirewallAttributeTypes)
		if !refreshed.APIFirewall.IsUnknown() {
			model.APIFirewall = refreshed.APIFirewall
		}
	}
}
