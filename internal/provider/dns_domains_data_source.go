// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// dnsDomainProviders are the providers the DNS inventory reports.
var dnsDomainProviders = []string{"ankra", "ankra_cloud", "avura", "cloudflare", "custom"}

var (
	_ datasource.DataSource              = (*dnsDomainsDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*dnsDomainsDataSource)(nil)
)

type dnsDomainsDataSource struct {
	configuredDataSourceClient
}

type dnsDomainsModel struct {
	DNSProvider types.String          `tfsdk:"dns_provider"`
	ClusterID   types.String          `tfsdk:"cluster_id"`
	Domains     []dnsDomainModel      `tfsdk:"domains"`
	Errors      []dnsDomainErrorModel `tfsdk:"errors"`
}

type dnsDomainModel struct {
	Name           types.String `tfsdk:"name"`
	Provider       types.String `tfsdk:"provider"`
	Scope          types.String `tfsdk:"scope"`
	ClusterID      types.String `tfsdk:"cluster_id"`
	ClusterName    types.String `tfsdk:"cluster_name"`
	CredentialName types.String `tfsdk:"credential_name"`
	ZoneID         types.String `tfsdk:"zone_id"`
	State          types.String `tfsdk:"state"`
	RecordAccess   types.String `tfsdk:"record_access"`
	ExternalDNS    types.Bool   `tfsdk:"external_dns"`
}

type dnsDomainErrorModel struct {
	Provider types.String `tfsdk:"provider"`
	Detail   types.String `tfsdk:"detail"`
}

// NewDNSDomainsDataSource returns the ankra_dns_domains data source, every
// DNS zone the organisation reaches across its providers.
func NewDNSDomainsDataSource() datasource.DataSource {
	return &dnsDomainsDataSource{}
}

func (domains *dnsDomainsDataSource) Metadata(_ context.Context, request datasource.MetadataRequest, response *datasource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_dns_domains"
}

func (domains *dnsDomainsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, response *datasource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "Every DNS zone the organisation reaches, across all its providers, in one list: the zones Ankra hosts for the " +
			"organisation and its clusters, custom zones served with your own DNS credentials, and the zones of connected Cloudflare and " +
			"Avura accounts. A provider that cannot be read is listed in `errors` and raised as a warning; its zones are then unknown, " +
			"not absent, and the zones of the other providers are still returned.",
		Attributes: map[string]schema.Attribute{
			"dns_provider": schema.StringAttribute{
				MarkdownDescription: "Keep only the zones of this provider: `ankra`, `ankra_cloud`, `avura`, `cloudflare` or `custom`. Unset lists every provider.",
				Optional:            true,
				Validators:          []validator.String{organisationStringOneOf{values: dnsDomainProviders}},
			},
			"cluster_id": schema.StringAttribute{
				MarkdownDescription: "Keep only the zones of this cluster.",
				Optional:            true,
				Validators:          []validator.String{applicationAlertUUIDValidator{refusal: "cluster_id must be the id of a cluster"}},
			},
			"domains": schema.ListNestedAttribute{
				MarkdownDescription: "The zones found.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":            computedStringAttribute("DNS name of the zone."),
						"provider":        computedStringAttribute("The provider that holds the zone: `ankra`, `ankra_cloud`, `avura`, `cloudflare` or `custom` (a zone a cluster serves with your own DNS credential)."),
						"scope":           computedStringAttribute("`organisation`, or `cluster` for a zone that belongs to one cluster."),
						"cluster_id":      computedStringAttribute("Identifier of the cluster the zone belongs to; null for an organisation zone."),
						"cluster_name":    computedStringAttribute("Name of that cluster; null for an organisation zone."),
						"credential_name": computedStringAttribute("Name of the credential the zone is reached with; null when it needs none."),
						"zone_id":         computedStringAttribute("Identifier of the zone at its provider; null when its records are not addressed by id."),
						"state":           computedStringAttribute("State of the zone, as its provider or Ankra reports it."),
						"record_access":   computedStringAttribute("What Ankra can do with the zone's records: `read_write`, `read` or `none`."),
						"external_dns":    computedBoolAttribute("Whether a cluster's external-dns publishes records in the zone."),
					},
				},
			},
			"errors": schema.ListNestedAttribute{
				MarkdownDescription: "Providers that could not be read. Empty when the list is complete.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"provider": computedStringAttribute("The provider."),
						"detail":   computedStringAttribute("Why it could not be read."),
					},
				},
			},
		},
	}
}

func (domains *dnsDomainsDataSource) Read(ctx context.Context, request datasource.ReadRequest, response *datasource.ReadResponse) {
	apiClient := domains.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state dnsDomainsModel
	response.Diagnostics.Append(request.Config.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	listing, readError := apiClient.ListDNSDomains(ctx, state.DNSProvider.ValueString(), state.ClusterID.ValueString())
	if readError != nil {
		response.Diagnostics.AddError("Unable to list the organisation's DNS zones", readError.Error())
		return
	}
	state.Domains = make([]dnsDomainModel, 0, len(listing.Items))
	for _, domain := range listing.Items {
		state.Domains = append(state.Domains, dnsDomainModel{
			Name:           types.StringValue(domain.Name),
			Provider:       types.StringValue(domain.Provider),
			Scope:          types.StringValue(domain.Scope),
			ClusterID:      types.StringPointerValue(domain.ClusterID),
			ClusterName:    types.StringPointerValue(domain.ClusterName),
			CredentialName: types.StringPointerValue(domain.CredentialName),
			ZoneID:         types.StringPointerValue(domain.ZoneID),
			State:          types.StringValue(domain.State),
			RecordAccess:   types.StringValue(domain.RecordAccess),
			ExternalDNS:    types.BoolValue(domain.ExternalDNS),
		})
	}
	state.Errors = make([]dnsDomainErrorModel, 0, len(listing.Errors))
	for _, listingError := range listing.Errors {
		state.Errors = append(state.Errors, dnsDomainErrorModel{
			Provider: types.StringValue(listingError.Provider), Detail: types.StringValue(listingError.Detail),
		})
		response.Diagnostics.AddWarning("A DNS provider could not be read",
			fmt.Sprintf("%s: %s. Its zones are missing from domains; the other providers' zones are listed.", listingError.Provider, listingError.Detail))
	}
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
}
