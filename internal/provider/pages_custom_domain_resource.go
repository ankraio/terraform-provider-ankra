// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

// pagesCustomDomainsOffNote says that custom domains cannot be added yet.
const pagesCustomDomainsOffNote = "~> **Custom domains are not available for Ankra Pages yet.** Until Ankra switches them on, the platform refuses to add one " +
	"and Terraform shows its answer."

var pagesHostnamePattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

var pagesDNSRecordType = map[string]attr.Type{
	"purpose": types.StringType, "type": types.StringType, "name": types.StringType, "value": types.StringType,
}

var (
	_ resource.Resource                = (*pagesCustomDomainResource)(nil)
	_ resource.ResourceWithConfigure   = (*pagesCustomDomainResource)(nil)
	_ resource.ResourceWithImportState = (*pagesCustomDomainResource)(nil)
	_ resource.Resource                = (*pagesPrimaryDomainResource)(nil)
	_ resource.ResourceWithConfigure   = (*pagesPrimaryDomainResource)(nil)
	_ resource.ResourceWithImportState = (*pagesPrimaryDomainResource)(nil)
)

type pagesCustomDomainResource struct {
	configuredClient
}

type pagesCustomDomainModel struct {
	ID         types.String `tfsdk:"id"`
	SiteName   types.String `tfsdk:"site_name"`
	Hostname   types.String `tfsdk:"hostname"`
	DNSRecords types.List   `tfsdk:"dns_records"`
	IsApex     types.Bool   `tfsdk:"is_apex"`
	Status     types.String `tfsdk:"status"`
	State      types.String `tfsdk:"state"`
	URL        types.String `tfsdk:"url"`
}

// NewPagesCustomDomainResource returns the ankra_pages_custom_domain
// resource, the counterpart of `ankra pages domains add` and `remove`.
func NewPagesCustomDomainResource() resource.Resource {
	return &pagesCustomDomainResource{}
}

func (domainResource *pagesCustomDomainResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_pages_custom_domain"
}

func pagesHostnameAttribute(description string, modifiers ...planmodifier.String) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: description,
		Required:            true,
		PlanModifiers:       modifiers,
		Validators:          []validator.String{deployPatternValidator{subject: "hostname", pattern: pagesHostnamePattern}},
	}
}

func (domainResource *pagesCustomDomainResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "A hostname of your own that an Ankra Pages site answers at. The resource claims the hostname and exports the two DNS records " +
			"that prove it is yours and send it to the site, so the DNS provider of your domain can publish them in the same apply. The platform " +
			"looks for the records by itself, and the hostname serves the site once both are there and it has a certificate; `state` says where " +
			"it stands at each refresh.\n\n" +
			pagesCustomDomainsOffNote + "\n\n" +
			"Destroying the resource takes the hostname off the site, which stops answering there. Remove the DNS records too. Claiming the same " +
			"hostname again gives it a new ownership record.\n\n" +
			"It needs `applications.write`.",
		Attributes: map[string]schema.Attribute{
			"id":        clusterSettingsIDAttribute("`<site_name>/<hostname>`."),
			"site_name": pagesSiteNameAttribute(),
			"hostname": pagesHostnameAttribute("The full hostname in lower case, such as `www.example.com`; an internationalised name in its `xn--` form. "+
				"No wildcards. Changing it replaces the resource.", stringplanmodifier.RequiresReplace()),
			"dns_records": schema.ListNestedAttribute{
				MarkdownDescription: "Records to publish, always in this order: the ownership record, then the routing record.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"purpose": schema.StringAttribute{MarkdownDescription: "`ownership` or `routing`.", Computed: true},
					"type": schema.StringAttribute{MarkdownDescription: "`TXT` for ownership; `CNAME` for routing, or `ALIAS` when the hostname is the domain " +
						"itself, which cannot have a CNAME.", Computed: true},
					"name":  schema.StringAttribute{MarkdownDescription: "Full name of the record.", Computed: true},
					"value": schema.StringAttribute{MarkdownDescription: "Its value.", Computed: true},
				}},
			},
			"is_apex": schema.BoolAttribute{MarkdownDescription: "Whether the hostname is a registered domain itself, such as `example.com`.", Computed: true},
			"status":  schema.StringAttribute{MarkdownDescription: "`pending` until both records were found, then `verified`.", Computed: true},
			"state": schema.StringAttribute{MarkdownDescription: "`waiting_for_dns`, `points_elsewhere`, `taken`, `getting_certificate`, `no_certificate` or " +
				"`serving`.", Computed: true},
			"url": schema.StringAttribute{MarkdownDescription: "Address the hostname serves the site at.", Computed: true},
		},
	}
}

func (domainResource *pagesCustomDomainResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := domainResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan pagesCustomDomainModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	siteName, hostname := plan.SiteName.ValueString(), plan.Hostname.ValueString()
	domain, addError := apiClient.AddPagesCustomDomain(ctx, siteName, hostname)
	if addError != nil {
		detail := pagesErrorText(addError)
		if pagesHasCode(addError, client.PagesCodeDomainClaimed) {
			detail += " If it is site " + siteName + ", import it: terraform import <address> " + siteName + "/" + hostname
		}
		response.Diagnostics.AddError("Unable to add the custom domain", detail)
		return
	}
	pagesCustomDomainApply(&plan, *domain)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (domainResource *pagesCustomDomainResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := domainResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pagesCustomDomainModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	domains, readError := apiClient.ListPagesCustomDomains(ctx, state.SiteName.ValueString())
	if readError != nil {
		if !pagesReadGone(ctx, readError, apiClient, response) {
			response.Diagnostics.AddError("Unable to read the site's custom domains", pagesErrorText(readError))
		}
		return
	}
	index := slices.IndexFunc(domains, func(domain client.PagesCustomDomain) bool { return domain.Hostname == state.Hostname.ValueString() })
	if index < 0 {
		response.State.RemoveResource(ctx)
		return
	}
	pagesCustomDomainApply(&state, domains[index])
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Update is never called with a change: every argument replaces the claim.
func (domainResource *pagesCustomDomainResource) Update(_ context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	response.State.Raw = request.Plan.Raw
}

// Delete takes the hostname off the site.
func (domainResource *pagesCustomDomainResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := domainResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pagesCustomDomainModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	pagesDeleteFailed(ctx, "Unable to remove the custom domain", apiClient.RemovePagesCustomDomain(ctx, state.SiteName.ValueString(), state.Hostname.ValueString()),
		apiClient, request.Private, &response.Diagnostics)
}

// ImportState imports by "<site_name>/<hostname>".
func (domainResource *pagesCustomDomainResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	pagesImportHostname(ctx, request, response)
}

func pagesImportHostname(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	parts, splitError := applicationSplitImportID(request.ID, "site_name", "hostname")
	if splitError != nil {
		response.Diagnostics.AddError("Invalid import ID", splitError.Error())
		return
	}
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), request.ID)...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("site_name"), parts[0])...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("hostname"), strings.ToLower(parts[1]))...)
}

func pagesCustomDomainApply(model *pagesCustomDomainModel, domain client.PagesCustomDomain) {
	records := make([]attr.Value, 0, len(domain.DNSRecords))
	for _, purpose := range []string{"ownership", "routing"} {
		for _, record := range domain.DNSRecords {
			if record.Purpose == purpose {
				records = append(records, types.ObjectValueMust(pagesDNSRecordType, map[string]attr.Value{
					"purpose": types.StringValue(record.Purpose), "type": types.StringValue(record.Type),
					"name": types.StringValue(record.Name), "value": types.StringValue(record.Value),
				}))
			}
		}
	}
	model.ID = types.StringValue(model.SiteName.ValueString() + "/" + model.Hostname.ValueString())
	model.DNSRecords = types.ListValueMust(types.ObjectType{AttrTypes: pagesDNSRecordType}, records)
	model.IsApex = types.BoolValue(domain.IsApex)
	model.Status = types.StringValue(domain.Status)
	model.State = types.StringValue(domain.State)
	model.URL = types.StringValue(domain.URL)
}

type pagesPrimaryDomainResource struct {
	configuredClient
}

type pagesPrimaryDomainModel struct {
	ID       types.String `tfsdk:"id"`
	SiteName types.String `tfsdk:"site_name"`
	Hostname types.String `tfsdk:"hostname"`
}

// NewPagesPrimaryDomainResource returns the ankra_pages_primary_domain
// resource, the counterpart of `ankra pages domains primary`.
func NewPagesPrimaryDomainResource() resource.Resource {
	return &pagesPrimaryDomainResource{}
}

func (primaryResource *pagesPrimaryDomainResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_pages_primary_domain"
}

func (primaryResource *pagesPrimaryDomainResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "The custom domain that visitors of an Ankra Pages site's other addresses are sent to. The hostname must serve the site first: " +
			"its DNS records must be found and its certificate issued, which takes a few minutes after `ankra_pages_custom_domain` is " +
			"created. Until then the platform refuses it; apply again once its `state` is `serving`.\n\n" +
			pagesCustomDomainsOffNote + "\n\n" +
			"Creating it while another hostname is chosen is refused, so import it first. Destroying it sends visitors nowhere: each address serves " +
			"the site itself again.\n\n" +
			"It needs `applications.write`.",
		Attributes: map[string]schema.Attribute{
			"id":        clusterSettingsIDAttribute("The site name."),
			"site_name": pagesSiteNameAttribute(),
			"hostname":  pagesHostnameAttribute("One of the site's custom domains. Changing it sends visitors to the new one, without a replacement."),
		},
	}
}

func pagesPrimaryHostname(domains []client.PagesCustomDomain) string {
	for _, domain := range domains {
		if domain.IsPrimary {
			return domain.Hostname
		}
	}
	return ""
}

func (primaryResource *pagesPrimaryDomainResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := primaryResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan pagesPrimaryDomainModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	siteName, hostname := plan.SiteName.ValueString(), plan.Hostname.ValueString()
	domains, readError := apiClient.ListPagesCustomDomains(ctx, siteName)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the site's custom domains", pagesErrorText(readError))
		return
	}
	if primary := pagesPrimaryHostname(domains); primary != "" {
		var changes storedSettingChanges
		changes.add("hostname", quotedSetting(&primary), quotedSetting(&hostname))
		if refuseCreateOverStoredSettings(&response.Diagnostics, "a primary domain for site "+siteName, "terraform import <address> "+siteName, changes) {
			return
		}
	} else if setError := apiClient.SetPagesPrimaryDomain(ctx, siteName, hostname); setError != nil {
		response.Diagnostics.AddError("Unable to choose the primary domain", pagesPrimaryErrorText(setError))
		return
	}
	plan.ID = plan.SiteName
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func pagesPrimaryErrorText(requestError error) string {
	text := pagesErrorText(requestError)
	if pagesHasCode(requestError, client.PagesCodeDomainNotServing) {
		text += " Publish the dns_records of its ankra_pages_custom_domain and apply again once its state is serving."
	}
	return text
}

func (primaryResource *pagesPrimaryDomainResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := primaryResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pagesPrimaryDomainModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	domains, readError := apiClient.ListPagesCustomDomains(ctx, state.SiteName.ValueString())
	if readError != nil {
		if !pagesReadGone(ctx, readError, apiClient, response) {
			response.Diagnostics.AddError("Unable to read the site's custom domains", pagesErrorText(readError))
		}
		return
	}
	primary := pagesPrimaryHostname(domains)
	if primary == "" {
		response.State.RemoveResource(ctx)
		return
	}
	state.ID, state.Hostname = state.SiteName, types.StringValue(primary)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (primaryResource *pagesPrimaryDomainResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := primaryResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state pagesPrimaryDomainModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	domains, readError := apiClient.ListPagesCustomDomains(ctx, plan.SiteName.ValueString())
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the site's custom domains", pagesErrorText(readError))
		return
	}
	primary := pagesPrimaryHostname(domains)
	var changes storedSettingChanges
	changes.add("hostname", quotedSetting(&primary), knownStringSetting(state.Hostname))
	if refuseUpdateOverChangedSettings(&response.Diagnostics, "the primary domain of site "+plan.SiteName.ValueString(), changes) {
		return
	}
	if setError := apiClient.SetPagesPrimaryDomain(ctx, plan.SiteName.ValueString(), plan.Hostname.ValueString()); setError != nil {
		response.Diagnostics.AddError("Unable to choose the primary domain", pagesPrimaryErrorText(setError))
		return
	}
	plan.ID = plan.SiteName
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete stops sending visitors to the hostname.
func (primaryResource *pagesPrimaryDomainResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := primaryResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pagesPrimaryDomainModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	pagesDeleteFailed(ctx, "Unable to clear the primary domain", apiClient.ClearPagesPrimaryDomain(ctx, state.SiteName.ValueString(), state.Hostname.ValueString()),
		apiClient, request.Private, &response.Diagnostics)
}

// ImportState imports by site name.
func (primaryResource *pagesPrimaryDomainResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	pagesImportSite(ctx, request, response)
}
