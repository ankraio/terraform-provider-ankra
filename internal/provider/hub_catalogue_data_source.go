// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ datasource.DataSource              = (*hubCatalogueDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*hubCatalogueDataSource)(nil)
)

type hubCatalogueDataSource struct {
	configuredDataSourceClient
}

type hubAddonModel struct {
	Name             types.String `tfsdk:"name"`
	DisplayName      types.String `tfsdk:"display_name"`
	Description      types.String `tfsdk:"description"`
	Category         types.String `tfsdk:"category"`
	IconURL          types.String `tfsdk:"icon_url"`
	WebsiteURL       types.String `tfsdk:"website_url"`
	DocumentationURL types.String `tfsdk:"documentation_url"`
}

type hubStackProfileModel struct {
	ID                types.String `tfsdk:"id"`
	Name              types.String `tfsdk:"name"`
	Description       types.String `tfsdk:"description"`
	Category          types.String `tfsdk:"category"`
	Tags              types.List   `tfsdk:"tags"`
	LogoURL           types.String `tfsdk:"logo_url"`
	CurrentVersion    types.Int64  `tfsdk:"current_version"`
	PublisherName     types.String `tfsdk:"publisher_name"`
	PublisherSlug     types.String `tfsdk:"publisher_slug"`
	PublisherIsAnkra  types.Bool   `tfsdk:"publisher_is_ankra"`
	PublisherVerified types.Bool   `tfsdk:"publisher_verified"`
	UpdatedAt         types.String `tfsdk:"updated_at"`
}

type hubMCPServerModel struct {
	Key         types.String `tfsdk:"key"`
	DisplayName types.String `tfsdk:"display_name"`
	Description types.String `tfsdk:"description"`
	DocsURL     types.String `tfsdk:"docs_url"`
	Transport   types.String `tfsdk:"transport"`
	IsHosted    types.Bool   `tfsdk:"is_hosted"`
}

type hubCatalogueModel struct {
	ID            types.String           `tfsdk:"id"`
	GeneratedAt   types.String           `tfsdk:"generated_at"`
	Addons        []hubAddonModel        `tfsdk:"addons"`
	StackProfiles []hubStackProfileModel `tfsdk:"stack_profiles"`
	MCPServers    []hubMCPServerModel    `tfsdk:"mcp_servers"`
}

// NewHubCatalogueDataSource returns the ankra_hub_catalogue data source.
func NewHubCatalogueDataSource() datasource.DataSource {
	return &hubCatalogueDataSource{}
}

func (catalogueSource *hubCatalogueDataSource) Metadata(_ context.Context, request datasource.MetadataRequest, response *datasource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_hub_catalogue"
}

func (catalogueSource *hubCatalogueDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, response *datasource.SchemaResponse) {
	list := func(description string, attributes map[string]schema.Attribute) schema.ListNestedAttribute {
		return schema.ListNestedAttribute{MarkdownDescription: description, Computed: true, NestedObject: schema.NestedAttributeObject{Attributes: attributes}}
	}
	response.Schema = schema.Schema{
		MarkdownDescription: "The public catalogue of Ankra Hub: curated add-ons, the stack profiles Ankra and verified publishers made public, and " +
			"curated MCP servers. It is the same for every organisation. While Ankra Hub is not switched on, reading it is an error and never " +
			"an empty catalogue.",
		Attributes: map[string]schema.Attribute{
			"id":           computedStringAttribute("Placeholder identifier for the data source."),
			"generated_at": computedStringAttribute("When the platform put the catalogue together."),
			"addons": list("Curated add-ons.", map[string]schema.Attribute{
				"name":              computedStringAttribute("Name of the add-on."),
				"display_name":      computedStringAttribute("Name shown to people."),
				"description":       computedStringAttribute("What it is."),
				"category":          computedStringAttribute("Category it is listed under."),
				"icon_url":          computedStringAttribute("Address of its icon."),
				"website_url":       computedStringAttribute("Address of its website."),
				"documentation_url": computedStringAttribute("Address of its documentation."),
			}),
			"stack_profiles": list("Public stack profiles.", map[string]schema.Attribute{
				"id":                 computedStringAttribute("Identifier of the profile."),
				"name":               computedStringAttribute("Name of the profile."),
				"description":        computedStringAttribute("What it is."),
				"category":           computedStringAttribute("Category it is listed under."),
				"tags":               computedListString("Its tags."),
				"logo_url":           computedStringAttribute("Address of its logo."),
				"current_version":    schema.Int64Attribute{MarkdownDescription: "Its current version.", Computed: true},
				"publisher_name":     computedStringAttribute("Organisation that published it."),
				"publisher_slug":     computedStringAttribute("Slug of that organisation."),
				"publisher_is_ankra": computedBoolAttribute("Whether Ankra published it."),
				"publisher_verified": computedBoolAttribute("Whether Ankra verified the publisher."),
				"updated_at":         computedStringAttribute("When it last changed."),
			}),
			"mcp_servers": list("Curated MCP servers.", map[string]schema.Attribute{
				"key":          computedStringAttribute("Key of the server."),
				"display_name": computedStringAttribute("Name shown to people."),
				"description":  computedStringAttribute("What it is."),
				"docs_url":     computedStringAttribute("Address of its documentation."),
				"transport":    computedStringAttribute("Transport it speaks."),
				"is_hosted":    computedBoolAttribute("Whether its vendor hosts it."),
			}),
		},
	}
}

func (catalogueSource *hubCatalogueDataSource) Read(ctx context.Context, _ datasource.ReadRequest, response *datasource.ReadResponse) {
	apiClient := catalogueSource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	catalogue, readError := apiClient.GetHubCatalogue(ctx)
	if client.IsNotFound(readError) {
		response.Diagnostics.AddError("Ankra Hub is not switched on",
			"The platform answers no catalogue while Ankra Hub is off. This is no missing permission, and the data source works once Ankra Hub is on.")
		return
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the Ankra Hub catalogue", cloudDNSAccessErrorText(readError))
		return
	}
	state := hubCatalogueModel{
		ID: types.StringValue("ankra_hub_catalogue"), GeneratedAt: types.StringValue(catalogue.GeneratedAt),
		Addons: make([]hubAddonModel, 0, len(catalogue.Addons)), StackProfiles: make([]hubStackProfileModel, 0, len(catalogue.StackProfiles)),
		MCPServers: make([]hubMCPServerModel, 0, len(catalogue.MCPServers)),
	}
	for _, addon := range catalogue.Addons {
		state.Addons = append(state.Addons, hubAddonModel{
			Name: types.StringValue(addon.Name), DisplayName: types.StringValue(addon.DisplayName), Description: types.StringPointerValue(addon.Description),
			Category: types.StringPointerValue(addon.Category), IconURL: types.StringPointerValue(addon.IconURL),
			WebsiteURL: types.StringPointerValue(addon.WebsiteURL), DocumentationURL: types.StringPointerValue(addon.DocumentationURL),
		})
	}
	for _, profile := range catalogue.StackProfiles {
		state.StackProfiles = append(state.StackProfiles, hubStackProfileModel{
			ID: types.StringValue(profile.ID), Name: types.StringValue(profile.Name), Description: types.StringPointerValue(profile.Description),
			Category: types.StringValue(profile.Category), Tags: listFromStringsOrEmpty(profile.Tags), LogoURL: types.StringPointerValue(profile.LogoURL),
			CurrentVersion: types.Int64Value(profile.CurrentVersion), PublisherName: types.StringValue(profile.PublisherName),
			PublisherSlug: types.StringPointerValue(profile.PublisherSlug), PublisherIsAnkra: types.BoolValue(profile.PublisherIsAnkra),
			PublisherVerified: types.BoolValue(profile.PublisherVerified), UpdatedAt: types.StringValue(profile.UpdatedAt),
		})
	}
	for _, server := range catalogue.MCPServers {
		state.MCPServers = append(state.MCPServers, hubMCPServerModel{
			Key: types.StringValue(server.Key), DisplayName: types.StringValue(server.DisplayName), Description: types.StringValue(server.Description),
			DocsURL: types.StringValue(server.DocsURL), Transport: types.StringValue(server.Transport), IsHosted: types.BoolValue(server.IsHosted),
		})
	}
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
}
