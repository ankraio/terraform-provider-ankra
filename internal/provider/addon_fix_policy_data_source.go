// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ datasource.DataSource              = (*addonFixPolicyDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*addonFixPolicyDataSource)(nil)
)

type addonFixPolicyDataSource struct {
	configuredDataSourceClient
}

type addonFixPolicyDataSourceModel struct {
	ID                          types.String `tfsdk:"id"`
	ClusterID                   types.String `tfsdk:"cluster_id"`
	ProductionLevel             types.String `tfsdk:"production_level"`
	NonProductionLevel          types.String `tfsdk:"non_production_level"`
	MaintenanceWindow           types.Object `tfsdk:"maintenance_window"`
	SeverityFloor               types.String `tfsdk:"severity_floor"`
	ProductionRehearsalHours    types.Int64  `tfsdk:"production_rehearsal_hours"`
	MaxUpgradesPerClusterPerDay types.Int64  `tfsdk:"max_upgrades_per_cluster_per_day"`
	IsDefault                   types.Bool   `tfsdk:"is_default"`
	UpdatedAt                   types.String `tfsdk:"updated_at"`
	UpdatedBy                   types.String `tfsdk:"updated_by"`
	Effective                   types.Object `tfsdk:"effective"`
	Cluster                     types.Object `tfsdk:"cluster"`
	Holds                       types.List   `tfsdk:"holds"`
}

var addonFixEffectiveLevelAttributeTypes = map[string]attr.Type{
	"level": types.StringType,
	"rule":  types.StringType,
}

var addonFixEffectiveAttributeTypes = map[string]attr.Type{
	"production":     types.ObjectType{AttrTypes: addonFixEffectiveLevelAttributeTypes},
	"non_production": types.ObjectType{AttrTypes: addonFixEffectiveLevelAttributeTypes},
}

var addonFixClusterDecisionAttributeTypes = map[string]attr.Type{
	"level":               types.StringType,
	"rule":                types.StringType,
	"class":               types.StringType,
	"purpose":             types.StringType,
	"class_level":         types.StringType,
	"override_level":      types.StringType,
	"is_override_clamped": types.BoolType,
}

var addonFixHoldAttributeTypes = map[string]attr.Type{
	"id":         types.StringType,
	"chart_name": types.StringType,
	"cluster_id": types.StringType,
	"reason":     types.StringType,
	"created_at": types.StringType,
	"created_by": types.StringType,
}

// NewAddonFixPolicyDataSource returns the ankra_addon_fix_policy data
// source, the counterpart of `ankra security addon-fixes get` and
// `ankra security addon-fixes cluster get`.
func NewAddonFixPolicyDataSource() datasource.DataSource {
	return &addonFixPolicyDataSource{}
}

func (dataSource *addonFixPolicyDataSource) Metadata(_ context.Context, request datasource.MetadataRequest, response *datasource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_addon_fix_policy"
}

func (dataSource *addonFixPolicyDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, response *datasource.SchemaResponse) {
	levelRule := func(description string) schema.SingleNestedAttribute {
		return schema.SingleNestedAttribute{
			MarkdownDescription: description,
			Computed:            true,
			Attributes: map[string]schema.Attribute{
				"level": serviceComputedString("The level: `you_run_it`, `together` or `ankra_runs_it`."),
				"rule":  serviceComputedString("What decided it: `organisation_default` or `organisation_class_level`."),
			},
		}
	}
	response.Schema = schema.Schema{
		MarkdownDescription: "The organisation's **Security fixes for add-ons** setting in force (`ankra security addon-fixes get`): " +
			"who upgrades a Helm add-on to the release that clears its vulnerabilities, the limits, and the level each column " +
			"gives. With `cluster_id`, also the level that cluster gets, the rule that decided it, and every hold that covers " +
			"it (`ankra security addon-fixes cluster get`). An organisation that stored no setting reads the defaults.",
		Attributes: map[string]schema.Attribute{
			"id": serviceComputedString("`addon_fix_policy`, or the cluster id with `cluster_id`."),
			"cluster_id": schema.StringAttribute{
				MarkdownDescription: "A cluster to read the level of. It must be in the provider's project.",
				Optional:            true,
				Validators:          []validator.String{securityUUIDValidator{}},
			},
			"production_level":     serviceComputedString("Level for production clusters and every cluster whose purpose nobody confirmed."),
			"non_production_level": serviceComputedString("Level for clusters a person confirmed are not production."),
			"maintenance_window": schema.SingleNestedAttribute{
				MarkdownDescription: "When automatic upgrades may start, in UTC: `any_time` for any hour, or a weekly window.",
				Computed:            true,
				Attributes: map[string]schema.Attribute{
					"any_time": serviceComputedBool("Whether Ankra may start an upgrade at any hour (no window)."),
					"days": schema.SetAttribute{
						MarkdownDescription: "Days the window opens on, null for any time.",
						Computed:            true,
						ElementType:         types.StringType,
					},
					"start_hour_utc": serviceComputedInt64("Hour the window opens at, in UTC; null for any time."),
					"duration_hours": serviceComputedInt64("How long the window stays open; null for any time."),
				},
			},
			"severity_floor":                   serviceComputedString("The least a release must clear before Ankra upgrades to it without a person."),
			"production_rehearsal_hours":       serviceComputedInt64("How long an upgrade must have run on a non-production cluster before production may run it without a person."),
			"max_upgrades_per_cluster_per_day": serviceComputedInt64("The most automatic add-on upgrades one cluster takes in a day."),
			"is_default":                       serviceComputedBool("Whether the organisation never stored a setting, so every field is the platform's default."),
			"updated_at":                       serviceComputedString("When the setting was last changed (RFC 3339), or null."),
			"updated_by":                       serviceComputedString("Who last changed the setting, or null."),
			"effective": schema.SingleNestedAttribute{
				MarkdownDescription: "The level each column gives a cluster with no own level and no hold.",
				Computed:            true,
				Attributes: map[string]schema.Attribute{
					"production":     levelRule("Production clusters, and every cluster whose purpose nobody confirmed."),
					"non_production": levelRule("Clusters a person confirmed are not production."),
				},
			},
			"cluster": schema.SingleNestedAttribute{
				MarkdownDescription: "With `cluster_id`: the level the cluster's add-ons get before holds. Null without.",
				Computed:            true,
				Attributes: map[string]schema.Attribute{
					"level": serviceComputedString("The level the cluster's add-ons get before holds."),
					"rule": serviceComputedString("What decided it: `organisation_default`, `organisation_class_level` or " +
						"`cluster_override`."),
					"class":          serviceComputedString("The column the cluster reads: `production` or `non_production`."),
					"purpose":        serviceComputedString("What its purpose was read as: `production`, `unconfirmed` or `confirmed_non_production`."),
					"class_level":    serviceComputedString("The level the cluster's column gives."),
					"override_level": serviceComputedString("The cluster's own level as stored, null when it has none."),
					"is_override_clamped": serviceComputedBool("Whether the own level asks for more than the column gives, so the " +
						"column's level applies."),
				},
			},
			"holds": schema.ListNestedAttribute{
				MarkdownDescription: "Charts Ankra never upgrades on its own: with `cluster_id`, every hold that covers the cluster " +
					"(the organisation's and its own); without, the organisation-wide holds.",
				Computed: true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":         serviceComputedString("Identifier of the hold."),
						"chart_name": serviceComputedString("The held chart."),
						"cluster_id": serviceComputedString("The cluster the hold is on; null for an organisation-wide hold."),
						"reason":     serviceComputedString("Why the chart is held, as given when the hold was created, or null."),
						"created_at": serviceComputedString("When the hold was made (RFC 3339)."),
						"created_by": serviceComputedString("Who made the hold."),
					},
				},
			},
		},
	}
}

func (dataSource *addonFixPolicyDataSource) Read(ctx context.Context, request datasource.ReadRequest, response *datasource.ReadResponse) {
	var config addonFixPolicyDataSourceModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	var apiClient *client.Client
	if config.ClusterID.IsNull() {
		apiClient = dataSource.requireOrganisationClient(&response.Diagnostics)
	} else {
		apiClient = dataSource.requireClient(&response.Diagnostics)
	}
	if apiClient == nil {
		return
	}
	setting, readError := apiClient.GetAddonFixSetting(ctx)
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the add-on security fix setting", addonFixErrorText(readError, ""))
		return
	}
	policy := addonFixPolicyModelFrom(ctx, setting, &response.Diagnostics)
	config.ID = types.StringValue(addonFixPolicyID)
	config.ProductionLevel, config.NonProductionLevel = policy.ProductionLevel, policy.NonProductionLevel
	config.MaintenanceWindow, config.SeverityFloor = policy.MaintenanceWindow, policy.SeverityFloor
	config.ProductionRehearsalHours, config.MaxUpgradesPerClusterPerDay = policy.ProductionRehearsalHours, policy.MaxUpgradesPerClusterPerDay
	config.IsDefault, config.UpdatedAt, config.UpdatedBy = policy.IsDefault, policy.UpdatedAt, policy.UpdatedBy
	config.Effective = addonFixEffectiveObject(setting.Effective, &response.Diagnostics)
	config.Cluster = types.ObjectNull(addonFixClusterDecisionAttributeTypes)

	var holds []client.AddonFixHold
	if config.ClusterID.IsNull() {
		all, listError := apiClient.ListAddonFixHolds(ctx, "")
		if listError != nil {
			response.Diagnostics.AddError("Unable to read the add-on holds", addonFixErrorText(listError, ""))
			return
		}
		for _, hold := range all {
			if hold.ClusterID == nil {
				holds = append(holds, hold)
			}
		}
	} else {
		clusterID := config.ClusterID.ValueString()
		cluster, clusterError := apiClient.GetAddonFixCluster(ctx, clusterID)
		if clusterError != nil {
			response.Diagnostics.AddError("Unable to read the cluster's add-on security fix level", addonFixErrorText(clusterError, clusterID))
			return
		}
		config.ID = config.ClusterID
		config.Cluster = addonFixClusterDecisionObject(cluster.Effective, &response.Diagnostics)
		holds = cluster.Holds
	}
	config.Holds = addonFixHoldsList(holds, &response.Diagnostics)
	response.Diagnostics.Append(response.State.Set(ctx, &config)...)
}

func addonFixEffectiveObject(effective client.AddonFixEffective, diagnostics *diag.Diagnostics) types.Object {
	levelRule := func(level client.AddonFixEffectiveLevel) attr.Value {
		object, objectDiagnostics := types.ObjectValue(addonFixEffectiveLevelAttributeTypes, map[string]attr.Value{
			"level": types.StringValue(level.Level),
			"rule":  types.StringValue(level.Rule),
		})
		diagnostics.Append(objectDiagnostics...)
		return object
	}
	object, objectDiagnostics := types.ObjectValue(addonFixEffectiveAttributeTypes, map[string]attr.Value{
		"production":     levelRule(effective.Production),
		"non_production": levelRule(effective.NonProduction),
	})
	diagnostics.Append(objectDiagnostics...)
	return object
}

func addonFixClusterDecisionObject(decision client.AddonFixClusterDecision, diagnostics *diag.Diagnostics) types.Object {
	object, objectDiagnostics := types.ObjectValue(addonFixClusterDecisionAttributeTypes, map[string]attr.Value{
		"level":               types.StringValue(decision.Level),
		"rule":                types.StringValue(decision.Rule),
		"class":               types.StringValue(decision.Class),
		"purpose":             types.StringValue(decision.Purpose),
		"class_level":         types.StringValue(decision.ClassLevel),
		"override_level":      types.StringPointerValue(decision.ClusterOverride),
		"is_override_clamped": types.BoolValue(decision.IsOverrideClamped),
	})
	diagnostics.Append(objectDiagnostics...)
	return object
}

func addonFixHoldsList(holds []client.AddonFixHold, diagnostics *diag.Diagnostics) types.List {
	elements := make([]attr.Value, 0, len(holds))
	for _, hold := range holds {
		object, objectDiagnostics := types.ObjectValue(addonFixHoldAttributeTypes, map[string]attr.Value{
			"id":         types.StringValue(hold.ID),
			"chart_name": types.StringValue(hold.ChartName),
			"cluster_id": types.StringPointerValue(hold.ClusterID),
			"reason":     types.StringPointerValue(hold.Reason),
			"created_at": optionalString(hold.CreatedAt),
			"created_by": types.StringPointerValue(hold.CreatedBy),
		})
		diagnostics.Append(objectDiagnostics...)
		elements = append(elements, object)
	}
	list, listDiagnostics := types.ListValue(types.ObjectType{AttrTypes: addonFixHoldAttributeTypes}, elements)
	diagnostics.Append(listDiagnostics...)
	return list
}
