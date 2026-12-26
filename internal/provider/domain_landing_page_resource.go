// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

const (
	domainLandingPageID     = "domain_landing_page"
	domainLandingLogoID     = "domain_landing_page_logo"
	domainLandingLogoLimit  = 256 * 1024
	domainLandingModeAnkra  = "ankra"
	domainLandingModeCustom = "custom"
	domainLandingModePages  = "pages"
	domainLandingModeOff    = "off"
)

var domainLandingButtonType = map[string]attr.Type{"label": types.StringType, "url": types.StringType}

var domainLandingAccentPattern = regexp.MustCompile(`^#[0-9a-f]{6}$`)

var (
	_ resource.Resource                   = (*domainLandingPageResource)(nil)
	_ resource.ResourceWithConfigure      = (*domainLandingPageResource)(nil)
	_ resource.ResourceWithImportState    = (*domainLandingPageResource)(nil)
	_ resource.ResourceWithValidateConfig = (*domainLandingPageResource)(nil)
	_ resource.Resource                   = (*domainLandingLogoResource)(nil)
	_ resource.ResourceWithConfigure      = (*domainLandingLogoResource)(nil)
	_ resource.ResourceWithImportState    = (*domainLandingLogoResource)(nil)
)

type domainLandingPageResource struct {
	configuredClient
}

type domainLandingButtonModel struct {
	Label types.String `tfsdk:"label"`
	URL   types.String `tfsdk:"url"`
}

type domainLandingPageModel struct {
	ID             types.String `tfsdk:"id"`
	Mode           types.String `tfsdk:"mode"`
	Headline       types.String `tfsdk:"headline"`
	Paragraph      types.String `tfsdk:"paragraph"`
	Buttons        types.List   `tfsdk:"buttons"`
	Accent         types.String `tfsdk:"accent"`
	PoweredByAnkra types.Bool   `tfsdk:"powered_by_ankra"`
	PagesSite      types.String `tfsdk:"pages_site"`
}

// NewDomainLandingPageResource returns the ankra_domain_landing_page
// resource.
func NewDomainLandingPageResource() resource.Resource {
	return &domainLandingPageResource{}
}

func (landingPage *domainLandingPageResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_domain_landing_page"
}

func (landingPage *domainLandingPageResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "What the domains an organisation bought through Ankra show until they point somewhere. An organisation has one landing page, so " +
			"declare the resource once; a domain can still have a setting of its own. The logo is `ankra_domain_landing_page_logo`.\n\n" +
			"Creating the resource over saved settings that differ is refused, so import them first. Destroying it puts Ankra's own page back and " +
			"clears the text, buttons, accent and Pages site. The logo stays.\n\n" +
			"Reading needs membership of the organisation; changing it needs `ai.manage`. Buying domains must be switched on for the organisation. " +
			"Terraform buys no domains.",
		Attributes: map[string]schema.Attribute{
			"id": clusterSettingsIDAttribute("Always `domain_landing_page`."),
			"mode": schema.StringAttribute{
				MarkdownDescription: "`ankra` for Ankra's own page, `custom` for your text and buttons, `pages` for one of your Ankra Pages sites, or `off` for " +
					"no page.",
				Required: true,
				Validators: []validator.String{organisationStringOneOf{values: []string{
					domainLandingModeAnkra, domainLandingModeCustom, domainLandingModePages, domainLandingModeOff}}},
			},
			"headline": schema.StringAttribute{
				MarkdownDescription: "Headline of a custom page, at most 80 characters.",
				Optional:            true,
				Validators:          []validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 80}},
			},
			"paragraph": schema.StringAttribute{
				MarkdownDescription: "Text of a custom page, at most 280 characters.",
				Optional:            true,
				Validators:          []validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 280}},
			},
			"buttons": schema.ListNestedAttribute{
				MarkdownDescription: "Buttons of a custom page, at most 2.",
				Optional:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"label": schema.StringAttribute{MarkdownDescription: "Text of the button, at most 32 characters.", Required: true,
						Validators: []validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 32}}},
					"url": schema.StringAttribute{MarkdownDescription: "An `https` address.", Required: true,
						Validators: []validator.String{alertDNSTrimmedValidator{}}},
				}},
			},
			"accent": schema.StringAttribute{
				MarkdownDescription: "Accent colour of a custom page as `#rrggbb` in lower case. The platform refuses one that is hard to read.",
				Optional:            true,
				Validators:          []validator.String{deployPatternValidator{subject: "accent", pattern: domainLandingAccentPattern}},
			},
			"powered_by_ankra": schema.BoolAttribute{
				MarkdownDescription: "Whether a custom page says that Ankra runs it. Defaults to `true`.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(true),
			},
			"pages_site": schema.StringAttribute{
				MarkdownDescription: "Name of the organisation's Ankra Pages site to show. Required with `pages`.",
				Optional:            true,
				Validators:          []validator.String{deployPatternValidator{subject: "site name", pattern: pagesSiteNamePattern}},
			},
		},
	}
}

func (landingPage *domainLandingPageResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var config domainLandingPageModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	if config.Mode.ValueString() == domainLandingModePages && config.PagesSite.IsNull() {
		response.Diagnostics.AddAttributeError(path.Root("pages_site"), "Missing Pages site", "Set pages_site to the site to show with mode = \"pages\".")
	}
	if config.Buttons.IsNull() || config.Buttons.IsUnknown() {
		return
	}
	if count := len(config.Buttons.Elements()); count == 0 || count > 2 {
		response.Diagnostics.AddAttributeError(path.Root("buttons"), "Invalid buttons", "Set 1 or 2 buttons, or leave buttons out.")
	}
	var buttons []domainLandingButtonModel
	response.Diagnostics.Append(config.Buttons.ElementsAs(ctx, &buttons, true)...)
	for index, button := range buttons {
		if button.URL.IsNull() || button.URL.IsUnknown() {
			continue
		}
		address, parseError := url.Parse(button.URL.ValueString())
		if parseError != nil || address.Scheme != "https" || address.Host == "" {
			response.Diagnostics.AddAttributeError(path.Root("buttons").AtListIndex(index).AtName("url"), "Invalid button address", "A button needs an https address.")
		}
	}
}

func domainLandingFromModel(ctx context.Context, model domainLandingPageModel, diagnostics *diag.Diagnostics) client.DomainLandingSettings {
	settings := client.DomainLandingSettings{
		Mode: model.Mode.ValueString(), Headline: model.Headline.ValueString(), Paragraph: model.Paragraph.ValueString(),
		Buttons: []client.DomainLandingButton{}, Accent: stringPointer(model.Accent), PoweredByAnkra: model.PoweredByAnkra.ValueBool(),
		PagesSite: stringPointer(model.PagesSite),
	}
	if model.Buttons.IsNull() || model.Buttons.IsUnknown() {
		return settings
	}
	var buttons []domainLandingButtonModel
	diagnostics.Append(model.Buttons.ElementsAs(ctx, &buttons, false)...)
	for _, button := range buttons {
		settings.Buttons = append(settings.Buttons, client.DomainLandingButton{Label: button.Label.ValueString(), URL: button.URL.ValueString()})
	}
	return settings
}

func domainLandingChanges(stored, configured client.DomainLandingSettings) storedSettingChanges {
	text := func(value string) string { return knownStringSetting(optionalString(value)) }
	buttons := func(values []client.DomainLandingButton) string {
		if len(values) == 0 {
			return storedSettingNotSet
		}
		encoded, _ := json.Marshal(values)
		return string(encoded)
	}
	var changes storedSettingChanges
	changes.add("mode", text(stored.Mode), text(configured.Mode))
	changes.add("headline", text(stored.Headline), text(configured.Headline))
	changes.add("paragraph", text(stored.Paragraph), text(configured.Paragraph))
	changes.add("buttons", buttons(stored.Buttons), buttons(configured.Buttons))
	changes.add("accent", text(clusterSettingsValueOr(stored.Accent, "")), text(clusterSettingsValueOr(configured.Accent, "")))
	changes.add("powered_by_ankra", boolSetting(stored.PoweredByAnkra), boolSetting(configured.PoweredByAnkra))
	changes.add("pages_site", text(clusterSettingsValueOr(stored.PagesSite, "")), text(clusterSettingsValueOr(configured.PagesSite, "")))
	return changes
}

func domainLandingErrorText(requestError error) string {
	if isFeatureNotEnabled(requestError) {
		return "Buying domains is not switched on for this organisation, so it has no domain landing page. Nothing was changed."
	}
	return cloudDNSAccessErrorText(requestError)
}

func (landingPage *domainLandingPageResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := landingPage.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan domainLandingPageModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	configured := domainLandingFromModel(ctx, plan, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetDomainLandingSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the domain landing page", domainLandingErrorText(readError))
		return
	}
	changes := domainLandingChanges(stored.DomainLandingSettings, configured)
	if stored.UpdatedAt != nil && refuseCreateOverStoredSettings(&response.Diagnostics, "a domain landing page for this organisation",
		"terraform import <address> "+domainLandingPageID, changes) {
		return
	}
	if stored.UpdatedAt == nil {
		if setError := apiClient.SetDomainLandingSettings(ctx, configured); setError != nil {
			response.Diagnostics.AddError("Unable to set the domain landing page", domainLandingErrorText(setError))
			return
		}
	}
	plan.ID = types.StringValue(domainLandingPageID)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (landingPage *domainLandingPageResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := landingPage.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state domainLandingPageModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetDomainLandingSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the domain landing page", domainLandingErrorText(readError))
		return
	}
	buttons := make([]domainLandingButtonModel, 0, len(stored.Buttons))
	for _, button := range stored.Buttons {
		buttons = append(buttons, domainLandingButtonModel{Label: types.StringValue(button.Label), URL: types.StringValue(button.URL)})
	}
	buttonType := types.ObjectType{AttrTypes: domainLandingButtonType}
	state.Buttons = types.ListNull(buttonType)
	if len(buttons) > 0 {
		listed, diagnostics := types.ListValueFrom(ctx, buttonType, buttons)
		response.Diagnostics.Append(diagnostics...)
		state.Buttons = listed
	}
	state.ID, state.Mode = types.StringValue(domainLandingPageID), types.StringValue(stored.Mode)
	state.Headline, state.Paragraph = optionalString(stored.Headline), optionalString(stored.Paragraph)
	state.Accent = optionalString(clusterSettingsValueOr(stored.Accent, ""))
	state.PoweredByAnkra = types.BoolValue(stored.PoweredByAnkra)
	state.PagesSite = optionalString(clusterSettingsValueOr(stored.PagesSite, ""))
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (landingPage *domainLandingPageResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := landingPage.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state domainLandingPageModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	configured, inState := domainLandingFromModel(ctx, plan, &response.Diagnostics), domainLandingFromModel(ctx, state, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetDomainLandingSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the domain landing page", domainLandingErrorText(readError))
		return
	}
	if refuseUpdateOverChangedSettings(&response.Diagnostics, "the domain landing page", domainLandingChanges(stored.DomainLandingSettings, inState)) {
		return
	}
	if setError := apiClient.SetDomainLandingSettings(ctx, configured); setError != nil {
		response.Diagnostics.AddError("Unable to set the domain landing page", domainLandingErrorText(setError))
		return
	}
	plan.ID = types.StringValue(domainLandingPageID)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete puts Ankra's own page back. The logo stays.
func (landingPage *domainLandingPageResource) Delete(ctx context.Context, _ resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := landingPage.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	if setError := apiClient.SetDomainLandingSettings(ctx, client.DomainLandingSettings{Mode: domainLandingModeAnkra, PoweredByAnkra: true}); setError != nil {
		response.Diagnostics.AddError("Unable to put Ankra's landing page back", domainLandingErrorText(setError))
	}
}

// ImportState imports the organisation's landing page; any id does.
func (landingPage *domainLandingPageResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, response *resource.ImportStateResponse) {
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), domainLandingPageID)...)
}

type domainLandingLogoResource struct {
	configuredClient
}

type domainLandingLogoModel struct {
	ID            types.String `tfsdk:"id"`
	ContentBase64 types.String `tfsdk:"content_base64"`
	ContentType   types.String `tfsdk:"content_type"`
	ContentSHA256 types.String `tfsdk:"content_sha256"`
}

// NewDomainLandingLogoResource returns the ankra_domain_landing_page_logo
// resource.
func NewDomainLandingLogoResource() resource.Resource {
	return &domainLandingLogoResource{}
}

func (logoResource *domainLandingLogoResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_domain_landing_page_logo"
}

func (logoResource *domainLandingLogoResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "The logo of the organisation's custom domain landing page (`ankra_domain_landing_page`): a PNG, WebP or SVG image of at most " +
			"256 KiB. The platform refuses an SVG with scripts, event handlers or outside links.\n\n" +
			"Creating it over another stored logo is refused, so import it first. A logo replaced outside Terraform shows as a change to " +
			"`content_base64`. Destroying the resource removes the logo.\n\n" +
			"It needs `ai.manage`, and buying domains switched on for the organisation.",
		Attributes: map[string]schema.Attribute{
			"id": clusterSettingsIDAttribute("Always `domain_landing_page_logo`."),
			"content_base64": schema.StringAttribute{
				MarkdownDescription: "The image, base64-encoded; typically `filebase64(\"logo.svg\")`.",
				Required:            true,
			},
			"content_type": schema.StringAttribute{
				MarkdownDescription: "`image/png`, `image/webp` or `image/svg+xml`; it must match the image.",
				Required:            true,
				Validators:          []validator.String{organisationStringOneOf{values: []string{"image/png", "image/webp", "image/svg+xml"}}},
			},
			"content_sha256": schema.StringAttribute{MarkdownDescription: "SHA-256 of the image, hex-encoded.", Computed: true},
		},
	}
}

// decodeLogo answers the configured image, or adds why it cannot be uploaded.
func (logoResource *domainLandingLogoResource) decodeLogo(plan domainLandingLogoModel, diagnostics *diag.Diagnostics) []byte {
	image, decodeError := base64.StdEncoding.DecodeString(plan.ContentBase64.ValueString())
	if decodeError != nil || len(image) == 0 || len(image) > domainLandingLogoLimit {
		diagnostics.AddAttributeError(path.Root("content_base64"), "Invalid logo", "The logo must be a base64-encoded image of at most 256 KiB.")
		return nil
	}
	return image
}

func (logoResource *domainLandingLogoResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := logoResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan domainLandingLogoModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	image := logoResource.decodeLogo(plan, &response.Diagnostics)
	if image == nil {
		return
	}
	digest := stackProfileLogoDigest(image)
	stored, readError := apiClient.GetDomainLandingSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the landing page logo", domainLandingErrorText(readError))
		return
	}
	if stored.Logo != nil {
		var changes storedSettingChanges
		changes.add("content_type", quotedSetting(&stored.Logo.ContentType), knownStringSetting(plan.ContentType))
		changes.add("content_sha256", stored.Logo.SHA256, digest)
		if refuseCreateOverStoredSettings(&response.Diagnostics, "a landing page logo", "terraform import <address> "+domainLandingLogoID, changes) {
			return
		}
	} else if uploadError := apiClient.SetDomainLandingLogo(ctx, image, plan.ContentType.ValueString()); uploadError != nil {
		response.Diagnostics.AddError("Unable to upload the landing page logo", domainLandingErrorText(uploadError))
		return
	}
	plan.ID, plan.ContentSHA256 = types.StringValue(domainLandingLogoID), types.StringValue(digest)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (logoResource *domainLandingLogoResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := logoResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state domainLandingLogoModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetDomainLandingSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the landing page logo", domainLandingErrorText(readError))
		return
	}
	if stored.Logo == nil {
		response.State.RemoveResource(ctx)
		return
	}
	if stored.Logo.SHA256 != stackProfileLogoConfiguredDigest(state.ContentBase64) {
		image, imageError := apiClient.GetDomainLandingLogo(ctx)
		if imageError != nil {
			response.Diagnostics.AddError("Unable to read the landing page logo", cloudDNSAccessErrorText(imageError))
			return
		}
		state.ContentBase64 = types.StringValue(base64.StdEncoding.EncodeToString(image))
	}
	state.ID, state.ContentType = types.StringValue(domainLandingLogoID), types.StringValue(stored.Logo.ContentType)
	state.ContentSHA256 = types.StringValue(stored.Logo.SHA256)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (logoResource *domainLandingLogoResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := logoResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan domainLandingLogoModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	image := logoResource.decodeLogo(plan, &response.Diagnostics)
	if image == nil {
		return
	}
	if uploadError := apiClient.SetDomainLandingLogo(ctx, image, plan.ContentType.ValueString()); uploadError != nil {
		response.Diagnostics.AddError("Unable to upload the landing page logo", domainLandingErrorText(uploadError))
		return
	}
	plan.ID, plan.ContentSHA256 = types.StringValue(domainLandingLogoID), types.StringValue(stackProfileLogoDigest(image))
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete removes the logo.
func (logoResource *domainLandingLogoResource) Delete(ctx context.Context, _ resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := logoResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	if deleteError := apiClient.DeleteDomainLandingLogo(ctx); deleteError != nil {
		response.Diagnostics.AddError("Unable to remove the landing page logo", domainLandingErrorText(deleteError))
	}
}

// ImportState imports the organisation's logo; any id does.
func (logoResource *domainLandingLogoResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, response *resource.ImportStateResponse) {
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), domainLandingLogoID)...)
}
