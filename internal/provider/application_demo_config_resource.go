// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ resource.Resource                = (*applicationDemoConfigResource)(nil)
	_ resource.ResourceWithConfigure   = (*applicationDemoConfigResource)(nil)
	_ resource.ResourceWithImportState = (*applicationDemoConfigResource)(nil)
)

type applicationDemoConfigResource struct {
	configuredClient
}

type applicationDemoEnvironmentModel struct {
	Name   types.String `tfsdk:"name"`
	Value  types.String `tfsdk:"value"`
	Secret types.Bool   `tfsdk:"secret"`
}

type applicationDemoConfigModel struct {
	ApplicationID      types.String                      `tfsdk:"application_id"`
	Env                []applicationDemoEnvironmentModel `tfsdk:"env"`
	Database           types.Bool                        `tfsdk:"database"`
	BaseStackID        types.String                      `tfsdk:"base_stack_id"`
	MigrateCommand     types.String                      `tfsdk:"migrate_command"`
	DatabaseExtensions types.List                        `tfsdk:"database_extensions"`
	Protected          types.Bool                        `tfsdk:"protected"`
	ProtectedUsername  types.String                      `tfsdk:"protected_username"`
	GeneratedPassword  types.String                      `tfsdk:"generated_password"`
}

// NewApplicationDemoConfigResource returns the ankra_application_demo_config
// resource, the counterpart of `ankra application demo config set`.
func NewApplicationDemoConfigResource() resource.Resource {
	return &applicationDemoConfigResource{}
}

func (demoResource *applicationDemoConfigResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_application_demo_config"
}

func (demoResource *applicationDemoConfigResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "What every pull-request demo of an application starts with: environment variables, a throwaway database, " +
			"a shared base stack, a migration command, and an edge password guard. The counterpart of `ankra application demo config set`. " +
			"The full-stack profile and component routing are not managed here and are left as they are. " +
			"Destroying it restores the defaults: no variables, no database, no base stack and no password guard.",
		Attributes: map[string]schema.Attribute{
			"application_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the application. Changing it replaces the resource.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"env": schema.ListNestedAttribute{
				MarkdownDescription: "Environment variables every demo starts with. A secret one carries `${SECRET_SLOT:<uuid>}` references rather than plaintext. " +
					"When the platform answers `***` for a secret variable, or a `${SECRET_SLOT:<uuid>}` reference while its value in state is a plain one, " +
					"Terraform keeps the value it has in state, so a change made outside Terraform is not detected, " +
					"including one to another reference. After an import there is no such value: " +
					"the next plan shows the variable as changed, and applying it writes the configured value.",
				Optional: true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":  schema.StringAttribute{MarkdownDescription: "Variable name.", Required: true},
						"value": schema.StringAttribute{MarkdownDescription: "Variable value.", Required: true},
						"secret": schema.BoolAttribute{
							MarkdownDescription: "Whether the value references secret slots. Defaults to `false`.",
							Optional:            true,
							Computed:            true,
							Default:             booldefault.StaticBool(false),
						},
					},
				},
			},
			"database": schema.BoolAttribute{
				MarkdownDescription: "Whether each demo gets its own Postgres database. Defaults to `false`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"base_stack_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the shared demo base stack demos depend on.",
				Optional:            true,
			},
			"migrate_command": schema.StringAttribute{
				MarkdownDescription: "Command run in the application image before the demo starts. Needs `database` or `base_stack_id`.",
				Optional:            true,
			},
			"database_extensions": schema.ListAttribute{
				MarkdownDescription: "Postgres extensions the demo database creates. Needs `database`.",
				Optional:            true,
				ElementType:         types.StringType,
			},
			"protected": schema.BoolAttribute{
				MarkdownDescription: "Whether demos sit behind Ankra's edge password guard. Defaults to `false`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"protected_username": schema.StringAttribute{
				MarkdownDescription: "Login a protected demo accepts.",
				Computed:            true,
			},
			"generated_password": schema.StringAttribute{
				MarkdownDescription: "Password the platform minted when this resource turned protection on. It is only revealed once; " +
					"it stays null when protection was already on, and `ankra application demo config rotate-password` replaces it. It is held in Terraform state in plain text (marked sensitive): protect the state, or leave `protected` to the CLI.",
				Computed:      true,
				Sensitive:     true,
				PlanModifiers: []planmodifier.String{applicationDemoPasswordModifier{}},
			},
		},
	}
}

// applicationDemoPasswordModifier keeps the revealed password while protection
// stays as it is, and plans it unknown when the plan turns protection on.
type applicationDemoPasswordModifier struct{}

func (applicationDemoPasswordModifier) Description(_ context.Context) string {
	return "Keeps the minted password until protection is turned on again."
}

func (modifier applicationDemoPasswordModifier) MarkdownDescription(ctx context.Context) string {
	return modifier.Description(ctx)
}

func (applicationDemoPasswordModifier) PlanModifyString(ctx context.Context, request planmodifier.StringRequest, response *planmodifier.StringResponse) {
	if request.State.Raw.IsNull() {
		return
	}
	var plannedProtected, priorProtected types.Bool
	response.Diagnostics.Append(request.Plan.GetAttribute(ctx, path.Root("protected"), &plannedProtected)...)
	response.Diagnostics.Append(request.State.GetAttribute(ctx, path.Root("protected"), &priorProtected)...)
	if plannedProtected.IsUnknown() || (plannedProtected.ValueBool() && !priorProtected.ValueBool()) {
		return
	}
	if !plannedProtected.ValueBool() {
		response.PlanValue = types.StringNull()
		return
	}
	response.PlanValue = request.StateValue
}

func applicationDemoUpdateFrom(ctx context.Context, model *applicationDemoConfigModel, diagnostics *diag.Diagnostics) client.ApplicationDemoConfigurationUpdate {
	update := client.ApplicationDemoConfigurationUpdate{
		Env:                []client.ApplicationDemoEnvironmentVariable{},
		Database:           model.Database.ValueBool(),
		MigrateCommand:     model.MigrateCommand.ValueString(),
		DatabaseExtensions: []string{},
		Protected:          model.Protected.ValueBool(),
	}
	for _, variable := range model.Env {
		update.Env = append(update.Env, client.ApplicationDemoEnvironmentVariable{
			Name:   variable.Name.ValueString(),
			Value:  variable.Value.ValueString(),
			Secret: variable.Secret.ValueBool(),
		})
	}
	if !model.BaseStackID.IsNull() && !model.BaseStackID.IsUnknown() {
		update.BaseStack = &client.ApplicationDemoBaseStack{ID: model.BaseStackID.ValueString()}
	}
	if extensions := stringsFromList(ctx, model.DatabaseExtensions, diagnostics); extensions != nil {
		update.DatabaseExtensions = extensions
	}
	return update
}

var applicationDemoSecretReference = regexp.MustCompile(`^\$\{SECRET_SLOT:[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}\}$`)

// applicationDemoStateEnvironment is the environment a refresh takes the values
// the platform does not answer from. The platform always answers a reference,
// so one in state never stands for a hidden value: something else is stored
// there now, and the plan has to show it.
func applicationDemoStateEnvironment(environment []applicationDemoEnvironmentModel) []applicationDemoEnvironmentModel {
	known := slices.Clone(environment)
	for index := range known {
		if applicationDemoSecretReference.MatchString(known[index].Value.ValueString()) {
			known[index].Value = types.StringValue(client.ApplicationDemoHiddenValue)
		}
	}
	return known
}

// applicationDemoStandsForKnownValue reports whether the platform's answer for
// a secret variable stands for the known value: ApplicationDemoHiddenValue does
// for any, and a reference does for a plain one. A known value that is blank,
// or holds a reference or a placeholder, is compared with an answered reference
// as it is.
func applicationDemoStandsForKnownValue(answered string, known types.String) bool {
	if answered == client.ApplicationDemoHiddenValue {
		return true
	}
	plain := known.ValueString()
	return applicationDemoSecretReference.MatchString(answered) && strings.TrimSpace(plain) != "" &&
		plain != client.ApplicationDemoHiddenValue && !strings.Contains(plain, "${")
}

// applicationDemoEnvironmentFrom turns the platform's variables into the
// model's. A secret variable whose answer stands for a known value takes the
// value of the known secret variable of the same name; the first of a repeated
// name takes the first, the second the second. Without one it stays as answered.
func applicationDemoEnvironmentFrom(answered []client.ApplicationDemoEnvironmentVariable, known []applicationDemoEnvironmentModel) []applicationDemoEnvironmentModel {
	knownByName := map[string][]applicationDemoEnvironmentModel{}
	for _, variable := range known {
		name := variable.Name.ValueString()
		knownByName[name] = append(knownByName[name], variable)
	}
	var environment []applicationDemoEnvironmentModel
	for _, variable := range answered {
		value := types.StringValue(variable.Value)
		if sameName := knownByName[variable.Name]; len(sameName) > 0 {
			if variable.Secret && sameName[0].Secret.ValueBool() && applicationDemoStandsForKnownValue(variable.Value, sameName[0].Value) {
				value = sameName[0].Value
			}
			knownByName[variable.Name] = sameName[1:]
		}
		environment = append(environment, applicationDemoEnvironmentModel{
			Name:   types.StringValue(variable.Name),
			Value:  value,
			Secret: types.BoolValue(variable.Secret),
		})
	}
	return environment
}

// applicationDemoToModel writes the platform's answer into the model, whose own
// environment supplies the values the platform does not answer.
func applicationDemoToModel(configuration *client.ApplicationDemoConfiguration, model *applicationDemoConfigModel) {
	model.Env = applicationDemoEnvironmentFrom(configuration.Env, model.Env)
	model.Database = types.BoolValue(configuration.Database)
	model.BaseStackID = types.StringNull()
	if configuration.BaseStack != nil && configuration.BaseStack.ID != "" {
		model.BaseStackID = types.StringValue(configuration.BaseStack.ID)
	}
	model.MigrateCommand = types.StringNull()
	if configuration.MigrateCommand != nil {
		model.MigrateCommand = optionalString(*configuration.MigrateCommand)
	}
	model.DatabaseExtensions = types.ListNull(types.StringType)
	if configuration.DatabaseExtensions != nil && len(*configuration.DatabaseExtensions) > 0 {
		model.DatabaseExtensions = listFromStrings(*configuration.DatabaseExtensions)
	}
	isProtected := configuration.Protected != nil && *configuration.Protected
	model.Protected = types.BoolValue(isProtected)
	model.ProtectedUsername = optionalString(configuration.ProtectedUsername)
	if !isProtected {
		model.GeneratedPassword = types.StringNull()
	}
}

func (demoResource *applicationDemoConfigResource) write(ctx context.Context, plan *applicationDemoConfigModel, diagnostics *diag.Diagnostics) {
	update := applicationDemoUpdateFrom(ctx, plan, diagnostics)
	if diagnostics.HasError() {
		return
	}
	configuration, err := demoResource.client.UpdateApplicationDemoConfiguration(ctx, plan.ApplicationID.ValueString(), update)
	if err != nil {
		diagnostics.AddError("Unable to write application demo configuration", err.Error())
		return
	}
	if plan.GeneratedPassword.IsUnknown() {
		plan.GeneratedPassword = optionalString(configuration.GeneratedPassword)
	}
	applicationDemoToModel(configuration, plan)
}

func (demoResource *applicationDemoConfigResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	if demoResource.requireClient(&response.Diagnostics) == nil {
		return
	}
	var plan applicationDemoConfigModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	demoResource.write(ctx, &plan, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, demoResource.client, response.Private)...)
}

func (demoResource *applicationDemoConfigResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := demoResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state applicationDemoConfigModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	configuration, err := apiClient.GetApplicationDemoConfiguration(ctx, state.ApplicationID.ValueString())
	if removeWhenNotFound(ctx, err, demoResource.client, response) {
		return
	}
	if err != nil {
		response.Diagnostics.AddError("Unable to read application demo configuration", err.Error())
		return
	}
	state.Env = applicationDemoStateEnvironment(state.Env)
	applicationDemoToModel(configuration, &state)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, demoResource.client, response.Private)...)
}

func (demoResource *applicationDemoConfigResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	if demoResource.requireClient(&response.Diagnostics) == nil {
		return
	}
	var plan applicationDemoConfigModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	demoResource.write(ctx, &plan, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

func (demoResource *applicationDemoConfigResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := demoResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state applicationDemoConfigModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	_, err := apiClient.UpdateApplicationDemoConfiguration(ctx, state.ApplicationID.ValueString(), client.ApplicationDemoConfigurationUpdate{
		Env:                []client.ApplicationDemoEnvironmentVariable{},
		DatabaseExtensions: []string{},
	})
	if err == nil || deletedWhenNotFound(ctx, err, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError() {
		return
	}
	response.Diagnostics.AddError("Unable to restore application demo configuration", err.Error())
}

// ImportState imports by application id. The minted password is never read
// back, so `generated_password` imports as null, and a secret variable the
// platform does not answer imports as ApplicationDemoHiddenValue or a reference.
func (demoResource *applicationDemoConfigResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("application_id"), request, response)
}
