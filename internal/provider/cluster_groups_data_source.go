// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSource              = (*clusterGroupsDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*clusterGroupsDataSource)(nil)
)

type clusterGroupsDataSource struct {
	configuredDataSourceClient
}

type clusterGroupsModel struct {
	Groups []clusterGroupsItemModel `tfsdk:"groups"`
}

type clusterGroupsItemModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Slug           types.String `tfsdk:"slug"`
	Description    types.String `tfsdk:"description"`
	MembershipMode types.String `tfsdk:"membership_mode"`
	Selector       types.Map    `tfsdk:"selector"`
}

// NewClusterGroupsDataSource returns the ankra_cluster_groups data source,
// the organisation's cluster groups.
func NewClusterGroupsDataSource() datasource.DataSource {
	return &clusterGroupsDataSource{}
}

func (groups *clusterGroupsDataSource) Metadata(_ context.Context, request datasource.MetadataRequest, response *datasource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_cluster_groups"
}

func (groups *clusterGroupsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, response *datasource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "The organisation's cluster groups, the sets of clusters roles can be assigned over. Needs `members.manage`.",
		Attributes: map[string]schema.Attribute{
			"groups": schema.ListNestedAttribute{
				MarkdownDescription: "The groups.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":              computedStringAttribute("Identifier of the group."),
						"name":            computedStringAttribute("Display name."),
						"slug":            computedStringAttribute("Slug, unique in the organisation."),
						"description":     computedStringAttribute("Free-text description; null when there is none."),
						"membership_mode": computedStringAttribute("`static` for a group that lists its clusters, `dynamic` for one that selects them."),
						"selector": schema.MapAttribute{
							MarkdownDescription: "The pairs a cluster must match to be in a `dynamic` group; null for a `static` one.",
							ElementType:         types.StringType,
							Computed:            true,
						},
					},
				},
			},
		},
	}
}

func (groups *clusterGroupsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, response *datasource.ReadResponse) {
	apiClient := groups.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	listing, listError := apiClient.ListClusterGroups(ctx)
	if listError != nil {
		response.Diagnostics.AddError("Unable to list the cluster groups", clusterGroupErrorText(listError))
		return
	}
	state := clusterGroupsModel{Groups: make([]clusterGroupsItemModel, 0, len(listing))}
	for _, stored := range listing {
		state.Groups = append(state.Groups, clusterGroupsItemModel{
			ID: types.StringValue(stored.ID), Name: types.StringValue(stored.Name), Slug: types.StringValue(stored.Slug),
			Description: optionalString(stored.Description), MembershipMode: types.StringValue(stored.MembershipMode),
			Selector: applicationMapValue(stored.Selector),
		})
	}
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
}
