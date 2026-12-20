// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"ankra.io/terraform-provider-ankra/internal/client"
)

// addonFixPolicyID is the fixed identifier of the organisation's one
// add-on security fix setting.
const addonFixPolicyID = "addon_fix_policy"

// addonFixPolicySubject names the setting in refusals.
const addonFixPolicySubject = "the organisation's add-on security fix setting"

var (
	_ resource.Resource                   = (*addonFixPolicyResource)(nil)
	_ resource.ResourceWithConfigure      = (*addonFixPolicyResource)(nil)
	_ resource.ResourceWithImportState    = (*addonFixPolicyResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*addonFixPolicyResource)(nil)
	_ resource.ResourceWithValidateConfig = (*addonFixPolicyResource)(nil)
)

type addonFixPolicyResource struct {
	configuredClient
}

type addonFixPolicyModel struct {
	ID                          types.String `tfsdk:"id"`
	ProductionLevel             types.String `tfsdk:"production_level"`
	NonProductionLevel          types.String `tfsdk:"non_production_level"`
	MaintenanceWindow           types.Object `tfsdk:"maintenance_window"`
	SeverityFloor               types.String `tfsdk:"severity_floor"`
	ProductionRehearsalHours    types.Int64  `tfsdk:"production_rehearsal_hours"`
	MaxUpgradesPerClusterPerDay types.Int64  `tfsdk:"max_upgrades_per_cluster_per_day"`
	Reason                      types.String `tfsdk:"reason"`
	IsDefault                   types.Bool   `tfsdk:"is_default"`
	UpdatedAt                   types.String `tfsdk:"updated_at"`
	UpdatedBy                   types.String `tfsdk:"updated_by"`
}

// addonFixWindowModel is the maintenance window: any_time, or the days, the
// UTC start hour and the length of the window.
type addonFixWindowModel struct {
	AnyTime       types.Bool  `tfsdk:"any_time"`
	Days          types.Set   `tfsdk:"days"`
	StartHourUTC  types.Int64 `tfsdk:"start_hour_utc"`
	DurationHours types.Int64 `tfsdk:"duration_hours"`
}

var addonFixWindowAttributeTypes = map[string]attr.Type{
	"any_time":       types.BoolType,
	"days":           types.SetType{ElemType: types.StringType},
	"start_hour_utc": types.Int64Type,
	"duration_hours": types.Int64Type,
}

// addonFixPolicyField is one of the setting's six fields, as the model holds
// it.
type addonFixPolicyField struct {
	name  string
	value func(model *addonFixPolicyModel) attr.Value
}

// addonFixPolicyFields are the six fields a write may name, in the order
// the platform documents them.
var addonFixPolicyFields = []addonFixPolicyField{
	{"production_level", func(model *addonFixPolicyModel) attr.Value { return model.ProductionLevel }},
	{"non_production_level", func(model *addonFixPolicyModel) attr.Value { return model.NonProductionLevel }},
	{"maintenance_window", func(model *addonFixPolicyModel) attr.Value { return model.MaintenanceWindow }},
	{"severity_floor", func(model *addonFixPolicyModel) attr.Value { return model.SeverityFloor }},
	{"production_rehearsal_hours", func(model *addonFixPolicyModel) attr.Value { return model.ProductionRehearsalHours }},
	{"max_upgrades_per_cluster_per_day", func(model *addonFixPolicyModel) attr.Value { return model.MaxUpgradesPerClusterPerDay }},
}

// NewAddonFixPolicyResource returns the ankra_addon_fix_policy resource, the
// counterpart of `ankra security addon-fixes set`.
func NewAddonFixPolicyResource() resource.Resource {
	return &addonFixPolicyResource{}
}

func (policyResource *addonFixPolicyResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_addon_fix_policy"
}

// addonFixTrialToday says what ankra_runs_it does today, in the words the
// CLI uses (ankra-cli v0.114.1): the automatic lane runs as a trial.
const addonFixTrialToday = "today it runs as a trial that records what it would have done and changes nothing"

// addonFixLevelDescription explains the three levels.
const addonFixLevelDescription = "`you_run_it` (the fix card only), `together` (Ankra prepares the upgrade and a person approves it) " +
	"or `ankra_runs_it` (Ankra is to upgrade on its own, an upgrade that passed the fix proof and the breaking-change check, " +
	"inside the limits; " + addonFixTrialToday + ")"

func (policyResource *addonFixPolicyResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	optionalLevel := func(description string) schema.StringAttribute {
		return schema.StringAttribute{
			MarkdownDescription: description + ": " + addonFixLevelDescription + ". Unset, Terraform leaves it as stored.",
			Optional:            true,
			Computed:            true,
			Validators:          []validator.String{securityOneOf(client.AddonFixLevels...)},
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
	}
	response.Schema = schema.Schema{
		MarkdownDescription: "The organisation's **Security fixes for add-ons** setting (`ankra security addon-fixes`): who upgrades a " +
			"Helm add-on to the release that clears its vulnerabilities, for production clusters (with every cluster nobody " +
			"confirmed as non-production) and for confirmed non-production clusters, and the limits Ankra keeps to when it " +
			"is to upgrade on its own (" + addonFixTrialToday + "). There is one setting per organisation, so declare this " +
			"resource at most once. It belongs to " +
			"the organisation, not to a project, so it needs no provider `project_id`.\n\n" +
			"**Only what the configuration sets is written.** Every write names only the fields the configuration sets (a " +
			"merge patch), so a field it leaves out keeps what the portal, the CLI or anything else stored, and reads back " +
			"without a plan. Removing a field from the configuration stops managing it and leaves its value. Creating the " +
			"resource while the organisation stores a setting whose configured fields differ is refused: import it first, so " +
			"the plan shows each change. An apply reads the setting again just before it writes and is refused when a field " +
			"it would write changed since the last refresh. That read and the write are two requests, so a change made in the " +
			"moment between them is not caught; the platform applies the write under the organisation's lock and to the " +
			"fields it names only.\n\n" +
			"**Raising a column to `ankra_runs_it` is the organisation's consent.** Only an organisation owner or admin can make " +
			"it, through a token that carries `organisation.manage` when it is a scoped token, and it needs `reason`, one line " +
			"the platform keeps in the audit log: a plan that raises a column without one is refused. Loosening a limit while a " +
			"column is `ankra_runs_it` (clearing or moving the window, a higher daily cap, a shorter rehearsal) also needs an " +
			"owner or admin.\n\n" +
			"**Destroy writes the platform's defaults back to the whole setting**, including the fields the configuration did " +
			"not set: `together` for both columns, any time, the `high` floor, a 24 hour rehearsal and at most 2 upgrades per " +
			"cluster a day. The platform has no reset, so the setting stays the organisation's own afterwards (`is_default` " +
			"stays `false`).\n\n" +
			"Reading needs `security.read`; writing needs `security.manage`. The trial records of what Ankra would have done " +
			"are read-only and not managed here (`ankra security addon-fixes trial`).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Fixed identifier of the setting, `" + addonFixPolicyID + "`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"production_level":     optionalLevel("Level for production clusters and every cluster whose purpose nobody confirmed"),
			"non_production_level": optionalLevel("Level for clusters a person confirmed are not production"),
			"maintenance_window": schema.SingleNestedAttribute{
				MarkdownDescription: "When automatic upgrades may start, in UTC: `any_time = true` for any hour (the default), or " +
					"`days`, `start_hour_utc` and `duration_hours` for a weekly window. A window that runs past midnight belongs to " +
					"the day it opened on. Unset, Terraform leaves it as stored.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Object{objectplanmodifier.UseStateForUnknown()},
				Attributes: map[string]schema.Attribute{
					"any_time": schema.BoolAttribute{
						MarkdownDescription: "`true`: no window, Ankra may start an upgrade at any hour, and the other three stay unset. " +
							"Leave it out (or `false`) with a window.",
						Optional: true,
						Computed: true,
					},
					"days": schema.SetAttribute{
						MarkdownDescription: "Days the window opens on: `mon`, `tue`, `wed`, `thu`, `fri`, `sat` or `sun`.",
						Optional:            true,
						ElementType:         types.StringType,
						Validators:          []validator.Set{osPatchWindowDaysValidator{}},
					},
					"start_hour_utc": schema.Int64Attribute{
						MarkdownDescription: "Hour the window opens at, in UTC, 0 to 23.",
						Optional:            true,
						Validators:          []validator.Int64{costInt64RangeValidator{minimum: 0, maximum: client.AddonFixMaxWindowStartHour}},
					},
					"duration_hours": schema.Int64Attribute{
						MarkdownDescription: "How long the window stays open, 1 to 12 hours.",
						Optional:            true,
						Validators: []validator.Int64{costInt64RangeValidator{
							minimum: client.AddonFixMinWindowHours, maximum: client.AddonFixMaxWindowHours,
						}},
					},
				},
			},
			"severity_floor": schema.StringAttribute{
				MarkdownDescription: "The least a release must clear before Ankra upgrades to it without a person: `high` (at least " +
					"one HIGH, CRITICAL or known-exploited finding), the only floor today. Unset, Terraform leaves it as stored.",
				Optional:      true,
				Computed:      true,
				Validators:    []validator.String{securityOneOf(client.AddonFixSeverityFloors...)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"production_rehearsal_hours": schema.Int64Attribute{
				MarkdownDescription: "How long the same upgrade must have run on a non-production cluster before production may run " +
					"it without a person, 24 to 720 hours. Unset, Terraform leaves it as stored.",
				Optional: true,
				Computed: true,
				Validators: []validator.Int64{costInt64RangeValidator{
					minimum: client.AddonFixMinRehearsalHours, maximum: client.AddonFixMaxRehearsalHours,
				}},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"max_upgrades_per_cluster_per_day": schema.Int64Attribute{
				MarkdownDescription: "The most automatic add-on upgrades one cluster takes in a day, 1 to 10. Unset, Terraform leaves " +
					"it as stored.",
				Optional: true,
				Computed: true,
				Validators: []validator.Int64{costInt64RangeValidator{
					minimum: client.AddonFixMinUpgradesPerDay, maximum: client.AddonFixMaxUpgradesPerDay,
				}},
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"reason": schema.StringAttribute{
				MarkdownDescription: "Why, in one line of at most 500 characters, sent with every change this resource writes and " +
					"kept in the organisation's audit log. Required when a change raises a column to `ankra_runs_it`. The platform " +
					"does not return it, so changing only the reason writes nothing.",
				Optional:   true,
				Validators: []validator.String{addonFixReasonValidator{maximum: client.AddonFixMaxReasonLength, isOneLine: true}},
			},
			"is_default": schema.BoolAttribute{
				MarkdownDescription: "Whether the organisation never stored a setting, so every field is the platform's default. Any " +
					"write, including the defaults destroy writes back, makes it `false`.",
				Computed: true,
			},
			"updated_at": schema.StringAttribute{
				MarkdownDescription: "When the setting was last changed (RFC 3339), or null while the organisation never stored one.",
				Computed:            true,
			},
			"updated_by": schema.StringAttribute{
				MarkdownDescription: "Who last changed the setting, or null while the organisation never stored one.",
				Computed:            true,
			},
		},
	}
}

// ValidateConfig refuses a window that is neither any time nor a whole
// window.
func (policyResource *addonFixPolicyResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var window types.Object
	response.Diagnostics.Append(request.Config.GetAttribute(ctx, path.Root("maintenance_window"), &window)...)
	if response.Diagnostics.HasError() {
		return
	}
	addonFixValidateWindow(ctx, path.Root("maintenance_window"), window, &response.Diagnostics)
}

// addonFixValidateWindow holds a configured window to one of its two forms:
// any_time = true alone, or days, start_hour_utc and duration_hours.
func addonFixValidateWindow(ctx context.Context, windowPath path.Path, window types.Object, diagnostics *diag.Diagnostics) {
	if window.IsNull() || window.IsUnknown() {
		return
	}
	var model addonFixWindowModel
	diagnostics.Append(window.As(ctx, &model, basetypes.ObjectAsOptions{UnhandledUnknownAsEmpty: true})...)
	if diagnostics.HasError() || model.AnyTime.IsUnknown() {
		return
	}
	hasWindowField := !model.Days.IsNull() || !model.StartHourUTC.IsNull() || !model.DurationHours.IsNull()
	if model.AnyTime.ValueBool() {
		if hasWindowField {
			diagnostics.AddAttributeError(windowPath, "Window and any time both set",
				"any_time = true means no window. Leave days, start_hour_utc and duration_hours out, or drop any_time to set a window.")
		}
		return
	}
	for _, missing := range []struct {
		name      string
		isMissing bool
	}{
		{"days", model.Days.IsNull()},
		{"start_hour_utc", model.StartHourUTC.IsNull()},
		{"duration_hours", model.DurationHours.IsNull()},
	} {
		if missing.isMissing {
			diagnostics.AddAttributeError(windowPath.AtName(missing.name), "Incomplete maintenance window",
				"A window needs days, start_hour_utc and duration_hours. Set "+missing.name+", or set any_time = true for any hour.")
		}
	}
}

// ModifyPlan completes a configured window (any_time is false beside one),
// refuses at plan time a raise to ankra_runs_it without a reason, and keeps
// the computed attributes when nothing the platform stores changes.
func (policyResource *addonFixPolicyResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.Plan.Raw.IsNull() {
		return
	}
	var plan addonFixPolicyModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	var state *addonFixPolicyModel
	if !request.State.Raw.IsNull() {
		state = &addonFixPolicyModel{}
		response.Diagnostics.Append(request.State.Get(ctx, state)...)
	}
	if response.Diagnostics.HasError() {
		return
	}
	var config addonFixPolicyModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	plan.MaintenanceWindow = addonFixCompleteWindow(ctx, plan.MaintenanceWindow, &response.Diagnostics)
	columns := []struct {
		name       string
		configured types.String
		planned    types.String
		prior      func(model *addonFixPolicyModel) types.String
	}{
		{"production_level", config.ProductionLevel, plan.ProductionLevel,
			func(model *addonFixPolicyModel) types.String { return model.ProductionLevel }},
		{"non_production_level", config.NonProductionLevel, plan.NonProductionLevel,
			func(model *addonFixPolicyModel) types.String { return model.NonProductionLevel }},
	}
	for _, column := range columns {
		if column.configured.IsUnknown() {
			response.Diagnostics.AddAttributeError(path.Root(column.name), "Level not known when planning",
				"The level must be known when planning, so the plan shows whether it lets Ankra upgrade on its own. Set "+
					column.name+" from a value known before apply.")
		}
	}
	// The level before this change: the refreshed state, or on create what
	// the platform stores now, read only when a column is planned to
	// ankra_runs_it without a reason.
	prior := state
	for _, column := range columns {
		if column.planned.IsUnknown() || column.planned.ValueString() != client.AddonFixLevelAnkraRunsIt || !plan.Reason.IsNull() {
			continue
		}
		if prior == nil {
			prior = policyResource.storedForPlan(ctx)
		}
		if prior != nil && column.prior(prior).ValueString() == client.AddonFixLevelAnkraRunsIt {
			continue
		}
		response.Diagnostics.AddAttributeError(path.Root("reason"), "Reason required to let Ankra run add-on fixes",
			fmt.Sprintf("%s = \"ankra_runs_it\" means Ankra is to upgrade add-ons on its own on every cluster the column covers "+
				"(%s). That is the organisation's consent: set reason to one line (at most 500 characters) saying why. The "+
				"platform keeps it in the audit log and refuses the change without one. Only an organisation owner or admin can "+
				"make this change.", column.name, addonFixTrialToday))
	}
	if state != nil && addonFixStoredFieldsEqual(&plan, state) {
		plan.IsDefault = state.IsDefault
		plan.UpdatedAt = state.UpdatedAt
		plan.UpdatedBy = state.UpdatedBy
	}
	response.Diagnostics.Append(response.Plan.Set(ctx, &plan)...)
}

// storedForPlan reads the setting the platform stores, for a plan that
// has no state to compare with. It answers nil when it cannot read it, and
// the plan then treats the change as a raise.
func (policyResource *addonFixPolicyResource) storedForPlan(ctx context.Context) *addonFixPolicyModel {
	var lookup diag.Diagnostics
	apiClient := policyResource.requireOrganisationClient(&lookup)
	if apiClient == nil {
		return nil
	}
	current, readError := apiClient.GetAddonFixSetting(ctx)
	if readError != nil {
		return nil
	}
	stored := addonFixPolicyModelFrom(ctx, current, &lookup)
	if lookup.HasError() {
		return nil
	}
	return &stored
}

// addonFixCompleteWindow fills any_time, left out beside a window, with
// false.
func addonFixCompleteWindow(ctx context.Context, window types.Object, diagnostics *diag.Diagnostics) types.Object {
	if window.IsNull() || window.IsUnknown() {
		return window
	}
	var model addonFixWindowModel
	diagnostics.Append(window.As(ctx, &model, basetypes.ObjectAsOptions{})...)
	if diagnostics.HasError() || !model.AnyTime.IsUnknown() {
		return window
	}
	model.AnyTime = types.BoolValue(false)
	completed, completeDiagnostics := types.ObjectValueFrom(ctx, addonFixWindowAttributeTypes, model)
	diagnostics.Append(completeDiagnostics...)
	return completed
}

// addonFixStoredFieldsEqual reports whether the six fields of two models
// are the same.
func addonFixStoredFieldsEqual(left, right *addonFixPolicyModel) bool {
	for _, field := range addonFixPolicyFields {
		if !field.value(left).Equal(field.value(right)) {
			return false
		}
	}
	return true
}

func (policyResource *addonFixPolicyResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := policyResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, config addonFixPolicyModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	current, readError := apiClient.GetAddonFixSetting(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the add-on security fix setting", addonFixErrorText(readError, ""))
		return
	}
	stored := addonFixPolicyModelFrom(ctx, current, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	var changes storedSettingChanges
	var names []string
	for _, field := range addonFixPolicyFields {
		if field.value(&config).IsNull() {
			continue
		}
		planned, inStore := field.value(&plan), field.value(&stored)
		if !planned.Equal(inStore) {
			changes.add(field.name, inStore.String(), planned.String())
			names = append(names, field.name)
		}
	}
	// A setting that equals the defaults, as destroy leaves it, holds nothing
	// a create would take over.
	isDefault := current.IsDefault || addonFixPoliciesEqual(current.AddonFixPolicy, addonFixDefaultsOf(current))
	if !isDefault && refuseCreateOverStoredSettings(&response.Diagnostics, addonFixPolicySubject,
		"terraform import <address> "+addonFixPolicyID, changes) {
		return
	}
	written := current
	if len(names) > 0 {
		patch := addonFixPatchFor(ctx, &plan, names, &response.Diagnostics)
		if response.Diagnostics.HasError() {
			return
		}
		var writeError error
		written, writeError = apiClient.PatchAddonFixSetting(ctx, patch)
		if writeError != nil {
			response.Diagnostics.AddError("Unable to write the add-on security fix setting", addonFixErrorText(writeError, ""))
			return
		}
	}
	next := addonFixPolicyModelFrom(ctx, written, &response.Diagnostics)
	next.Reason = plan.Reason
	response.Diagnostics.Append(response.State.Set(ctx, &next)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (policyResource *addonFixPolicyResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := policyResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state addonFixPolicyModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	current, readError := apiClient.GetAddonFixSetting(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the add-on security fix setting", addonFixErrorText(readError, ""))
		return
	}
	next := addonFixPolicyModelFrom(ctx, current, &response.Diagnostics)
	next.Reason = state.Reason
	response.Diagnostics.Append(response.State.Set(ctx, &next)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Update writes the configured fields that changed, and only those, after
// checking that the platform still stores each of them as the last refresh
// saw it. A change of the reason alone writes nothing.
func (policyResource *addonFixPolicyResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := policyResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state, config addonFixPolicyModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	var names []string
	for _, field := range addonFixPolicyFields {
		planned := field.value(&plan)
		if field.value(&config).IsNull() || planned.IsUnknown() || planned.Equal(field.value(&state)) {
			continue
		}
		names = append(names, field.name)
	}
	plan.ID = types.StringValue(addonFixPolicyID)
	if len(names) == 0 {
		response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
		return
	}
	current, readError := apiClient.GetAddonFixSetting(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the add-on security fix setting", addonFixErrorText(readError, ""))
		return
	}
	stored := addonFixPolicyModelFrom(ctx, current, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	var changes storedSettingChanges
	for _, field := range addonFixPolicyFields {
		// Equal, not the text: a set's text follows its order, and state
		// holds the window's days in another order than the platform answers.
		if inStore, inState := field.value(&stored), field.value(&state); slices.Contains(names, field.name) && !inStore.Equal(inState) {
			changes.add(field.name, inStore.String(), inState.String())
		}
	}
	if refuseUpdateOverChangedSettings(&response.Diagnostics, addonFixPolicySubject, changes) {
		return
	}
	patch := addonFixPatchFor(ctx, &plan, names, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	written, writeError := apiClient.PatchAddonFixSetting(ctx, patch)
	if writeError != nil {
		response.Diagnostics.AddError("Unable to write the add-on security fix setting", addonFixErrorText(writeError, ""))
		return
	}
	next := addonFixPolicyModelFrom(ctx, written, &response.Diagnostics)
	// A field this apply did not write keeps its planned value: what the
	// platform holds for it may have changed since the plan, and the next
	// refresh reads that.
	next.ProductionLevel = addonFixKeepUnwritten(names, "production_level", plan.ProductionLevel, next.ProductionLevel)
	next.NonProductionLevel = addonFixKeepUnwritten(names, "non_production_level", plan.NonProductionLevel, next.NonProductionLevel)
	next.MaintenanceWindow = addonFixKeepUnwritten(names, "maintenance_window", plan.MaintenanceWindow, next.MaintenanceWindow)
	next.SeverityFloor = addonFixKeepUnwritten(names, "severity_floor", plan.SeverityFloor, next.SeverityFloor)
	next.ProductionRehearsalHours = addonFixKeepUnwritten(names, "production_rehearsal_hours", plan.ProductionRehearsalHours,
		next.ProductionRehearsalHours)
	next.MaxUpgradesPerClusterPerDay = addonFixKeepUnwritten(names, "max_upgrades_per_cluster_per_day",
		plan.MaxUpgradesPerClusterPerDay, next.MaxUpgradesPerClusterPerDay)
	next.Reason = plan.Reason
	response.Diagnostics.Append(response.State.Set(ctx, &next)...)
}

// addonFixKeepUnwritten is the planned value of a field the write did not
// name, when the plan knows it, and the written value otherwise.
func addonFixKeepUnwritten[T attr.Value](names []string, name string, planned, written T) T {
	if slices.Contains(names, name) || planned.IsUnknown() {
		return written
	}
	return planned
}

// Delete writes the platform's defaults back to the whole setting. The
// platform has no reset, so an organisation that stores no setting, or
// stores the defaults already, is left untouched.
func (policyResource *addonFixPolicyResource) Delete(ctx context.Context, _ resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := policyResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	current, readError := apiClient.GetAddonFixSetting(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the add-on security fix setting", addonFixErrorText(readError, ""))
		return
	}
	defaults := addonFixDefaultsOf(current)
	if current.IsDefault || addonFixPoliciesEqual(current.AddonFixPolicy, defaults) {
		return
	}
	patch := client.AddonFixSettingPatch{
		ProductionLevel:             &defaults.ProductionLevel,
		NonProductionLevel:          &defaults.NonProductionLevel,
		MaintenanceWindow:           defaults.MaintenanceWindow,
		ClearMaintenanceWindow:      defaults.MaintenanceWindow == nil,
		SeverityFloor:               &defaults.SeverityFloor,
		ProductionRehearsalHours:    &defaults.ProductionRehearsalHours,
		MaxUpgradesPerClusterPerDay: &defaults.MaxUpgradesPerClusterPerDay,
	}
	if _, writeError := apiClient.PatchAddonFixSetting(ctx, patch); writeError != nil {
		response.Diagnostics.AddError("Unable to write the add-on security fix defaults back", addonFixErrorText(writeError, ""))
	}
}

// ImportState accepts any identifier; the organisation has one setting.
func (policyResource *addonFixPolicyResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, response *resource.ImportStateResponse) {
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), addonFixPolicyID)...)
}

// addonFixDefaultsOf is the platform's defaults as it answered them, or
// the known defaults for an answer without them.
func addonFixDefaultsOf(setting *client.AddonFixSetting) client.AddonFixPolicy {
	if setting.Defaults.ProductionLevel == "" {
		return client.AddonFixDefaultPolicy()
	}
	return setting.Defaults
}

// addonFixPatchFor is the patch that writes the named fields of plan.
func addonFixPatchFor(ctx context.Context, plan *addonFixPolicyModel, names []string, diagnostics *diag.Diagnostics) client.AddonFixSettingPatch {
	patch := client.AddonFixSettingPatch{Reason: stringPointer(plan.Reason)}
	for _, name := range names {
		switch name {
		case "production_level":
			patch.ProductionLevel = stringPointer(plan.ProductionLevel)
		case "non_production_level":
			patch.NonProductionLevel = stringPointer(plan.NonProductionLevel)
		case "severity_floor":
			patch.SeverityFloor = stringPointer(plan.SeverityFloor)
		case "production_rehearsal_hours":
			patch.ProductionRehearsalHours = int64Pointer(plan.ProductionRehearsalHours)
		case "max_upgrades_per_cluster_per_day":
			patch.MaxUpgradesPerClusterPerDay = int64Pointer(plan.MaxUpgradesPerClusterPerDay)
		case "maintenance_window":
			window := addonFixWindowFrom(ctx, plan.MaintenanceWindow, diagnostics)
			patch.MaintenanceWindow = window
			patch.ClearMaintenanceWindow = window == nil
		}
	}
	return patch
}

// addonFixWindowFrom reads a planned window: nil for any time, the days in
// the platform's order otherwise.
func addonFixWindowFrom(ctx context.Context, window types.Object, diagnostics *diag.Diagnostics) *client.AddonFixMaintenanceWindow {
	var model addonFixWindowModel
	diagnostics.Append(window.As(ctx, &model, basetypes.ObjectAsOptions{})...)
	if diagnostics.HasError() || model.AnyTime.ValueBool() {
		return nil
	}
	days := clusterSettingsStringsFromSet(ctx, model.Days, diagnostics)
	slices.SortFunc(days, func(left, right string) int {
		return slices.Index(client.AddonFixWindowDays, left) - slices.Index(client.AddonFixWindowDays, right)
	})
	return &client.AddonFixMaintenanceWindow{
		Days:          days,
		StartHourUTC:  model.StartHourUTC.ValueInt64(),
		DurationHours: model.DurationHours.ValueInt64(),
	}
}

// addonFixWindowObject is a stored window as the model holds it: any_time
// for none.
func addonFixWindowObject(ctx context.Context, window *client.AddonFixMaintenanceWindow, diagnostics *diag.Diagnostics) types.Object {
	model := addonFixWindowModel{
		AnyTime:       types.BoolValue(true),
		Days:          types.SetNull(types.StringType),
		StartHourUTC:  types.Int64Null(),
		DurationHours: types.Int64Null(),
	}
	if window != nil {
		days, daysDiagnostics := types.SetValueFrom(ctx, types.StringType, window.Days)
		diagnostics.Append(daysDiagnostics...)
		model = addonFixWindowModel{
			AnyTime:       types.BoolValue(false),
			Days:          days,
			StartHourUTC:  types.Int64Value(window.StartHourUTC),
			DurationHours: types.Int64Value(window.DurationHours),
		}
	}
	object, objectDiagnostics := types.ObjectValueFrom(ctx, addonFixWindowAttributeTypes, model)
	diagnostics.Append(objectDiagnostics...)
	return object
}

// addonFixPolicyModelFrom maps the platform's answer to state; the reason
// is the caller's to set.
func addonFixPolicyModelFrom(ctx context.Context, setting *client.AddonFixSetting, diagnostics *diag.Diagnostics) addonFixPolicyModel {
	return addonFixPolicyModel{
		ID:                          types.StringValue(addonFixPolicyID),
		ProductionLevel:             types.StringValue(setting.ProductionLevel),
		NonProductionLevel:          types.StringValue(setting.NonProductionLevel),
		MaintenanceWindow:           addonFixWindowObject(ctx, setting.MaintenanceWindow, diagnostics),
		SeverityFloor:               types.StringValue(setting.SeverityFloor),
		ProductionRehearsalHours:    types.Int64Value(setting.ProductionRehearsalHours),
		MaxUpgradesPerClusterPerDay: types.Int64Value(setting.MaxUpgradesPerClusterPerDay),
		Reason:                      types.StringNull(),
		IsDefault:                   types.BoolValue(setting.IsDefault),
		UpdatedAt:                   types.StringPointerValue(setting.UpdatedAt),
		UpdatedBy:                   types.StringPointerValue(setting.UpdatedBy),
	}
}

// addonFixPoliciesEqual reports whether two settings are the same: the
// same levels, limits and window, days compared as a set.
func addonFixPoliciesEqual(left, right client.AddonFixPolicy) bool {
	if left.ProductionLevel != right.ProductionLevel || left.NonProductionLevel != right.NonProductionLevel ||
		left.SeverityFloor != right.SeverityFloor || left.ProductionRehearsalHours != right.ProductionRehearsalHours ||
		left.MaxUpgradesPerClusterPerDay != right.MaxUpgradesPerClusterPerDay {
		return false
	}
	if left.MaintenanceWindow == nil || right.MaintenanceWindow == nil {
		return left.MaintenanceWindow == nil && right.MaintenanceWindow == nil
	}
	leftDays, rightDays := slices.Clone(left.MaintenanceWindow.Days), slices.Clone(right.MaintenanceWindow.Days)
	slices.Sort(leftDays)
	slices.Sort(rightDays)
	return left.MaintenanceWindow.StartHourUTC == right.MaintenanceWindow.StartHourUTC &&
		left.MaintenanceWindow.DurationHours == right.MaintenanceWindow.DurationHours && slices.Equal(leftDays, rightDays)
}
