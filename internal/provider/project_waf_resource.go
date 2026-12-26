// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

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

var (
	_ resource.Resource                = (*projectWAFResource)(nil)
	_ resource.ResourceWithConfigure   = (*projectWAFResource)(nil)
	_ resource.ResourceWithImportState = (*projectWAFResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*projectWAFResource)(nil)
)

type projectWAFResource struct {
	configuredClient
}

type projectWAFModel struct {
	ID          types.String `tfsdk:"id"`
	ProjectID   types.String `tfsdk:"project_id"`
	Mode        types.String `tfsdk:"mode"`
	Sensitivity types.String `tfsdk:"sensitivity"`
}

// projectWAFErrorText is the platform's detail for a refused project WAF
// request, naming the flag when that is what the 404 means.
func projectWAFErrorText(requestError error) string {
	text := cloudDNSAccessErrorText(requestError)
	if isFeatureNotEnabled(requestError) {
		text += ". The edge WAF is off for this organisation: the platform answers 404 for every edge WAF call while the edge_waf flag is off. " +
			"Nothing was changed, in Ankra or in Terraform's state."
	}
	return text
}

// projectWAFProjectIDAttribute is the project a project WAF resource belongs
// to.
func projectWAFProjectIDAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "Identifier of the project (`ankra_project`). Changing it replaces the resource.",
		Required:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
		Validators:          []validator.String{applicationAlertUUIDValidator{refusal: "project_id must be the id of a project"}},
	}
}

// NewProjectWAFResource returns the ankra_project_waf resource, a project's
// own edge WAF policy.
func NewProjectWAFResource() resource.Resource {
	return &projectWAFResource{}
}

func (projectWAF *projectWAFResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_project_waf"
}

func (projectWAF *projectWAFResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "A project's edge WAF policy, which every hosted zone of the project without a policy of its own " +
			"(`ankra_organisation_dns_zone_waf`) follows. A project without one lets its zones follow the zones above them.\n\n" +
			"Creating the resource adopts a policy the project already has when it matches the configuration, and is refused when it " +
			"differs: import it first. A policy removed outside Terraform plans it again.\n\n" +
			"~> **Destroy can end the protection of the project's zones.** It removes the project's policy, and every zone that followed it then " +
			"follows the zone above it. Where that zone is `off`, inspection stops; where it is `monitor`, a project that blocked no longer does. " +
			"To keep the zones protected, give them or the zone above them a policy first. The plan warns.\n\nThe provider needs no `project_id` for this " +
			"resource. " + organisationWAFFlagNote,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The project id.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project_id":  projectWAFProjectIDAttribute(),
			"mode":        organisationWAFModeAttribute(),
			"sensitivity": organisationWAFSensitivityAttribute(),
		},
	}
}

// ModifyPlan warns when the project is about to lose its policy, because the
// zones above decide from then on.
func (projectWAF *projectWAFResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.State.Raw.IsNull() {
		return
	}
	var state projectWAFModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() || state.Mode.ValueString() == "off" {
		return
	}
	if !request.Plan.Raw.IsNull() {
		var plannedProject types.String
		response.Diagnostics.Append(request.Plan.GetAttribute(ctx, path.Root("project_id"), &plannedProject)...)
		if response.Diagnostics.HasError() || plannedProject.Equal(state.ProjectID) {
			return
		}
	}
	response.Diagnostics.AddWarning("Project "+state.ProjectID.ValueString()+" loses its edge WAF policy",
		"Its zones without a policy of their own now follow this project's "+state.Mode.ValueString()+" policy. After this apply they follow the "+
			"zone above them: inspection stops where that zone is off, and nothing is blocked where it is monitor.")
}

func (projectWAF *projectWAFResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := projectWAF.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan projectWAFModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	projectID := plan.ProjectID.ValueString()
	stored, readError := apiClient.GetProjectWAF(ctx, projectID)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the project's edge WAF policy", projectWAFErrorText(readError))
		return
	}
	hasPolicy := !stored.Inherits && stored.WAF != nil
	var changes storedSettingChanges
	if hasPolicy {
		changes.add("mode", quotedSetting(&stored.WAF.Mode), knownStringSetting(plan.Mode))
		changes.add("sensitivity", quotedSetting(&stored.WAF.Sensitivity), knownStringSetting(plan.Sensitivity))
	}
	if refuseCreateOverStoredSettings(&response.Diagnostics, "an edge WAF policy for project "+projectID, "terraform import <address> "+projectID, changes) {
		return
	}
	if !hasPolicy && !projectWAF.write(ctx, apiClient, plan, &response.Diagnostics) {
		return
	}
	plan.ID = plan.ProjectID
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (projectWAF *projectWAFResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := projectWAF.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan projectWAFModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() || !projectWAF.write(ctx, apiClient, plan, &response.Diagnostics) {
		return
	}
	plan.ID = plan.ProjectID
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

func (projectWAF *projectWAFResource) write(ctx context.Context, apiClient *client.Client, plan projectWAFModel, diagnostics *diag.Diagnostics) bool {
	_, writeError := apiClient.SetProjectWAF(ctx, plan.ProjectID.ValueString(), client.OrganisationDNSZoneWAFPolicy{
		Mode:        plan.Mode.ValueString(),
		Sensitivity: plan.Sensitivity.ValueString(),
	})
	if writeError != nil {
		diagnostics.AddError("Unable to set the project's edge WAF policy", projectWAFErrorText(writeError))
		return false
	}
	return true
}

func (projectWAF *projectWAFResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := projectWAF.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state projectWAFModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetProjectWAF(ctx, state.ProjectID.ValueString())
	if !isFeatureNotEnabled(readError) && removeWhenNotFound(ctx, readError, apiClient, response) {
		return
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the project's edge WAF policy", projectWAFErrorText(readError))
		return
	}
	if stored.Inherits || stored.WAF == nil {
		response.State.RemoveResource(ctx)
		return
	}
	state.ID = state.ProjectID
	state.Mode = types.StringValue(stored.WAF.Mode)
	state.Sensitivity = types.StringValue(stored.WAF.Sensitivity)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Delete removes the project's policy, so its zones inherit again.
func (projectWAF *projectWAFResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := projectWAF.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state projectWAFModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	_, inheritError := apiClient.InheritProjectWAF(ctx, state.ProjectID.ValueString())
	if inheritError == nil || (!isFeatureNotEnabled(inheritError) && deletedWhenNotFound(ctx, inheritError, apiClient, request.Private, &response.Diagnostics)) {
		return
	}
	if !response.Diagnostics.HasError() {
		response.Diagnostics.AddError("Unable to remove the project's edge WAF policy", projectWAFErrorText(inheritError))
	}
}

// ImportState imports by project id.
func (projectWAF *projectWAFResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("project_id"), request, response)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), request.ID)...)
}
