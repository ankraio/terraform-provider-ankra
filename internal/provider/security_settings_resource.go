// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

// securitySettingsID is the fixed identifier of the organisation's one set of
// security settings.
const securitySettingsID = "security_settings"

var (
	_ resource.Resource                = (*securitySettingsResource)(nil)
	_ resource.ResourceWithConfigure   = (*securitySettingsResource)(nil)
	_ resource.ResourceWithImportState = (*securitySettingsResource)(nil)
)

type securitySettingsResource struct {
	configuredClient
}

type securitySettingsModel struct {
	ID              types.String `tfsdk:"id"`
	CriticalFixDays types.Int64  `tfsdk:"critical_fix_days"`
	HighFixDays     types.Int64  `tfsdk:"high_fix_days"`
	IsDefault       types.Bool   `tfsdk:"is_default"`
	UpdatedAt       types.String `tfsdk:"updated_at"`
}

// securitySettingsAttributes are the settings the configuration may set.
var securitySettingsAttributes = []string{"critical_fix_days", "high_fix_days"}

// NewSecuritySettingsResource returns the ankra_security_settings resource:
// the organisation's fix deadlines, the goals of Security > Dashboard.
func NewSecuritySettingsResource() resource.Resource {
	return &securitySettingsResource{}
}

func (settingsResource *securitySettingsResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_security_settings"
}

func (settingsResource *securitySettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "The organisation's security fix deadlines: how many days a critical or a high issue may stay open, the goals " +
			"**Security → Dashboard** measures time to fix against. There is one set per organisation, so declare this resource at most once. " +
			"It belongs to the organisation, not to a project, so it needs no provider `project_id`. " +
			"Creating it while the deadlines were already set outside Terraform (and differ from the configuration) is refused: import it instead. " +
			"The platform has no reset, so destroying it writes the default back (30 days for critical, 90 for high) for each deadline the " +
			"configuration set, and leaves the other as it is; the deadlines then stay the organisation's own (`is_default` stays `false`). " +
			"After an import, before the first apply, both deadlines count as set. " +
			"Reading needs `security.read`; writing needs `security.manage` on a token that is not pinned to a project.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Fixed identifier of the settings, `" + securitySettingsID + "`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"critical_fix_days": schema.Int64Attribute{
				MarkdownDescription: fmt.Sprintf("Days a critical issue may stay open before it counts as past its deadline, 1 to 365. Defaults to `%d`.",
					client.SecuritySettingsDefaultCriticalFixDays),
				Optional:   true,
				Computed:   true,
				Default:    int64default.StaticInt64(client.SecuritySettingsDefaultCriticalFixDays),
				Validators: []validator.Int64{costInt64RangeValidator{minimum: 1, maximum: 365}},
			},
			"high_fix_days": schema.Int64Attribute{
				MarkdownDescription: fmt.Sprintf("Days a high issue may stay open before it counts as past its deadline, 1 to 365. Defaults to `%d`.",
					client.SecuritySettingsDefaultHighFixDays),
				Optional:   true,
				Computed:   true,
				Default:    int64default.StaticInt64(client.SecuritySettingsDefaultHighFixDays),
				Validators: []validator.Int64{costInt64RangeValidator{minimum: 1, maximum: 365}},
			},
			"is_default": schema.BoolAttribute{
				MarkdownDescription: "Whether the organisation never set its own deadlines, so both are the platform's. Any write, " +
					"including the defaults written back on destroy, makes it `false`.",
				Computed: true,
			},
			"updated_at": schema.StringAttribute{
				MarkdownDescription: "When the deadlines were last written (RFC 3339), or null while the organisation never set them.",
				Computed:            true,
			},
		},
	}
}

func (settingsResource *securitySettingsResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := settingsResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan securitySettingsModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	current, err := apiClient.GetSecuritySettings(ctx)
	if err != nil {
		response.Diagnostics.AddError("Unable to read security settings", err.Error())
		return
	}
	if !current.IsDefault && !securitySettingsMatch(current, plan) {
		response.Diagnostics.AddError("Security settings already set",
			fmt.Sprintf("The organisation's fix deadlines were set outside Terraform (critical %d days, high %d days). "+
				"Creating this resource would overwrite them, so import it instead: terraform import <address> %s",
				current.CriticalFixDays, current.HighFixDays, securitySettingsID))
		return
	}
	written, err := apiClient.UpdateSecuritySettings(ctx, securitySettingsUpdateFromModel(plan))
	if err != nil {
		response.Diagnostics.AddError("Unable to write security settings", err.Error())
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, securitySettingsModelFrom(written))...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
	costRecordConfiguredAttributes(ctx, request.Config, securitySettingsAttributes, response.Private, &response.Diagnostics)
}

func (settingsResource *securitySettingsResource) Read(ctx context.Context, _ resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := settingsResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	settings, err := apiClient.GetSecuritySettings(ctx)
	if err != nil {
		response.Diagnostics.AddError("Unable to read security settings", err.Error())
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, securitySettingsModelFrom(settings))...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (settingsResource *securitySettingsResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := settingsResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan securitySettingsModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	written, err := apiClient.UpdateSecuritySettings(ctx, securitySettingsUpdateFromModel(plan))
	if err != nil {
		response.Diagnostics.AddError("Unable to write security settings", err.Error())
		return
	}
	response.Diagnostics.Append(response.State.Set(ctx, securitySettingsModelFrom(written))...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
	costRecordConfiguredAttributes(ctx, request.Config, securitySettingsAttributes, response.Private, &response.Diagnostics)
}

// Delete writes the default back for every deadline the configuration set and
// keeps the other as it is now. The platform has no reset, so an organisation
// whose deadlines are still the platform's is left untouched, and a write
// that would change nothing is not sent.
func (settingsResource *securitySettingsResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := settingsResource.requireOrganisationClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	configured := costConfiguredAttributes(ctx, securitySettingsAttributes, request.Private, &response.Diagnostics)
	current, err := apiClient.GetSecuritySettings(ctx)
	if err != nil {
		response.Diagnostics.AddError("Unable to read security settings", err.Error())
		return
	}
	if current.IsDefault {
		return
	}
	reset := client.SecuritySettingsUpdate{CriticalFixDays: current.CriticalFixDays, HighFixDays: current.HighFixDays}
	if configured["critical_fix_days"] {
		reset.CriticalFixDays = client.SecuritySettingsDefaultCriticalFixDays
	}
	if configured["high_fix_days"] {
		reset.HighFixDays = client.SecuritySettingsDefaultHighFixDays
	}
	if reset.CriticalFixDays == current.CriticalFixDays && reset.HighFixDays == current.HighFixDays {
		return
	}
	if _, err := apiClient.UpdateSecuritySettings(ctx, reset); err != nil {
		response.Diagnostics.AddError("Unable to reset security settings", err.Error())
	}
}

// ImportState accepts any identifier; the organisation has one set of
// security settings.
func (settingsResource *securitySettingsResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, response *resource.ImportStateResponse) {
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), securitySettingsID)...)
}

// securitySettingsMatch reports whether the stored deadlines already are what
// the plan declares, in which case adopting them overwrites nothing.
func securitySettingsMatch(settings *client.SecuritySettings, plan securitySettingsModel) bool {
	return settings.CriticalFixDays == plan.CriticalFixDays.ValueInt64() && settings.HighFixDays == plan.HighFixDays.ValueInt64()
}

func securitySettingsUpdateFromModel(model securitySettingsModel) client.SecuritySettingsUpdate {
	return client.SecuritySettingsUpdate{
		CriticalFixDays: model.CriticalFixDays.ValueInt64(),
		HighFixDays:     model.HighFixDays.ValueInt64(),
	}
}

// securitySettingsModelFrom maps the platform's answer to state. The
// deadlines are always the ones in force, so a change made in the portal
// reads as drift.
func securitySettingsModelFrom(settings *client.SecuritySettings) *securitySettingsModel {
	return &securitySettingsModel{
		ID:              types.StringValue(securitySettingsID),
		CriticalFixDays: types.Int64Value(settings.CriticalFixDays),
		HighFixDays:     types.Int64Value(settings.HighFixDays),
		IsDefault:       types.BoolValue(settings.IsDefault),
		UpdatedAt:       types.StringPointerValue(settings.UpdatedAt),
	}
}
