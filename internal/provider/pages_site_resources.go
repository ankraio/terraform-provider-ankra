// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ resource.Resource                = (*pagesSiteNetworksResource)(nil)
	_ resource.ResourceWithConfigure   = (*pagesSiteNetworksResource)(nil)
	_ resource.ResourceWithImportState = (*pagesSiteNetworksResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*pagesSiteNetworksResource)(nil)
	_ resource.Resource                = (*pagesSiteHeadersResource)(nil)
	_ resource.ResourceWithConfigure   = (*pagesSiteHeadersResource)(nil)
	_ resource.ResourceWithImportState = (*pagesSiteHeadersResource)(nil)
)

// pagesDefaultHeaders are the settings a new site has.
var pagesDefaultHeaders = client.PagesSiteHeaders{IsIndexingAllowed: true, IsFramingAllowed: false}

type pagesSiteNetworksResource struct {
	configuredClient
}

type pagesSiteNetworksModel struct {
	ID              types.String `tfsdk:"id"`
	SiteName        types.String `tfsdk:"site_name"`
	AllowedNetworks types.Set    `tfsdk:"allowed_networks"`
}

// NewPagesSiteNetworksResource returns the ankra_pages_site_networks
// resource, the counterpart of `ankra pages networks`.
func NewPagesSiteNetworksResource() resource.Resource {
	return &pagesSiteNetworksResource{}
}

func (networksResource *pagesSiteNetworksResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_pages_site_networks"
}

func (networksResource *pagesSiteNetworksResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "The networks one Ankra Pages site opens from. They say where from, never who, and only narrow: a visitor must also be in " +
			"the networks the organisation's rules name (`ankra_pages_rules`).\n\n" +
			"**Destroying the resource clears the list**, so the site then opens from anywhere the organisation's rules allow. Changing `site_name` does " +
			"the same to the site it leaves. The plan warns about both. Creating it over a " +
			"different stored list is refused, so import it first.\n\n" +
			"It needs `applications.deploy`, and site sharing switched on for the organisation. Removing a list works either way.",
		Attributes: map[string]schema.Attribute{
			"id":        clusterSettingsIDAttribute("The site name."),
			"site_name": pagesSiteNameAttribute(),
			"allowed_networks": schema.SetAttribute{
				MarkdownDescription: "Networks in CIDR form, such as `203.0.113.0/24`; one address is a `/32` or `/128`. The platform refuses IPv6 networks " +
					"alone, and a list that shares no address with the organisation's networks, since nobody could open the site.",
				Required:    true,
				ElementType: types.StringType,
				Validators:  []validator.Set{pagesNetworksValidator{isEmptyRefused: true}},
			},
		},
	}
}

// ModifyPlan warns when a site is about to lose its networks.
func (networksResource *pagesSiteNetworksResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.State.Raw.IsNull() {
		return
	}
	var siteName, plannedSiteName types.String
	response.Diagnostics.Append(request.State.GetAttribute(ctx, path.Root("site_name"), &siteName)...)
	if !request.Plan.Raw.IsNull() {
		response.Diagnostics.Append(request.Plan.GetAttribute(ctx, path.Root("site_name"), &plannedSiteName)...)
	}
	if response.Diagnostics.HasError() || plannedSiteName.Equal(siteName) {
		return
	}
	response.Diagnostics.AddWarning("Site "+siteName.ValueString()+" opens from more networks after this apply",
		"Its list of networks is cleared, so it opens from anywhere the organisation's rules allow. Who may open it does not change.")
}

func (networksResource *pagesSiteNetworksResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := networksResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan pagesSiteNetworksModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	configured := organisationStringsFromSet(ctx, plan.AllowedNetworks, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	siteName := plan.SiteName.ValueString()
	site, readError := apiClient.GetPagesSite(ctx, siteName)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the Pages site", pagesErrorText(readError))
		return
	}
	stored := pagesNetworks(site.Access.AllowedNetworks)
	if len(stored) > 0 {
		var changes storedSettingChanges
		changes.add("allowed_networks", listSetting(stored), listSetting(configured))
		if refuseCreateOverStoredSettings(&response.Diagnostics, "networks for site "+siteName, "terraform import <address> "+siteName, changes) {
			return
		}
	} else if setError := apiClient.SetPagesSiteNetworks(ctx, siteName, configured); setError != nil {
		response.Diagnostics.AddError("Unable to set the site's networks", pagesErrorText(setError))
		return
	}
	plan.ID = plan.SiteName
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (networksResource *pagesSiteNetworksResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := networksResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pagesSiteNetworksModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	site, readError := apiClient.GetPagesSite(ctx, state.SiteName.ValueString())
	if readError != nil {
		if !pagesReadGone(ctx, readError, apiClient, response) {
			response.Diagnostics.AddError("Unable to read the Pages site", pagesErrorText(readError))
		}
		return
	}
	if len(site.Access.AllowedNetworks) == 0 {
		response.State.RemoveResource(ctx)
		return
	}
	state.ID = state.SiteName
	state.AllowedNetworks = organisationSetFromStrings(pagesNetworks(site.Access.AllowedNetworks))
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (networksResource *pagesSiteNetworksResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := networksResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state pagesSiteNetworksModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	configured := organisationStringsFromSet(ctx, plan.AllowedNetworks, &response.Diagnostics)
	inState := organisationStringsFromSet(ctx, state.AllowedNetworks, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	siteName := plan.SiteName.ValueString()
	site, readError := apiClient.GetPagesSite(ctx, siteName)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the Pages site", pagesErrorText(readError))
		return
	}
	var changes storedSettingChanges
	changes.add("allowed_networks", listSetting(pagesNetworks(site.Access.AllowedNetworks)), listSetting(inState))
	if refuseUpdateOverChangedSettings(&response.Diagnostics, "the networks of site "+siteName, changes) {
		return
	}
	if setError := apiClient.SetPagesSiteNetworks(ctx, siteName, configured); setError != nil {
		response.Diagnostics.AddError("Unable to set the site's networks", pagesErrorText(setError))
		return
	}
	plan.ID = plan.SiteName
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete clears the list: the site opens from anywhere the organisation's
// rules allow.
func (networksResource *pagesSiteNetworksResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := networksResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pagesSiteNetworksModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	pagesDeleteFailed(ctx, "Unable to clear the site's networks", apiClient.SetPagesSiteNetworks(ctx, state.SiteName.ValueString(), nil),
		apiClient, request.Private, &response.Diagnostics)
}

// ImportState imports by site name.
func (networksResource *pagesSiteNetworksResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	pagesImportSite(ctx, request, response)
}

type pagesSiteHeadersResource struct {
	configuredClient
}

type pagesSiteHeadersModel struct {
	ID                types.String `tfsdk:"id"`
	SiteName          types.String `tfsdk:"site_name"`
	IsIndexingAllowed types.Bool   `tfsdk:"is_indexing_allowed"`
	IsFramingAllowed  types.Bool   `tfsdk:"is_framing_allowed"`
}

// NewPagesSiteHeadersResource returns the ankra_pages_site_headers resource,
// the counterpart of `ankra pages headers`.
func NewPagesSiteHeadersResource() resource.Resource {
	return &pagesSiteHeadersResource{}
}

func (headersResource *pagesSiteHeadersResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_pages_site_headers"
}

func (headersResource *pagesSiteHeadersResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "What browsers and search engines are told of one Ankra Pages site. Neither setting says who may open it. A `_headers` file " +
			"in the published files can set the same headers on the paths it names: for search engines the stricter of the two holds, for " +
			"framing the file does.\n\n" +
			"Destroying the resource puts both settings back to what a new site has: search engines may list it, and other sites may not show it in " +
			"a frame. Creating it over other stored settings is refused, so import it first.\n\n" +
			"It needs `applications.deploy`.",
		Attributes: map[string]schema.Attribute{
			"id":        clusterSettingsIDAttribute("The site name."),
			"site_name": pagesSiteNameAttribute(),
			"is_indexing_allowed": schema.BoolAttribute{
				MarkdownDescription: "Whether search engines may list the site. A site that is not open to anyone is never listed. Defaults to `true`.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(pagesDefaultHeaders.IsIndexingAllowed),
			},
			"is_framing_allowed": schema.BoolAttribute{
				MarkdownDescription: "Whether another site may show this one in a frame. Defaults to `false`.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(pagesDefaultHeaders.IsFramingAllowed),
			},
		},
	}
}

func pagesHeadersFromModel(model pagesSiteHeadersModel) client.PagesSiteHeaders {
	return client.PagesSiteHeaders{IsIndexingAllowed: model.IsIndexingAllowed.ValueBool(), IsFramingAllowed: model.IsFramingAllowed.ValueBool()}
}

func pagesHeadersChanges(stored, configured client.PagesSiteHeaders) storedSettingChanges {
	var changes storedSettingChanges
	changes.add("is_indexing_allowed", boolSetting(stored.IsIndexingAllowed), boolSetting(configured.IsIndexingAllowed))
	changes.add("is_framing_allowed", boolSetting(stored.IsFramingAllowed), boolSetting(configured.IsFramingAllowed))
	return changes
}

func (headersResource *pagesSiteHeadersResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := headersResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan pagesSiteHeadersModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	siteName, configured := plan.SiteName.ValueString(), pagesHeadersFromModel(plan)
	stored, readError := apiClient.GetPagesSiteHeaders(ctx, siteName)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the site's headers", pagesErrorText(readError))
		return
	}
	if *stored != pagesDefaultHeaders && refuseCreateOverStoredSettings(&response.Diagnostics, "headers for site "+siteName,
		"terraform import <address> "+siteName, pagesHeadersChanges(*stored, configured)) {
		return
	}
	if *stored != configured && !headersResource.write(ctx, apiClient, siteName, configured, &response.Diagnostics) {
		return
	}
	plan.ID = plan.SiteName
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (headersResource *pagesSiteHeadersResource) write(ctx context.Context, apiClient *client.Client, siteName string, headers client.PagesSiteHeaders, diagnostics *diag.Diagnostics) bool {
	if setError := apiClient.SetPagesSiteHeaders(ctx, siteName, headers); setError != nil {
		diagnostics.AddError("Unable to set the site's headers", pagesErrorText(setError))
		return false
	}
	return true
}

func (headersResource *pagesSiteHeadersResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := headersResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pagesSiteHeadersModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetPagesSiteHeaders(ctx, state.SiteName.ValueString())
	if readError != nil {
		if !pagesReadGone(ctx, readError, apiClient, response) {
			response.Diagnostics.AddError("Unable to read the site's headers", pagesErrorText(readError))
		}
		return
	}
	state.ID = state.SiteName
	state.IsIndexingAllowed, state.IsFramingAllowed = types.BoolValue(stored.IsIndexingAllowed), types.BoolValue(stored.IsFramingAllowed)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (headersResource *pagesSiteHeadersResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := headersResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state pagesSiteHeadersModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	siteName := plan.SiteName.ValueString()
	stored, readError := apiClient.GetPagesSiteHeaders(ctx, siteName)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the site's headers", pagesErrorText(readError))
		return
	}
	if refuseUpdateOverChangedSettings(&response.Diagnostics, "the headers of site "+siteName, pagesHeadersChanges(*stored, pagesHeadersFromModel(state))) ||
		!headersResource.write(ctx, apiClient, siteName, pagesHeadersFromModel(plan), &response.Diagnostics) {
		return
	}
	plan.ID = plan.SiteName
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete puts both settings back to what a new site has.
func (headersResource *pagesSiteHeadersResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := headersResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pagesSiteHeadersModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	pagesDeleteFailed(ctx, "Unable to reset the site's headers", apiClient.SetPagesSiteHeaders(ctx, state.SiteName.ValueString(), pagesDefaultHeaders),
		apiClient, request.Private, &response.Diagnostics)
}

// ImportState imports by site name.
func (headersResource *pagesSiteHeadersResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	pagesImportSite(ctx, request, response)
}
