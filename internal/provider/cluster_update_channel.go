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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

// updateChannelPendingKey marks, in private state, a cluster whose create
// succeeded but whose configured update channel the platform refused. The
// next refresh records the channel as unset, so the plan shows the channel
// again and the apply retries it as an in-place update: a create that
// returned an error instead would taint, and so replace, the new cluster.
const updateChannelPendingKey = "kubernetes_update_channel_pending"

var updateChannelPendingMarker = []byte(`true`)

// updateChannelNotEnabledDetail explains the platform's 404 on the channel
// routes.
const updateChannelNotEnabledDetail = "The Ankra platform answered 404 for the cluster's update channel. Kubernetes update " +
	"channels are held behind the organisation feature flag `kubernetes_update_channels`, and the platform answers 404 " +
	"while it is off for the organisation, or when the platform predates ankraio/cluster#7654. Remove " +
	"`kubernetes_update_channel` from the configuration, or ask Ankra to enable update channels for the organisation."

// clusterUpdateChannelModel holds the update channel attributes every
// self-managed cluster resource shares. Each cluster model embeds it.
type clusterUpdateChannelModel struct {
	KubernetesUpdateChannel      types.String `tfsdk:"kubernetes_update_channel"`
	KubernetesRecommendedVersion types.String `tfsdk:"kubernetes_recommended_version"`
}

// addUpdateChannelAttributes adds the update channel attributes to a
// self-managed cluster resource's schema.
func addUpdateChannelAttributes(attributes map[string]schema.Attribute) map[string]schema.Attribute {
	attributes["kubernetes_update_channel"] = schema.StringAttribute{
		MarkdownDescription: "Kubernetes update channel of the cluster: `stable` (recommends the catalogue's default minor " +
			"once a release is 14 days old), `fast` (any supported minor once a release is 3 days old) or `candidate` (the " +
			"newest catalogue version at once). The channel decides which version the platform recommends; setting it " +
			"starts no upgrade. Changes in place. Unset, Terraform does not manage the channel, and removing it from the " +
			"configuration leaves the platform's channel as it is. Needs the organisation's `kubernetes_update_channels` " +
			"flag: while it is off the platform answers 404, a create keeps the new cluster and warns, and the next " +
			"apply that sets the channel fails.",
		Optional:   true,
		Validators: []validator.String{laneOneOf(client.KubernetesUpdateChannels...)},
	}
	attributes["kubernetes_recommended_version"] = schema.StringAttribute{
		MarkdownDescription: "The Kubernetes version the cluster's update channel recommends now, read from the platform's " +
			"upgrade recommendation. Null when `kubernetes_update_channel` is unset, when the cluster is up to date, or " +
			"when nothing newer is eligible on its channel.",
		Computed:      true,
		PlanModifiers: []planmodifier.String{recommendedVersionPlanModifier{}},
	}
	return attributes
}

// recommendedVersionPlanModifier keeps the recorded recommendation while the
// channel stays the same, plans none when the channel is unset, and leaves it
// unknown when the channel changes, as the apply reads it again then.
type recommendedVersionPlanModifier struct{}

func (recommendedVersionPlanModifier) Description(_ context.Context) string {
	return "Keeps the recorded recommendation unless the update channel changes."
}

func (modifier recommendedVersionPlanModifier) MarkdownDescription(ctx context.Context) string {
	return modifier.Description(ctx)
}

func (recommendedVersionPlanModifier) PlanModifyString(ctx context.Context, request planmodifier.StringRequest, response *planmodifier.StringResponse) {
	if request.Plan.Raw.IsNull() {
		return
	}
	var plannedChannel types.String
	response.Diagnostics.Append(request.Plan.GetAttribute(ctx, path.Root("kubernetes_update_channel"), &plannedChannel)...)
	if response.Diagnostics.HasError() || plannedChannel.IsUnknown() {
		return
	}
	if plannedChannel.IsNull() {
		response.PlanValue = types.StringNull()
		return
	}
	if request.State.Raw.IsNull() {
		return
	}
	var priorChannel types.String
	response.Diagnostics.Append(request.State.GetAttribute(ctx, path.Root("kubernetes_update_channel"), &priorChannel)...)
	if response.Diagnostics.HasError() {
		return
	}
	if plannedChannel.Equal(priorChannel) {
		response.PlanValue = request.StateValue
	}
}

// updateChannelTarget names the cluster an update channel call is for.
type updateChannelTarget struct {
	apiClient *client.Client
	lane      string
	clusterID string
}

// recommendedVersionValue maps the platform's recommendation to the
// attribute value.
func recommendedVersionValue(recommendation client.ClusterUpgradeRecommendation) types.String {
	if recommendation.RecommendedVersion == nil || *recommendation.RecommendedVersion == "" {
		return types.StringNull()
	}
	return types.StringValue(*recommendation.RecommendedVersion)
}

// applyAfterCreate stores the configured channel of a cluster that was just
// created and records its recommendation. A refusal is a warning and a
// pending marker rather than an error, so the new cluster is not tainted; the
// next refresh plans the channel again.
func (model *clusterUpdateChannelModel) applyAfterCreate(ctx context.Context, target updateChannelTarget,
	private privateStateWriter, diagnostics *diag.Diagnostics) {
	model.KubernetesRecommendedVersion = types.StringNull()
	if model.KubernetesUpdateChannel.IsNull() || model.KubernetesUpdateChannel.IsUnknown() {
		return
	}
	channel := model.KubernetesUpdateChannel.ValueString()
	if _, setError := target.apiClient.SetClusterUpdateChannel(ctx, target.lane, target.clusterID, channel); setError != nil {
		detail := setError.Error()
		if client.IsNotFound(setError) {
			detail = updateChannelNotEnabledDetail
		}
		diagnostics.AddWarning("Kubernetes update channel not set",
			fmt.Sprintf("The cluster %s was created, but the platform did not store the update channel %q: %s The next "+
				"plan shows the channel as a change, and applying it tries again.", target.clusterID, channel, detail))
		diagnostics.Append(private.SetKey(ctx, updateChannelPendingKey, updateChannelPendingMarker)...)
		return
	}
	model.readRecommendationAfterWrite(ctx, target, diagnostics)
}

// applyOnUpdate stores a changed channel. An unchanged or unset channel calls
// nothing: removing the attribute leaves the platform's channel as it is.
func (model *clusterUpdateChannelModel) applyOnUpdate(ctx context.Context, target updateChannelTarget,
	prior clusterUpdateChannelModel, diagnostics *diag.Diagnostics) {
	if model.KubernetesUpdateChannel.IsNull() || model.KubernetesUpdateChannel.IsUnknown() {
		model.KubernetesRecommendedVersion = types.StringNull()
		return
	}
	if model.KubernetesUpdateChannel.Equal(prior.KubernetesUpdateChannel) {
		model.KubernetesRecommendedVersion = prior.KubernetesRecommendedVersion
		return
	}
	if target.apiClient == nil || target.apiClient.Token == "" {
		diagnostics.AddError("Missing API token", missingTokenDetail)
		return
	}
	channel := model.KubernetesUpdateChannel.ValueString()
	if _, setError := target.apiClient.SetClusterUpdateChannel(ctx, target.lane, target.clusterID, channel); setError != nil {
		detail := setError.Error()
		if client.IsNotFound(setError) {
			detail = updateChannelNotEnabledDetail
		}
		diagnostics.AddAttributeError(path.Root("kubernetes_update_channel"), "Unable to set the Kubernetes update channel",
			fmt.Sprintf("The platform did not store the update channel %q of cluster %s: %s", channel, target.clusterID, detail))
		return
	}
	model.KubernetesRecommendedVersion = types.StringNull()
	model.readRecommendationAfterWrite(ctx, target, diagnostics)
}

// readRecommendationAfterWrite records the recommendation once the channel
// is stored. The channel is already applied, so a failed read is a warning.
func (model *clusterUpdateChannelModel) readRecommendationAfterWrite(ctx context.Context, target updateChannelTarget,
	diagnostics *diag.Diagnostics) {
	recommendation, readError := target.apiClient.GetClusterUpgradeRecommendation(ctx, target.lane, target.clusterID)
	if readError != nil {
		diagnostics.AddWarning("Unable to read the upgrade recommendation",
			fmt.Sprintf("The update channel of cluster %s was stored, but its upgrade recommendation could not be read: %s. "+
				"The next refresh reads it again.", target.clusterID, readError.Error()))
		return
	}
	model.KubernetesRecommendedVersion = recommendedVersionValue(recommendation)
}

// refresh reads the channel and its recommendation of a cluster whose
// channel Terraform manages. A 404 (the flag is off, or the platform has no
// update channels) keeps the recorded values, so a refresh never fails
// because of it.
func (model *clusterUpdateChannelModel) refresh(ctx context.Context, target updateChannelTarget,
	privateReader privateStateReader, privateWriter privateStateWriter, diagnostics *diag.Diagnostics) {
	pending, pendingDiagnostics := privateReader.GetKey(ctx, updateChannelPendingKey)
	diagnostics.Append(pendingDiagnostics...)
	if len(pending) > 0 {
		model.KubernetesUpdateChannel = types.StringNull()
		model.KubernetesRecommendedVersion = types.StringNull()
		diagnostics.Append(privateWriter.SetKey(ctx, updateChannelPendingKey, nil)...)
		return
	}
	if model.KubernetesUpdateChannel.IsNull() {
		model.KubernetesRecommendedVersion = types.StringNull()
		return
	}
	recommendation, readError := target.apiClient.GetClusterUpgradeRecommendation(ctx, target.lane, target.clusterID)
	if readError != nil {
		if client.IsNotFound(readError) {
			return
		}
		diagnostics.AddError("Unable to read the upgrade recommendation", readError.Error())
		return
	}
	if recommendation.Channel != "" {
		model.KubernetesUpdateChannel = types.StringValue(recommendation.Channel)
	}
	model.KubernetesRecommendedVersion = recommendedVersionValue(recommendation)
}

// applyUpdateChannelChange stores a changed channel during an Update, with
// the prior values read from the request's state. On a refusal it keeps the
// prior state, so nothing else of the plan is recorded as applied, and
// answers false.
func applyUpdateChannelChange(ctx context.Context, target updateChannelTarget, request resource.UpdateRequest,
	response *resource.UpdateResponse, planned *clusterUpdateChannelModel) bool {
	var prior clusterUpdateChannelModel
	response.Diagnostics.Append(request.State.GetAttribute(ctx, path.Root("kubernetes_update_channel"), &prior.KubernetesUpdateChannel)...)
	response.Diagnostics.Append(request.State.GetAttribute(ctx, path.Root("kubernetes_recommended_version"), &prior.KubernetesRecommendedVersion)...)
	if response.Diagnostics.HasError() {
		return false
	}
	planned.applyOnUpdate(ctx, target, prior, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		response.State.Raw = request.State.Raw.Copy()
		return false
	}
	return true
}
