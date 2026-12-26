// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

// clusterGroupSlugPattern is the platform's slug rule.
var clusterGroupSlugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,48}[a-z0-9]$`)

var (
	_ resource.Resource                   = (*clusterGroupResource)(nil)
	_ resource.ResourceWithConfigure      = (*clusterGroupResource)(nil)
	_ resource.ResourceWithImportState    = (*clusterGroupResource)(nil)
	_ resource.ResourceWithValidateConfig = (*clusterGroupResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*clusterGroupResource)(nil)
)

type clusterGroupResource struct {
	configuredClient
}

type clusterGroupModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Slug        types.String `tfsdk:"slug"`
	Description types.String `tfsdk:"description"`
	ClusterIDs  types.Set    `tfsdk:"cluster_ids"`
	Selector    types.Map    `tfsdk:"selector"`
}

// NewClusterGroupResource returns the ankra_cluster_group resource, a set of
// clusters roles can be assigned over.
func NewClusterGroupResource() resource.Resource {
	return &clusterGroupResource{}
}

func (group *clusterGroupResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_cluster_group"
}

func (group *clusterGroupResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "A cluster group: a named set of clusters a role can be assigned over, so everyone holding a role on the group " +
			"reaches the clusters in it. A group either lists its clusters (`cluster_ids`) or selects them (`selector`). Changing which " +
			"clusters are in a group changes who can reach them, at once.\n\n" +
			"`cluster_ids` and `selector` change in place. The platform cannot change `name`, `slug` or `description`, nor turn a group " +
			"with a selector back into a listed one, so those changes replace the group. **Destroying or replacing a group also retires every " +
			"role assignment made over it**, and a replacement does not bring them back; the plan warns when it would. No cluster is touched.\n\n" +
			"Managing groups needs `members.manage` and a token that is not limited to a project. The platform shows the clusters of a group " +
			"only to an unrestricted personal token: with a service or scoped token, `cluster_ids` keeps the value in state, a refresh says " +
			"that it could not be checked, and a change made outside Terraform goes unnoticed.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the group.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Display name of the group. Changing it replaces the group.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 255}},
			},
			"slug": schema.StringAttribute{
				MarkdownDescription: "Slug of the group, unique in the organisation: 3 to 50 lower-case letters, digits and hyphens, starting with a letter. Changing it replaces the group.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{clusterGroupSlugValidator{}},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Free-text description. Changing it replaces the group.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{costStringLengthValidator{minimum: 1, maximum: 1000}},
			},
			"cluster_ids": schema.SetAttribute{
				MarkdownDescription: "Identifiers of the clusters in the group, the whole list. An empty set holds no cluster. Unset leaves the " +
					"clusters to whoever manages them elsewhere. Conflicts with `selector`.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"selector": schema.MapAttribute{
				MarkdownDescription: "Select the clusters that match every pair: `environment` matches the cluster's environment, any other key a " +
					"cluster label. Adding it to a group that lists its clusters drops that list; removing it replaces the group. " +
					"Conflicts with `cluster_ids`.",
				ElementType: types.StringType,
				Optional:    true,
				PlanModifiers: []planmodifier.Map{mapplanmodifier.RequiresReplaceIf(
					func(_ context.Context, request planmodifier.MapRequest, response *mapplanmodifier.RequiresReplaceIfFuncResponse) {
						response.RequiresReplace = !request.StateValue.IsNull() && request.PlanValue.IsNull()
					},
					"Removing the selector replaces the group.",
					"Removing the selector replaces the group.",
				)},
			},
		},
	}
}

func (group *clusterGroupResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var config clusterGroupModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	if !config.ClusterIDs.IsNull() && !config.Selector.IsNull() {
		response.Diagnostics.AddAttributeError(path.Root("selector"), "cluster_ids conflicts with selector",
			"A group either lists its clusters in cluster_ids or selects them with selector.")
	}
	if !config.Selector.IsNull() && !config.Selector.IsUnknown() && len(config.Selector.Elements()) == 0 {
		response.Diagnostics.AddAttributeError(path.Root("selector"), "Empty selector",
			"A selector needs at least one pair, such as environment = \"production\".")
	}
}

// ModifyPlan warns that a planned destroy or replacement also retires the
// role assignments made over the group.
func (group *clusterGroupResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.State.Raw.IsNull() {
		return
	}
	var state clusterGroupModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() || (!request.Plan.Raw.IsNull() && len(response.RequiresReplace) == 0) {
		return
	}
	consequence := "Destroying the group retires every role assignment made over it, so whoever reached its clusters only through the group loses that access."
	if !request.Plan.Raw.IsNull() {
		consequence = "The platform cannot make this change to an existing group, so it is replaced. That retires every role assignment made over " +
			"the group, and the new group starts without them: assign the roles again afterwards."
	}
	response.Diagnostics.AddWarning("Role assignments over cluster group "+state.Slug.ValueString()+" will be retired", consequence)
}

func (group *clusterGroupResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := group.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan clusterGroupModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	selector := applicationStringMap(ctx, plan.Selector, &response.Diagnostics)
	clusterIDs := organisationStringsFromSet(ctx, plan.ClusterIDs, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	body := client.ClusterGroupCreate{
		Name: plan.Name.ValueString(), Slug: plan.Slug.ValueString(), Description: plan.Description.ValueString(),
		MembershipMode: client.ClusterGroupStatic, Selector: selector,
	}
	if len(selector) > 0 {
		body.MembershipMode = client.ClusterGroupDynamic
	}
	created, createError := apiClient.CreateClusterGroup(ctx, body)
	if createError != nil {
		response.Diagnostics.AddError("Unable to create the cluster group", clusterGroupErrorText(createError)+
			clusterGroupConflictHint(createError, body.Slug))
		return
	}
	plan.ID = types.StringValue(created.ID)
	configuredClusterIDs := plan.ClusterIDs
	if len(clusterIDs) > 0 {
		plan.ClusterIDs = organisationSetFromStrings([]string{})
	}
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
	if len(clusterIDs) == 0 || response.Diagnostics.HasError() {
		return
	}
	if membersError := apiClient.SetClusterGroupMembers(ctx, created.ID, clusterIDs); membersError != nil {
		response.Diagnostics.AddError("Unable to add the clusters to the new cluster group",
			clusterGroupErrorText(membersError)+". The group exists and holds no cluster; the next apply replaces it.")
		return
	}
	plan.ClusterIDs = configuredClusterIDs
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

func (group *clusterGroupResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := group.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterGroupModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	groups, listError := apiClient.ListClusterGroups(ctx)
	if listError != nil {
		response.Diagnostics.AddError("Unable to read the cluster groups", clusterGroupErrorText(listError))
		return
	}
	stored := clusterGroupFind(groups, state.ID.ValueString(), state.Slug.ValueString())
	if stored == nil {
		removeWhenTargetChanged(ctx, apiClient, response)
		return
	}
	isImport := state.Name.IsNull()
	state.ID = types.StringValue(stored.ID)
	state.Name = types.StringValue(stored.Name)
	state.Slug = types.StringValue(stored.Slug)
	state.Description = optionalString(stored.Description)
	if stored.MembershipMode == client.ClusterGroupDynamic {
		state.Selector = costStringMap(stored.Selector)
		state.ClusterIDs = types.SetNull(types.StringType)
	} else {
		state.Selector = types.MapNull(types.StringType)
		if isImport || !state.ClusterIDs.IsNull() {
			clusterGroupReadMembers(ctx, apiClient, &state, &response.Diagnostics)
		}
	}
	if response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// clusterGroupReadMembers refreshes cluster_ids. A token the platform does
// not show the members to leaves the value in state, with a warning.
func clusterGroupReadMembers(ctx context.Context, apiClient *client.Client, state *clusterGroupModel, diagnostics *diag.Diagnostics) {
	clusterIDs, membersError := apiClient.GetClusterGroupMembers(ctx, state.ID.ValueString())
	var apiError *client.APIError
	switch {
	case errors.As(membersError, &apiError) && apiError.StatusCode == http.StatusForbidden:
		diagnostics.AddWarning("The clusters of group "+state.Slug.ValueString()+" could not be checked",
			"The platform shows the clusters of a group only to an unrestricted personal token, so cluster_ids keeps the value Terraform "+
				"last wrote and a change made outside Terraform is not detected. An apply still writes the whole list.")
	case membersError != nil:
		diagnostics.AddError("Unable to read the clusters of the cluster group", clusterGroupErrorText(membersError))
	default:
		state.ClusterIDs = organisationSetFromStrings(clusterIDs)
	}
}

func (group *clusterGroupResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := group.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state clusterGroupModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	selector := applicationStringMap(ctx, plan.Selector, &response.Diagnostics)
	clusterIDs := organisationStringsFromSet(ctx, plan.ClusterIDs, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	var updateError error
	switch {
	case !plan.Selector.IsNull() && !plan.Selector.Equal(state.Selector):
		updateError = apiClient.SetClusterGroupSelector(ctx, state.ID.ValueString(), selector)
	case !plan.ClusterIDs.IsNull() && !plan.ClusterIDs.Equal(state.ClusterIDs):
		updateError = apiClient.SetClusterGroupMembers(ctx, state.ID.ValueString(), clusterIDs)
	}
	if updateError != nil {
		response.Diagnostics.AddError("Unable to change the clusters of the cluster group", clusterGroupErrorText(updateError))
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete deletes the group, which retires the role assignments made over it.
func (group *clusterGroupResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := group.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterGroupModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	deleteError := apiClient.DeleteClusterGroup(ctx, state.ID.ValueString())
	if deleteError == nil || deletedWhenNotFound(ctx, deleteError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.AddError("Unable to delete the cluster group", clusterGroupErrorText(deleteError))
}

// ImportState imports by group id or slug.
func (group *clusterGroupResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	attribute := path.Root("slug")
	if securityUUIDPattern.MatchString(request.ID) {
		attribute = path.Root("id")
	}
	response.Diagnostics.Append(response.State.SetAttribute(ctx, attribute, request.ID)...)
}

// clusterGroupFind finds a group by id or, before the id is known (an import
// by slug), by slug.
func clusterGroupFind(groups []client.ClusterGroup, groupID string, slug string) *client.ClusterGroup {
	for index := range groups {
		if (groupID != "" && groups[index].ID == groupID) || (groupID == "" && slug != "" && groups[index].Slug == slug) {
			return &groups[index]
		}
	}
	return nil
}

func clusterGroupErrorText(requestError error) string {
	return cloudDNSAccessErrorText(requestError)
}

func clusterGroupConflictHint(createError error, slug string) string {
	if !clusterSettingsIsConflict(createError) {
		return ""
	}
	return ". To manage that group with Terraform, import it: terraform import <address> " + slug
}

// clusterGroupSlugValidator applies the platform's slug rule.
type clusterGroupSlugValidator struct{}

func (clusterGroupSlugValidator) Description(_ context.Context) string {
	return "value must be 3 to 50 lower-case letters, digits and hyphens, starting with a letter and not ending with a hyphen"
}

func (slug clusterGroupSlugValidator) MarkdownDescription(ctx context.Context) string {
	return slug.Description(ctx)
}

func (slug clusterGroupSlugValidator) ValidateString(ctx context.Context, request validator.StringRequest, response *validator.StringResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() || clusterGroupSlugPattern.MatchString(request.ConfigValue.ValueString()) {
		return
	}
	response.Diagnostics.AddAttributeError(request.Path, "Invalid slug", fmt.Sprintf("%q is not accepted: %s.", request.ConfigValue.ValueString(), slug.Description(ctx)))
}
