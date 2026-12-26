// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"maps"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = (*projectWAFRuleResource)(nil)
	_ resource.ResourceWithConfigure      = (*projectWAFRuleResource)(nil)
	_ resource.ResourceWithImportState    = (*projectWAFRuleResource)(nil)
	_ resource.ResourceWithValidateConfig = (*projectWAFRuleResource)(nil)
)

type projectWAFRuleResource struct {
	configuredClient
}

type projectWAFRuleModel struct {
	ID        types.String `tfsdk:"id"`
	ProjectID types.String `tfsdk:"project_id"`
	organisationWAFRuleSettingsModel
}

// NewProjectWAFRuleResource returns the ankra_project_waf_rule resource, an
// edge WAF rule for every hosted zone of a project.
func NewProjectWAFRuleResource() resource.Resource {
	return &projectWAFRuleResource{}
}

func (ruleResource *projectWAFRuleResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_project_waf_rule"
}

func (ruleResource *projectWAFRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	attributes := organisationWAFRuleSettingsAttributes("Apply the rule to this one hostname of the project's zones, in lower case without a trailing dot. " +
		"Unset applies it to every hostname of the project's zones.")
	maps.Copy(attributes, map[string]schema.Attribute{
		"id": schema.StringAttribute{
			MarkdownDescription: "Identifier of the rule.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"project_id": projectWAFProjectIDAttribute(),
	})
	response.Schema = schema.Schema{
		MarkdownDescription: "An edge WAF rule or exception set at a project, for the hostnames of every hosted zone of the project. " +
			"`block` answers 403 in every mode; `allow` forwards a request without inspection; `skip_rules` leaves OWASP Core Rule Set rules out " +
			"of inspection. A matching `block` wins, then `allow`; the skipped rules of every matching rule combine, those set at a zone " +
			"(`ankra_organisation_dns_zone_waf_rule`) included. A rule matches the requests that meet every condition it sets, so `block` and " +
			"`allow` need `path_prefix`, `methods` or `sources`: a whole project is changed with `ankra_project_waf`.\n\n" +
			"Every attribute but `project_id` changes in place. Destroy deletes the rule. The provider needs no `project_id` for this resource. " +
			organisationWAFFlagNote,
		Attributes: attributes,
	}
}

func (ruleResource *projectWAFRuleResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var config projectWAFRuleModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	organisationWAFValidateRuleSettings(config.organisationWAFRuleSettingsModel, "To change a whole project, use ankra_project_waf.", &response.Diagnostics)
}

func (ruleResource *projectWAFRuleResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := ruleResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan projectWAFRuleModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	body := organisationWAFRuleWriteFromPlan(ctx, &plan.organisationWAFRuleSettingsModel, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	rule, createError := apiClient.CreateProjectWAFRule(ctx, plan.ProjectID.ValueString(), body)
	if createError != nil {
		response.Diagnostics.AddError("Unable to add the project's edge WAF rule", projectWAFErrorText(createError))
		return
	}
	plan.ID = types.StringValue(rule.ID)
	organisationWAFRuleSettingsApply(rule, &plan.organisationWAFRuleSettingsModel)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (ruleResource *projectWAFRuleResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := ruleResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state projectWAFRuleModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	rule, readError := apiClient.GetProjectWAFRule(ctx, state.ProjectID.ValueString(), state.ID.ValueString())
	if !isFeatureNotEnabled(readError) && removeWhenNotFound(ctx, readError, apiClient, response) {
		return
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the project's edge WAF rule", projectWAFErrorText(readError))
		return
	}
	organisationWAFRuleSettingsApply(rule, &state.organisationWAFRuleSettingsModel)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (ruleResource *projectWAFRuleResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := ruleResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan projectWAFRuleModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	body := organisationWAFRuleWriteFromPlan(ctx, &plan.organisationWAFRuleSettingsModel, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	rule, replaceError := apiClient.ReplaceProjectWAFRule(ctx, plan.ProjectID.ValueString(), plan.ID.ValueString(), body)
	if replaceError != nil {
		response.Diagnostics.AddError("Unable to update the project's edge WAF rule", projectWAFErrorText(replaceError))
		return
	}
	organisationWAFRuleSettingsApply(rule, &plan.organisationWAFRuleSettingsModel)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

func (ruleResource *projectWAFRuleResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := ruleResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state projectWAFRuleModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	deleteError := apiClient.DeleteProjectWAFRule(ctx, state.ProjectID.ValueString(), state.ID.ValueString())
	if deleteError == nil || (!isFeatureNotEnabled(deleteError) && deletedWhenNotFound(ctx, deleteError, apiClient, request.Private, &response.Diagnostics)) {
		return
	}
	if !response.Diagnostics.HasError() {
		response.Diagnostics.AddError("Unable to delete the project's edge WAF rule", projectWAFErrorText(deleteError))
	}
}

// ImportState imports by `<project_id>/<rule_id>`.
func (ruleResource *projectWAFRuleResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	parts, splitError := organisationSplitImportID(request.ID, 2, "<project_id>/<rule_id>")
	if splitError != nil {
		response.Diagnostics.AddError("Invalid import id", splitError.Error())
		return
	}
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("project_id"), parts[0])...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}
