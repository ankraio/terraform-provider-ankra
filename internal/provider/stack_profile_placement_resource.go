// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"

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

// stackProfilePlacementOffDetail is the detail of the 404 the placement
// routes answer while the feature is off for the organisation.
const stackProfilePlacementOffDetail = "Stack profile placement is not enabled for this organisation."

const stackProfilePlacementMaximumLabels = 16

// stackProfilePlacementEnvironmentKey selects on the cluster's environment.
// No cluster label carries it, so a placement cannot spread across it.
const stackProfilePlacementEnvironmentKey = "environment"

// The platform's own rules for a stack name, a cluster label's key and its
// value, each with its limit of 63 characters.
var (
	stackProfilePlacementStackNamePattern  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	stackProfilePlacementLabelKeyPattern   = regexp.MustCompile(`^[a-z0-9]([a-z0-9._/-]{0,61}[a-z0-9])?$`)
	stackProfilePlacementLabelValuePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,61}[A-Za-z0-9])?$`)
)

var (
	_ resource.Resource                   = (*stackProfilePlacementResource)(nil)
	_ resource.ResourceWithConfigure      = (*stackProfilePlacementResource)(nil)
	_ resource.ResourceWithImportState    = (*stackProfilePlacementResource)(nil)
	_ resource.ResourceWithValidateConfig = (*stackProfilePlacementResource)(nil)
)

type stackProfilePlacementResource struct {
	configuredClient
}

type stackProfilePlacementModel struct {
	ID              types.String `tfsdk:"id"`
	ProfileID       types.String `tfsdk:"profile_id"`
	Selector        types.Map    `tfsdk:"selector"`
	MaximumClusters types.Int64  `tfsdk:"max_clusters"`
	SpreadBy        types.String `tfsdk:"spread_by"`
	Version         types.Int64  `tfsdk:"version"`
	StackName       types.String `tfsdk:"stack_name"`
	Parameters      types.Map    `tfsdk:"parameters"`
}

// NewStackProfilePlacementResource returns the ankra_stack_profile_placement
// resource, the counterpart of `ankra stack-profiles placement set`.
func NewStackProfilePlacementResource() resource.Resource {
	return &stackProfilePlacementResource{}
}

func (placement *stackProfilePlacementResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_stack_profile_placement"
}

func (placement *stackProfilePlacementResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "Which clusters a stack profile belongs on: every cluster whose labels match a selector, with an optional cap and an " +
			"optional label to spread across. A profile has one placement in an organisation. **Setting the placement deploys nothing**: " +
			"`ankra stack-profiles placement plan` shows, cluster by cluster, what keeping the profile applied would do.\n\n" +
			"Creating the resource over a placement that differs from the configuration is refused, so import it first. Destroying it removes " +
			"the rule; stacks already deployed from the profile stay where they are.\n\n" +
			"It needs `profiles.write`, and `clusters.write` for the whole organisation. Placement is switched on per organisation. While it is " +
			"off for yours, the platform refuses this resource and Terraform says so.",
		Attributes: map[string]schema.Attribute{
			"id": clusterSettingsIDAttribute("The profile id."),
			"profile_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the stack profile. Changing it replaces the resource.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"selector": schema.MapAttribute{
				MarkdownDescription: "Labels a cluster must all carry, 1 to 16. `environment` matches the cluster's environment, any other key a cluster label. " +
					"A key is 1 to 63 lower-case letters, digits, `.`, `_`, `-` or `/`, and a value 1 to 63 letters, digits, `.`, `_` or `-`; " +
					"both start and end with a letter or digit.",
				Required:    true,
				ElementType: types.StringType,
			},
			"max_clusters": schema.Int64Attribute{
				MarkdownDescription: "At most this many clusters carry the profile, 1 to 10000. Unset is no limit. Lowering it takes the profile off no cluster.",
				Optional:            true,
				Validators:          []validator.Int64{alertDNSRangeValidator{minimum: 1, maximum: 10000}},
			},
			"spread_by": schema.StringAttribute{
				MarkdownDescription: "A cluster label: new clusters are picked across its values in turn, so a cap fills every zone or team before doubling up on one. " +
					"It follows the rule of a `selector` key and cannot be `environment`.",
				Optional:   true,
				Validators: []validator.String{deployPatternValidator{subject: "spread_by", pattern: stackProfilePlacementLabelKeyPattern}},
			},
			"version": schema.Int64Attribute{
				MarkdownDescription: "Hold the clusters on this version of the profile. Unset follows the profile's current version. A deprecated version is refused.",
				Optional:            true,
				Validators:          []validator.Int64{alertDNSRangeValidator{minimum: 1, maximum: 2147483647}},
			},
			"stack_name": schema.StringAttribute{
				MarkdownDescription: "Name of the stack on each cluster, 1 to 63 lower-case letters, digits and hyphens, starting and ending with a letter or digit. Unset uses the profile's own name.",
				Optional:            true,
				Validators:          []validator.String{deployPatternValidator{subject: "stack_name", pattern: stackProfilePlacementStackNamePattern}},
			},
			"parameters": schema.MapAttribute{
				MarkdownDescription: "Values of the profile's parameters, by name. They are stored in plain text. A secret parameter takes only a " +
					"reference to a secret slot (`${SECRET_SLOT:<id>}`, see `ankra_secret_slot`), never the secret itself.",
				Optional:    true,
				ElementType: types.StringType,
			},
		},
	}
}

func (placement *stackProfilePlacementResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var selector types.Map
	var spreadBy types.String
	response.Diagnostics.Append(request.Config.GetAttribute(ctx, path.Root("selector"), &selector)...)
	response.Diagnostics.Append(request.Config.GetAttribute(ctx, path.Root("spread_by"), &spreadBy)...)
	if spreadBy.ValueString() == stackProfilePlacementEnvironmentKey {
		response.Diagnostics.AddAttributeError(path.Root("spread_by"), "Invalid spread_by",
			"spread_by must be a cluster label, and environment is not one: it is set on the cluster itself.")
	}
	if response.Diagnostics.HasError() || selector.IsNull() || selector.IsUnknown() {
		return
	}
	if count := len(selector.Elements()); count == 0 || count > stackProfilePlacementMaximumLabels {
		response.Diagnostics.AddAttributeError(path.Root("selector"), "Invalid selector",
			fmt.Sprintf("A selector takes 1 to %d labels. An empty one would match no cluster.", stackProfilePlacementMaximumLabels))
	}
	for key, element := range selector.Elements() {
		if !stackProfilePlacementLabelKeyPattern.MatchString(key) {
			response.Diagnostics.AddAttributeError(path.Root("selector").AtMapKey(key), "Invalid selector label",
				fmt.Sprintf("Label key %q is not valid: use 1 to 63 lower-case letters, digits, '.', '_', '-' or '/', starting and ending with a letter or digit.", key))
		}
		value, isString := element.(types.String)
		if isString && !value.IsUnknown() && !stackProfilePlacementLabelValuePattern.MatchString(value.ValueString()) {
			response.Diagnostics.AddAttributeError(path.Root("selector").AtMapKey(key), "Invalid selector label",
				fmt.Sprintf("Label value %q for %q is not valid: use 1 to 63 letters, digits, '.', '_' or '-', starting and ending with a letter or digit.", value.ValueString(), key))
		}
	}
}

func (placement *stackProfilePlacementResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := placement.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan stackProfilePlacementModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	configured := stackProfilePlacementFromModel(ctx, plan, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	profileID := plan.ProfileID.ValueString()
	stored, readError := apiClient.GetStackProfilePlacement(ctx, profileID)
	if readError != nil && (!client.IsNotFound(readError) || stackProfilePlacementIsOff(readError)) {
		response.Diagnostics.AddError("Unable to read the stack profile's placement", stackProfilePlacementErrorText(readError))
		return
	}
	if readError == nil {
		if refuseCreateOverStoredSettings(&response.Diagnostics, "a placement of stack profile "+profileID,
			"terraform import <address> "+profileID, stackProfilePlacementChanges(*stored, configured)) {
			return
		}
	} else if !placement.write(ctx, apiClient, profileID, configured, &response.Diagnostics) {
		return
	}
	plan.ID = plan.ProfileID
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (placement *stackProfilePlacementResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := placement.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state stackProfilePlacementModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	configured := stackProfilePlacementFromModel(ctx, plan, &response.Diagnostics)
	inState := stackProfilePlacementFromModel(ctx, state, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	profileID := plan.ProfileID.ValueString()
	stored, readError := apiClient.GetStackProfilePlacement(ctx, profileID)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the stack profile's placement", stackProfilePlacementErrorText(readError))
		return
	}
	if refuseUpdateOverChangedSettings(&response.Diagnostics, "the placement of stack profile "+profileID, stackProfilePlacementChanges(*stored, inState)) ||
		!placement.write(ctx, apiClient, profileID, configured, &response.Diagnostics) {
		return
	}
	plan.ID = plan.ProfileID
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

func (placement *stackProfilePlacementResource) write(ctx context.Context, apiClient *client.Client, profileID string,
	configured client.StackProfilePlacement, diagnostics *diag.Diagnostics) bool {
	if _, writeError := apiClient.SetStackProfilePlacement(ctx, profileID, configured); writeError != nil {
		diagnostics.AddError("Unable to set the stack profile's placement", stackProfilePlacementErrorText(writeError))
		return false
	}
	return true
}

func (placement *stackProfilePlacementResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := placement.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state stackProfilePlacementModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetStackProfilePlacement(ctx, state.ProfileID.ValueString())
	if readError != nil {
		if !stackProfilePlacementIsOff(readError) && removeWhenNotFound(ctx, readError, apiClient, response) {
			return
		}
		response.Diagnostics.AddError("Unable to read the stack profile's placement", stackProfilePlacementErrorText(readError))
		return
	}
	parameters := map[string]string{}
	for _, binding := range stored.Parameters {
		parameters[binding.Name] = binding.Value
	}
	hasEmptyParameters := !state.Parameters.IsNull() && len(parameters) == 0 && len(state.Parameters.Elements()) == 0
	state.ID = state.ProfileID
	state.Selector = applicationMapValue(stored.Selector)
	state.MaximumClusters = types.Int64PointerValue(stored.MaximumClusters)
	state.SpreadBy = optionalString(clusterSettingsValueOr(stored.SpreadBy, ""))
	state.Version = types.Int64PointerValue(stored.Version)
	state.StackName = optionalString(clusterSettingsValueOr(stored.StackName, ""))
	if !hasEmptyParameters {
		state.Parameters = applicationMapValue(parameters)
	}
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Delete removes the rule. Stacks deployed from the profile stay.
func (placement *stackProfilePlacementResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := placement.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state stackProfilePlacementModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	deleteError := apiClient.DeleteStackProfilePlacement(ctx, state.ProfileID.ValueString())
	if deleteError == nil {
		return
	}
	if !stackProfilePlacementIsOff(deleteError) &&
		(deletedWhenNotFound(ctx, deleteError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError()) {
		return
	}
	response.Diagnostics.AddError("Unable to remove the stack profile's placement", stackProfilePlacementErrorText(deleteError))
}

// ImportState imports by profile id.
func (placement *stackProfilePlacementResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), request.ID)...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("profile_id"), request.ID)...)
}

func stackProfilePlacementFromModel(ctx context.Context, model stackProfilePlacementModel, diagnostics *diag.Diagnostics) client.StackProfilePlacement {
	parameters := applicationStringMap(ctx, model.Parameters, diagnostics)
	bindings := make([]client.StackProfileParameterBinding, 0, len(parameters))
	for _, name := range slices.Sorted(maps.Keys(parameters)) {
		bindings = append(bindings, client.StackProfileParameterBinding{Name: name, Value: parameters[name], Explicit: parameters[name] == ""})
	}
	return client.StackProfilePlacement{
		Selector: applicationStringMap(ctx, model.Selector, diagnostics), MaximumClusters: int64Pointer(model.MaximumClusters),
		SpreadBy: stringPointer(model.SpreadBy), Version: int64Pointer(model.Version), StackName: stringPointer(model.StackName), Parameters: bindings,
	}
}

func stackProfilePlacementChanges(stored, configured client.StackProfilePlacement) storedSettingChanges {
	number := func(value *int64) string {
		if value == nil {
			return storedSettingNotSet
		}
		return strconv.FormatInt(*value, 10)
	}
	text := func(value *string) string {
		if value == nil || *value == "" {
			return storedSettingNotSet
		}
		return strconv.Quote(*value)
	}
	selector := func(labels map[string]string) string {
		encoded, _ := json.Marshal(labels)
		return string(encoded)
	}
	parameters := func(bindings []client.StackProfileParameterBinding) map[string]string {
		values := map[string]string{}
		for _, binding := range bindings {
			values[binding.Name] = binding.Value
		}
		return values
	}
	var changes storedSettingChanges
	changes.add("selector", selector(stored.Selector), selector(configured.Selector))
	changes.add("max_clusters", number(stored.MaximumClusters), number(configured.MaximumClusters))
	changes.add("spread_by", text(stored.SpreadBy), text(configured.SpreadBy))
	changes.add("version", number(stored.Version), number(configured.Version))
	changes.add("stack_name", text(stored.StackName), text(configured.StackName))
	storedParameters, configuredParameters := parameters(stored.Parameters), parameters(configured.Parameters)
	if !maps.Equal(storedParameters, configuredParameters) {
		changes.add("parameters", fmt.Sprintf("%d stored", len(storedParameters)), fmt.Sprintf("%d others", len(configuredParameters)))
	}
	return changes
}

// stackProfilePlacementIsOff reports whether requestError says that placement
// is off for the organisation, which says nothing about the placement.
func stackProfilePlacementIsOff(requestError error) bool {
	detail, isNotFound := clusterSettingsNotFoundDetail(requestError)
	return isNotFound && (detail == stackProfilePlacementOffDetail || detail == "Not Found")
}

func stackProfilePlacementErrorText(requestError error) string {
	if stackProfilePlacementIsOff(requestError) {
		return "Stack profile placement is not switched on for this organisation, or the platform does not serve it yet. Nothing was changed."
	}
	return cloudDNSAccessErrorText(requestError)
}
