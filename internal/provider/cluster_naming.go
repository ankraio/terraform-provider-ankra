// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

const clusterNameDescription = "Name of the cluster. Changing it renames the cluster in place; the cluster is never replaced for it. " +
	"The platform refuses to rename a cluster that is connected to a Git repository and a cluster on Ankra Cloud: the apply then " +
	"fails and nothing changes."

// clusterNameAttribute is the name of a cluster resource. It carries no
// RequiresReplace: a rename must never destroy a cluster.
func clusterNameAttribute() schema.StringAttribute {
	return schema.StringAttribute{MarkdownDescription: clusterNameDescription, Required: true}
}

// clusterDescriptionAttribute is the description of a cluster resource,
// which changes in place too.
func clusterDescriptionAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "Description of the cluster. Changing it changes the cluster in place, and unsetting it clears the description. " +
			"A change made outside Terraform shows in the next plan, but only while this argument is set. " +
			"Manage it here or with `ankra_cluster_description`, not with both.",
		Optional: true,
	}
}

// refreshedClusterDescription is the description a refresh records. One that
// was never set stays unset, so a description written elsewhere plans no
// change. The platform trims a description, so whitespace around it is no
// drift either.
func refreshedClusterDescription(current types.String, cluster *client.Cluster) types.String {
	stored := clusterSettingsValueOr(cluster.Description, "")
	if current.IsNull() || strings.TrimSpace(current.ValueString()) == strings.TrimSpace(stored) {
		return current
	}
	return optionalString(stored)
}

// renameClusterInPlace renames the cluster when the planned name differs
// from the one in state, and records the new name at once, so a later step
// of the same apply that fails does not lose it. It reports whether the
// update may go on.
func renameClusterInPlace(ctx context.Context, apiClient *client.Client, clusterID string, nameAttribute path.Path,
	request resource.UpdateRequest, response *resource.UpdateResponse) bool {
	var planned, current types.String
	response.Diagnostics.Append(request.Plan.GetAttribute(ctx, nameAttribute, &planned)...)
	response.Diagnostics.Append(request.State.GetAttribute(ctx, nameAttribute, &current)...)
	if response.Diagnostics.HasError() {
		return false
	}
	if planned.Equal(current) || current.IsNull() {
		return true
	}
	renamed, renameError := apiClient.RenameCluster(ctx, clusterID, planned.ValueString())
	if renameError != nil {
		response.Diagnostics.AddAttributeError(nameAttribute, "Unable to rename the cluster",
			"Cluster "+current.ValueString()+" keeps its name, and nothing was replaced: "+cloudDNSAccessErrorText(renameError)+
				". Set the name back to "+current.String()+" to apply other changes.")
		return false
	}
	response.Diagnostics.Append(response.State.SetAttribute(ctx, nameAttribute, renamed)...)
	return !response.Diagnostics.HasError()
}

// applyClusterNaming changes the name and the description of a provisioned
// cluster in place. It reports whether the update may go on.
func applyClusterNaming(ctx context.Context, apiClient *client.Client, clusterID string, request resource.UpdateRequest, response *resource.UpdateResponse) bool {
	if !renameClusterInPlace(ctx, apiClient, clusterID, path.Root("name"), request, response) {
		return false
	}
	var planned, current types.String
	response.Diagnostics.Append(request.Plan.GetAttribute(ctx, path.Root("description"), &planned)...)
	response.Diagnostics.Append(request.State.GetAttribute(ctx, path.Root("description"), &current)...)
	if response.Diagnostics.HasError() {
		return false
	}
	if planned.ValueString() == current.ValueString() {
		return true
	}
	if _, descriptionError := apiClient.SetClusterDescription(ctx, clusterID, planned.ValueString()); descriptionError != nil {
		response.Diagnostics.AddAttributeError(path.Root("description"), "Unable to change the cluster's description", cloudDNSAccessErrorText(descriptionError))
		return false
	}
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("description"), planned)...)
	return !response.Diagnostics.HasError()
}
