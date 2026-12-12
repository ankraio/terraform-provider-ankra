// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strconv"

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

var operatingExpectationsDataRegions = []string{"eu", "us", "any"}

const operatingExpectationsRoutineCare = "review_required"

var (
	_ resource.Resource                = (*applicationEnvironmentResource)(nil)
	_ resource.ResourceWithConfigure   = (*applicationEnvironmentResource)(nil)
	_ resource.ResourceWithImportState = (*applicationEnvironmentResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*applicationEnvironmentResource)(nil)
)

// operatingExpectationsImportedKey marks, in private state, an import whose
// read fills in the stored operating expectations.
const operatingExpectationsImportedKey = "operating_expectations_imported"

type applicationEnvironmentResource struct {
	configuredClient
}

type applicationEnvironmentModel struct {
	ID                            types.String                `tfsdk:"id"`
	ApplicationID                 types.String                `tfsdk:"application_id"`
	EnvironmentID                 types.String                `tfsdk:"environment_id"`
	Name                          types.String                `tfsdk:"name"`
	Role                          types.String                `tfsdk:"role"`
	Level                         types.String                `tfsdk:"level"`
	Areas                         types.Map                   `tfsdk:"areas"`
	Limits                        types.Object                `tfsdk:"limits"`
	OperatingExpectations         *operatingExpectationsModel `tfsdk:"operating_expectations"`
	OperatingExpectationsRevision types.Int64                 `tfsdk:"operating_expectations_revision"`
	WidenedByAdmin                types.Bool                  `tfsdk:"widened_by_admin"`
}

type operatingExpectationsModel struct {
	AvailabilityPercent types.Float64 `tfsdk:"availability_percent"`
	DataRegion          types.String  `tfsdk:"data_region"`
	RecoveryMinutes     types.Int64   `tfsdk:"recovery_minutes"`
	DataLossMinutes     types.Int64   `tfsdk:"data_loss_minutes"`
	RetentionDays       types.Int64   `tfsdk:"retention_days"`
	MonthlyBudgetCents  types.Int64   `tfsdk:"monthly_budget_cents"`
}

// NewApplicationEnvironmentResource returns the
// ankra_application_environment resource, the counterpart of
// `ankra application environments set`.
func NewApplicationEnvironmentResource() resource.Resource {
	return &applicationEnvironmentResource{}
}

func (environment *applicationEnvironmentResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_application_environment"
}

func operatingExpectationsInt64(description string, minimum, maximum int64) schema.Int64Attribute {
	return schema.Int64Attribute{
		MarkdownDescription: description,
		Required:            true,
		Validators:          []validator.Int64{alertDNSRangeValidator{minimum: minimum, maximum: maximum}},
	}
}

func (environment *applicationEnvironmentResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	attributes := autonomyLayerAttributes("the environment")
	attributes["id"] = schema.StringAttribute{
		MarkdownDescription: "`<application_id>/<environment_id>`.",
		Computed:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
	attributes["application_id"] = schema.StringAttribute{
		MarkdownDescription: "Identifier of the application. Changing it replaces the resource.",
		Required:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	attributes["environment_id"] = schema.StringAttribute{
		MarkdownDescription: "Identifier of one of the application's environments. Changing it replaces the resource.",
		Required:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	attributes["name"] = schema.StringAttribute{
		MarkdownDescription: "Name of the environment. Setting it renames the environment; one still named after its cluster cannot be renamed yet.",
		Optional:            true,
		Computed:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
	attributes["role"] = schema.StringAttribute{
		MarkdownDescription: "Role of the environment: `playground`, `production`, `staging`, `development` or `custom`.",
		Computed:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
	attributes["operating_expectations"] = schema.SingleNestedAttribute{
		MarkdownDescription: "The environment's operating expectations: intent Ankra plans and reports against. They do not provision or certify runtime controls.",
		Optional:            true,
		Attributes: map[string]schema.Attribute{
			"availability_percent": schema.Float64Attribute{
				MarkdownDescription: "Availability aimed for, 90 to 100 percent.",
				Required:            true,
			},
			"data_region": schema.StringAttribute{
				MarkdownDescription: "Where data may live: `eu`, `us` or `any`.",
				Required:            true,
				Validators:          []validator.String{organisationStringOneOf{values: operatingExpectationsDataRegions}},
			},
			"recovery_minutes":     operatingExpectationsInt64("Longest acceptable recovery, 1 to 10080 minutes.", 1, 10080),
			"data_loss_minutes":    operatingExpectationsInt64("Most data loss acceptable, 0 to 10080 minutes.", 0, 10080),
			"retention_days":       operatingExpectationsInt64("How long backups are kept, 1 to 3650 days.", 1, 3650),
			"monthly_budget_cents": operatingExpectationsInt64("Monthly budget, in cents.", 0, 100000000),
		},
	}
	attributes["operating_expectations_revision"] = schema.Int64Attribute{
		MarkdownDescription: "Revision of the adopted operating expectations; null when none was adopted.",
		Computed:            true,
	}
	response.Schema = schema.Schema{
		MarkdownDescription: "Settings of one environment of an application (`ankra application environments set`): its name, its own " +
			"\"who runs it\" layer, which applies over the application's, and its operating expectations. Environments come from " +
			"where the application is deployed, so this resource adopts an existing one and never creates or deletes it. `level`, " +
			"`areas` and `limits` always report the stored layer; a change replaces it as a whole and sends the layer the last " +
			"refresh saw as the expected one, so a layer changed between plan and apply is refused. Creating the resource adopts " +
			"the stored layer and operating expectations when the configuration matches them and writes nothing; when a level, " +
			"area, limit or expectation differs, is left out or is added to a stored layer, the create is refused and the error " +
			"names each one as `stored -> configured`: import it first. The name is checked the same way on create; an update " +
			"renames the environment after its layer is written, and refuses when it was renamed since the last refresh. " +
			"Removing the layer's level, areas or limits stays imperative (`ankra application autonomy set`). Operating " +
			"expectations are adopted as a new revision over the revision the last refresh saw, keeping their routine care. " +
			"Each part is written only when it changes. A caller confined to a project manages only environments placed in it. " +
			"Cloning an environment onto another cluster stays imperative. Destroy leaves the environment's settings as they are.",
		Attributes: attributes,
	}
}

func (environment *applicationEnvironmentResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	var plan applicationEnvironmentModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if environment.write(ctx, &plan, nil, nil, response.Private, &response.Diagnostics) {
		response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
		response.Diagnostics.Append(trackScope(ctx, environment.client, response.Private)...)
	}
}

func (environment *applicationEnvironmentResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	var plan, state applicationEnvironmentModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if environment.write(ctx, &plan, &state, request.Private, response.Private, &response.Diagnostics) {
		response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	}
}

func (environment *applicationEnvironmentResource) write(ctx context.Context, plan, state *applicationEnvironmentModel, seen privateStateReader,
	private privateStateWriter, diagnostics *diag.Diagnostics) bool {
	apiClient := environment.requireClient(diagnostics)
	if apiClient == nil || diagnostics.HasError() {
		return false
	}
	applicationID, environmentID := plan.ApplicationID.ValueString(), plan.EnvironmentID.ValueString()
	current, findError := applicationEnvironmentFind(ctx, apiClient, applicationID, environmentID)
	if findError != nil {
		diagnostics.AddError("Unable to read the application's environments", findError.Error())
		return false
	}
	if current == nil {
		diagnostics.AddAttributeError(path.Root("environment_id"), "Environment not found",
			fmt.Sprintf("Application %s has no environment %s visible to this token.", applicationID, environmentID))
		return false
	}
	store := applicationEnvironmentStore(apiClient, applicationID, environmentID)
	importCommand := "terraform import <address> " + applicationID + "/" + environmentID
	isRenamed := state != nil && !plan.Name.IsUnknown() && !plan.Name.Equal(state.Name)
	isExpectationsChanged := plan.OperatingExpectations != nil && (state == nil || state.OperatingExpectations == nil ||
		!operatingExpectationsEqual(*state.OperatingExpectations, *plan.OperatingExpectations))
	var storedExpectations *client.OperatingExpectationsRevision
	if isExpectationsChanged {
		expectations, readError := apiClient.GetOperatingExpectations(ctx, applicationID, environmentID)
		if readError != nil {
			diagnostics.AddError("Unable to read the operating expectations", readError.Error())
			return false
		}
		storedExpectations = expectations
	}
	var storedLayer *client.AutonomyLayer
	if state == nil {
		stored, changes, isRead := autonomyLayerReadStored(ctx, store, applicationEnvironmentParts(plan), diagnostics)
		if !isRead {
			return false
		}
		storedLayer = stored
		if !plan.Name.IsUnknown() {
			changes.add("name", strconv.Quote(current.Name), knownStringSetting(plan.Name))
		}
		changes = append(changes, operatingExpectationsChanges(storedExpectations, plan.OperatingExpectations)...)
		if refuseCreateOverStoredSettings(diagnostics, "settings for environment "+environmentID, importCommand, changes) {
			return false
		}
	} else {
		if isExpectationsChanged && storedExpectations != nil && state.OperatingExpectations == nil &&
			refuseCreateOverStoredSettings(diagnostics, "operating expectations for environment "+environmentID,
				"terraform state rm <address>, then "+importCommand,
				operatingExpectationsChanges(storedExpectations, plan.OperatingExpectations)) {
			return false
		}
		var changed storedSettingChanges
		if isRenamed {
			changed.add("name", strconv.Quote(current.Name), knownStringSetting(state.Name))
		}
		if isExpectationsChanged && storedExpectations != nil && state.OperatingExpectations != nil {
			changed.add("operating_expectations_revision", strconv.FormatInt(storedExpectations.Revision, 10), state.OperatingExpectationsRevision.String())
		}
		if refuseUpdateOverChangedSettings(diagnostics, "settings of environment "+environmentID, changed) {
			return false
		}
	}
	var written []string
	var isLayerWritten, isLayerDone bool
	if state == nil {
		isLayerWritten, isLayerDone = autonomyLayerAdoptOrWrite(ctx, store, applicationEnvironmentParts(plan), storedLayer, private, diagnostics)
	} else {
		isLayerWritten, isLayerDone = autonomyLayerUpdate(ctx, store, applicationEnvironmentParts(plan), applicationEnvironmentParts(state), seen, private, diagnostics)
	}
	if !isLayerDone {
		return false
	}
	if isLayerWritten {
		written = append(written, "the environment's \"who runs it\" layer")
	}
	if isRenamed {
		if renameError := apiClient.RenameApplicationEnvironment(ctx, applicationID, environmentID, plan.Name.ValueString()); renameError != nil {
			diagnostics.AddError("Unable to rename the environment", alreadyWritten(renameError.Error(), written))
			return false
		}
		written = append(written, "the environment's name")
	} else if plan.Name.IsUnknown() {
		plan.Name = types.StringValue(current.Name)
	}
	plan.Role = types.StringValue(current.Role)
	if !environment.writeExpectations(ctx, apiClient, plan, state, storedExpectations, isExpectationsChanged, written, diagnostics) {
		return false
	}
	plan.ID = types.StringValue(applicationID + "/" + environmentID)
	return true
}

// writeExpectations adopts the planned operating expectations when they
// changed. stored is the current revision, read and checked before any write:
// adopted as it is when the plan matches it and the state holds none, and
// otherwise the revision a new one is adopted over, keeping its routine care.
func (environment *applicationEnvironmentResource) writeExpectations(ctx context.Context, apiClient *client.Client, plan, state *applicationEnvironmentModel,
	stored *client.OperatingExpectationsRevision, isChanged bool, written []string, diagnostics *diag.Diagnostics) bool {
	if plan.OperatingExpectations == nil || !isChanged {
		if plan.OperatingExpectationsRevision.IsUnknown() {
			plan.OperatingExpectationsRevision = types.Int64Null()
			if state != nil {
				plan.OperatingExpectationsRevision = state.OperatingExpectationsRevision
			}
		}
		return true
	}
	if stored != nil && (state == nil || state.OperatingExpectations == nil) {
		plan.OperatingExpectationsRevision = types.Int64Value(stored.Revision)
		return true
	}
	expectedRevision := int64(0)
	routineCare := operatingExpectationsRoutineCare
	if stored != nil {
		expectedRevision = stored.Revision
		if stored.Expectations.RoutineCare != "" {
			routineCare = stored.Expectations.RoutineCare
		}
	}
	applicationID, environmentID := plan.ApplicationID.ValueString(), plan.EnvironmentID.ValueString()
	adopted, adoptError := apiClient.AdoptOperatingExpectations(ctx, applicationID, environmentID, client.OperatingExpectations{
		AvailabilityPercent: plan.OperatingExpectations.AvailabilityPercent.ValueFloat64(),
		DataRegion:          plan.OperatingExpectations.DataRegion.ValueString(),
		RecoveryMinutes:     plan.OperatingExpectations.RecoveryMinutes.ValueInt64(),
		DataLossMinutes:     plan.OperatingExpectations.DataLossMinutes.ValueInt64(),
		RetentionDays:       plan.OperatingExpectations.RetentionDays.ValueInt64(),
		MonthlyBudgetCents:  plan.OperatingExpectations.MonthlyBudgetCents.ValueInt64(),
		RoutineCare:         routineCare,
	}, expectedRevision)
	if adoptError != nil {
		diagnostics.AddError("Unable to adopt the operating expectations", alreadyWritten(adoptError.Error(), written))
		return false
	}
	plan.OperatingExpectationsRevision = types.Int64Null()
	if adopted != nil {
		plan.OperatingExpectationsRevision = types.Int64Value(adopted.Revision)
	}
	return true
}

// operatingExpectationsChanges compares the stored revision with the planned
// expectations; nothing stored has no changes.
func operatingExpectationsChanges(stored *client.OperatingExpectationsRevision, planned *operatingExpectationsModel) storedSettingChanges {
	if stored == nil || planned == nil {
		return nil
	}
	var changes storedSettingChanges
	current := stored.Expectations
	changes.add("operating_expectations.availability_percent", strconv.FormatFloat(current.AvailabilityPercent, 'g', -1, 64),
		strconv.FormatFloat(planned.AvailabilityPercent.ValueFloat64(), 'g', -1, 64))
	changes.add("operating_expectations.data_region", strconv.Quote(current.DataRegion), strconv.Quote(planned.DataRegion.ValueString()))
	changes.add("operating_expectations.recovery_minutes", strconv.FormatInt(current.RecoveryMinutes, 10), strconv.FormatInt(planned.RecoveryMinutes.ValueInt64(), 10))
	changes.add("operating_expectations.data_loss_minutes", strconv.FormatInt(current.DataLossMinutes, 10), strconv.FormatInt(planned.DataLossMinutes.ValueInt64(), 10))
	changes.add("operating_expectations.retention_days", strconv.FormatInt(current.RetentionDays, 10), strconv.FormatInt(planned.RetentionDays.ValueInt64(), 10))
	changes.add("operating_expectations.monthly_budget_cents", strconv.FormatInt(current.MonthlyBudgetCents, 10),
		strconv.FormatInt(planned.MonthlyBudgetCents.ValueInt64(), 10))
	return changes
}

// ModifyPlan warns when the layer changes.
func (environment *applicationEnvironmentResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.State.Raw.IsNull() || request.Plan.Raw.IsNull() {
		return
	}
	var plan, state applicationEnvironmentModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	autonomyLayerWarnOnChange(applicationEnvironmentParts(&plan), applicationEnvironmentParts(&state), &response.Diagnostics)
}

func (environment *applicationEnvironmentResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := environment.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state applicationEnvironmentModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	applicationID, environmentID := state.ApplicationID.ValueString(), state.EnvironmentID.ValueString()
	current, findError := applicationEnvironmentFind(ctx, apiClient, applicationID, environmentID)
	if removeWhenNotFound(ctx, findError, apiClient, response) {
		return
	}
	if findError != nil {
		response.Diagnostics.AddError("Unable to read the application's environments", findError.Error())
		return
	}
	if current == nil {
		removeWhenTargetChanged(ctx, apiClient, response)
		return
	}
	state.ID = types.StringValue(applicationID + "/" + environmentID)
	state.Name = types.StringValue(current.Name)
	state.Role = types.StringValue(current.Role)
	if !autonomyLayerRefresh(ctx, applicationEnvironmentStore(apiClient, applicationID, environmentID), applicationEnvironmentParts(&state),
		response.Private, &response.Diagnostics) {
		return
	}
	expectations, readError := apiClient.GetOperatingExpectations(ctx, applicationID, environmentID)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the operating expectations", readError.Error())
		return
	}
	state.OperatingExpectationsRevision = types.Int64Null()
	if expectations != nil {
		state.OperatingExpectationsRevision = types.Int64Value(expectations.Revision)
	}
	imported, importedDiagnostics := request.Private.GetKey(ctx, operatingExpectationsImportedKey)
	response.Diagnostics.Append(importedDiagnostics...)
	if len(imported) > 0 {
		if state.OperatingExpectations == nil {
			state.OperatingExpectations = &operatingExpectationsModel{}
		}
		response.Diagnostics.Append(response.Private.SetKey(ctx, operatingExpectationsImportedKey, nil)...)
	}
	if state.OperatingExpectations != nil {
		state.OperatingExpectations = nil
		if expectations != nil {
			state.OperatingExpectations = &operatingExpectationsModel{
				AvailabilityPercent: types.Float64Value(expectations.Expectations.AvailabilityPercent),
				DataRegion:          types.StringValue(expectations.Expectations.DataRegion),
				RecoveryMinutes:     types.Int64Value(expectations.Expectations.RecoveryMinutes),
				DataLossMinutes:     types.Int64Value(expectations.Expectations.DataLossMinutes),
				RetentionDays:       types.Int64Value(expectations.Expectations.RetentionDays),
				MonthlyBudgetCents:  types.Int64Value(expectations.Expectations.MonthlyBudgetCents),
			}
		}
	}
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Delete leaves the environment's settings as they are: the environment
// itself lives as long as the application is deployed there.
func (environment *applicationEnvironmentResource) Delete(_ context.Context, _ resource.DeleteRequest, response *resource.DeleteResponse) {
	response.Diagnostics.AddWarning("Environment settings left in place",
		"Destroy does not change the environment's name, its \"who runs it\" layer or its operating expectations: resetting the "+
			"layer could widen what Ankra does unasked. Change them with ankra application environments set if they should change.")
}

// ImportState imports by `<application_id>/<environment_id>`.
func (environment *applicationEnvironmentResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	parts, splitError := organisationSplitImportID(request.ID, 2, "<application_id>/<environment_id>")
	if splitError != nil {
		response.Diagnostics.AddError("Invalid import id", splitError.Error())
		return
	}
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("application_id"), parts[0])...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("environment_id"), parts[1])...)
	response.Diagnostics.Append(response.Private.SetKey(ctx, operatingExpectationsImportedKey, []byte("true"))...)
}

func applicationEnvironmentFind(ctx context.Context, apiClient *client.Client, applicationID, environmentID string) (*client.ApplicationEnvironmentSummary, error) {
	environments, listError := apiClient.ListApplicationEnvironments(ctx, applicationID)
	if listError != nil {
		return nil, listError
	}
	for index := range environments {
		if environments[index].ID == environmentID {
			return &environments[index], nil
		}
	}
	return nil, nil
}

// operatingExpectationsEqual compares two expectation blocks by value: a
// Float64 holds a pointer, so struct equality would never match.
func operatingExpectationsEqual(left, right operatingExpectationsModel) bool {
	return left.AvailabilityPercent.Equal(right.AvailabilityPercent) && left.DataRegion.Equal(right.DataRegion) &&
		left.RecoveryMinutes.Equal(right.RecoveryMinutes) && left.DataLossMinutes.Equal(right.DataLossMinutes) &&
		left.RetentionDays.Equal(right.RetentionDays) && left.MonthlyBudgetCents.Equal(right.MonthlyBudgetCents)
}

func applicationEnvironmentParts(model *applicationEnvironmentModel) autonomyLayerParts {
	return autonomyLayerParts{Level: &model.Level, Areas: &model.Areas, Limits: &model.Limits, WidenedByAdmin: &model.WidenedByAdmin}
}

func applicationEnvironmentStore(apiClient *client.Client, applicationID, environmentID string) autonomyLayerStore {
	return autonomyLayerStore{
		read: func(ctx context.Context) (*client.AutonomyLayer, error) {
			return apiClient.GetApplicationEnvironmentAutonomyLayer(ctx, applicationID, environmentID)
		},
		write: func(ctx context.Context, write client.AutonomyLayerWrite) (*client.AutonomyLayer, error) {
			return apiClient.SetApplicationEnvironmentAutonomyLayer(ctx, applicationID, environmentID, write)
		},
	}
}
