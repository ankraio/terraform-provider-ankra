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
	_ datasource.DataSource              = (*organisationSSODataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*organisationSSODataSource)(nil)
)

type organisationSSODataSource struct {
	configuredDataSourceClient
}

type organisationSSODataModel struct {
	IsAvailable          types.Bool                       `tfsdk:"is_available"`
	RedirectURI          types.String                     `tfsdk:"redirect_uri"`
	SignInURL            types.String                     `tfsdk:"sign_in_url"`
	ConnectionID         types.String                     `tfsdk:"connection_id"`
	Issuer               types.String                     `tfsdk:"issuer"`
	ClientID             types.String                     `tfsdk:"client_id"`
	IsEnabled            types.Bool                       `tfsdk:"is_enabled"`
	Enforcement          types.String                     `tfsdk:"enforcement"`
	LastLoginAt          types.String                     `tfsdk:"last_login_at"`
	GovernedMemberCount  types.Int64                      `tfsdk:"governed_member_count"`
	SuspendedMemberCount types.Int64                      `tfsdk:"suspended_member_count"`
	Domains              []organisationSSODomainDataModel `tfsdk:"domains"`
	GroupRoles           types.Map                        `tfsdk:"group_roles"`
}

type organisationSSODomainDataModel struct {
	ID          types.String `tfsdk:"id"`
	Domain      types.String `tfsdk:"domain"`
	IsVerified  types.Bool   `tfsdk:"is_verified"`
	RecordName  types.String `tfsdk:"verification_record_name"`
	RecordValue types.String `tfsdk:"verification_record_value"`
}

// NewOrganisationSSODataSource returns the ankra_organisation_sso data
// source.
func NewOrganisationSSODataSource() datasource.DataSource {
	return &organisationSSODataSource{}
}

func (ssoDataSource *organisationSSODataSource) Metadata(_ context.Context, request datasource.MetadataRequest, response *datasource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_organisation_sso"
}

func (ssoDataSource *organisationSSODataSource) Schema(_ context.Context, _ datasource.SchemaRequest, response *datasource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "The organisation's single sign-on settings. `redirect_uri` is there before a connection exists, so the application at the identity " +
			"provider can be registered first. The client secret is never returned. It needs the same token as `ankra_organisation_sso_connection`.",
		Attributes: map[string]schema.Attribute{
			"is_available":           computedBoolAttribute("Whether single sign-on can be set up."),
			"redirect_uri":           computedStringAttribute("Redirect URI to register with the identity provider."),
			"sign_in_url":            computedStringAttribute("Address that sends somebody straight to the identity provider. Null until a domain is verified."),
			"connection_id":          computedStringAttribute("Identifier of the connection. Null while the organisation has none, like the other settings of the connection."),
			"issuer":                 computedStringAttribute("Issuer URL of the identity provider."),
			"client_id":              computedStringAttribute("Client ID Ankra signs in with."),
			"is_enabled":             computedBoolAttribute("Whether single sign-on is switched on."),
			"enforcement":            computedStringAttribute("`optional` or `required`."),
			"last_login_at":          computedStringAttribute("Last sign-in through the identity provider. Null means nobody has, and single sign-on cannot be required yet."),
			"governed_member_count":  schema.Int64Attribute{MarkdownDescription: "Active members whose access depends on the identity provider.", Computed: true},
			"suspended_member_count": schema.Int64Attribute{MarkdownDescription: "Members suspended because it stopped vouching for them.", Computed: true},
			"domains": schema.ListNestedAttribute{
				MarkdownDescription: "Claimed email domains.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":                        computedStringAttribute("Identifier of the claim."),
					"domain":                    computedStringAttribute("Email domain."),
					"is_verified":               computedBoolAttribute("Whether the domain is verified."),
					"verification_record_name":  computedStringAttribute("Name of the TXT record that proves it."),
					"verification_record_value": computedStringAttribute("Value of that record."),
				}},
			},
			"group_roles": schema.MapAttribute{MarkdownDescription: "Role by mapped group.", Computed: true, ElementType: types.StringType},
		},
	}
}

func (ssoDataSource *organisationSSODataSource) Read(ctx context.Context, _ datasource.ReadRequest, response *datasource.ReadResponse) {
	apiClient := ssoDataSource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	settings, readError := apiClient.GetSSOSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the single sign-on settings", cloudDNSAccessErrorText(readError))
		return
	}
	model := organisationSSODataModel{
		IsAvailable: types.BoolValue(settings.IsAvailable), RedirectURI: optionalString(settings.RedirectURI), SignInURL: optionalStringFromPointer(settings.SignInURL),
		GovernedMemberCount: types.Int64Value(settings.GovernedMemberCount), SuspendedMemberCount: types.Int64Value(settings.SuspendedMemberCount),
		Domains: []organisationSSODomainDataModel{}, GroupRoles: applicationMapValue(ssoRolesFromMappings(settings.GroupMappings)),
	}
	if connection := settings.Connection; connection != nil {
		model.ConnectionID, model.Issuer, model.ClientID = types.StringValue(connection.ID), types.StringValue(connection.Issuer), types.StringValue(connection.ClientID)
		model.IsEnabled, model.Enforcement = types.BoolValue(connection.IsEnabled), types.StringValue(connection.Enforcement)
		model.LastLoginAt = optionalStringFromPointer(connection.LastLoginAt)
	}
	for _, domain := range settings.Domains {
		model.Domains = append(model.Domains, organisationSSODomainDataModel{
			ID: types.StringValue(domain.ID), Domain: types.StringValue(domain.Domain), IsVerified: types.BoolValue(domain.IsVerified),
			RecordName: types.StringValue(domain.VerificationRecordName), RecordValue: types.StringValue(domain.VerificationRecordValue),
		})
	}
	response.Diagnostics.Append(response.State.Set(ctx, &model)...)
}
