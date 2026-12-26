// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ datasource.DataSource                   = (*disasterRecoveryPairDataSource)(nil)
	_ datasource.DataSourceWithConfigure      = (*disasterRecoveryPairDataSource)(nil)
	_ datasource.DataSourceWithValidateConfig = (*disasterRecoveryPairDataSource)(nil)
)

type disasterRecoveryPairDataSource struct {
	configuredDataSourceClient
}

type disasterRecoveryPairDataSourceModel struct {
	ID                          types.String `tfsdk:"id"`
	PrimaryClusterID            types.String `tfsdk:"primary_cluster_id"`
	StackName                   types.String `tfsdk:"stack_name"`
	StandbyClusterID            types.String `tfsdk:"standby_cluster_id"`
	ActiveSide                  types.String `tfsdk:"active_side"`
	DNSRecordID                 types.String `tfsdk:"dns_record_id"`
	PrimaryDNSTarget            types.String `tfsdk:"primary_dns_target"`
	StandbyDNSTarget            types.String `tfsdk:"standby_dns_target"`
	FailedOverAt                types.String `tfsdk:"failed_over_at"`
	SyncStatus                  types.String `tfsdk:"sync_status"`
	SyncError                   types.String `tfsdk:"sync_error"`
	StandbyDataAsOf             types.String `tfsdk:"standby_data_as_of"`
	RecoveryPointSeconds        types.Int64  `tfsdk:"recovery_point_seconds"`
	LatestPrimaryRestorePointAt types.String `tfsdk:"latest_primary_restore_point_at"`
	LastRecoveryTimeSeconds     types.Int64  `tfsdk:"last_recovery_time_seconds"`
	IsFailoverReady             types.Bool   `tfsdk:"is_failover_ready"`
	FailoverBlockers            types.List   `tfsdk:"failover_blockers"`
}

// NewDisasterRecoveryPairDataSource returns the ankra_disaster_recovery_pair
// data source, the counterpart of `ankra backup dr get`.
func NewDisasterRecoveryPairDataSource() datasource.DataSource {
	return &disasterRecoveryPairDataSource{}
}

func (pairSource *disasterRecoveryPairDataSource) Metadata(_ context.Context, request datasource.MetadataRequest, response *datasource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_disaster_recovery_pair"
}

func (pairSource *disasterRecoveryPairDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, response *datasource.SchemaResponse) {
	lookup := func(description string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: description, Optional: true, Computed: true}
	}
	seconds := func(description string) schema.Int64Attribute {
		return schema.Int64Attribute{MarkdownDescription: description, Computed: true}
	}
	response.Schema = schema.Schema{
		MarkdownDescription: "A disaster recovery pair and its readiness, measured when it is read. Find it by `id`, or by `primary_cluster_id` and " +
			"`stack_name`. It needs `backups.read`, and disaster recovery switched on for the organisation.",
		Attributes: map[string]schema.Attribute{
			"id":                              lookup("Identifier of the pair. Set it, or `primary_cluster_id` and `stack_name`."),
			"primary_cluster_id":              lookup("Cluster the stack runs on."),
			"stack_name":                      lookup("Name of the stack."),
			"standby_cluster_id":              computedStringAttribute("Cluster that holds the standby."),
			"active_side":                     computedStringAttribute("The side that serves: `primary`, or `standby` after a failover."),
			"dns_record_id":                   computedStringAttribute("Record a failover points at the standby; null when the pair moves none."),
			"primary_dns_target":              computedStringAttribute("What the record pointed at when the pair was created."),
			"standby_dns_target":              computedStringAttribute("What the record points at after a failover."),
			"failed_over_at":                  computedStringAttribute("When the pair failed over; null before that."),
			"sync_status":                     computedStringAttribute("`never_synced`, or the status of the last sync."),
			"sync_error":                      computedStringAttribute("Why the last sync failed; null when it did not."),
			"standby_data_as_of":              computedStringAttribute("When the data on the standby was taken. Nothing written later is on the standby. Null while it holds none."),
			"recovery_point_seconds":          seconds("How many seconds of data a failover now would lose; null while the standby holds none."),
			"latest_primary_restore_point_at": computedStringAttribute("The newest complete restore point of the primary stack, which the next sync uses."),
			"last_recovery_time_seconds":      seconds("How long the last failover took; null before the first."),
			"is_failover_ready":               computedBoolAttribute("Whether a failover would be accepted now."),
			"failover_blockers":               computedListString("Why a failover would be refused."),
		},
	}
}

func (pairSource *disasterRecoveryPairDataSource) ValidateConfig(ctx context.Context, request datasource.ValidateConfigRequest, response *datasource.ValidateConfigResponse) {
	var config disasterRecoveryPairDataSourceModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	hasID, hasCluster, hasStack := !config.ID.IsNull(), !config.PrimaryClusterID.IsNull(), !config.StackName.IsNull()
	if (hasID && (hasCluster || hasStack)) || (!hasID && (!hasCluster || !hasStack)) {
		response.Diagnostics.AddError("Ambiguous lookup", "Set id, or primary_cluster_id and stack_name together.")
	}
}

func (pairSource *disasterRecoveryPairDataSource) Read(ctx context.Context, request datasource.ReadRequest, response *datasource.ReadResponse) {
	apiClient := pairSource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state disasterRecoveryPairDataSourceModel
	response.Diagnostics.Append(request.Config.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	var pair *client.DisasterRecoveryPair
	var readError error
	if state.ID.IsNull() {
		pair, readError = apiClient.FindDisasterRecoveryPair(ctx, state.PrimaryClusterID.ValueString(), state.StackName.ValueString())
	} else {
		pair, readError = apiClient.GetDisasterRecoveryPair(ctx, state.ID.ValueString())
	}
	if readError != nil {
		response.Diagnostics.AddError("Unable to read the disaster recovery pair", cloudDNSAccessErrorText(readError))
		return
	}
	if pair == nil {
		response.Diagnostics.AddError("Disaster recovery pair not found",
			"Stack "+state.StackName.ValueString()+" on cluster "+state.PrimaryClusterID.ValueString()+" has no disaster recovery pair.")
		return
	}
	readiness := pair.Readiness
	response.Diagnostics.Append(response.State.Set(ctx, &disasterRecoveryPairDataSourceModel{
		ID: types.StringValue(pair.ID), PrimaryClusterID: types.StringValue(pair.PrimaryClusterID), StackName: types.StringValue(pair.StackName),
		StandbyClusterID: types.StringValue(pair.StandbyClusterID), ActiveSide: types.StringValue(pair.ActiveSide),
		DNSRecordID: types.StringPointerValue(pair.DNSRecordID), PrimaryDNSTarget: optionalString(pair.PrimaryDNSTarget),
		StandbyDNSTarget: optionalString(pair.StandbyDNSTarget), FailedOverAt: types.StringPointerValue(pair.FailedOverAt),
		SyncStatus: types.StringValue(readiness.SyncStatus), SyncError: optionalString(readiness.SyncError),
		StandbyDataAsOf: types.StringPointerValue(readiness.StandbyDataAsOf), RecoveryPointSeconds: types.Int64PointerValue(readiness.RecoveryPointSeconds),
		LatestPrimaryRestorePointAt: types.StringPointerValue(readiness.LatestPrimaryRestorePointAt),
		LastRecoveryTimeSeconds:     types.Int64PointerValue(readiness.LastRecoveryTimeSeconds),
		IsFailoverReady:             types.BoolValue(readiness.IsFailoverReady), FailoverBlockers: listFromStringsOrEmpty(readiness.FailoverBlockers),
	})...)
}
