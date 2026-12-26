// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strings"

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

const applicationEnvValueMaximumBytes = 8192

var (
	_ resource.Resource                = (*applicationEnvValueResource)(nil)
	_ resource.ResourceWithConfigure   = (*applicationEnvValueResource)(nil)
	_ resource.ResourceWithImportState = (*applicationEnvValueResource)(nil)
)

type applicationEnvValueResource struct {
	configuredClient
}

type applicationEnvValueModel struct {
	ID            types.String `tfsdk:"id"`
	ApplicationID types.String `tfsdk:"application_id"`
	EnvironmentID types.String `tfsdk:"environment_id"`
	Key           types.String `tfsdk:"key"`
	Value         types.String `tfsdk:"value"`
	ConfirmPlain  types.Bool   `tfsdk:"confirm_plain"`
}

// NewApplicationEnvValueResource returns the ankra_application_env_value
// resource, the counterpart of `ankra application env-values`.
func NewApplicationEnvValueResource() resource.Resource {
	return &applicationEnvValueResource{}
}

func (valueResource *applicationEnvValueResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_application_env_value"
}

func (valueResource *applicationEnvValueResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	response.Schema = schema.Schema{
		MarkdownDescription: "One plain environment variable of an application: the default every environment shares, or one environment's own " +
			"value. **The value is not a secret**: it is readable in Ankra by everyone who can read the application, and it is stored in " +
			"Terraform state and shown in plans in plain text. Use `ankra_application_env_secret` for a credential.\n\n" +
			"A new value reaches a running environment with its next deploy. Creating the resource over a value that differs from the " +
			"configuration is refused, so import it first. Destroying a shared default removes it. Destroying an environment's own value makes " +
			"the shared default apply there again; it does not turn the variable off in that environment.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "`<application_id>/<key>`, or `<application_id>/<environment_id>/<key>` for an environment's own value.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"application_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the application. Changing it replaces the value.",
				Required:            true,
				PlanModifiers:       replace,
			},
			"environment_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the environment the value is for. Unset manages the default every environment shares. Changing it replaces the value.",
				Optional:            true,
				PlanModifiers:       replace,
			},
			"key": schema.StringAttribute{
				MarkdownDescription: "Name of the environment variable: letters, digits and underscores, starting with a letter or underscore, at most 63 characters. Changing it replaces the value.",
				Required:            true,
				PlanModifiers:       replace,
				Validators:          []validator.String{applicationEnvSecretKeyValidator{}},
			},
			"value": schema.StringAttribute{
				MarkdownDescription: "The value, 1 to 8192 bytes, stored in plain text.",
				Required:            true,
				Validators:          []validator.String{applicationEnvValueValidator{}},
			},
			"confirm_plain": schema.BoolAttribute{
				MarkdownDescription: "The platform refuses a value that looks like a credential. Set this to `true` to say that it is not one. " +
					"It counts when the value is written and is not stored on the platform.",
				Optional: true,
			},
		},
	}
}

func (valueResource *applicationEnvValueResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := valueResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan applicationEnvValueModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetApplicationEnvValue(ctx, plan.ApplicationID.ValueString(), plan.EnvironmentID.ValueString(), plan.Key.ValueString())
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the application's environment values", cloudDNSAccessErrorText(readError))
		return
	}
	plan.ID = types.StringValue(applicationEnvValueID(plan))
	if applicationEnvValueIsTurnedOff(stored, plan) {
		response.Diagnostics.AddError("Environment variable is turned off in this environment",
			fmt.Sprintf("%s is turned off in environment %s, and creating the resource would turn it on again. Nothing was changed. To manage it "+
				"here, first make the shared value apply again: ankra application env-values inherit.", plan.Key.ValueString(), plan.EnvironmentID.ValueString()))
		return
	}
	if applicationEnvValueIsOwn(stored, plan) {
		var changes storedSettingChanges
		changes.add("value of "+plan.Key.ValueString(), quotedSetting(stored.Value), knownStringSetting(plan.Value))
		if refuseCreateOverStoredSettings(&response.Diagnostics, "an environment variable "+plan.Key.ValueString(),
			"terraform import <address> "+plan.ID.ValueString(), changes) {
			return
		}
	} else if !valueResource.write(ctx, apiClient, plan, &response.Diagnostics) {
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (valueResource *applicationEnvValueResource) write(ctx context.Context, apiClient *client.Client, plan applicationEnvValueModel, diagnostics *diag.Diagnostics) bool {
	if writeError := apiClient.SetApplicationEnvValue(ctx, plan.ApplicationID.ValueString(), plan.EnvironmentID.ValueString(),
		plan.Key.ValueString(), plan.Value.ValueString(), plan.ConfirmPlain.ValueBool()); writeError != nil {
		diagnostics.AddError("Unable to set the environment variable "+plan.Key.ValueString(), cloudDNSAccessErrorText(writeError))
		return false
	}
	return true
}

func (valueResource *applicationEnvValueResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := valueResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state applicationEnvValueModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	stored, readError := apiClient.GetApplicationEnvValue(ctx, state.ApplicationID.ValueString(), state.EnvironmentID.ValueString(), state.Key.ValueString())
	if readError != nil {
		if !isFeatureNotEnabled(readError) && removeWhenNotFound(ctx, readError, apiClient, response) {
			return
		}
		response.Diagnostics.AddError("Unable to read the application's environment values", cloudDNSAccessErrorText(readError))
		return
	}
	if !applicationEnvValueIsOwn(stored, state) {
		response.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(applicationEnvValueID(state))
	state.Value = types.StringPointerValue(stored.Value)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (valueResource *applicationEnvValueResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := valueResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state applicationEnvValueModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	if !plan.Value.Equal(state.Value) && !valueResource.write(ctx, apiClient, plan, &response.Diagnostics) {
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete removes the shared default, or makes it apply again in the
// environment that had its own value.
func (valueResource *applicationEnvValueResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := valueResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state applicationEnvValueModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	deleteError := apiClient.RemoveApplicationEnvValue(ctx, state.ApplicationID.ValueString(), state.EnvironmentID.ValueString(), state.Key.ValueString())
	if deleteError == nil {
		return
	}
	if !isFeatureNotEnabled(deleteError) &&
		(deletedWhenNotFound(ctx, deleteError, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError()) {
		return
	}
	response.Diagnostics.AddError("Unable to remove the environment variable "+state.Key.ValueString(), cloudDNSAccessErrorText(deleteError))
}

// ImportState imports a shared default by <application_id>/<key> and an
// environment's own value by <application_id>/<environment_id>/<key>.
func (valueResource *applicationEnvValueResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	names := []string{"application_id", "key"}
	if strings.Count(request.ID, "/") == 2 {
		names = []string{"application_id", "environment_id", "key"}
	}
	parts, splitError := applicationSplitImportID(request.ID, names...)
	if splitError != nil {
		response.Diagnostics.AddError("Invalid import id", splitError.Error()+", or application_id/environment_id/key for an environment's own value")
		return
	}
	for index, name := range names {
		response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root(name), parts[index])...)
	}
}

func applicationEnvValueID(model applicationEnvValueModel) string {
	if model.EnvironmentID.ValueString() == "" {
		return model.ApplicationID.ValueString() + "/" + model.Key.ValueString()
	}
	return model.ApplicationID.ValueString() + "/" + model.EnvironmentID.ValueString() + "/" + model.Key.ValueString()
}

// applicationEnvValueIsOwn reports whether stored is the value the resource
// manages: in an environment a shared default shows too, and is not its own.
func applicationEnvValueIsOwn(stored *client.ApplicationEnvValue, model applicationEnvValueModel) bool {
	return stored != nil && stored.Status == client.ApplicationEnvValueSet &&
		(model.EnvironmentID.IsNull() || clusterSettingsValueOr(stored.Source, "") == client.ApplicationEnvValueFromEnvironment)
}

func applicationEnvValueIsTurnedOff(stored *client.ApplicationEnvValue, model applicationEnvValueModel) bool {
	return stored != nil && !model.EnvironmentID.IsNull() && stored.Status == client.ApplicationEnvValueDisabled
}

// applicationEnvValueValidator applies the platform's bounds on a value.
type applicationEnvValueValidator struct{}

func (applicationEnvValueValidator) Description(_ context.Context) string {
	return fmt.Sprintf("value must be 1 to %d bytes and hold no NUL character", applicationEnvValueMaximumBytes)
}

func (value applicationEnvValueValidator) MarkdownDescription(ctx context.Context) string {
	return value.Description(ctx)
}

func (value applicationEnvValueValidator) ValidateString(ctx context.Context, request validator.StringRequest, response *validator.StringResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	configured := request.ConfigValue.ValueString()
	if configured == "" || len(configured) > applicationEnvValueMaximumBytes || strings.ContainsRune(configured, 0) {
		response.Diagnostics.AddAttributeError(request.Path, "Invalid environment value", value.Description(ctx)+".")
	}
}
