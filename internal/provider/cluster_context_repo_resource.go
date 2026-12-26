// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ resource.Resource                = (*clusterContextRepoResource)(nil)
	_ resource.ResourceWithConfigure   = (*clusterContextRepoResource)(nil)
	_ resource.ResourceWithImportState = (*clusterContextRepoResource)(nil)
)

var clusterContextRepoNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

type clusterContextRepoResource struct {
	configuredClient
}

type clusterContextRepoModel struct {
	ID         types.String `tfsdk:"id"`
	ClusterID  types.String `tfsdk:"cluster_id"`
	Provider   types.String `tfsdk:"provider_name"`
	Owner      types.String `tfsdk:"owner"`
	Repository types.String `tfsdk:"repository"`
	Branch     types.String `tfsdk:"branch"`
	Note       types.String `tfsdk:"note"`
}

// NewClusterContextRepoResource returns the ankra_cluster_context_repo
// resource.
func NewClusterContextRepoResource() resource.Resource {
	return &clusterContextRepoResource{}
}

func (contextRepo *clusterContextRepoResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_cluster_context_repo"
}

func (contextRepo *clusterContextRepoResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	response.Schema = schema.Schema{
		MarkdownDescription: "A repository Ankra's AI reads for context when it works on a cluster, such as the infrastructure code or the " +
			"application the cluster runs. A cluster has at most 20. `branch` and `note` change in place; another repository replaces the " +
			"resource. Destroying it removes the repository from the cluster's context and does not touch the repository.\n\n" +
			"The platform shows a cluster's context repositories only to an unrestricted personal token: with a service or scoped token the " +
			"values stay as Terraform last wrote them, a refresh says that they could not be checked, and a change made outside Terraform " +
			"goes unnoticed. Import needs an unrestricted personal token.",
		Attributes: map[string]schema.Attribute{
			"id":         clusterSettingsIDAttribute("Identifier of the entry."),
			"cluster_id": clusterSettingsClusterIDAttribute(),
			"provider_name": schema.StringAttribute{
				MarkdownDescription: "Git provider that hosts the repository. Only `github` (default) today. Changing it replaces the resource.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("github"),
				PlanModifiers:       replace,
			},
			"owner": schema.StringAttribute{
				MarkdownDescription: "Owner of the repository: the user or organisation. Changing it replaces the resource.",
				Required:            true,
				PlanModifiers:       replace,
				Validators:          []validator.String{costStringLengthValidator{minimum: 1, maximum: 100}, clusterContextRepoNameValidator{}},
			},
			"repository": schema.StringAttribute{
				MarkdownDescription: "Name of the repository, without the owner. Changing it replaces the resource.",
				Required:            true,
				PlanModifiers:       replace,
				Validators:          []validator.String{costStringLengthValidator{minimum: 1, maximum: 200}, clusterContextRepoNameValidator{}},
			},
			"branch": schema.StringAttribute{
				MarkdownDescription: "Branch to read. Unset reads the repository's default branch.",
				Optional:            true,
				Validators:          []validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 255}},
			},
			"note": schema.StringAttribute{
				MarkdownDescription: "What the repository is for, in up to 500 characters. The AI reads it.",
				Optional:            true,
				Validators:          []validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 500}},
			},
		},
	}
}

func (contextRepo *clusterContextRepoResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := contextRepo.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan clusterContextRepoModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	created, createError := apiClient.CreateClusterContextRepository(ctx, plan.ClusterID.ValueString(), client.ClusterContextRepositoryCreate{
		Provider: plan.Provider.ValueString(), Owner: plan.Owner.ValueString(), Repository: plan.Repository.ValueString(),
		Branch: stringPointer(plan.Branch), Note: stringPointer(plan.Note),
	})
	if createError != nil {
		detail := cloudDNSAccessErrorText(createError)
		if clusterSettingsIsConflict(createError) {
			detail += ". To manage a repository that is already in the cluster's context, import it: terraform import <address> <cluster_id>/<id>"
		}
		response.Diagnostics.AddError("Unable to add the context repository", detail)
		return
	}
	plan.ID = types.StringValue(created.ID)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (contextRepo *clusterContextRepoResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := contextRepo.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterContextRepoModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := state.ClusterID.ValueString()
	listed, listError := apiClient.ListClusterContextRepositories(ctx, clusterID)
	var apiError *client.APIError
	if errors.As(listError, &apiError) && apiError.StatusCode == http.StatusForbidden && !state.Repository.IsNull() {
		response.Diagnostics.AddWarning("Context repository "+state.Owner.ValueString()+"/"+state.Repository.ValueString()+" could not be checked",
			"The platform shows a cluster's context repositories only to an unrestricted personal token, so the resource keeps the values "+
				"Terraform last wrote and a change made outside Terraform is not detected.")
		return
	}
	if clusterSettingsReadNotFound(ctx, listError, apiClient, clusterID, response) {
		return
	}
	if listError != nil {
		response.Diagnostics.AddError("Unable to read the cluster's context repositories", cloudDNSAccessErrorText(listError))
		return
	}
	for _, stored := range listed {
		if stored.ID != state.ID.ValueString() {
			continue
		}
		state.Provider = types.StringValue(stored.Provider)
		state.Owner = types.StringValue(stored.Owner)
		state.Repository = types.StringValue(stored.Repository)
		state.Branch = optionalString(clusterSettingsValueOr(stored.Branch, ""))
		state.Note = optionalString(clusterSettingsValueOr(stored.Note, ""))
		response.Diagnostics.Append(response.State.Set(ctx, &state)...)
		response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
		return
	}
	removeWhenTargetChanged(ctx, apiClient, response)
}

func (contextRepo *clusterContextRepoResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := contextRepo.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan clusterContextRepoModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	if _, updateError := apiClient.UpdateClusterContextRepository(ctx, plan.ClusterID.ValueString(), plan.ID.ValueString(),
		client.ClusterContextRepositoryUpdate{Branch: stringPointer(plan.Branch), Note: stringPointer(plan.Note)}); updateError != nil {
		response.Diagnostics.AddError("Unable to change the context repository", cloudDNSAccessErrorText(updateError))
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete removes the repository from the cluster's context.
func (contextRepo *clusterContextRepoResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := contextRepo.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterContextRepoModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	deleteError := apiClient.DeleteClusterContextRepository(ctx, state.ClusterID.ValueString(), state.ID.ValueString())
	if deleteError == nil || deletedWhenNotFound(ctx, deleteError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.AddError("Unable to remove the context repository", cloudDNSAccessErrorText(deleteError))
}

// ImportState imports by <cluster_id>/<id>.
func (contextRepo *clusterContextRepoResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	clusterSettingsImportComposite(ctx, request, response, "id")
}

// clusterContextRepoNameValidator applies the platform's rule for the owner
// and the name of a repository.
type clusterContextRepoNameValidator struct{}

func (clusterContextRepoNameValidator) Description(_ context.Context) string {
	return "value may hold only letters, digits, dots, underscores and hyphens"
}

func (name clusterContextRepoNameValidator) MarkdownDescription(ctx context.Context) string {
	return name.Description(ctx)
}

func (name clusterContextRepoNameValidator) ValidateString(ctx context.Context, request validator.StringRequest, response *validator.StringResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() || clusterContextRepoNamePattern.MatchString(request.ConfigValue.ValueString()) {
		return
	}
	response.Diagnostics.AddAttributeError(request.Path, "Invalid repository name", name.Description(ctx)+".")
}
