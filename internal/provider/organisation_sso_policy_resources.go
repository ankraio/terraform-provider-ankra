// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

const (
	ssoPolicyID        = "sso_policy"
	ssoGroupMappingsID = "sso_group_mappings"

	ssoEnforcementOptional = "optional"
	ssoEnforcementRequired = "required"
	ssoDefaultRole         = "member"
	ssoDefaultReverify     = 24
)

var (
	ssoRoles         = []string{"member", "admin", "read-only"}
	ssoUserIDPattern = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
)

var (
	_ resource.Resource                   = (*organisationSSOPolicyResource)(nil)
	_ resource.ResourceWithConfigure      = (*organisationSSOPolicyResource)(nil)
	_ resource.ResourceWithImportState    = (*organisationSSOPolicyResource)(nil)
	_ resource.ResourceWithValidateConfig = (*organisationSSOPolicyResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*organisationSSOPolicyResource)(nil)
	_ resource.Resource                   = (*organisationSSOGroupMappingsResource)(nil)
	_ resource.ResourceWithConfigure      = (*organisationSSOGroupMappingsResource)(nil)
	_ resource.ResourceWithImportState    = (*organisationSSOGroupMappingsResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*organisationSSOGroupMappingsResource)(nil)
)

type organisationSSOPolicyResource struct {
	configuredClient
}

type organisationSSOPolicyModel struct {
	ID                    types.String `tfsdk:"id"`
	IsEnabled             types.Bool   `tfsdk:"is_enabled"`
	Enforcement           types.String `tfsdk:"enforcement"`
	JITEnabled            types.Bool   `tfsdk:"jit_enabled"`
	JITDefaultRole        types.String `tfsdk:"jit_default_role"`
	ReverifyIntervalHours types.Int64  `tfsdk:"reverify_interval_hours"`
	BreakGlassUserIDs     types.Set    `tfsdk:"break_glass_user_ids"`
	SignInURL             types.String `tfsdk:"sign_in_url"`
}

// NewOrganisationSSOPolicyResource returns the ankra_organisation_sso_policy
// resource.
func NewOrganisationSSOPolicyResource() resource.Resource {
	return &organisationSSOPolicyResource{}
}

func (policyResource *organisationSSOPolicyResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_organisation_sso_policy"
}

func (policyResource *organisationSSOPolicyResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "Whether the organisation's single sign-on is switched on, whether members must use it, and who keeps another way in. An " +
			"organisation has one policy. It needs `ankra_organisation_sso_connection`, and a verified domain before it can be switched on.\n\n" +
			"~> **A mistake here can lock members out.** Roll it out in two applies: first `enforcement = \"optional\"`, then sign in through " +
			"`sign_in_url` once, then `enforcement = \"required\"`. A plan that requires single sign-on before anybody has signed in through it is " +
			"refused.\n\n" +
			"With `required`, every active member on a verified domain who is not a break-glass member must sign in through the identity provider within " +
			"`reverify_interval_hours`, or is suspended until they do.\n\n" +
			"Creating the resource over a stored policy that differs is refused, so import it first. **Destroying it changes nothing**: single sign-on " +
			"stays as it is, because switching it off would stop everybody who can sign in only through the identity provider. To take single sign-on " +
			"away, set `is_enabled = false` and apply first. A plan that does so while members sign in through it shows a warning.\n\n" +
			"It needs the same token as `ankra_organisation_sso_connection`.",
		Attributes: map[string]schema.Attribute{
			"id": clusterSettingsIDAttribute("Always `sso_policy`."),
			"is_enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether people can sign in through the identity provider.",
				Required:            true,
			},
			"enforcement": schema.StringAttribute{
				MarkdownDescription: "`optional`, or `required` to make members on a verified domain sign in through the identity provider. Defaults to `optional`.",
				Optional:            true, Computed: true, Default: stringdefault.StaticString(ssoEnforcementOptional),
				Validators: []validator.String{organisationStringOneOf{values: []string{ssoEnforcementOptional, ssoEnforcementRequired}}},
			},
			"jit_enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether somebody the identity provider admits becomes a member at their first sign-in, without an invitation. Defaults to `true`.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(true),
			},
			"jit_default_role": schema.StringAttribute{
				MarkdownDescription: "Role such a member gets: `member`, `admin` or `read-only`. Defaults to `member`.",
				Optional:            true, Computed: true, Default: stringdefault.StaticString(ssoDefaultRole),
				Validators: []validator.String{organisationStringOneOf{values: ssoRoles}},
			},
			"reverify_interval_hours": schema.Int64Attribute{
				MarkdownDescription: "How long a member keeps access after the identity provider last vouched for them, 1 to 720 hours. Somebody removed there loses " +
					"access within this time. Defaults to 24.",
				Optional: true, Computed: true, Default: int64default.StaticInt64(ssoDefaultReverify),
				Validators: []validator.Int64{alertDNSRangeValidator{minimum: 1, maximum: 720}},
			},
			"break_glass_user_ids": schema.SetAttribute{
				MarkdownDescription: "User ids of the 1 to 20 members who keep their other sign-in and are never suspended. At least one must be able to manage the " +
					"organisation. Name people whose account does not depend on the identity provider, and the person whose token Terraform uses: when " +
					"single sign-on becomes required, the platform adds that person by itself.",
				Required:    true,
				ElementType: types.StringType,
				Validators:  []validator.Set{ssoBreakGlassValidator{}},
			},
			"sign_in_url": schema.StringAttribute{
				MarkdownDescription: "Address that sends somebody straight to the identity provider. Null until a domain is verified.",
				Computed:            true,
			},
		},
	}
}

func (policyResource *organisationSSOPolicyResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var config organisationSSOPolicyModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	if config.Enforcement.ValueString() == ssoEnforcementRequired && !config.IsEnabled.IsUnknown() && !config.IsEnabled.ValueBool() {
		response.Diagnostics.AddAttributeError(path.Root("enforcement"), "Single sign-on is switched off",
			"Single sign-on that is switched off cannot be required. Set is_enabled = true or enforcement = \"optional\".")
	}
}

// ModifyPlan refuses to require single sign-on nobody has signed in through,
// and warns when a plan switches it off under members who use it.
func (policyResource *organisationSSOPolicyResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	apiClient := policyResource.client
	if request.Plan.Raw.IsNull() || apiClient == nil || apiClient.Token == "" || apiClient.UnresolvedScope != "" {
		return
	}
	var plan organisationSSOPolicyModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	isRequired := plan.Enforcement.ValueString() == ssoEnforcementRequired
	isSwitchedOff := !plan.IsEnabled.IsUnknown() && !plan.IsEnabled.ValueBool()
	if !isRequired && !isSwitchedOff {
		return
	}
	stored, readError := apiClient.GetSSOSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the single sign-on settings", cloudDNSAccessErrorText(readError))
		return
	}
	if isRequired && (stored.Connection == nil || (stored.Connection.LastLoginAt == nil && stored.Connection.Enforcement != ssoEnforcementRequired)) {
		response.Diagnostics.AddAttributeError(path.Root("enforcement"), "Nobody has signed in through single sign-on yet",
			"Requiring it now could lock every member out. Apply enforcement = \"optional\" with is_enabled = true, sign in once through sign_in_url, then require it.")
	}
	if isSwitchedOff && stored.Connection != nil && stored.Connection.IsEnabled && stored.GovernedMemberCount > 0 {
		response.Diagnostics.AddAttributeWarning(path.Root("is_enabled"), "Switching single sign-on off",
			fmt.Sprintf("%d active members sign in through the identity provider. Those whose account exists only through it cannot sign in while it is off.",
				stored.GovernedMemberCount))
	}
}

func ssoPolicyFromModel(ctx context.Context, model organisationSSOPolicyModel, diagnostics *diag.Diagnostics) client.SSOPolicy {
	return client.SSOPolicy{
		IsEnabled: model.IsEnabled.ValueBool(), Enforcement: model.Enforcement.ValueString(),
		JITEnabled: model.JITEnabled.ValueBool(), JITDefaultRole: model.JITDefaultRole.ValueString(),
		ReverifyIntervalHours: model.ReverifyIntervalHours.ValueInt64(),
		BreakGlassUserIDs:     organisationStringsFromSet(ctx, model.BreakGlassUserIDs, diagnostics),
	}
}

func ssoPolicyFromConnection(connection client.SSOConnection) client.SSOPolicy {
	return client.SSOPolicy{
		IsEnabled: connection.IsEnabled, Enforcement: connection.Enforcement, JITEnabled: connection.JITEnabled,
		JITDefaultRole: connection.JITDefaultRole, ReverifyIntervalHours: connection.ReverifyIntervalHours, BreakGlassUserIDs: connection.BreakGlassUserIDs,
	}
}

// ssoIsNewPolicy reports a policy nobody has set: a new connection's, with
// the person who made it as its only break-glass member.
func ssoIsNewPolicy(policy client.SSOPolicy) bool {
	return !policy.IsEnabled && policy.Enforcement == ssoEnforcementOptional && policy.JITEnabled && policy.JITDefaultRole == ssoDefaultRole &&
		policy.ReverifyIntervalHours == ssoDefaultReverify && len(policy.BreakGlassUserIDs) <= 1
}

func ssoPolicyChanges(stored, configured client.SSOPolicy) storedSettingChanges {
	var changes storedSettingChanges
	changes.add("is_enabled", boolSetting(stored.IsEnabled), boolSetting(configured.IsEnabled))
	changes.add("enforcement", quotedSetting(&stored.Enforcement), quotedSetting(&configured.Enforcement))
	changes.add("jit_enabled", boolSetting(stored.JITEnabled), boolSetting(configured.JITEnabled))
	changes.add("jit_default_role", quotedSetting(&stored.JITDefaultRole), quotedSetting(&configured.JITDefaultRole))
	changes.add("reverify_interval_hours", strconv.FormatInt(stored.ReverifyIntervalHours, 10), strconv.FormatInt(configured.ReverifyIntervalHours, 10))
	changes.add("break_glass_user_ids", listSetting(slices.Sorted(slices.Values(stored.BreakGlassUserIDs))),
		listSetting(slices.Sorted(slices.Values(configured.BreakGlassUserIDs))))
	return changes
}

// writePolicy sets the policy and records what follows from it. The platform
// adds the caller to the break-glass members when single sign-on becomes
// required; the plan cannot know who that is, so a warning names them.
func (policyResource *organisationSSOPolicyResource) writePolicy(ctx context.Context, apiClient *client.Client, plan *organisationSSOPolicyModel, policy client.SSOPolicy, diagnostics *diag.Diagnostics) bool {
	saved, setError := apiClient.SetSSOPolicy(ctx, policy)
	if setError != nil {
		diagnostics.AddError("Unable to set the single sign-on policy", cloudDNSAccessErrorText(setError))
		return false
	}
	plan.SignInURL = optionalStringFromPointer(saved.SignInURL)
	if saved.Connection == nil {
		return true
	}
	for _, userID := range saved.Connection.BreakGlassUserIDs {
		if !slices.Contains(policy.BreakGlassUserIDs, userID) {
			diagnostics.AddAttributeWarning(path.Root("break_glass_user_ids"), "The platform added a break-glass member",
				"It added "+userID+", the person whose token made single sign-on required. Add them to break_glass_user_ids, or the next apply takes them off the list.")
		}
	}
	return true
}

func (policyResource *organisationSSOPolicyResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := policyResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan organisationSSOPolicyModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	configured := ssoPolicyFromModel(ctx, plan, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetSSOSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the single sign-on settings", cloudDNSAccessErrorText(readError))
		return
	}
	if stored.Connection != nil && !ssoIsNewPolicy(ssoPolicyFromConnection(*stored.Connection)) {
		if refuseCreateOverStoredSettings(&response.Diagnostics, "a single sign-on policy for this organisation", "terraform import <address> "+ssoPolicyID,
			ssoPolicyChanges(ssoPolicyFromConnection(*stored.Connection), configured)) {
			return
		}
		plan.SignInURL = optionalStringFromPointer(stored.SignInURL)
	} else if !policyResource.writePolicy(ctx, apiClient, &plan, configured, &response.Diagnostics) {
		return
	}
	plan.ID = types.StringValue(ssoPolicyID)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (policyResource *organisationSSOPolicyResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := policyResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	stored := ssoReadConnection(ctx, apiClient, response)
	if stored == nil {
		return
	}
	connection := stored.Connection
	state := organisationSSOPolicyModel{
		ID: types.StringValue(ssoPolicyID), IsEnabled: types.BoolValue(connection.IsEnabled), Enforcement: types.StringValue(connection.Enforcement),
		JITEnabled: types.BoolValue(connection.JITEnabled), JITDefaultRole: types.StringValue(connection.JITDefaultRole),
		ReverifyIntervalHours: types.Int64Value(connection.ReverifyIntervalHours),
		BreakGlassUserIDs:     organisationSetFromStrings(append([]string{}, connection.BreakGlassUserIDs...)),
		SignInURL:             optionalStringFromPointer(stored.SignInURL),
	}
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (policyResource *organisationSSOPolicyResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := policyResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state organisationSSOPolicyModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	configured, inState := ssoPolicyFromModel(ctx, plan, &response.Diagnostics), ssoPolicyFromModel(ctx, state, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetSSOSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the single sign-on settings", cloudDNSAccessErrorText(readError))
		return
	}
	if stored.Connection != nil && refuseUpdateOverChangedSettings(&response.Diagnostics, "the single sign-on policy",
		ssoPolicyChanges(ssoPolicyFromConnection(*stored.Connection), inState)) {
		return
	}
	if !policyResource.writePolicy(ctx, apiClient, &plan, configured, &response.Diagnostics) {
		return
	}
	plan.ID = types.StringValue(ssoPolicyID)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete leaves single sign-on as it is.
func (policyResource *organisationSSOPolicyResource) Delete(_ context.Context, _ resource.DeleteRequest, response *resource.DeleteResponse) {
	response.Diagnostics.AddWarning("Single sign-on stays as it is",
		"Terraform no longer manages the single sign-on policy, and nothing about how members sign in was changed.")
}

// ImportState imports the organisation's policy; any id does.
func (policyResource *organisationSSOPolicyResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, response *resource.ImportStateResponse) {
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), ssoPolicyID)...)
}

type ssoBreakGlassValidator struct{}

func (ssoBreakGlassValidator) Description(_ context.Context) string {
	return "value must hold 1 to 20 user ids, as lower-case UUIDs"
}

func (breakGlassValidator ssoBreakGlassValidator) MarkdownDescription(ctx context.Context) string {
	return breakGlassValidator.Description(ctx)
}

func (breakGlassValidator ssoBreakGlassValidator) ValidateSet(ctx context.Context, request validator.SetRequest, response *validator.SetResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	isValid := len(request.ConfigValue.Elements()) >= 1 && len(request.ConfigValue.Elements()) <= 20
	for _, element := range request.ConfigValue.Elements() {
		if userID, isString := element.(types.String); isString && !userID.IsNull() && !userID.IsUnknown() {
			isValid = isValid && ssoUserIDPattern.MatchString(userID.ValueString())
		}
	}
	if !isValid {
		response.Diagnostics.AddAttributeError(request.Path, "Invalid break-glass members", breakGlassValidator.Description(ctx)+".")
	}
}

type organisationSSOGroupMappingsResource struct {
	configuredClient
}

type organisationSSOGroupMappingsModel struct {
	ID           types.String `tfsdk:"id"`
	Roles        types.Map    `tfsdk:"roles"`
	AllowRemoval types.Bool   `tfsdk:"allow_removal_while_enabled"`
}

// NewOrganisationSSOGroupMappingsResource returns the
// ankra_organisation_sso_group_mappings resource.
func NewOrganisationSSOGroupMappingsResource() resource.Resource {
	return &organisationSSOGroupMappingsResource{}
}

func (mappingsResource *organisationSSOGroupMappingsResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_organisation_sso_group_mappings"
}

func (mappingsResource *organisationSSOGroupMappingsResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "Which organisation role each group of the identity provider gives. An organisation has one set of mappings, and this resource " +
			"holds all of it. It needs `ankra_organisation_sso_connection`.\n\n" +
			"~> **Once there is one mapping, roles follow groups.** At each sign-in a member gets the highest role of their mapped groups, and a member in " +
			"no mapped group, an admin included, goes back to `jit_default_role`. Owners and break-glass members keep their role. So map the group of " +
			"your admins before anything else.\n\n" +
			"Creating the resource over other stored mappings is refused, so import them first. Destroying it removes every mapping; members keep the " +
			"role they have then, and roles are managed in Ankra again. While single sign-on is switched on, the plan warns about that and the apply " +
			"refuses it. Switch single sign-on off first, or set `allow_removal_while_enabled = true`, apply, and then destroy.\n\n" +
			"It needs the same token as `ankra_organisation_sso_connection`.",
		Attributes: map[string]schema.Attribute{
			"id":                          clusterSettingsIDAttribute("Always `sso_group_mappings`."),
			"allow_removal_while_enabled": ssoRemovalWhileEnabledAttribute(),
			"roles": schema.MapAttribute{
				MarkdownDescription: "Role by group: `member`, `admin` or `read-only`, for 1 to 50 groups. A group is the exact value the provider sends in its " +
					"groups claim, which in Microsoft Entra ID is the group's object id.",
				Required:    true,
				ElementType: types.StringType,
				Validators:  []validator.Map{ssoGroupRolesValidator{}},
			},
		},
	}
}

func ssoMappingsFromRoles(roles map[string]string) []client.SSOGroupMapping {
	mappings := make([]client.SSOGroupMapping, 0, len(roles))
	for _, group := range slices.Sorted(maps.Keys(roles)) {
		mappings = append(mappings, client.SSOGroupMapping{Group: group, Role: roles[group]})
	}
	return mappings
}

func ssoRolesFromMappings(mappings []client.SSOGroupMapping) map[string]string {
	roles := make(map[string]string, len(mappings))
	for _, mapping := range mappings {
		roles[mapping.Group] = mapping.Role
	}
	return roles
}

func ssoMappingsChanges(stored, configured map[string]string) storedSettingChanges {
	text := func(roles map[string]string) string {
		listed := make([]string, 0, len(roles))
		for _, mapping := range ssoMappingsFromRoles(roles) {
			listed = append(listed, mapping.Group+"="+mapping.Role)
		}
		return listSetting(listed)
	}
	var changes storedSettingChanges
	changes.add("roles", text(stored), text(configured))
	return changes
}

// ModifyPlan warns when the mappings are about to go while single sign-on is
// switched on. The same apply may switch it off first, so the destroy refuses
// and not the plan.
func (mappingsResource *organisationSSOGroupMappingsResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.State.Raw.IsNull() || !request.Plan.Raw.IsNull() {
		return
	}
	var state organisationSSOGroupMappingsModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	settings := ssoSettingsWhileEnabled(ctx, mappingsResource.requireOrganisationClient(&response.Diagnostics), &response.Diagnostics)
	if settings != nil && len(settings.GroupMappings) > 0 {
		detail := "Single sign-on is switched on. Members keep the role they have now, and a change of group no longer changes it."
		if !state.AllowRemoval.ValueBool() {
			detail += " The apply refuses this unless single sign-on is switched off before it gets here, or allow_removal_while_enabled = true was applied."
		}
		response.Diagnostics.AddWarning("Roles no longer follow the groups of the identity provider", detail)
	}
}

func (mappingsResource *organisationSSOGroupMappingsResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := mappingsResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan organisationSSOGroupMappingsModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	configured := applicationStringMap(ctx, plan.Roles, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetSSOSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the single sign-on settings", cloudDNSAccessErrorText(readError))
		return
	}
	if len(stored.GroupMappings) > 0 {
		if refuseCreateOverStoredSettings(&response.Diagnostics, "single sign-on group mappings for this organisation", "terraform import <address> "+ssoGroupMappingsID,
			ssoMappingsChanges(ssoRolesFromMappings(stored.GroupMappings), configured)) {
			return
		}
	} else if _, setError := apiClient.SetSSOGroupMappings(ctx, ssoMappingsFromRoles(configured)); setError != nil {
		response.Diagnostics.AddError("Unable to set the group mappings", cloudDNSAccessErrorText(setError))
		return
	}
	plan.ID = types.StringValue(ssoGroupMappingsID)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (mappingsResource *organisationSSOGroupMappingsResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := mappingsResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	stored := ssoReadConnection(ctx, apiClient, response)
	if stored == nil {
		return
	}
	if len(stored.GroupMappings) == 0 {
		response.State.RemoveResource(ctx)
		return
	}
	var state organisationSSOGroupMappingsModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	state.ID, state.Roles = types.StringValue(ssoGroupMappingsID), applicationMapValue(ssoRolesFromMappings(stored.GroupMappings))
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (mappingsResource *organisationSSOGroupMappingsResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := mappingsResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state organisationSSOGroupMappingsModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	configured, inState := applicationStringMap(ctx, plan.Roles, &response.Diagnostics), applicationStringMap(ctx, state.Roles, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetSSOSettings(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the single sign-on settings", cloudDNSAccessErrorText(readError))
		return
	}
	if refuseUpdateOverChangedSettings(&response.Diagnostics, "the single sign-on group mappings",
		ssoMappingsChanges(ssoRolesFromMappings(stored.GroupMappings), inState)) {
		return
	}
	if !maps.Equal(configured, inState) {
		if _, setError := apiClient.SetSSOGroupMappings(ctx, ssoMappingsFromRoles(configured)); setError != nil {
			response.Diagnostics.AddError("Unable to set the group mappings", cloudDNSAccessErrorText(setError))
			return
		}
	}
	plan.ID = types.StringValue(ssoGroupMappingsID)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete removes every mapping. Nobody's role changes with it.
func (mappingsResource *organisationSSOGroupMappingsResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := mappingsResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state organisationSSOGroupMappingsModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if !state.AllowRemoval.ValueBool() && !response.Diagnostics.HasError() {
		if settings := ssoSettingsWhileEnabled(ctx, apiClient, &response.Diagnostics); settings != nil && len(settings.GroupMappings) > 0 {
			response.Diagnostics.AddError("Roles follow these group mappings", "Single sign-on is switched on. Nothing was removed. Set is_enabled = false on "+
				"ankra_organisation_sso_policy and apply, or put the mappings back with allow_removal_while_enabled = true, apply, and then remove them.")
		}
	}
	if response.Diagnostics.HasError() {
		return
	}
	_, deleteError := apiClient.SetSSOGroupMappings(ctx, nil)
	if deleteError == nil {
		return
	}
	if !isFeatureNotEnabled(deleteError) && (deletedWhenNotFound(ctx, deleteError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError()) {
		return
	}
	response.Diagnostics.AddError("Unable to remove the group mappings", cloudDNSAccessErrorText(deleteError))
}

// ImportState imports the organisation's mappings; any id does.
func (mappingsResource *organisationSSOGroupMappingsResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, response *resource.ImportStateResponse) {
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), ssoGroupMappingsID)...)
}

type ssoGroupRolesValidator struct{}

func (ssoGroupRolesValidator) Description(_ context.Context) string {
	return "value must map 1 to 50 groups, without spaces around them, to member, admin or read-only"
}

func (rolesValidator ssoGroupRolesValidator) MarkdownDescription(ctx context.Context) string {
	return rolesValidator.Description(ctx)
}

func (rolesValidator ssoGroupRolesValidator) ValidateMap(ctx context.Context, request validator.MapRequest, response *validator.MapResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	elements := request.ConfigValue.Elements()
	isValid := len(elements) >= 1 && len(elements) <= 50
	for group, element := range elements {
		isValid = isValid && group != "" && group == strings.TrimSpace(group)
		if role, isString := element.(types.String); isString && !role.IsUnknown() {
			isValid = isValid && slices.Contains(ssoRoles, role.ValueString())
		}
	}
	if !isValid {
		response.Diagnostics.AddAttributeError(request.Path, "Invalid group mappings", rolesValidator.Description(ctx)+".")
	}
}
