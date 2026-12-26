// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

const (
	ssoProviderChangeDetail = "The platform does not let an API token change which identity provider signs people in, and removing the connection to make a " +
		"new one would take the sign-in of every account that exists only through it. An organisation owner changes the issuer or the client ID on the " +
		"Single sign-on page of the organisation's settings. Then set the same values here."
	ssoProtectedDetail = "Removing the connection releases every account that exists only through it, and those people can no longer sign in. Set " +
		"deletion_protection = false and apply that first."
)

var (
	_ resource.Resource                   = (*organisationSSOConnectionResource)(nil)
	_ resource.ResourceWithConfigure      = (*organisationSSOConnectionResource)(nil)
	_ resource.ResourceWithImportState    = (*organisationSSOConnectionResource)(nil)
	_ resource.ResourceWithValidateConfig = (*organisationSSOConnectionResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*organisationSSOConnectionResource)(nil)
)

const (
	ssoStillEnabledSummary = "Single sign-on is still switched on"
	ssoStillEnabledDetail  = "Set is_enabled = false on ankra_organisation_sso_policy and apply, or switch it off in the portal, and check that the " +
		"members who must keep access can sign in another way. Then destroy the connection. Nothing was removed."
)

type organisationSSOConnectionResource struct {
	configuredClient
}

type organisationSSOConnectionModel struct {
	ID                    types.String `tfsdk:"id"`
	Issuer                types.String `tfsdk:"issuer"`
	ClientID              types.String `tfsdk:"client_id"`
	ClientSecret          types.String `tfsdk:"client_secret"`
	ClientSecretWO        types.String `tfsdk:"client_secret_wo"`
	ClientSecretWOVersion types.Int64  `tfsdk:"client_secret_wo_version"`
	DeletionProtection    types.Bool   `tfsdk:"deletion_protection"`
	RedirectURI           types.String `tfsdk:"redirect_uri"`
}

// NewOrganisationSSOConnectionResource returns the
// ankra_organisation_sso_connection resource.
func NewOrganisationSSOConnectionResource() resource.Resource {
	return &organisationSSOConnectionResource{}
}

func (connectionResource *organisationSSOConnectionResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_organisation_sso_connection"
}

func (connectionResource *organisationSSOConnectionResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "The OpenID Connect identity provider an organisation signs in with, such as Microsoft Entra ID, Okta or Keycloak. An " +
			"organisation has one. A new connection is switched off: claim an email domain with `ankra_organisation_sso_domain`, verify it with " +
			"`ankra_organisation_sso_domain_verification`, then switch single sign-on on with `ankra_organisation_sso_policy`.\n\n" +
			"~> **This decides who can sign in. A mistake can lock members out.** Keep a break-glass member who signs in without the identity " +
			"provider, and keep the token Terraform uses with somebody who does not depend on it either.\n\n" +
			"**Destroying the resource takes the sign-in of every account that exists only through this connection**, and revokes their tokens. " +
			"Other members become ordinary members again, and suspended ones stay suspended. The claimed domains, the policy and the group " +
			"mappings go with it. So the plan refuses a destroy while `deletion_protection` is `true`, which it is unless you say otherwise, and while " +
			"single sign-on is still switched on. To remove it: set `is_enabled = false` on `ankra_organisation_sso_policy` and `deletion_protection = " +
			"false` here, apply, check that everybody who needs access can sign in, then destroy.\n\n" +
			"**The issuer and the client ID cannot be changed by Terraform.** The platform leaves that to an organisation owner in the portal, so " +
			"the plan is refused; nothing here ever replaces the connection. The client secret can be changed in place. The platform cannot tell " +
			"whether a new secret works until somebody signs in, so sign in once after changing it.\n\n" +
			"Creating the resource when the organisation has a connection is refused, so import it. It needs a personal API token with " +
			"`organisation.manage`, made in this organisation: a project token, a service token and a token delegated to Ankra Cloud are refused.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the connection.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"issuer": schema.StringAttribute{
				MarkdownDescription: "Issuer URL of the provider, such as `https://login.microsoftonline.com/<tenant-id>/v2.0`, without " +
					"`/.well-known/openid-configuration`. It cannot be changed here.",
				Required:   true,
				Validators: []validator.String{ssoIssuerValidator{}, costStringLengthValidator{minimum: 1, maximum: 512}},
			},
			"client_id": schema.StringAttribute{
				MarkdownDescription: "Client ID of the application registered with the provider. It cannot be changed here.",
				Required:            true,
				Validators:          []validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 256}},
			},
			"client_secret": schema.StringAttribute{
				MarkdownDescription: "Client secret of the application. It is stored in Terraform state in plain text (marked sensitive); on Terraform 1.11 or " +
					"later use `client_secret_wo`, which never reaches state. The platform never returns it, so a secret changed elsewhere is not detected. " +
					"Set exactly one of `client_secret` and `client_secret_wo`.",
				Optional:   true,
				Sensitive:  true,
				Validators: []validator.String{costStringLengthValidator{minimum: 1, maximum: 2048}},
			},
			"client_secret_wo": schema.StringAttribute{
				MarkdownDescription: "Client secret as a write-only attribute (Terraform 1.11 or later): it is sent to the platform and never stored in plan or " +
					"state. Terraform cannot see a change to it, so bump `client_secret_wo_version` to send a new one.",
				Optional:   true,
				Sensitive:  true,
				WriteOnly:  true,
				Validators: []validator.String{costStringLengthValidator{minimum: 1, maximum: 2048}},
			},
			"client_secret_wo_version": schema.Int64Attribute{
				MarkdownDescription: "Version of `client_secret_wo`. Changing it sends the secret again. Required with `client_secret_wo`.",
				Optional:            true,
			},
			"deletion_protection": schema.BoolAttribute{
				MarkdownDescription: "Whether Terraform refuses to destroy the connection. Defaults to `true`. Set it to `false` and apply before a destroy.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(true),
			},
			"redirect_uri": schema.StringAttribute{
				MarkdownDescription: "Redirect URI to register with the provider. `data.ankra_organisation_sso` has it before the connection exists.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (connectionResource *organisationSSOConnectionResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var config organisationSSOConnectionModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() || config.ClientSecret.IsUnknown() || config.ClientSecretWO.IsUnknown() {
		return
	}
	if config.ClientSecret.IsNull() == config.ClientSecretWO.IsNull() {
		response.Diagnostics.AddAttributeError(path.Root("client_secret"), "Invalid client secret", "Set exactly one of client_secret and client_secret_wo.")
	}
	if !config.ClientSecretWO.IsNull() && config.ClientSecretWOVersion.IsNull() {
		response.Diagnostics.AddAttributeError(path.Root("client_secret_wo_version"), "Missing client_secret_wo_version",
			"client_secret_wo is never stored, so Terraform needs client_secret_wo_version to know when to send it again.")
	}
}

// ModifyPlan refuses, before anything is applied, a plan that removes a
// protected connection or moves it to another identity provider.
func (connectionResource *organisationSSOConnectionResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.State.Raw.IsNull() {
		return
	}
	var state organisationSSOConnectionModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	if request.Plan.Raw.IsNull() {
		if ssoIsProtected(state) {
			response.Diagnostics.AddError("The single sign-on connection is protected", ssoProtectedDetail)
			return
		}
		if settings := ssoSettingsWhileEnabled(ctx, connectionResource.requireOrganisationClient(&response.Diagnostics), &response.Diagnostics); settings != nil {
			response.Diagnostics.AddError(ssoStillEnabledSummary, ssoStillEnabledDetail)
		}
		return
	}
	var plan organisationSSOConnectionModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if !response.Diagnostics.HasError() && ssoMovesProvider(state, plan) {
		response.Diagnostics.AddError("Terraform cannot change the identity provider", ssoProviderChangeDetail)
	}
}

// ssoSettingsWhileEnabled reads the settings for a plan or a destroy that must
// not take single sign-on apart while members use it. It answers nil when it
// is switched off or not configured, or after it added an error.
func ssoSettingsWhileEnabled(ctx context.Context, apiClient *client.Client, diagnostics *diag.Diagnostics) *client.SSOSettings {
	if apiClient == nil {
		return nil
	}
	settings, readError := apiClient.GetSSOSettings(ctx)
	if readError != nil {
		diagnostics.AddError("Unable to read the single sign-on settings", cloudDNSAccessErrorText(readError))
		return nil
	}
	if settings.Connection == nil || !settings.Connection.IsEnabled {
		return nil
	}
	return settings
}

// ssoRemovalWhileEnabledAttribute is the opt-in of a resource that is part of
// how members sign in.
func ssoRemovalWhileEnabledAttribute() schema.BoolAttribute {
	return schema.BoolAttribute{
		MarkdownDescription: "Set to `true` and apply to let a later destroy go through while single sign-on is switched on. Leave it out to have that refused.",
		Optional:            true,
	}
}

func ssoIsProtected(state organisationSSOConnectionModel) bool {
	return state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool()
}

func ssoMovesProvider(state, plan organisationSSOConnectionModel) bool {
	return (!plan.Issuer.IsUnknown() && !plan.Issuer.Equal(state.Issuer)) || (!plan.ClientID.IsUnknown() && !plan.ClientID.Equal(state.ClientID))
}

func (connectionResource *organisationSSOConnectionResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := connectionResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan organisationSSOConnectionModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	secret := plan.ClientSecret.ValueString()
	if plan.ClientSecret.IsNull() {
		secret = writeOnlyString(ctx, request.Config, "client_secret_wo", &response.Diagnostics)
	}
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetSSOSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the single sign-on settings", cloudDNSAccessErrorText(readError))
		return
	}
	if stored.Connection != nil {
		response.Diagnostics.AddError("The organisation already has a single sign-on connection",
			"It signs in through "+stored.Connection.Issuer+". Nothing was changed. Import it: terraform import <address> "+stored.Connection.ID)
		return
	}
	saved, saveError := apiClient.SaveSSOConnection(ctx, plan.Issuer.ValueString(), plan.ClientID.ValueString(), secret)
	if saveError != nil {
		response.Diagnostics.AddError("Unable to create the single sign-on connection", cloudDNSAccessErrorText(saveError))
		return
	}
	if saved.Connection == nil {
		response.Diagnostics.AddError("Unable to create the single sign-on connection", "The platform did not answer the connection it made.")
		return
	}
	plan.ID, plan.RedirectURI = types.StringValue(saved.Connection.ID), types.StringValue(saved.RedirectURI)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (connectionResource *organisationSSOConnectionResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := connectionResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state organisationSSOConnectionModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored := ssoReadConnection(ctx, apiClient, response)
	if stored == nil {
		return
	}
	if stored.Connection.ID != state.ID.ValueString() {
		response.Diagnostics.AddWarning("The organisation has another single sign-on connection",
			"Connection "+state.ID.ValueString()+" is gone, and "+stored.Connection.ID+" signs in through "+stored.Connection.Issuer+". Terraform does not manage "+
				"that one, so it is not taken into state. Check who made it before you import it: terraform import <address> "+stored.Connection.ID)
		response.State.RemoveResource(ctx)
		return
	}
	state.Issuer, state.ClientID = types.StringValue(stored.Connection.Issuer), types.StringValue(stored.Connection.ClientID)
	state.RedirectURI = types.StringValue(stored.RedirectURI)
	if state.DeletionProtection.IsNull() {
		state.DeletionProtection = types.BoolValue(true)
	}
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// ssoReadConnection reads the settings for a resource that needs the
// connection. It answers nil after it added an error, or removed the resource
// from state because the organisation has no connection.
func ssoReadConnection(ctx context.Context, apiClient *client.Client, response *resource.ReadResponse) *client.SSOSettings {
	stored, readError := apiClient.GetSSOSettings(ctx)
	if readError != nil {
		if isFeatureNotEnabled(readError) || !removeWhenNotFound(ctx, readError, apiClient, response) {
			response.Diagnostics.AddError("Unable to read the single sign-on settings", cloudDNSAccessErrorText(readError))
		}
		return nil
	}
	if stored.Connection == nil {
		response.State.RemoveResource(ctx)
		return nil
	}
	return stored
}

// Update sends a changed client secret. Protection is Terraform's own.
func (connectionResource *organisationSSOConnectionResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := connectionResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state organisationSSOConnectionModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	if ssoMovesProvider(state, plan) {
		response.Diagnostics.AddError("Terraform cannot change the identity provider", ssoProviderChangeDetail)
		return
	}
	secret := ""
	if !plan.ClientSecret.IsNull() && !plan.ClientSecret.Equal(state.ClientSecret) {
		secret = plan.ClientSecret.ValueString()
	} else if plan.ClientSecret.IsNull() && !plan.ClientSecretWOVersion.Equal(state.ClientSecretWOVersion) {
		secret = writeOnlyString(ctx, request.Config, "client_secret_wo", &response.Diagnostics)
	}
	if response.Diagnostics.HasError() {
		return
	}
	if secret != "" {
		if _, saveError := apiClient.SaveSSOConnection(ctx, plan.Issuer.ValueString(), plan.ClientID.ValueString(), secret); saveError != nil {
			response.Diagnostics.AddError("Unable to change the client secret", cloudDNSAccessErrorText(saveError))
			return
		}
	}
	plan.ID, plan.RedirectURI = state.ID, state.RedirectURI
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete removes the connection once it is unprotected and switched off.
func (connectionResource *organisationSSOConnectionResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := connectionResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state organisationSSOConnectionModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	if ssoIsProtected(state) {
		response.Diagnostics.AddError("The single sign-on connection is protected", ssoProtectedDetail)
		return
	}
	stored, readError := apiClient.GetSSOSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the single sign-on settings", cloudDNSAccessErrorText(readError))
		return
	}
	if stored.Connection == nil {
		return
	}
	if stored.Connection.ID != state.ID.ValueString() {
		response.Diagnostics.AddError("The organisation has another single sign-on connection", "The connection in state is gone and another took its place. "+
			"Nothing was removed. Refresh the state and plan again.")
		return
	}
	if stored.Connection.IsEnabled {
		response.Diagnostics.AddError(ssoStillEnabledSummary, ssoStillEnabledDetail)
		return
	}
	if deleteError := apiClient.DeleteSSOConnection(ctx); deleteError != nil {
		response.Diagnostics.AddError("Unable to remove the single sign-on connection", cloudDNSAccessErrorText(deleteError))
	}
}

// ImportState imports the organisation's connection by its id. The read
// refuses the id of another one.
func (connectionResource *organisationSSOConnectionResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), request, response)
}

type ssoIssuerValidator struct{}

func (ssoIssuerValidator) Description(_ context.Context) string {
	return "value must be an https issuer URL without spaces around it"
}

func (issuerValidator ssoIssuerValidator) MarkdownDescription(ctx context.Context) string {
	return issuerValidator.Description(ctx)
}

func (issuerValidator ssoIssuerValidator) ValidateString(ctx context.Context, request validator.StringRequest, response *validator.StringResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	issuer := request.ConfigValue.ValueString()
	if issuer != strings.TrimSpace(issuer) || !strings.HasPrefix(issuer, "https://") {
		response.Diagnostics.AddAttributeError(request.Path, "Invalid issuer", issuerValidator.Description(ctx)+".")
	}
}
