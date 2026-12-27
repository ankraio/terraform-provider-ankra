// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"net/netip"
	"regexp"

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

var pagesSiteNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func pagesSiteNameAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "Name of the Ankra Pages site, such as `handbook`. The site must exist: `ankra pages deploy` makes one. Changing it replaces the resource.",
		Required:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
		Validators:          []validator.String{deployPatternValidator{subject: "site name", pattern: pagesSiteNamePattern}},
	}
}

// pagesIsOff reports whether requestError says that Ankra Pages, or the part
// of it the route serves, is off, which says nothing about the object.
func pagesIsOff(requestError error) bool {
	code, _, _ := client.PagesRefusal(requestError)
	return code == client.PagesCodeCustomDomainsUnavailable || code == client.PagesCodeSharingUnavailable || isFeatureNotEnabled(requestError)
}

func pagesHasCode(requestError error, wanted string) bool {
	code, _, isRefusal := client.PagesRefusal(requestError)
	return isRefusal && code == wanted
}

func pagesErrorText(requestError error) string {
	if _, message, isRefusal := client.PagesRefusal(requestError); isRefusal && message != "" {
		return message
	}
	if isFeatureNotEnabled(requestError) {
		return "The platform does not serve this part of Ankra Pages yet. Nothing was changed."
	}
	return cloudDNSAccessErrorText(requestError)
}

// pagesReadGone removes the resource from state when the site or the object
// is gone, and reports whether it did. A feature that is off keeps it.
func pagesReadGone(ctx context.Context, readError error, apiClient *client.Client, response *resource.ReadResponse) bool {
	return !pagesIsOff(readError) && removeWhenNotFound(ctx, readError, apiClient, response)
}

func pagesDeleteFailed(ctx context.Context, summary string, deleteError error, apiClient *client.Client, private privateStateReader, diagnostics *diag.Diagnostics) {
	if deleteError == nil {
		return
	}
	if !pagesIsOff(deleteError) && (deletedWhenNotFound(ctx, deleteError, apiClient, private, diagnostics) || diagnostics.HasError()) {
		return
	}
	diagnostics.AddError(summary, pagesErrorText(deleteError))
}

func pagesImportSite(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), request.ID)...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("site_name"), request.ID)...)
}

// pagesNetworks spells each network the way the platform takes it.
func pagesNetworks(networks []string) []string {
	spelled := make([]string, 0, len(networks))
	for _, network := range networks {
		if prefix, parseError := netip.ParsePrefix(network); parseError == nil {
			network = prefix.String()
		}
		spelled = append(spelled, network)
	}
	return spelled
}

// pagesNetworksValidator takes networks in CIDR form with no address bits
// past the prefix, spelled as the platform answers them, so a plan after the
// apply is empty.
type pagesNetworksValidator struct {
	isEmptyRefused bool
}

func (pagesNetworksValidator) Description(_ context.Context) string {
	return "each entry must be a network in CIDR form, such as 203.0.113.0/24"
}

func (networksValidator pagesNetworksValidator) MarkdownDescription(ctx context.Context) string {
	return networksValidator.Description(ctx)
}

func (networksValidator pagesNetworksValidator) ValidateSet(ctx context.Context, request validator.SetRequest, response *validator.SetResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	if networksValidator.isEmptyRefused && len(request.ConfigValue.Elements()) == 0 {
		response.Diagnostics.AddAttributeError(request.Path, "No networks", "Name at least one network. To open the site from anywhere, remove the resource.")
	}
	for _, element := range request.ConfigValue.Elements() {
		text, isString := element.(types.String)
		if !isString || text.IsNull() || text.IsUnknown() {
			continue
		}
		prefix, parseError := netip.ParsePrefix(text.ValueString())
		switch {
		case parseError != nil:
			response.Diagnostics.AddAttributeError(request.Path, "Invalid network", text.String()+" is not a network. "+networksValidator.Description(ctx)+".")
		case prefix.Masked().String() != text.ValueString():
			response.Diagnostics.AddAttributeError(request.Path, "Invalid network", "Write "+text.String()+" as \""+prefix.Masked().String()+"\".")
		}
	}
}
