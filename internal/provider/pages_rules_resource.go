// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

const pagesRulesID = "pages_rules"

var (
	_ resource.Resource                   = (*pagesRulesResource)(nil)
	_ resource.ResourceWithConfigure      = (*pagesRulesResource)(nil)
	_ resource.ResourceWithImportState    = (*pagesRulesResource)(nil)
	_ resource.ResourceWithValidateConfig = (*pagesRulesResource)(nil)
)

type pagesRulesResource struct {
	configuredClient
}

type pagesRulesModel struct {
	ID               types.String `tfsdk:"id"`
	PublicBy         types.String `tfsdk:"public_by"`
	GuestsBy         types.String `tfsdk:"guests_by"`
	GuestDomains     types.Set    `tfsdk:"guest_domains"`
	GuestLongestDays types.Int64  `tfsdk:"guest_longest_days"`
	UnholdBy         types.String `tfsdk:"unhold_by"`
	Networks         types.Set    `tfsdk:"networks"`
	DefaultAudience  types.String `tfsdk:"default_audience"`
}

// pagesRule is one rule of a model: its value as the platform takes it, and
// as an error shows it. isSet is false when the configuration leaves it out.
type pagesRule struct {
	key   string
	value any
	text  string
	isSet bool
}

// NewPagesRulesResource returns the ankra_pages_rules resource, the
// counterpart of `ankra pages rules set`.
func NewPagesRulesResource() resource.Resource {
	return &pagesRulesResource{}
}

func (rulesResource *pagesRulesResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_pages_rules"
}

func (rulesResource *pagesRulesResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	keepString := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	keepSet := []planmodifier.Set{setplanmodifier.UseStateForUnknown()}
	who := func(description string) schema.StringAttribute {
		return schema.StringAttribute{
			MarkdownDescription: description + " `publishers` (anyone who can deploy the site), `admins` (owners and admins) or `nobody`.",
			Optional:            true, Computed: true, PlanModifiers: keepString,
			Validators: []validator.String{organisationStringOneOf{values: []string{"publishers", "admins", "nobody"}}},
		}
	}
	response.Schema = schema.Schema{
		MarkdownDescription: "The rules an organisation holds all of its Ankra Pages sites to. An organisation has one set of rules, so declare the resource " +
			"once. A rule you leave out stays as it is stored.\n\n" +
			"**The first rule an organisation saves puts all seven in force**, the ones you leave out with Ankra's defaults: `public_by` and " +
			"`guests_by` `publishers`, `unhold_by` `admins`, `guest_longest_days` 90, `default_audience` `organisation`, and no limit on guest " +
			"domains or networks.\n\n" +
			"A stricter rule closes nothing that is already open. After an apply, a warning names the sites and guests that break the rules, and the " +
			"sites nobody can open any more. `ankra pages rules set <rule> <value> --dry-run` shows that before a change.\n\n" +
			"Rules are saved one at a time. If one is refused, the ones before it stay in force and in state, and the error names them. When that happens " +
			"while the resource is created, Terraform marks it as tainted: correct the rule, run `terraform untaint <address>` and apply again.\n\n" +
			"Creating the resource over rules in force that differ from the configuration is refused, so import them first. **Destroying it changes " +
			"nothing**: the rules stay in force, because putting the defaults back could open sites the rules keep closed.\n\n" +
			"Changing rules needs `organisation.manage` for the whole organisation, and site sharing switched on for it.",
		Attributes: map[string]schema.Attribute{
			"id":        clusterSettingsIDAttribute("Always `pages_rules`."),
			"public_by": who("Who may open a site to anyone, with the link or with a password:"),
			"guests_by": who("Who may share a site with guests outside the organisation:"),
			"guest_domains": schema.SetAttribute{
				MarkdownDescription: "Email domains guests may come from, in lower case. An empty set allows any.",
				Optional:            true, Computed: true, ElementType: types.StringType, PlanModifiers: keepSet,
				Validators: []validator.Set{pagesGuestDomainsValidator{}},
			},
			"guest_longest_days": schema.Int64Attribute{
				MarkdownDescription: "The longest a guest keeps access, `30` or `90` days.",
				Optional:            true, Computed: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
				Validators: []validator.Int64{pagesLongestDaysValidator{}},
			},
			"unhold_by": who("Who may put a version live that is held over what looks like a secret in it:"),
			"networks": schema.SetAttribute{
				MarkdownDescription: "Networks every site opens from, in CIDR form such as `203.0.113.0/24`. An empty set is anywhere. The platform refuses IPv6 " +
					"networks alone. `ankra_pages_site_networks` narrows one site further.",
				Optional: true, Computed: true, ElementType: types.StringType, PlanModifiers: keepSet,
				Validators: []validator.Set{pagesNetworksValidator{}},
			},
			"default_audience": schema.StringAttribute{
				MarkdownDescription: "Who opens a new site when its first version does not say: `organisation`, or `named` for only the people it is shared with.",
				Optional:            true, Computed: true, PlanModifiers: keepString,
				Validators: []validator.String{organisationStringOneOf{values: []string{"organisation", "named"}}},
			},
		},
	}
}

func (rulesResource *pagesRulesResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var config pagesRulesModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	if config.PublicBy.IsNull() && config.GuestsBy.IsNull() && config.GuestDomains.IsNull() && config.GuestLongestDays.IsNull() &&
		config.UnholdBy.IsNull() && config.Networks.IsNull() && config.DefaultAudience.IsNull() {
		response.Diagnostics.AddError("No rules", "Set at least one rule.")
	}
}

func pagesRulesFromModel(ctx context.Context, model pagesRulesModel, diagnostics *diag.Diagnostics) []pagesRule {
	text := func(key string, value types.String) pagesRule {
		return pagesRule{key: key, value: value.ValueString(), text: knownStringSetting(value), isSet: !value.IsNull() && !value.IsUnknown()}
	}
	list := func(key string, set types.Set) pagesRule {
		values := append([]string{}, organisationStringsFromSet(ctx, set, diagnostics)...)
		return pagesRule{key: key, value: values, text: listSetting(values), isSet: !set.IsNull() && !set.IsUnknown()}
	}
	return []pagesRule{
		text("public_by", model.PublicBy), text("guests_by", model.GuestsBy), list("guest_domains", model.GuestDomains),
		{key: "guest_longest_days", value: model.GuestLongestDays.ValueInt64(), text: strconv.FormatInt(model.GuestLongestDays.ValueInt64(), 10),
			isSet: !model.GuestLongestDays.IsNull() && !model.GuestLongestDays.IsUnknown()},
		text("unhold_by", model.UnholdBy), list("networks", model.Networks), text("default_audience", model.DefaultAudience),
	}
}

func pagesRulesApply(model *pagesRulesModel, rules client.PagesRules) {
	model.ID = types.StringValue(pagesRulesID)
	model.PublicBy, model.GuestsBy = types.StringValue(rules.PublicBy), types.StringValue(rules.GuestsBy)
	model.GuestDomains = organisationSetFromStrings(append([]string{}, rules.GuestDomains...))
	model.GuestLongestDays, model.UnholdBy = types.Int64Value(rules.GuestLongestDays), types.StringValue(rules.UnholdBy)
	model.Networks = organisationSetFromStrings(pagesNetworks(rules.Networks))
	model.DefaultAudience = types.StringValue(rules.DefaultAudience)
}

// pagesRulesChanges is every rule wanted sets that stored has another value for.
func pagesRulesChanges(stored, wanted []pagesRule) storedSettingChanges {
	var changes storedSettingChanges
	for index, rule := range wanted {
		if rule.isSet {
			changes.add(rule.key, stored[index].text, rule.text)
		}
	}
	return changes
}

// save writes the rules one at a time, each against the version the one
// before it made. It answers the rules as the last save left them, nil when
// none was saved, and whether every rule was.
func (rulesResource *pagesRulesResource) save(ctx context.Context, apiClient *client.Client, version int64, rules []pagesRule,
	diagnostics *diag.Diagnostics) (*client.PagesRulesAnswer, bool) {
	var answer *client.PagesRulesAnswer
	saved := []string{}
	for _, rule := range rules {
		changed, setError := apiClient.SetPagesRule(ctx, rule.key, rule.value, version)
		if setError != nil {
			diagnostics.AddError("Unable to change the Pages rule "+rule.key, alreadyWritten(pagesErrorText(setError), saved))
			return answer, false
		}
		answer, version = changed, changed.Version
		saved = append(saved, rule.key)
	}
	return answer, true
}

func (rulesResource *pagesRulesResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := rulesResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan pagesRulesModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	wanted := pagesRulesFromModel(ctx, plan, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	answer, readError := apiClient.GetPagesRules(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the Pages rules", pagesErrorText(readError))
		return
	}
	if answer.InForce {
		var stored pagesRulesModel
		pagesRulesApply(&stored, answer.Rules)
		if refuseCreateOverStoredSettings(&response.Diagnostics, "Pages rules for this organisation", "terraform import <address> "+pagesRulesID,
			pagesRulesChanges(pagesRulesFromModel(ctx, stored, &response.Diagnostics), wanted)) {
			return
		}
	} else {
		configured := []pagesRule{}
		for _, rule := range wanted {
			if rule.isSet {
				configured = append(configured, rule)
			}
		}
		var isSaved bool
		if answer, isSaved = rulesResource.save(ctx, apiClient, answer.Version, configured, &response.Diagnostics); answer == nil {
			return
		}
		if !isSaved {
			response.Diagnostics.AddWarning("The Pages rules are in force and in state",
				"Terraform marks the resource as tainted because not every rule was saved. Correct the rule, run terraform untaint <address> and apply again.")
		}
		pagesRulesWarn(answer, &response.Diagnostics)
	}
	pagesRulesApply(&plan, answer.Rules)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (rulesResource *pagesRulesResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := rulesResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pagesRulesModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	answer, readError := apiClient.GetPagesRules(ctx)
	if readError != nil {
		if !pagesReadGone(ctx, readError, apiClient, response) {
			response.Diagnostics.AddError("Unable to read the Pages rules", pagesErrorText(readError))
		}
		return
	}
	if !answer.InForce {
		response.State.RemoveResource(ctx)
		return
	}
	pagesRulesApply(&state, answer.Rules)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (rulesResource *pagesRulesResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := rulesResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state pagesRulesModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	wanted, inState := pagesRulesFromModel(ctx, plan, &response.Diagnostics), pagesRulesFromModel(ctx, state, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	answer, readError := apiClient.GetPagesRules(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the Pages rules", pagesErrorText(readError))
		return
	}
	var storedModel pagesRulesModel
	pagesRulesApply(&storedModel, answer.Rules)
	stored := pagesRulesFromModel(ctx, storedModel, &response.Diagnostics)
	changed := []pagesRule{}
	var movedSinceRefresh storedSettingChanges
	for index, rule := range wanted {
		if rule.isSet && rule.text != inState[index].text {
			changed = append(changed, rule)
			movedSinceRefresh.add(rule.key, stored[index].text, inState[index].text)
		}
	}
	if refuseUpdateOverChangedSettings(&response.Diagnostics, "the organisation's Pages rules", movedSinceRefresh) {
		return
	}
	if len(changed) > 0 {
		var isSaved bool
		if answer, isSaved = rulesResource.save(ctx, apiClient, answer.Version, changed, &response.Diagnostics); answer == nil {
			return
		}
		if !isSaved {
			pagesRulesApply(&plan, answer.Rules)
		}
		pagesRulesWarn(answer, &response.Diagnostics)
	}
	for _, rule := range wanted {
		if !rule.isSet {
			pagesRulesApply(&plan, answer.Rules)
			break
		}
	}
	plan.ID = types.StringValue(pagesRulesID)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete leaves the rules in force: the defaults could open what they keep
// closed.
func (rulesResource *pagesRulesResource) Delete(_ context.Context, _ resource.DeleteRequest, response *resource.DeleteResponse) {
	response.Diagnostics.AddWarning("The Pages rules stay in force",
		"Terraform no longer manages the organisation's Pages rules, and they stay as they are. Change them on the Pages Rules page or with `ankra pages rules set`.")
}

// ImportState imports the organisation's rules; any id does.
func (rulesResource *pagesRulesResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, response *resource.ImportStateResponse) {
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), pagesRulesID)...)
}

// pagesRulesWarn names what the rules now in force do not allow but leave
// open, and the sites nobody can open.
func pagesRulesWarn(answer *client.PagesRulesAnswer, diagnostics *diag.Diagnostics) {
	lines := []string{}
	for _, site := range answer.Breaking.Sites {
		lines = append(lines, "site "+site.Name+" is still open to anyone")
	}
	for _, guest := range answer.Breaking.Guests {
		lines = append(lines, guest.Subject+" still has access to site "+guest.Site)
	}
	for _, site := range answer.Breaking.ClosedSites {
		lines = append(lines, "nobody can open site "+site.Name+": its own networks share no address with the rules'")
	}
	const shown = 20
	if left := len(lines) - shown; left > 0 {
		lines = append(lines[:shown], fmt.Sprintf("and %d more (`ankra pages rules`)", left))
	}
	if len(lines) > 0 {
		diagnostics.AddWarning("The Pages rules do not match what is open", "The rules are saved:\n\n  "+strings.Join(lines, "\n  "))
	}
}

type pagesGuestDomainsValidator struct{}

func (pagesGuestDomainsValidator) Description(_ context.Context) string {
	return "each entry must be an email domain in lower case, such as partner.example"
}

func (domainsValidator pagesGuestDomainsValidator) MarkdownDescription(ctx context.Context) string {
	return domainsValidator.Description(ctx)
}

func (domainsValidator pagesGuestDomainsValidator) ValidateSet(ctx context.Context, request validator.SetRequest, response *validator.SetResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	for _, element := range request.ConfigValue.Elements() {
		if text, isString := element.(types.String); isString && !text.IsNull() && !text.IsUnknown() && !pagesHostnamePattern.MatchString(text.ValueString()) {
			response.Diagnostics.AddAttributeError(request.Path, "Invalid guest domain", text.String()+" is not one: "+domainsValidator.Description(ctx)+".")
		}
	}
}

type pagesLongestDaysValidator struct{}

func (pagesLongestDaysValidator) Description(_ context.Context) string {
	return "value must be 30 or 90"
}

func (daysValidator pagesLongestDaysValidator) MarkdownDescription(ctx context.Context) string {
	return daysValidator.Description(ctx)
}

func (daysValidator pagesLongestDaysValidator) ValidateInt64(ctx context.Context, request validator.Int64Request, response *validator.Int64Response) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	if days := request.ConfigValue.ValueInt64(); days != 30 && days != 90 {
		response.Diagnostics.AddAttributeError(request.Path, "Invalid number of days", daysValidator.Description(ctx)+".")
	}
}
