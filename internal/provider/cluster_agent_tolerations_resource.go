// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

const (
	clusterAgentTolerationEqual   = "Equal"
	clusterAgentTolerationExists  = "Exists"
	clusterAgentTolerationMaximum = 8
)

var (
	_ resource.Resource                   = (*clusterAgentTolerationsResource)(nil)
	_ resource.ResourceWithConfigure      = (*clusterAgentTolerationsResource)(nil)
	_ resource.ResourceWithImportState    = (*clusterAgentTolerationsResource)(nil)
	_ resource.ResourceWithValidateConfig = (*clusterAgentTolerationsResource)(nil)
)

type clusterAgentTolerationsResource struct {
	configuredClient
}

type clusterAgentTolerationModel struct {
	Key      types.String `tfsdk:"key"`
	Operator types.String `tfsdk:"operator"`
	Value    types.String `tfsdk:"value"`
	Effect   types.String `tfsdk:"effect"`
}

type clusterAgentTolerationsModel struct {
	ID          types.String `tfsdk:"id"`
	ClusterID   types.String `tfsdk:"cluster_id"`
	Tolerations types.Set    `tfsdk:"tolerations"`
	ApplyState  types.String `tfsdk:"apply_state"`
}

// NewClusterAgentTolerationsResource returns the
// ankra_cluster_agent_tolerations resource, the counterpart of
// `ankra cluster agent tolerations set`.
func NewClusterAgentTolerationsResource() resource.Resource {
	return &clusterAgentTolerationsResource{}
}

func (tolerationsResource *clusterAgentTolerationsResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_cluster_agent_tolerations"
}

func (tolerationsResource *clusterAgentTolerationsResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "The taints the cluster's Ankra agent tolerates, on top of the ones its chart sets, so the agent can run on tainted " +
			"nodes. The counterpart of `ankra cluster agent tolerations set`. The resource owns the whole list. **Every change restarts the " +
			"agent.**\n\n" +
			"Creating the resource over a list that differs from the configuration is refused, so import it first. Destroying the resource " +
			"clears the list, which restarts the agent; make sure the agent still has a node it can run on.",
		Attributes: map[string]schema.Attribute{
			"id":         clusterSettingsIDAttribute("The cluster id."),
			"cluster_id": clusterSettingsClusterIDAttribute(),
			"tolerations": schema.SetNestedAttribute{
				MarkdownDescription: "The tolerations, 1 to 8. Taints that Kubernetes, the cloud provider and Ankra set themselves are refused.",
				Required:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"key": schema.StringAttribute{
							MarkdownDescription: "Key of the taint.",
							Required:            true,
							Validators:          []validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 317}},
						},
						"operator": schema.StringAttribute{
							MarkdownDescription: "`Equal` (default) tolerates the taint with the given `value`; `Exists` tolerates it with any value.",
							Optional:            true,
							Computed:            true,
							Default:             stringdefault.StaticString(clusterAgentTolerationEqual),
							Validators:          []validator.String{clusterSettingsOneOf(clusterAgentTolerationEqual, clusterAgentTolerationExists)},
						},
						"value": schema.StringAttribute{
							MarkdownDescription: "Value of the taint. Only with `operator = \"Equal\"`; leave it unset for a taint without a value.",
							Optional:            true,
							Validators:          []validator.String{costStringLengthValidator{minimum: 1, maximum: 63}},
						},
						"effect": schema.StringAttribute{
							MarkdownDescription: "Effect of the taint: `NoSchedule`, `PreferNoSchedule` or `NoExecute`.",
							Required:            true,
							Validators:          []validator.String{clusterSettingsOneOf("NoSchedule", "PreferNoSchedule", "NoExecute")},
						},
					},
				},
			},
			"apply_state": schema.StringAttribute{
				MarkdownDescription: "How the last write reached the agent: `applied`, `pending_upgrade` (the agent takes it with its next upgrade), `agent_offline` or `not_set`.",
				Computed:            true,
			},
		},
	}
}

// ValidateConfig checks the size of the list and that Exists names no value.
func (tolerationsResource *clusterAgentTolerationsResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var configured types.Set
	response.Diagnostics.Append(request.Config.GetAttribute(ctx, path.Root("tolerations"), &configured)...)
	if response.Diagnostics.HasError() || configured.IsNull() || configured.IsUnknown() {
		return
	}
	if count := len(configured.Elements()); count == 0 || count > clusterAgentTolerationMaximum {
		response.Diagnostics.AddAttributeError(path.Root("tolerations"), "Invalid number of tolerations",
			fmt.Sprintf("Set 1 to %d tolerations. To clear the list, remove the resource.", clusterAgentTolerationMaximum))
	}
	var tolerations []clusterAgentTolerationModel
	if configured.ElementsAs(ctx, &tolerations, false).HasError() {
		return
	}
	for _, toleration := range tolerations {
		if toleration.Operator.ValueString() == clusterAgentTolerationExists && !toleration.Value.IsNull() {
			response.Diagnostics.AddAttributeError(path.Root("tolerations"), "Exists takes no value",
				fmt.Sprintf("The toleration of %q has operator Exists, which tolerates every value: remove its value.", toleration.Key.ValueString()))
		}
	}
}

func (tolerationsResource *clusterAgentTolerationsResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := tolerationsResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan clusterAgentTolerationsModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	configured := clusterAgentTolerationsFromSet(ctx, plan.Tolerations, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := plan.ClusterID.ValueString()
	stored, readError := apiClient.GetClusterAgentTolerations(ctx, clusterID)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the agent's tolerations", cloudDNSAccessErrorText(readError))
		return
	}
	if len(stored.Tolerations) > 0 {
		var changes storedSettingChanges
		changes.add("tolerations", clusterAgentTolerationsText(stored.Tolerations), clusterAgentTolerationsText(configured))
		if refuseCreateOverStoredSettings(&response.Diagnostics, "agent tolerations for cluster "+clusterID, "terraform import <address> "+clusterID, changes) {
			return
		}
	} else if stored = tolerationsResource.write(ctx, apiClient, clusterID, configured, &response.Diagnostics); stored == nil {
		return
	}
	plan.ID = plan.ClusterID
	plan.ApplyState = types.StringValue(stored.ApplyState)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (tolerationsResource *clusterAgentTolerationsResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := tolerationsResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state clusterAgentTolerationsModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	configured := clusterAgentTolerationsFromSet(ctx, plan.Tolerations, &response.Diagnostics)
	inState := clusterAgentTolerationsFromSet(ctx, state.Tolerations, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := plan.ClusterID.ValueString()
	stored, readError := apiClient.GetClusterAgentTolerations(ctx, clusterID)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the agent's tolerations", cloudDNSAccessErrorText(readError))
		return
	}
	var changes storedSettingChanges
	changes.add("tolerations", clusterAgentTolerationsText(stored.Tolerations), clusterAgentTolerationsText(inState))
	if refuseUpdateOverChangedSettings(&response.Diagnostics, "the agent tolerations of cluster "+clusterID, changes) {
		return
	}
	if clusterAgentTolerationsText(stored.Tolerations) != clusterAgentTolerationsText(configured) {
		if stored = tolerationsResource.write(ctx, apiClient, clusterID, configured, &response.Diagnostics); stored == nil {
			return
		}
	}
	plan.ID = plan.ClusterID
	plan.ApplyState = types.StringValue(stored.ApplyState)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

func (tolerationsResource *clusterAgentTolerationsResource) write(ctx context.Context, apiClient *client.Client, clusterID string,
	configured []client.ClusterAgentToleration, diagnostics *diag.Diagnostics) *client.ClusterAgentTolerations {
	stored, writeError := apiClient.SetClusterAgentTolerations(ctx, clusterID, configured)
	if writeError != nil {
		diagnostics.AddError("Unable to set the agent's tolerations", cloudDNSAccessErrorText(writeError))
		return nil
	}
	return stored
}

func (tolerationsResource *clusterAgentTolerationsResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := tolerationsResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterAgentTolerationsModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetClusterAgentTolerations(ctx, state.ClusterID.ValueString())
	if clusterSettingsReadNotFound(ctx, readError, apiClient, state.ClusterID.ValueString(), response) {
		return
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the agent's tolerations", cloudDNSAccessErrorText(readError))
		return
	}
	if len(stored.Tolerations) == 0 {
		response.State.RemoveResource(ctx)
		return
	}
	tolerations := make([]clusterAgentTolerationModel, len(stored.Tolerations))
	for index, toleration := range stored.Tolerations {
		tolerations[index] = clusterAgentTolerationModel{
			Key: types.StringValue(toleration.Key), Operator: types.StringValue(toleration.Operator),
			Value: optionalString(clusterSettingsValueOr(toleration.Value, "")), Effect: types.StringValue(toleration.Effect),
		}
	}
	state.ID = state.ClusterID
	state.ApplyState = types.StringValue(stored.ApplyState)
	response.Diagnostics.Append(response.State.Set(ctx, &clusterAgentTolerationsModel{
		ID: state.ID, ClusterID: state.ClusterID, ApplyState: state.ApplyState, Tolerations: state.Tolerations,
	})...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("tolerations"), tolerations)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Delete clears the list.
func (tolerationsResource *clusterAgentTolerationsResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := tolerationsResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterAgentTolerationsModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	_, clearError := apiClient.SetClusterAgentTolerations(ctx, state.ClusterID.ValueString(), nil)
	if deleteError := clusterSettingsDeleteError(clearError, state.ClusterID.ValueString()); deleteError != nil {
		response.Diagnostics.AddError("Unable to clear the agent's tolerations", deleteError.Error())
	}
}

// ImportState imports by cluster id.
func (tolerationsResource *clusterAgentTolerationsResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	clusterSettingsImportClusterID(ctx, request, response)
}

func clusterAgentTolerationsFromSet(ctx context.Context, configured types.Set, diagnostics *diag.Diagnostics) []client.ClusterAgentToleration {
	var models []clusterAgentTolerationModel
	diagnostics.Append(configured.ElementsAs(ctx, &models, false)...)
	tolerations := make([]client.ClusterAgentToleration, len(models))
	for index, model := range models {
		tolerations[index] = client.ClusterAgentToleration{
			Key: model.Key.ValueString(), Operator: model.Operator.ValueString(), Value: stringPointer(model.Value), Effect: model.Effect.ValueString(),
		}
	}
	return tolerations
}

// clusterAgentTolerationsText is the list in the CLI's spelling, sorted, so
// two lists compare as sets.
func clusterAgentTolerationsText(tolerations []client.ClusterAgentToleration) string {
	if len(tolerations) == 0 {
		return storedSettingNotSet
	}
	lines := make([]string, len(tolerations))
	for index, toleration := range tolerations {
		lines[index] = toleration.Key + ":" + toleration.Effect
		if toleration.Operator != clusterAgentTolerationExists {
			lines[index] = toleration.Key + "=" + clusterSettingsValueOr(toleration.Value, "") + ":" + toleration.Effect
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, ", ")
}
