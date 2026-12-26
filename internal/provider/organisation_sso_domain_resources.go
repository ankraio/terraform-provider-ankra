// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	ssoDomainPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

	ssoVerificationPollInterval = 15 * time.Second
)

var (
	_ resource.Resource                = (*organisationSSODomainResource)(nil)
	_ resource.ResourceWithConfigure   = (*organisationSSODomainResource)(nil)
	_ resource.ResourceWithImportState = (*organisationSSODomainResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*organisationSSODomainResource)(nil)
	_ resource.Resource                = (*organisationSSODomainVerificationResource)(nil)
	_ resource.ResourceWithConfigure   = (*organisationSSODomainVerificationResource)(nil)
	_ resource.ResourceWithImportState = (*organisationSSODomainVerificationResource)(nil)
)

type organisationSSODomainResource struct {
	configuredClient
}

type organisationSSODomainModel struct {
	ID           types.String `tfsdk:"id"`
	Domain       types.String `tfsdk:"domain"`
	AllowRemoval types.Bool   `tfsdk:"allow_removal_while_enabled"`
	RecordName   types.String `tfsdk:"verification_record_name"`
	RecordValue  types.String `tfsdk:"verification_record_value"`
}

// NewOrganisationSSODomainResource returns the ankra_organisation_sso_domain
// resource.
func NewOrganisationSSODomainResource() resource.Resource {
	return &organisationSSODomainResource{}
}

func (domainResource *organisationSSODomainResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_organisation_sso_domain"
}

func (domainResource *organisationSSODomainResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	response.Schema = schema.Schema{
		MarkdownDescription: "An email domain the organisation claims for its single sign-on connection. The identity provider signs in only people whose " +
			"address is on a domain the organisation has proved. The resource exports the TXT record that proves it; publish it, then verify the " +
			"domain with `ankra_organisation_sso_domain_verification`. `example.com` does not cover `sub.example.com`, and public email providers " +
			"cannot be claimed.\n\n" +
			"**Destroying the resource stops people on that domain from signing in through the identity provider.** Active members on it become " +
			"ordinary members and need another way to sign in; suspended ones stay suspended. So while single sign-on is switched on, the plan warns " +
			"and the apply refuses to remove or replace a verified domain. Switch single sign-on off first, or, to drop one of several domains, set " +
			"`allow_removal_while_enabled = true`, apply, and then remove it. The platform always refuses to remove the last verified domain " +
			"while single sign-on is switched on.\n\n" +
			"It needs the connection, so refer to it or use `depends_on`, and the same token as `ankra_organisation_sso_connection`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{MarkdownDescription: "Identifier of the claim.", Computed: true, PlanModifiers: keep},
			"domain": schema.StringAttribute{
				MarkdownDescription: "Email domain in lower case, such as `example.com`. Changing it replaces the claim.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{deployPatternValidator{subject: "domain", pattern: ssoDomainPattern}},
			},
			"allow_removal_while_enabled": ssoRemovalWhileEnabledAttribute(),
			"verification_record_name":    schema.StringAttribute{MarkdownDescription: "Full name of the TXT record to publish.", Computed: true, PlanModifiers: keep},
			"verification_record_value": schema.StringAttribute{
				MarkdownDescription: "Value of the TXT record. It changes when an owner moves the connection to another identity provider.",
				Computed:            true,
				PlanModifiers:       keep,
			},
		},
	}
}

func ssoFindDomain(settings *client.SSOSettings, isWanted func(client.SSODomain) bool) *client.SSODomain {
	for index := range settings.Domains {
		if isWanted(settings.Domains[index]) {
			return &settings.Domains[index]
		}
	}
	return nil
}

func organisationSSODomainApply(model *organisationSSODomainModel, domain client.SSODomain) {
	model.ID, model.Domain = types.StringValue(domain.ID), types.StringValue(domain.Domain)
	model.RecordName, model.RecordValue = types.StringValue(domain.VerificationRecordName), types.StringValue(domain.VerificationRecordValue)
}

// ssoIsVerifiedInUse reports whether members sign in through the claim.
func ssoIsVerifiedInUse(settings *client.SSOSettings, claimID string) bool {
	if settings == nil {
		return false
	}
	claimed := ssoFindDomain(settings, func(domain client.SSODomain) bool { return domain.ID == claimID })
	return claimed != nil && claimed.IsVerified
}

// ModifyPlan warns when a verified domain is about to go while single sign-on
// is switched on. The same apply may switch it off first, so the destroy
// refuses and not the plan.
func (domainResource *organisationSSODomainResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.State.Raw.IsNull() {
		return
	}
	var state, plan organisationSSODomainModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if !request.Plan.Raw.IsNull() {
		response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	}
	if response.Diagnostics.HasError() || plan.Domain.Equal(state.Domain) {
		return
	}
	settings := ssoSettingsWhileEnabled(ctx, domainResource.requireOrganisationClient(&response.Diagnostics), &response.Diagnostics)
	if ssoIsVerifiedInUse(settings, state.ID.ValueString()) {
		detail := "Single sign-on is switched on, and members on this domain lose it as their way to sign in."
		if !state.AllowRemoval.ValueBool() {
			detail += " The apply refuses this unless single sign-on is switched off before it gets here, or allow_removal_while_enabled = true was applied."
		}
		response.Diagnostics.AddWarning("People on "+state.Domain.ValueString()+" can no longer sign in through the identity provider", detail)
	}
}

func (domainResource *organisationSSODomainResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := domainResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan organisationSSODomainModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	settings, addError := apiClient.AddSSODomain(ctx, plan.Domain.ValueString())
	if addError != nil {
		response.Diagnostics.AddError("Unable to claim the email domain", cloudDNSAccessErrorText(addError))
		return
	}
	claimed := ssoFindDomain(settings, func(domain client.SSODomain) bool { return domain.Domain == plan.Domain.ValueString() })
	if claimed == nil {
		response.Diagnostics.AddError("Unable to claim the email domain", "The platform did not answer the domain it claimed.")
		return
	}
	organisationSSODomainApply(&plan, *claimed)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (domainResource *organisationSSODomainResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := domainResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state organisationSSODomainModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	settings := ssoReadConnection(ctx, apiClient, response)
	if settings == nil {
		return
	}
	claimed := ssoFindDomain(settings, func(domain client.SSODomain) bool { return domain.ID == state.ID.ValueString() })
	if claimed == nil {
		response.State.RemoveResource(ctx)
		return
	}
	organisationSSODomainApply(&state, *claimed)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Update only records allow_removal_while_enabled: the domain replaces the
// claim.
func (domainResource *organisationSSODomainResource) Update(_ context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	response.State.Raw = request.Plan.Raw
}

// Delete drops the claim.
func (domainResource *organisationSSODomainResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := domainResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state organisationSSODomainModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	if !state.AllowRemoval.ValueBool() {
		settings := ssoSettingsWhileEnabled(ctx, apiClient, &response.Diagnostics)
		if response.Diagnostics.HasError() {
			return
		}
		if ssoIsVerifiedInUse(settings, state.ID.ValueString()) {
			response.Diagnostics.AddError("Members sign in through "+state.Domain.ValueString(), "Single sign-on is switched on and this domain is verified. "+
				"Nothing was removed. Set is_enabled = false on ankra_organisation_sso_policy and apply, or put the domain back with "+
				"allow_removal_while_enabled = true, apply, and then remove it.")
			return
		}
	}
	deleteError := apiClient.RemoveSSODomain(ctx, state.ID.ValueString())
	if deleteError == nil {
		return
	}
	if !isFeatureNotEnabled(deleteError) && (deletedWhenNotFound(ctx, deleteError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError()) {
		return
	}
	response.Diagnostics.AddError("Unable to remove the email domain", cloudDNSAccessErrorText(deleteError))
}

// ImportState imports by the id of the claim, which the data source
// ankra_organisation_sso lists.
func (domainResource *organisationSSODomainResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), request, response)
}

type organisationSSODomainVerificationResource struct {
	configuredClient
}

type organisationSSODomainVerificationModel struct {
	ID             types.String `tfsdk:"id"`
	DomainID       types.String `tfsdk:"domain_id"`
	TimeoutMinutes types.Int64  `tfsdk:"timeout_minutes"`
}

// NewOrganisationSSODomainVerificationResource returns the
// ankra_organisation_sso_domain_verification resource.
func NewOrganisationSSODomainVerificationResource() resource.Resource {
	return &organisationSSODomainVerificationResource{}
}

func (verification *organisationSSODomainVerificationResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_organisation_sso_domain_verification"
}

func (verification *organisationSSODomainVerificationResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "Verifies an email domain claimed with `ankra_organisation_sso_domain`: it looks for the TXT record until it finds it or the time " +
			"is up. Add `depends_on` for the DNS record, so it is published first. Let `ankra_organisation_sso_policy` depend on this resource: " +
			"single sign-on cannot be switched on without a verified domain.\n\n" +
			"When a domain loses its verification, the next plan verifies it again. Destroying the resource changes nothing: the domain stays verified " +
			"until `ankra_organisation_sso_domain` is destroyed.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the claim.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"domain_id": schema.StringAttribute{
				MarkdownDescription: "`id` of the `ankra_organisation_sso_domain`. Changing it replaces the resource.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 64}},
			},
			"timeout_minutes": schema.Int64Attribute{
				MarkdownDescription: "How long to look for the record, 0 to 60 minutes. 0 looks once. Defaults to 10.",
				Optional:            true, Computed: true, Default: int64default.StaticInt64(10),
				Validators: []validator.Int64{alertDNSRangeValidator{minimum: 0, maximum: 60}},
			},
		},
	}
}

func (verification *organisationSSODomainVerificationResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := verification.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan organisationSSODomainVerificationModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	deadline := time.Now().Add(time.Duration(plan.TimeoutMinutes.ValueInt64()) * time.Minute)
	for {
		_, verifyError := apiClient.VerifySSODomain(ctx, plan.DomainID.ValueString())
		if verifyError == nil {
			break
		}
		if !ssoIsRecordMissing(verifyError) || time.Now().Add(ssoVerificationPollInterval).After(deadline) {
			response.Diagnostics.AddError("Unable to verify the email domain", cloudDNSAccessErrorText(verifyError))
			return
		}
		select {
		case <-ctx.Done():
			response.Diagnostics.AddError("Unable to verify the email domain", ctx.Err().Error())
			return
		case <-time.After(ssoVerificationPollInterval):
		}
	}
	plan.ID = plan.DomainID
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// ssoIsRecordMissing reports an answer that a later look can change: the
// record is not published yet, or the DNS lookup failed.
func ssoIsRecordMissing(verifyError error) bool {
	var apiError *client.APIError
	return errors.As(verifyError, &apiError) && (apiError.StatusCode == http.StatusUnprocessableEntity || apiError.StatusCode == http.StatusBadGateway)
}

func (verification *organisationSSODomainVerificationResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := verification.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state organisationSSODomainVerificationModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	settings := ssoReadConnection(ctx, apiClient, response)
	if settings == nil {
		return
	}
	claimed := ssoFindDomain(settings, func(domain client.SSODomain) bool { return domain.ID == state.ID.ValueString() })
	if claimed == nil || !claimed.IsVerified {
		response.State.RemoveResource(ctx)
		return
	}
	state.DomainID = state.ID
	if state.TimeoutMinutes.IsNull() {
		state.TimeoutMinutes = types.Int64Value(10)
	}
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Update only records another timeout.
func (verification *organisationSSODomainVerificationResource) Update(_ context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	response.State.Raw = request.Plan.Raw
}

// Delete changes nothing: the domain stays verified.
func (verification *organisationSSODomainVerificationResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

// ImportState imports by the id of the claim.
func (verification *organisationSSODomainVerificationResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), request, response)
}
