// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

const (
	organisationWAFSensitivityStandard = "standard"

	organisationWAFFlagNote = "The edge WAF ships behind the organisation's `edge_waf` flag: while it is off, every edge WAF call answers 404. " +
		"Reads need an organisation member, writes an organisation admin."
)

var (
	organisationWAFModes         = []string{"block", "monitor", "off"}
	organisationWAFSensitivities = []string{"standard", "strict"}
)

// organisationWAFErrorText is the platform's detail for a refused edge WAF
// request, with the two reasons the platform answers 404 for.
func organisationWAFErrorText(err error) string {
	text := cloudDNSAccessErrorText(err)
	if client.IsNotFound(err) {
		text += ". The platform answers 404 for a zone the organisation does not host, and for every edge WAF call while the organisation's edge_waf flag is off."
	}
	return text
}

// organisationWAFZoneAttribute is the zone a WAF resource belongs to.
func organisationWAFZoneAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "DNS name of the hosted zone: the organisation zone (`ankra_organisation_dns_zone`) or one of its cluster zones, " +
			"in lower case without a trailing dot. Changing it replaces the resource.",
		Required:      true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		Validators:    []validator.String{alertDNSLowerCaseValidator{}},
	}
}

func organisationWAFModeAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "`block` refuses requests the OWASP Core Rule Set flags, `monitor` logs them and refuses nothing, `off` skips inspection.",
		Required:            true,
		Validators:          []validator.String{organisationStringOneOf{values: organisationWAFModes}},
	}
}

func organisationWAFSensitivityAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "`standard` runs the OWASP Core Rule Set at paranoia level 1, `strict` at level 2, which flags more. Defaults to `standard`.",
		Optional:            true,
		Computed:            true,
		Default:             stringdefault.StaticString(organisationWAFSensitivityStandard),
		Validators:          []validator.String{organisationStringOneOf{values: organisationWAFSensitivities}},
	}
}

// organisationWAFHostnameInZone reports whether hostname is the zone name or
// a name below it.
func organisationWAFHostnameInZone(hostname string, zone string) bool {
	return client.SameDNSZoneName(hostname, zone) || strings.HasSuffix(strings.ToLower(hostname), "."+strings.ToLower(strings.TrimSuffix(zone, ".")))
}

// organisationWAFValidateHostname refuses a known hostname outside a known
// zone, which the platform refuses too.
func organisationWAFValidateHostname(hostname types.String, zone types.String, diagnostics *diag.Diagnostics) {
	if hostname.IsNull() || hostname.IsUnknown() || zone.IsNull() || zone.IsUnknown() {
		return
	}
	if !organisationWAFHostnameInZone(hostname.ValueString(), zone.ValueString()) {
		diagnostics.AddAttributeError(path.Root("hostname"), "Hostname outside the zone",
			fmt.Sprintf("%q is neither the zone %q nor a name below it.", hostname.ValueString(), zone.ValueString()))
	}
}

var (
	_ resource.Resource                = (*organisationDNSZoneWAFResource)(nil)
	_ resource.ResourceWithConfigure   = (*organisationDNSZoneWAFResource)(nil)
	_ resource.ResourceWithImportState = (*organisationDNSZoneWAFResource)(nil)
)

type organisationDNSZoneWAFResource struct {
	configuredClient
}

type organisationDNSZoneWAFModel struct {
	ID          types.String `tfsdk:"id"`
	Zone        types.String `tfsdk:"zone"`
	Mode        types.String `tfsdk:"mode"`
	Sensitivity types.String `tfsdk:"sensitivity"`
	ZoneID      types.String `tfsdk:"zone_id"`
}

// NewOrganisationDNSZoneWAFResource returns the
// ankra_organisation_dns_zone_waf resource, the counterpart of
// `ankra org waf set|inherit`.
func NewOrganisationDNSZoneWAFResource() resource.Resource {
	return &organisationDNSZoneWAFResource{}
}

func (zoneWAF *organisationDNSZoneWAFResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_organisation_dns_zone_waf"
}

func (zoneWAF *organisationDNSZoneWAFResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "A hosted zone's own edge WAF policy (`ankra org waf set`), which the edge applies to every hostname at or below the zone " +
			"that has no policy of its own (`ankra_organisation_dns_zone_waf_hostname`). A cluster zone's own policy wins over its organisation zone's. " +
			"A zone without one follows the nearest zone above it, and the organisation zone then gets `block`/`standard`.\n\n" +
			"Destroy makes the zone inherit again (`ankra org waf inherit`). A zone made to inherit outside Terraform plans the policy again. " +
			organisationWAFFlagNote,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The zone name.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"zone":        organisationWAFZoneAttribute(),
			"mode":        organisationWAFModeAttribute(),
			"sensitivity": organisationWAFSensitivityAttribute(),
			"zone_id": schema.StringAttribute{
				MarkdownDescription: "Identifier of the zone in Ankra Cloud.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (zoneWAF *organisationDNSZoneWAFResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	var plan organisationDNSZoneWAFModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if zoneWAF.write(ctx, &plan, &response.Diagnostics) {
		response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
		response.Diagnostics.Append(trackScope(ctx, zoneWAF.client, response.Private)...)
	}
}

func (zoneWAF *organisationDNSZoneWAFResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	var plan organisationDNSZoneWAFModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if zoneWAF.write(ctx, &plan, &response.Diagnostics) {
		response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	}
}

func (zoneWAF *organisationDNSZoneWAFResource) write(ctx context.Context, plan *organisationDNSZoneWAFModel, diagnostics *diag.Diagnostics) bool {
	apiClient := zoneWAF.requireClient(diagnostics)
	if apiClient == nil || diagnostics.HasError() {
		return false
	}
	settings, writeError := apiClient.SetOrganisationDNSZoneWAF(ctx, plan.Zone.ValueString(), client.OrganisationDNSZoneWAFPolicy{
		Mode:        plan.Mode.ValueString(),
		Sensitivity: plan.Sensitivity.ValueString(),
	})
	if writeError != nil {
		diagnostics.AddError("Unable to set the zone's edge WAF policy", organisationWAFErrorText(writeError))
		return false
	}
	plan.ID = plan.Zone
	plan.ZoneID = types.StringValue(settings.ZoneID)
	return true
}

func (zoneWAF *organisationDNSZoneWAFResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := zoneWAF.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state organisationDNSZoneWAFModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	settings, readError := apiClient.GetOrganisationDNSZoneWAF(ctx, state.Zone.ValueString())
	if removeWhenNotFound(ctx, readError, apiClient, response) {
		return
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the zone's edge WAF policy", organisationWAFErrorText(readError))
		return
	}
	if settings.Inherits {
		response.State.RemoveResource(ctx)
		return
	}
	state.ID = state.Zone
	state.Mode = types.StringValue(settings.WAF.Mode)
	state.Sensitivity = types.StringValue(settings.WAF.Sensitivity)
	state.ZoneID = types.StringValue(settings.ZoneID)
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Delete makes the zone inherit its policy from the zone above it.
func (zoneWAF *organisationDNSZoneWAFResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := zoneWAF.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state organisationDNSZoneWAFModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	_, inheritError := apiClient.InheritOrganisationDNSZoneWAF(ctx, state.Zone.ValueString())
	if inheritError == nil || deletedWhenNotFound(ctx, inheritError, apiClient, request.Private, &response.Diagnostics) {
		return
	}
	if !response.Diagnostics.HasError() {
		response.Diagnostics.AddError("Unable to make the zone inherit its edge WAF policy", organisationWAFErrorText(inheritError))
	}
}

// ImportState imports by zone name.
func (zoneWAF *organisationDNSZoneWAFResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("zone"), request, response)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), request.ID)...)
}

var (
	_ datasource.DataSource              = (*organisationDNSZoneWAFDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*organisationDNSZoneWAFDataSource)(nil)
)

type organisationDNSZoneWAFDataSource struct {
	configuredDataSourceClient
}

type organisationDNSZoneWAFHostnameItemModel struct {
	Hostname    types.String `tfsdk:"hostname"`
	Mode        types.String `tfsdk:"mode"`
	Sensitivity types.String `tfsdk:"sensitivity"`
	SetAtZone   types.String `tfsdk:"set_at_zone"`
	UpdatedAt   types.String `tfsdk:"updated_at"`
}

type organisationDNSZoneWAFDataSourceModel struct {
	ID                   types.String                              `tfsdk:"id"`
	Zone                 types.String                              `tfsdk:"zone"`
	ZoneID               types.String                              `tfsdk:"zone_id"`
	ZoneName             types.String                              `tfsdk:"zone_name"`
	Inherits             types.Bool                                `tfsdk:"inherits"`
	Mode                 types.String                              `tfsdk:"mode"`
	Sensitivity          types.String                              `tfsdk:"sensitivity"`
	EffectiveMode        types.String                              `tfsdk:"effective_mode"`
	EffectiveSensitivity types.String                              `tfsdk:"effective_sensitivity"`
	EffectiveSource      types.String                              `tfsdk:"effective_source"`
	EffectiveSourceZone  types.String                              `tfsdk:"effective_source_zone"`
	Hostnames            []organisationDNSZoneWAFHostnameItemModel `tfsdk:"hostnames"`
}

// NewOrganisationDNSZoneWAFDataSource returns the
// ankra_organisation_dns_zone_waf data source, the counterpart of
// `ankra org waf get`.
func NewOrganisationDNSZoneWAFDataSource() datasource.DataSource {
	return &organisationDNSZoneWAFDataSource{}
}

func (zoneWAF *organisationDNSZoneWAFDataSource) Metadata(_ context.Context, request datasource.MetadataRequest, response *datasource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_organisation_dns_zone_waf"
}

func (zoneWAF *organisationDNSZoneWAFDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, response *datasource.SchemaResponse) {
	response.Schema = datasourceschema.Schema{
		MarkdownDescription: "A hosted zone's edge WAF settings (`ankra org waf get`): the zone's own policy or that it inherits, the policy its " +
			"hostnames get and the zone that set it, and the hostname policies in effect at or below it. The most specific setting wins: a " +
			"hostname's own policy, then the nearest zone at or above it with a policy of its own, then `block`/`standard`. " + organisationWAFFlagNote,
		Attributes: map[string]datasourceschema.Attribute{
			"id": computedStringAttribute("The zone name."),
			"zone": datasourceschema.StringAttribute{
				MarkdownDescription: "DNS name of the hosted zone: the organisation zone or one of its cluster zones.",
				Required:            true,
				Validators:          []validator.String{alertDNSLowerCaseValidator{}},
			},
			"zone_id":               computedStringAttribute("Identifier of the zone in Ankra Cloud."),
			"zone_name":             computedStringAttribute("DNS name of the zone, as the platform stores it."),
			"inherits":              computedBoolAttribute("Whether the zone has no policy of its own and follows the nearest zone above it."),
			"mode":                  computedStringAttribute("The zone's own mode; null while it inherits."),
			"sensitivity":           computedStringAttribute("The zone's own sensitivity; null while it inherits."),
			"effective_mode":        computedStringAttribute("The mode hostnames without a policy of their own get: `block`, `monitor` or `off`."),
			"effective_sensitivity": computedStringAttribute("The sensitivity hostnames without a policy of their own get: `standard` or `strict`."),
			"effective_source":      computedStringAttribute("Where the effective policy comes from: `zone`, a zone's own policy, or `default`."),
			"effective_source_zone": computedStringAttribute("The zone whose own policy is in effect; null for the default."),
			"hostnames": datasourceschema.ListNestedAttribute{
				MarkdownDescription: "Hostname policies in effect at or below the zone.",
				Computed:            true,
				NestedObject: datasourceschema.NestedAttributeObject{
					Attributes: map[string]datasourceschema.Attribute{
						"hostname":    computedStringAttribute("The hostname."),
						"mode":        computedStringAttribute("Its mode."),
						"sensitivity": computedStringAttribute("Its sensitivity."),
						"set_at_zone": computedStringAttribute("The zone the policy was set at."),
						"updated_at":  computedStringAttribute("When the policy last changed."),
					},
				},
			},
		},
	}
}

func (zoneWAF *organisationDNSZoneWAFDataSource) Read(ctx context.Context, request datasource.ReadRequest, response *datasource.ReadResponse) {
	apiClient := zoneWAF.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var config organisationDNSZoneWAFDataSourceModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	settings, readError := apiClient.GetOrganisationDNSZoneWAF(ctx, config.Zone.ValueString())
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the zone's edge WAF settings", organisationWAFErrorText(readError))
		return
	}
	state := organisationDNSZoneWAFDataSourceModel{
		ID:                   config.Zone,
		Zone:                 config.Zone,
		ZoneID:               types.StringValue(settings.ZoneID),
		ZoneName:             types.StringValue(settings.ZoneName),
		Inherits:             types.BoolValue(settings.Inherits),
		Mode:                 types.StringNull(),
		Sensitivity:          types.StringNull(),
		EffectiveMode:        types.StringValue(settings.Effective.Mode),
		EffectiveSensitivity: types.StringValue(settings.Effective.Sensitivity),
		EffectiveSource:      types.StringValue(settings.Effective.Source),
		EffectiveSourceZone:  types.StringPointerValue(settings.Effective.SourceZone),
		Hostnames:            make([]organisationDNSZoneWAFHostnameItemModel, 0, len(settings.Hostnames)),
	}
	if !settings.Inherits {
		state.Mode = types.StringValue(settings.WAF.Mode)
		state.Sensitivity = types.StringValue(settings.WAF.Sensitivity)
	}
	for _, hostname := range settings.Hostnames {
		state.Hostnames = append(state.Hostnames, organisationDNSZoneWAFHostnameItemModel{
			Hostname:    types.StringValue(hostname.Hostname),
			Mode:        types.StringValue(hostname.WAF.Mode),
			Sensitivity: types.StringValue(hostname.WAF.Sensitivity),
			SetAtZone:   types.StringValue(hostname.SetAtZone),
			UpdatedAt:   types.StringValue(hostname.UpdatedAt),
		})
	}
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
}
