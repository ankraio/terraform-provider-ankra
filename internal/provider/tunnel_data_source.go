// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ datasource.DataSource                   = (*tunnelDataSource)(nil)
	_ datasource.DataSourceWithConfigure      = (*tunnelDataSource)(nil)
	_ datasource.DataSourceWithValidateConfig = (*tunnelDataSource)(nil)
)

type tunnelDataSource struct {
	configuredDataSourceClient
}

type tunnelConnectorModel struct {
	Name        types.String `tfsdk:"name"`
	Remote      types.String `tfsdk:"remote"`
	ConnectedAt types.String `tfsdk:"connected_at"`
}

type tunnelDataSourceModel struct {
	ID               types.String           `tfsdk:"id"`
	Name             types.String           `tfsdk:"name"`
	Hostnames        types.Map              `tfsdk:"hostnames"`
	Status           types.String           `tfsdk:"status"`
	LastConnectedAt  types.String           `tfsdk:"last_connected_at"`
	Connectors       []tunnelConnectorModel `tfsdk:"connectors"`
	RelayAddress     types.String           `tfsdk:"relay_address"`
	ConnectorImage   types.String           `tfsdk:"connector_image"`
	ManagedClusterID types.String           `tfsdk:"managed_cluster_id"`
}

// NewTunnelDataSource returns the ankra_tunnel data source, the counterpart of
// `ankra tunnel get`.
func NewTunnelDataSource() datasource.DataSource {
	return &tunnelDataSource{}
}

func (tunnel *tunnelDataSource) Metadata(_ context.Context, request datasource.MetadataRequest, response *datasource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_tunnel"
}

func (tunnel *tunnelDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, response *datasource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "One Ankra Tunnel of the organisation (`ankra tunnel get`), looked up by `id` or `name`. It has no token: the platform returns that only when it is minted.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the tunnel. Set exactly one of `id` and `name`.",
				Optional:            true,
				Computed:            true,
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name of the tunnel. Set exactly one of `id` and `name`.",
				Optional:            true,
				Computed:            true,
			},
			"hostnames": schema.MapAttribute{
				MarkdownDescription: "The public hostnames, each with the URL its requests go to.",
				Computed:            true,
				ElementType:         types.StringType,
			},
			"status":            computedStringAttribute("`connected`, `disconnected` or `inactive` (no connector has connected yet)."),
			"last_connected_at": computedStringAttribute("When a connector was last connected. Null when none ever was."),
			"connectors": schema.ListNestedAttribute{
				MarkdownDescription: "The connectors connected now.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"name":         computedStringAttribute("Name of the connector."),
					"remote":       computedStringAttribute("Address the connector connects from."),
					"connected_at": computedStringAttribute("When it connected."),
				}},
			},
			"relay_address":      computedStringAttribute("Address the connector dials: its `ANKRA_TUNNEL_RELAY`."),
			"connector_image":    computedStringAttribute("Container image of the connector. Null while none is published."),
			"managed_cluster_id": computedStringAttribute("The cluster Ankra runs this tunnel for, which makes it read-only. Null for a tunnel you made."),
		},
	}
}

func (tunnel *tunnelDataSource) ValidateConfig(ctx context.Context, request datasource.ValidateConfigRequest, response *datasource.ValidateConfigResponse) {
	var config tunnelDataSourceModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() || config.ID.IsUnknown() || config.Name.IsUnknown() || config.ID.IsNull() != config.Name.IsNull() {
		return
	}
	response.Diagnostics.AddAttributeError(path.Root("id"), "Set exactly one of id and name", "Look a tunnel up by its id or by its name.")
}

func (tunnel *tunnelDataSource) Read(ctx context.Context, request datasource.ReadRequest, response *datasource.ReadResponse) {
	apiClient := tunnel.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state tunnelDataSourceModel
	response.Diagnostics.Append(request.Config.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	var stored *client.Tunnel
	var readError error
	if state.ID.IsNull() {
		var tunnels []client.Tunnel
		if tunnels, readError = apiClient.ListTunnels(ctx); readError == nil {
			stored = tunnelByName(tunnels, state.Name.ValueString())
		}
	} else {
		stored, readError = apiClient.GetTunnel(ctx, state.ID.ValueString())
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the tunnel", tunnelErrorText(readError))
		return
	}
	if stored == nil {
		response.Diagnostics.AddError("Tunnel not found", "This organisation has no tunnel named "+state.Name.ValueString()+".")
		return
	}
	state.ID = types.StringValue(stored.ID)
	state.Name = types.StringValue(stored.Name)
	hostnames, hostnameDiagnostics := types.MapValueFrom(ctx, types.StringType, tunnelHostnamesToMap(stored.Hostnames))
	response.Diagnostics.Append(hostnameDiagnostics...)
	state.Hostnames = hostnames
	state.Status = types.StringValue(stored.Status)
	state.LastConnectedAt = types.StringPointerValue(stored.LastConnectedAt)
	state.Connectors = make([]tunnelConnectorModel, 0, len(stored.Connectors))
	for _, connector := range stored.Connectors {
		state.Connectors = append(state.Connectors, tunnelConnectorModel{Name: types.StringValue(connector.Name),
			Remote: types.StringValue(connector.Remote), ConnectedAt: types.StringValue(connector.ConnectedAt)})
	}
	state.RelayAddress = optionalString(stored.Install.RelayAddress)
	state.ConnectorImage = optionalStringFromPointer(stored.Install.Image)
	state.ManagedClusterID = types.StringPointerValue(stored.ManagedClusterID)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
}
