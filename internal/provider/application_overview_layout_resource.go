// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ resource.Resource                = (*applicationOverviewLayoutResource)(nil)
	_ resource.ResourceWithConfigure   = (*applicationOverviewLayoutResource)(nil)
	_ resource.ResourceWithImportState = (*applicationOverviewLayoutResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*applicationOverviewLayoutResource)(nil)
)

type applicationOverviewLayoutResource struct {
	configuredClient
}

type applicationOverviewLayoutModel struct {
	ID            types.String         `tfsdk:"id"`
	ApplicationID types.String         `tfsdk:"application_id"`
	Content       jsontypes.Normalized `tfsdk:"content"`
	RevisionID    types.String         `tfsdk:"revision_id"`
	Number        types.Int64          `tfsdk:"number"`
}

// NewApplicationOverviewLayoutResource returns the
// ankra_application_overview_layout resource.
func NewApplicationOverviewLayoutResource() resource.Resource {
	return &applicationOverviewLayoutResource{}
}

func (layoutResource *applicationOverviewLayoutResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_application_overview_layout"
}

func (layoutResource *applicationOverviewLayoutResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "The layout of an application's Overview page, for giving several applications the same one. The layout belongs to the " +
			"team: people can also edit it on the page, and every save, there or here, adds a version. A save made on the page shows as a " +
			"change in the next plan, and applying puts the configured layout back as a new version.\n\n" +
			"Creating the resource over a layout the team already saved is refused when it differs from the configuration, so import it first. " +
			"Destroying the resource puts Ankra's own layout back on the page; the saved versions stay and can be put back there.",
		Attributes: map[string]schema.Attribute{
			"id": clusterSettingsIDAttribute("The application id."),
			"application_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the application. Changing it replaces the resource.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"content": schema.StringAttribute{
				MarkdownDescription: "The layout as JSON, `schema_version` 2, at most 64 KiB and 64 cards. Arrange an Overview on the page, import it, " +
					"and take the document from state. Formatting and key order do not count as a change.",
				Required:   true,
				CustomType: jsontypes.NormalizedType{},
			},
			"revision_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the version on the page.",
				Computed:            true,
			},
			"number": schema.Int64Attribute{
				MarkdownDescription: "Number of the version on the page.",
				Computed:            true,
			},
		},
	}
}

// ModifyPlan keeps the state as it is when the configured layout differs from
// it in formatting or key order only: the content type compares that way on a
// refresh, but not on a plan, and an update would save a new version.
func (layoutResource *applicationOverviewLayoutResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.State.Raw.IsNull() || request.Plan.Raw.IsNull() {
		return
	}
	var plan, state applicationOverviewLayoutModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() || plan.Content.IsUnknown() || !plan.ApplicationID.Equal(state.ApplicationID) ||
		!sameJSON([]byte(plan.Content.ValueString()), []byte(state.Content.ValueString())) {
		return
	}
	response.Plan.Raw = request.State.Raw
}

func (layoutResource *applicationOverviewLayoutResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := layoutResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan applicationOverviewLayoutModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	applicationID := plan.ApplicationID.ValueString()
	stored, readError := apiClient.GetApplicationOverviewLayout(ctx, applicationID)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the Overview layout", cloudDNSAccessErrorText(readError))
		return
	}
	if revision := applicationOverviewTeamRevision(stored); revision == nil {
		saved, saveError := apiClient.SaveApplicationOverviewLayout(ctx, applicationID, plan.Content.ValueString(), nil)
		if saveError != nil {
			response.Diagnostics.AddError("Unable to save the Overview layout", cloudDNSAccessErrorText(saveError))
			return
		}
		stored = saved
	} else if !sameJSON([]byte(revision.Content), []byte(plan.Content.ValueString())) {
		refuseCreateOverStoredSettings(&response.Diagnostics, "an Overview layout for application "+applicationID,
			"terraform import <address> "+applicationID, storedSettingChanges{{name: "content", stored: "the team's layout", configured: "the configured layout"}})
		return
	}
	applicationOverviewLayoutApply(&plan, applicationOverviewTeamRevision(stored))
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (layoutResource *applicationOverviewLayoutResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := layoutResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state applicationOverviewLayoutModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetApplicationOverviewLayout(ctx, state.ApplicationID.ValueString())
	if readError != nil {
		if !isFeatureNotEnabled(readError) && removeWhenNotFound(ctx, readError, apiClient, response) {
			return
		}
		response.Diagnostics.AddError("Unable to read the Overview layout", cloudDNSAccessErrorText(readError))
		return
	}
	revision := applicationOverviewTeamRevision(stored)
	if revision == nil {
		response.State.RemoveResource(ctx)
		return
	}
	state.Content = jsontypes.NewNormalizedValue(revision.Content)
	applicationOverviewLayoutApply(&state, revision)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Update saves on top of the version in state, so a version somebody saved
// since the last refresh is refused by the platform and never overwritten.
func (layoutResource *applicationOverviewLayoutResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := layoutResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state applicationOverviewLayoutModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	saved, saveError := apiClient.SaveApplicationOverviewLayout(ctx, plan.ApplicationID.ValueString(), plan.Content.ValueString(), state.RevisionID.ValueStringPointer())
	if saveError != nil {
		detail := cloudDNSAccessErrorText(saveError)
		if clusterSettingsIsConflict(saveError) {
			detail += ". Run plan again to review the change. Nothing was changed."
		}
		response.Diagnostics.AddError("Unable to save the Overview layout", detail)
		return
	}
	applicationOverviewLayoutApply(&plan, applicationOverviewTeamRevision(saved))
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete puts Ankra's own layout back.
func (layoutResource *applicationOverviewLayoutResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := layoutResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state applicationOverviewLayoutModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	resetError := apiClient.UseAnkraOverviewLayout(ctx, state.ApplicationID.ValueString(), state.RevisionID.ValueStringPointer())
	if resetError == nil {
		return
	}
	if !isFeatureNotEnabled(resetError) &&
		(deletedWhenNotFound(ctx, resetError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError()) {
		return
	}
	response.Diagnostics.AddError("Unable to put Ankra's Overview layout back", cloudDNSAccessErrorText(resetError))
}

// ImportState imports by application id.
func (layoutResource *applicationOverviewLayoutResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), request.ID)...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("application_id"), request.ID)...)
}

// applicationOverviewTeamRevision is the version the team put on the page,
// nil while the page shows Ankra's own layout.
func applicationOverviewTeamRevision(layout *client.ApplicationOverviewLayout) *client.ApplicationOverviewLayoutRevision {
	if layout.OnPage != client.OverviewLayoutByTeam {
		return nil
	}
	return layout.Revision
}

func applicationOverviewLayoutApply(model *applicationOverviewLayoutModel, revision *client.ApplicationOverviewLayoutRevision) {
	model.ID = model.ApplicationID
	model.RevisionID, model.Number = types.StringNull(), types.Int64Null()
	if revision != nil {
		model.RevisionID, model.Number = types.StringValue(revision.ID), types.Int64Value(revision.Number)
	}
}
