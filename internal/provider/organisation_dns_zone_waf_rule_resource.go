// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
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
	organisationWAFActionSkipRules = "skip_rules"

	organisationWAFMaximumSources   = 32
	organisationWAFMaximumRuleIDs   = 64
	organisationWAFMinimumRuleID    = 911000
	organisationWAFMaximumRuleID    = 944999
	organisationWAFMaximumPathBytes = 512
)

var (
	organisationWAFActions = []string{"block", "allow", organisationWAFActionSkipRules}
	organisationWAFMethods = []string{"DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"}
)

var (
	_ resource.Resource                   = (*organisationDNSZoneWAFRuleResource)(nil)
	_ resource.ResourceWithConfigure      = (*organisationDNSZoneWAFRuleResource)(nil)
	_ resource.ResourceWithImportState    = (*organisationDNSZoneWAFRuleResource)(nil)
	_ resource.ResourceWithValidateConfig = (*organisationDNSZoneWAFRuleResource)(nil)
)

type organisationDNSZoneWAFRuleResource struct {
	configuredClient
}

type organisationDNSZoneWAFRuleModel struct {
	ID     types.String `tfsdk:"id"`
	Zone   types.String `tfsdk:"zone"`
	ZoneID types.String `tfsdk:"zone_id"`
	organisationWAFRuleSettingsModel
}

// organisationWAFRuleSettingsModel is what a rule matches and does, the same
// for a rule set at a zone and one set at a project.
type organisationWAFRuleSettingsModel struct {
	Action      types.String `tfsdk:"action"`
	Hostname    types.String `tfsdk:"hostname"`
	Description types.String `tfsdk:"description"`
	PathPrefix  types.String `tfsdk:"path_prefix"`
	Methods     types.Set    `tfsdk:"methods"`
	Sources     types.Set    `tfsdk:"sources"`
	RuleIDs     types.Set    `tfsdk:"rule_ids"`
	Enabled     types.Bool   `tfsdk:"enabled"`
}

// NewOrganisationDNSZoneWAFRuleResource returns the
// ankra_organisation_dns_zone_waf_rule resource, the counterpart of
// `ankra org waf rules add|update|delete`.
func NewOrganisationDNSZoneWAFRuleResource() resource.Resource {
	return &organisationDNSZoneWAFRuleResource{}
}

func (ruleResource *organisationDNSZoneWAFRuleResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_organisation_dns_zone_waf_rule"
}

func (ruleResource *organisationDNSZoneWAFRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	attributes := organisationWAFRuleSettingsAttributes("Apply the rule to this one hostname, the zone name or a name below it, in lower case without a trailing dot. " +
		"Unset applies it to every hostname at or below the zone.")
	maps.Copy(attributes, map[string]schema.Attribute{
		"id": schema.StringAttribute{
			MarkdownDescription: "Identifier of the rule.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"zone": organisationWAFZoneAttribute(),
		"zone_id": schema.StringAttribute{
			MarkdownDescription: "Identifier of the zone in Ankra Cloud.",
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
	})
	response.Schema = schema.Schema{
		MarkdownDescription: "An edge WAF rule or exception set at a hosted zone (`ankra org waf rules add`), which tunes the WAF without turning it off. " +
			"`block` answers 403 in every mode; `allow` forwards a request without inspection; `skip_rules` leaves OWASP Core Rule Set rules out " +
			"of inspection. A matching `block` wins, then `allow`; the skipped rules of every matching rule combine. A rule matches the requests " +
			"that meet every condition it sets, so `block` and `allow` need `path_prefix`, `methods` or `sources`: a whole zone or hostname is " +
			"changed with `ankra_organisation_dns_zone_waf` or `ankra_organisation_dns_zone_waf_hostname`. A rule set at the organisation zone " +
			"reaches every cluster zone.\n\nEvery attribute but `zone` changes in place. Destroy deletes the rule. " + organisationWAFFlagNote,
		Attributes: attributes,
	}
}

// organisationWAFRuleSettingsAttributes are the attributes of a rule's
// settings; hostnameDescription says which hostnames the rule can name.
func organisationWAFRuleSettingsAttributes(hostnameDescription string) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"action": schema.StringAttribute{
			MarkdownDescription: "`block`, `allow` or `skip_rules`.",
			Required:            true,
			Validators:          []validator.String{organisationStringOneOf{values: organisationWAFActions}},
		},
		"hostname": schema.StringAttribute{
			MarkdownDescription: hostnameDescription,
			Optional:            true,
			Validators:          []validator.String{alertDNSLowerCaseValidator{}},
		},
		"description": schema.StringAttribute{
			MarkdownDescription: "What the rule is for, 1 to 200 characters.",
			Optional:            true,
			Validators:          []validator.String{costStringLengthValidator{minimum: 1, maximum: 200}, alertDNSTrimmedValidator{}},
		},
		"path_prefix": schema.StringAttribute{
			MarkdownDescription: "Match this path and everything below it, such as `/sparql`, at a segment boundary of the cleaned request path. " +
				"At most 512 bytes.",
			Optional:   true,
			Validators: []validator.String{organisationWAFPathPrefixValidator{}},
		},
		"methods": schema.SetAttribute{
			MarkdownDescription: "Match these request methods: `DELETE`, `GET`, `HEAD`, `OPTIONS`, `PATCH`, `POST` or `PUT`. Unset matches every method.",
			ElementType:         types.StringType,
			Optional:            true,
			Validators:          []validator.Set{organisationWAFMethodsValidator{}},
		},
		"sources": schema.SetAttribute{
			MarkdownDescription: "Match clients in these address prefixes, in CIDR notation written as the network address, such as " +
				"`192.0.2.0/24` or `2001:db8::/32`; at most 32. Unset matches every client.",
			ElementType: types.StringType,
			Optional:    true,
			Validators:  []validator.Set{organisationWAFSourcesValidator{}},
		},
		"rule_ids": schema.SetAttribute{
			MarkdownDescription: "For `skip_rules` only, and required there: the OWASP Core Rule Set rule ids to leave out, 911000 to 944999; " +
				"at most 64. The WAF events of a zone (`ankra org waf events`) show which rules a request tripped.",
			ElementType: types.Int64Type,
			Optional:    true,
			Validators:  []validator.Set{organisationWAFRuleIDsValidator{}},
		},
		"enabled": schema.BoolAttribute{
			MarkdownDescription: "Whether the rule applies; `false` stores it without applying it. Defaults to `true`.",
			Optional:            true,
			Computed:            true,
			Default:             booldefault.StaticBool(true),
		},
	}
}

func (ruleResource *organisationDNSZoneWAFRuleResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var config organisationDNSZoneWAFRuleModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	organisationWAFValidateHostname(config.Hostname, config.Zone, &response.Diagnostics)
	organisationWAFValidateRuleSettings(config.organisationWAFRuleSettingsModel, "To change a whole zone or hostname, use "+
		"ankra_organisation_dns_zone_waf or ankra_organisation_dns_zone_waf_hostname.", &response.Diagnostics)
}

// organisationWAFValidateRuleSettings refuses the combinations the platform
// refuses: skip_rules without rule_ids, rule_ids on another action, and a
// block or allow without a condition. unconditionalAlternative says what to
// use instead of the last.
func organisationWAFValidateRuleSettings(config organisationWAFRuleSettingsModel, unconditionalAlternative string, diagnostics *diag.Diagnostics) {
	if config.Action.IsUnknown() || config.Action.IsNull() {
		return
	}
	action := config.Action.ValueString()
	if action == organisationWAFActionSkipRules {
		if config.RuleIDs.IsNull() {
			diagnostics.AddAttributeError(path.Root("rule_ids"), "skip_rules needs rule_ids",
				"A skip_rules rule leaves Core Rule Set rules out of inspection, so it needs at least one rule id. "+
					"`ankra org waf events` shows which rules a request tripped.")
		}
		return
	}
	if !config.RuleIDs.IsNull() {
		diagnostics.AddAttributeError(path.Root("rule_ids"), "rule_ids needs action skip_rules",
			fmt.Sprintf("A %s rule does not skip Core Rule Set rules, so it cannot name rule_ids.", action))
	}
	if config.PathPrefix.IsNull() && config.Methods.IsNull() && config.Sources.IsNull() {
		diagnostics.AddAttributeError(path.Root("action"), "Unconditional "+action+" refused",
			fmt.Sprintf("A %s rule needs path_prefix, methods or sources. %s", action, unconditionalAlternative))
	}
}

func (ruleResource *organisationDNSZoneWAFRuleResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := ruleResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan organisationDNSZoneWAFRuleModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	body := organisationWAFRuleWriteFromPlan(ctx, &plan.organisationWAFRuleSettingsModel, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	rule, createError := apiClient.CreateOrganisationDNSZoneWAFRule(ctx, plan.Zone.ValueString(), body)
	if createError != nil {
		response.Diagnostics.AddError("Unable to add the edge WAF rule", organisationWAFErrorText(createError))
		return
	}
	organisationWAFRuleApply(rule, &plan)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (ruleResource *organisationDNSZoneWAFRuleResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := ruleResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state organisationDNSZoneWAFRuleModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	rule, readError := apiClient.GetOrganisationDNSZoneWAFRule(ctx, state.Zone.ValueString(), state.ID.ValueString())
	if removeWhenNotFound(ctx, readError, apiClient, response) {
		return
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the edge WAF rule", organisationWAFErrorText(readError))
		return
	}
	organisationWAFRuleApply(rule, &state)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (ruleResource *organisationDNSZoneWAFRuleResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := ruleResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan organisationDNSZoneWAFRuleModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	body := organisationWAFRuleWriteFromPlan(ctx, &plan.organisationWAFRuleSettingsModel, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	rule, replaceError := apiClient.ReplaceOrganisationDNSZoneWAFRule(ctx, plan.Zone.ValueString(), plan.ID.ValueString(), body)
	if replaceError != nil {
		response.Diagnostics.AddError("Unable to update the edge WAF rule", organisationWAFErrorText(replaceError))
		return
	}
	organisationWAFRuleApply(rule, &plan)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (ruleResource *organisationDNSZoneWAFRuleResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := ruleResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state organisationDNSZoneWAFRuleModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	deleteError := apiClient.DeleteOrganisationDNSZoneWAFRule(ctx, state.Zone.ValueString(), state.ID.ValueString())
	if deleteError == nil || deletedWhenNotFound(ctx, deleteError, apiClient, request.Private, &response.Diagnostics) {
		return
	}
	if !response.Diagnostics.HasError() {
		response.Diagnostics.AddError("Unable to delete the edge WAF rule", organisationWAFErrorText(deleteError))
	}
}

// ImportState imports by `<zone>/<rule_id>`.
func (ruleResource *organisationDNSZoneWAFRuleResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	parts, splitError := organisationSplitImportID(request.ID, 2, "<zone>/<rule_id>")
	if splitError != nil {
		response.Diagnostics.AddError("Invalid import id", splitError.Error())
		return
	}
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("zone"), parts[0])...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

// organisationWAFRuleWriteFromPlan maps the plan to the create or replace
// body. Every member is sent, because a replace resets the ones left out.
func organisationWAFRuleWriteFromPlan(ctx context.Context, plan *organisationWAFRuleSettingsModel, diagnostics *diag.Diagnostics) client.OrganisationDNSZoneWAFRuleWrite {
	enabled := plan.Enabled.ValueBool()
	body := client.OrganisationDNSZoneWAFRuleWrite{
		Action:      plan.Action.ValueString(),
		Hostname:    plan.Hostname.ValueString(),
		Description: plan.Description.ValueString(),
		PathPrefix:  plan.PathPrefix.ValueString(),
		Methods:     organisationStringsFromSet(ctx, plan.Methods, diagnostics),
		Sources:     organisationStringsFromSet(ctx, plan.Sources, diagnostics),
		Enabled:     &enabled,
	}
	if !plan.RuleIDs.IsNull() && !plan.RuleIDs.IsUnknown() {
		var ruleIDs []int64
		diagnostics.Append(plan.RuleIDs.ElementsAs(ctx, &ruleIDs, false)...)
		slices.Sort(ruleIDs)
		body.RuleIDs = ruleIDs
	}
	return body
}

// organisationWAFRuleApply copies the platform's rule onto a zone rule's model.
func organisationWAFRuleApply(rule *client.OrganisationDNSZoneWAFRule, model *organisationDNSZoneWAFRuleModel) {
	model.ID = types.StringValue(rule.ID)
	model.ZoneID = types.StringValue(rule.ZoneID)
	organisationWAFRuleSettingsApply(rule, &model.organisationWAFRuleSettingsModel)
}

// organisationWAFRuleSettingsApply copies a rule's settings onto a model. A
// list the platform answers empty stays null while the model holds null.
func organisationWAFRuleSettingsApply(rule *client.OrganisationDNSZoneWAFRule, model *organisationWAFRuleSettingsModel) {
	model.Action = types.StringValue(rule.Action)
	model.Hostname = types.StringPointerValue(rule.Hostname)
	if rule.Hostname != nil && *rule.Hostname == "" {
		model.Hostname = types.StringNull()
	}
	model.Description = optionalString(rule.Description)
	model.PathPrefix = types.StringPointerValue(rule.PathPrefix)
	if rule.PathPrefix != nil && *rule.PathPrefix == "" {
		model.PathPrefix = types.StringNull()
	}
	model.Methods = organisationOptionalSet(model.Methods, rule.Methods)
	model.Sources = organisationOptionalSet(model.Sources, rule.Sources)
	model.RuleIDs = organisationOptionalInt64Set(model.RuleIDs, rule.RuleIDs)
	model.Enabled = types.BoolValue(rule.Enabled)
}

// organisationOptionalInt64Set is organisationOptionalSet for a set of
// integers.
func organisationOptionalInt64Set(stateValue types.Set, values []int64) types.Set {
	if len(values) == 0 && stateValue.IsNull() {
		return stateValue
	}
	elements := make([]attr.Value, 0, len(values))
	for _, value := range values {
		elements = append(elements, types.Int64Value(value))
	}
	return types.SetValueMust(types.Int64Type, elements)
}

// organisationWAFPathPrefixValidator bounds a path prefix the way the
// platform does: 1 to 512 bytes.
type organisationWAFPathPrefixValidator struct{}

func (organisationWAFPathPrefixValidator) Description(_ context.Context) string {
	return fmt.Sprintf("value must be a request path of 1 to %d bytes, such as /sparql", organisationWAFMaximumPathBytes)
}

func (prefix organisationWAFPathPrefixValidator) MarkdownDescription(ctx context.Context) string {
	return prefix.Description(ctx)
}

func (prefix organisationWAFPathPrefixValidator) ValidateString(ctx context.Context, request validator.StringRequest, response *validator.StringResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	value := request.ConfigValue.ValueString()
	if value == "" || len(value) > organisationWAFMaximumPathBytes || strings.TrimSpace(value) != value {
		response.Diagnostics.AddAttributeError(request.Path, "Invalid path_prefix", fmt.Sprintf("%q is not accepted: %s.", value, prefix.Description(ctx)))
	}
}

// organisationWAFKnownStrings returns the known elements of a string set,
// and whether the set is known and not null.
func organisationWAFKnownStrings(ctx context.Context, set types.Set, diagnostics *diag.Diagnostics) ([]string, bool) {
	if set.IsNull() || set.IsUnknown() {
		return nil, false
	}
	return organisationStringsFromSet(ctx, set, diagnostics), true
}

// organisationWAFMethodsValidator accepts the request methods the platform
// matches, in upper case, and refuses an empty set, which matches every
// method exactly like leaving methods unset.
type organisationWAFMethodsValidator struct{}

func (organisationWAFMethodsValidator) Description(_ context.Context) string {
	return "each method must be one of " + strings.Join(organisationWAFMethods, ", ") + "; leave methods unset to match every method"
}

func (methods organisationWAFMethodsValidator) MarkdownDescription(ctx context.Context) string {
	return methods.Description(ctx)
}

func (methods organisationWAFMethodsValidator) ValidateSet(ctx context.Context, request validator.SetRequest, response *validator.SetResponse) {
	values, isKnown := organisationWAFKnownStrings(ctx, request.ConfigValue, &response.Diagnostics)
	if !isKnown {
		return
	}
	if len(request.ConfigValue.Elements()) == 0 {
		response.Diagnostics.AddAttributeError(request.Path, "Empty methods", methods.Description(ctx)+".")
		return
	}
	for _, value := range values {
		if !slices.Contains(organisationWAFMethods, value) {
			response.Diagnostics.AddAttributeError(request.Path, "Invalid method", fmt.Sprintf("%q is not accepted: %s.", value, methods.Description(ctx)))
		}
	}
}

// organisationWAFSourcesValidator accepts 1 to 32 CIDR prefixes, each written
// as its network address so the platform stores what was configured.
type organisationWAFSourcesValidator struct{}

func (organisationWAFSourcesValidator) Description(_ context.Context) string {
	return fmt.Sprintf("1 to %d address prefixes in CIDR notation, each written as its network address, such as 192.0.2.0/24; "+
		"leave sources unset to match every client", organisationWAFMaximumSources)
}

func (sources organisationWAFSourcesValidator) MarkdownDescription(ctx context.Context) string {
	return sources.Description(ctx)
}

func (sources organisationWAFSourcesValidator) ValidateSet(ctx context.Context, request validator.SetRequest, response *validator.SetResponse) {
	values, isKnown := organisationWAFKnownStrings(ctx, request.ConfigValue, &response.Diagnostics)
	if !isKnown {
		return
	}
	count := len(request.ConfigValue.Elements())
	if count == 0 || count > organisationWAFMaximumSources {
		response.Diagnostics.AddAttributeError(request.Path, "Invalid number of sources", sources.Description(ctx)+".")
		return
	}
	for _, value := range values {
		prefix, parseError := netip.ParsePrefix(value)
		if parseError != nil {
			response.Diagnostics.AddAttributeError(request.Path, "Invalid source", fmt.Sprintf("%q is not an address prefix in CIDR notation.", value))
			continue
		}
		if masked := prefix.Masked(); masked != prefix {
			response.Diagnostics.AddAttributeError(request.Path, "Source is not a network address",
				fmt.Sprintf("%q has host bits set; write it as %q.", value, masked.String()))
		}
	}
}

// organisationWAFRuleIDsValidator accepts 1 to 64 OWASP Core Rule Set rule
// ids from 911000 to 944999.
type organisationWAFRuleIDsValidator struct{}

func (organisationWAFRuleIDsValidator) Description(_ context.Context) string {
	return fmt.Sprintf("1 to %d OWASP Core Rule Set rule ids from %d to %d", organisationWAFMaximumRuleIDs, organisationWAFMinimumRuleID, organisationWAFMaximumRuleID)
}

func (ruleIDs organisationWAFRuleIDsValidator) MarkdownDescription(ctx context.Context) string {
	return ruleIDs.Description(ctx)
}

func (ruleIDs organisationWAFRuleIDsValidator) ValidateSet(ctx context.Context, request validator.SetRequest, response *validator.SetResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	elements := request.ConfigValue.Elements()
	if len(elements) == 0 || len(elements) > organisationWAFMaximumRuleIDs {
		response.Diagnostics.AddAttributeError(request.Path, "Invalid number of rule ids", ruleIDs.Description(ctx)+".")
		return
	}
	for _, element := range elements {
		number, ok := element.(types.Int64)
		if !ok || number.IsNull() || number.IsUnknown() {
			continue
		}
		if value := number.ValueInt64(); value < organisationWAFMinimumRuleID || value > organisationWAFMaximumRuleID {
			response.Diagnostics.AddAttributeError(request.Path, "Invalid rule id", fmt.Sprintf("%d is not accepted: %s.", value, ruleIDs.Description(ctx)))
		}
	}
}
