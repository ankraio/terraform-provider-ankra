// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ resource.Resource                   = (*organisationDNSZoneWAFHostnameResource)(nil)
	_ resource.ResourceWithConfigure      = (*organisationDNSZoneWAFHostnameResource)(nil)
	_ resource.ResourceWithImportState    = (*organisationDNSZoneWAFHostnameResource)(nil)
	_ resource.ResourceWithValidateConfig = (*organisationDNSZoneWAFHostnameResource)(nil)
)

type organisationDNSZoneWAFHostnameResource struct {
	configuredClient
}

type organisationDNSZoneWAFHostnameModel struct {
	ID          types.String `tfsdk:"id"`
	Zone        types.String `tfsdk:"zone"`
	Hostname    types.String `tfsdk:"hostname"`
	Mode        types.String `tfsdk:"mode"`
	Sensitivity types.String `tfsdk:"sensitivity"`
}

// NewOrganisationDNSZoneWAFHostnameResource returns the
// ankra_organisation_dns_zone_waf_hostname resource, the counterpart of
// `ankra org waf hostname set|remove`.
func NewOrganisationDNSZoneWAFHostnameResource() resource.Resource {
	return &organisationDNSZoneWAFHostnameResource{}
}

func (hostnameWAF *organisationDNSZoneWAFHostnameResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_organisation_dns_zone_waf_hostname"
}

func (hostnameWAF *organisationDNSZoneWAFHostnameResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "One hostname's own edge WAF policy (`ankra org waf hostname set`), set at a hosted zone. It wins over every zone " +
			"policy, needs no DNS record yet and survives external-dns rewriting the hostname's records. Destroy removes the hostname " +
			"policy, so the hostname follows its zones again. " + organisationWAFFlagNote,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "`<zone>/<hostname>`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"zone": organisationWAFZoneAttribute(),
			"hostname": schema.StringAttribute{
				MarkdownDescription: "The zone name or a hostname below it, in lower case without a trailing dot. Changing it replaces the resource.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{alertDNSLowerCaseValidator{}},
			},
			"mode":        organisationWAFModeAttribute(),
			"sensitivity": organisationWAFSensitivityAttribute(),
		},
	}
}

func (hostnameWAF *organisationDNSZoneWAFHostnameResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var config organisationDNSZoneWAFHostnameModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	organisationWAFValidateHostname(config.Hostname, config.Zone, &response.Diagnostics)
}

func (hostnameWAF *organisationDNSZoneWAFHostnameResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	var plan organisationDNSZoneWAFHostnameModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if hostnameWAF.write(ctx, &plan, &response.Diagnostics) {
		response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
		response.Diagnostics.Append(trackScope(ctx, hostnameWAF.client, response.Private)...)
	}
}

func (hostnameWAF *organisationDNSZoneWAFHostnameResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	var plan organisationDNSZoneWAFHostnameModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if hostnameWAF.write(ctx, &plan, &response.Diagnostics) {
		response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	}
}

func (hostnameWAF *organisationDNSZoneWAFHostnameResource) write(ctx context.Context, plan *organisationDNSZoneWAFHostnameModel, diagnostics *diag.Diagnostics) bool {
	apiClient := hostnameWAF.requireClient(diagnostics)
	if apiClient == nil || diagnostics.HasError() {
		return false
	}
	_, writeError := apiClient.SetOrganisationDNSZoneWAFHostname(ctx, plan.Zone.ValueString(), plan.Hostname.ValueString(), client.OrganisationDNSZoneWAFPolicy{
		Mode:        plan.Mode.ValueString(),
		Sensitivity: plan.Sensitivity.ValueString(),
	})
	if writeError != nil {
		diagnostics.AddError("Unable to set the hostname's edge WAF policy", organisationWAFErrorText(writeError))
		return false
	}
	plan.ID = types.StringValue(plan.Zone.ValueString() + "/" + plan.Hostname.ValueString())
	return true
}

func (hostnameWAF *organisationDNSZoneWAFHostnameResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := hostnameWAF.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state organisationDNSZoneWAFHostnameModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	settings, readError := apiClient.GetOrganisationDNSZoneWAF(ctx, state.Zone.ValueString())
	if removeWhenNotFound(ctx, readError, apiClient, response) {
		return
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the hostname's edge WAF policy", organisationWAFErrorText(readError))
		return
	}
	var stored *client.OrganisationDNSZoneWAFHostname
	for index := range settings.Hostnames {
		candidate := &settings.Hostnames[index]
		if client.SameDNSZoneName(candidate.Hostname, state.Hostname.ValueString()) && client.SameDNSZoneName(candidate.SetAtZone, state.Zone.ValueString()) {
			stored = candidate
			break
		}
	}
	if stored == nil {
		response.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(state.Zone.ValueString() + "/" + state.Hostname.ValueString())
	state.Mode = types.StringValue(stored.WAF.Mode)
	state.Sensitivity = types.StringValue(stored.WAF.Sensitivity)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Delete removes the hostname policy set at the zone.
func (hostnameWAF *organisationDNSZoneWAFHostnameResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := hostnameWAF.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state organisationDNSZoneWAFHostnameModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	_, removeError := apiClient.RemoveOrganisationDNSZoneWAFHostname(ctx, state.Zone.ValueString(), state.Hostname.ValueString())
	if removeError == nil || deletedWhenNotFound(ctx, removeError, apiClient, request.Private, &response.Diagnostics) {
		return
	}
	if !response.Diagnostics.HasError() {
		response.Diagnostics.AddError("Unable to remove the hostname's edge WAF policy", organisationWAFErrorText(removeError))
	}
}

// ImportState imports by `<zone>/<hostname>`.
func (hostnameWAF *organisationDNSZoneWAFHostnameResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	parts, splitError := organisationSplitImportID(request.ID, 2, "<zone>/<hostname>")
	if splitError != nil {
		response.Diagnostics.AddError("Invalid import id", splitError.Error())
		return
	}
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), request.ID)...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("zone"), parts[0])...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("hostname"), parts[1])...)
}
