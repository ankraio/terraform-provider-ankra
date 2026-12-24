// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

// Security fixes for add-ons: who upgrades a Helm add-on to the release that
// clears its vulnerabilities, per column (production clusters together with
// every cluster nobody confirmed as non-production, and confirmed
// non-production clusters), a cluster's own level, which can only be
// stricter, and the holds that keep a chart from being upgraded
// automatically. The routes are /api/v1/org/security/addon-autofix-policy
// and its children (ankraio/cluster securityapi/handlers_addonautofix.go).
//
// Raising a column to ankra_runs_it lets Ankra upgrade add-ons on its own,
// so it is the organisation's consent: an organisation owner or admin, and a
// one-line reason, by any route. Removing a hold or a cluster's own level
// always carries a reason.

// The three levels of a column, a cluster's own level or a decision.
const (
	AddonFixLevelYouRunIt    = "you_run_it"
	AddonFixLevelTogether    = "together"
	AddonFixLevelAnkraRunsIt = "ankra_runs_it"
)

// AddonFixLevels are the levels, from the one that leaves the most to a
// person to the one that leaves the least.
var AddonFixLevels = []string{AddonFixLevelYouRunIt, AddonFixLevelTogether, AddonFixLevelAnkraRunsIt}

// AddonFixSeverityFloors are the severity floors the platform takes: the
// severity_floor enum of AddonAutofixPolicy in the platform's openapi.json,
// where high is the only one today.
var AddonFixSeverityFloors = []string{"high"}

// AddonFixWindowDays are the maintenance window's day names as the platform
// writes them back, Monday first.
var AddonFixWindowDays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// The bounds the platform holds the setting to (enginekit addonautofixpolicy
// and maintwindow, and the minimum and maximum of each field in
// openapi.json), and the reason rules.
const (
	AddonFixMinRehearsalHours   = 24
	AddonFixMaxRehearsalHours   = 720
	AddonFixMinUpgradesPerDay   = 1
	AddonFixMaxUpgradesPerDay   = 10
	AddonFixMaxWindowStartHour  = 23
	AddonFixMinWindowHours      = 1
	AddonFixMaxWindowHours      = 12
	AddonFixMaxReasonLength     = 500
	AddonFixMaxHoldReasonLength = 1000
	AddonFixMaxChartNameLength  = 250
)

// AddonFixReasonRequiredErrorCode is the error_code of the 422 the platform
// answers a change that leaves a cluster at ankra_runs_it where it was not,
// sent without a reason.
const AddonFixReasonRequiredErrorCode = "ADDON_AUTOFIX_REASON_REQUIRED"

const (
	addonFixPolicyPath   = "/api/v1/org/security/addon-autofix-policy"
	addonFixHoldsPath    = addonFixPolicyPath + "/holds"
	addonFixClustersPath = addonFixPolicyPath + "/clusters"
)

// AddonFixMaintenanceWindow is when automatic upgrades may start: the days
// it opens, the hour it opens in UTC, and how many hours it stays open.
type AddonFixMaintenanceWindow struct {
	Days          []string `json:"days"`
	StartHourUTC  int64    `json:"start_hour_utc"`
	DurationHours int64    `json:"duration_hours"`
}

// AddonFixPolicy is the setting's six fields. A nil MaintenanceWindow is any
// hour.
type AddonFixPolicy struct {
	ProductionLevel             string                     `json:"production_level"`
	NonProductionLevel          string                     `json:"non_production_level"`
	MaintenanceWindow           *AddonFixMaintenanceWindow `json:"maintenance_window"`
	SeverityFloor               string                     `json:"severity_floor"`
	ProductionRehearsalHours    int64                      `json:"production_rehearsal_hours"`
	MaxUpgradesPerClusterPerDay int64                      `json:"max_upgrades_per_cluster_per_day"`
}

// AddonFixDefaultPolicy is the setting of an organisation that stored none
// (enginekit addonautofixpolicy.DefaultPolicy): together for both columns,
// any hour, the high floor, a 24 hour rehearsal and at most 2 upgrades per
// cluster a day. The platform also answers its defaults with every read;
// this stands in only for an answer without them.
func AddonFixDefaultPolicy() AddonFixPolicy {
	return AddonFixPolicy{
		ProductionLevel:             AddonFixLevelTogether,
		NonProductionLevel:          AddonFixLevelTogether,
		SeverityFloor:               "high",
		ProductionRehearsalHours:    24,
		MaxUpgradesPerClusterPerDay: 2,
	}
}

// AddonFixEffectiveLevel is what one column gives a cluster with no own
// level and no hold, and the rule that decided it.
type AddonFixEffectiveLevel struct {
	Level string `json:"level"`
	Rule  string `json:"rule"`
}

// AddonFixEffective is the effective level of each column.
type AddonFixEffective struct {
	Production    AddonFixEffectiveLevel `json:"production"`
	NonProduction AddonFixEffectiveLevel `json:"non_production"`
}

// AddonFixSetting is GET and PATCH /api/v1/org/security/addon-autofix-policy:
// the stored setting, or the defaults with IsDefault while the organisation
// stored none, the defaults beside it, and what each column gives.
type AddonFixSetting struct {
	AddonFixPolicy
	IsDefault bool              `json:"is_default"`
	UpdatedAt *string           `json:"updated_at"`
	UpdatedBy *string           `json:"updated_by"`
	Defaults  AddonFixPolicy    `json:"defaults"`
	Effective AddonFixEffective `json:"effective"`
}

// AddonFixSettingPatch changes the fields it names and keeps every other as
// stored: the platform lays it over the setting under the organisation's
// lock, so a field changed elsewhere since it was read is not written back.
// A nil field is left out. ClearMaintenanceWindow sends the window as null
// (any hour). Reason is the person's one line, sent when not empty: the
// platform requires it when the change raises a column to ankra_runs_it, and
// keeps it in the audit log.
type AddonFixSettingPatch struct {
	ProductionLevel             *string
	NonProductionLevel          *string
	MaintenanceWindow           *AddonFixMaintenanceWindow
	ClearMaintenanceWindow      bool
	SeverityFloor               *string
	ProductionRehearsalHours    *int64
	MaxUpgradesPerClusterPerDay *int64
	Reason                      *string
}

// IsEmpty reports a patch that names no field of the setting, which the
// platform refuses (422).
func (patch AddonFixSettingPatch) IsEmpty() bool {
	return patch.ProductionLevel == nil && patch.NonProductionLevel == nil && patch.MaintenanceWindow == nil &&
		!patch.ClearMaintenanceWindow && patch.SeverityFloor == nil && patch.ProductionRehearsalHours == nil &&
		patch.MaxUpgradesPerClusterPerDay == nil
}

// Body is the PATCH document: only the fields the patch names (a JSON merge
// patch, so null is sent only to clear the window), and the reason.
func (patch AddonFixSettingPatch) Body() map[string]any {
	body := map[string]any{}
	for key, value := range map[string]*string{
		"production_level":     patch.ProductionLevel,
		"non_production_level": patch.NonProductionLevel,
		"severity_floor":       patch.SeverityFloor,
	} {
		if value != nil {
			body[key] = *value
		}
	}
	for key, value := range map[string]*int64{
		"production_rehearsal_hours":       patch.ProductionRehearsalHours,
		"max_upgrades_per_cluster_per_day": patch.MaxUpgradesPerClusterPerDay,
	} {
		if value != nil {
			body[key] = *value
		}
	}
	switch {
	case patch.MaintenanceWindow != nil:
		body["maintenance_window"] = patch.MaintenanceWindow
	case patch.ClearMaintenanceWindow:
		body["maintenance_window"] = nil
	}
	if patch.Reason != nil && strings.TrimSpace(*patch.Reason) != "" {
		body["reason"] = *patch.Reason
	}
	return body
}

// AddonFixOverride is a cluster's own level, stored as it asked for it.
type AddonFixOverride struct {
	Level     string  `json:"level"`
	UpdatedAt string  `json:"updated_at"`
	UpdatedBy *string `json:"updated_by"`
}

// AddonFixClusterDecision is the level a cluster's add-ons get before holds,
// the rule that decided it, the column the cluster reads and what its purpose
// was read as, and whether an own level that asked for more than the column
// gives was clamped to the column's.
type AddonFixClusterDecision struct {
	Level             string  `json:"level"`
	Rule              string  `json:"rule"`
	Class             string  `json:"class"`
	Purpose           string  `json:"purpose"`
	ClassLevel        string  `json:"class_level"`
	ClusterOverride   *string `json:"cluster_override"`
	IsOverrideClamped bool    `json:"is_override_clamped"`
}

// AddonFixHold keeps a chart from being upgraded automatically, across the
// organisation (ClusterID nil) or on one cluster.
type AddonFixHold struct {
	ID        string  `json:"id"`
	ClusterID *string `json:"cluster_id"`
	ChartName string  `json:"chart_name"`
	Reason    *string `json:"reason"`
	CreatedAt string  `json:"created_at"`
	CreatedBy *string `json:"created_by"`
}

// AddonFixCluster is one cluster's side of the setting: GET, PUT and DELETE
// /api/v1/org/security/addon-autofix-policy/clusters/{cluster_id}.
type AddonFixCluster struct {
	ClusterID string                  `json:"cluster_id"`
	Override  *AddonFixOverride       `json:"override"`
	Effective AddonFixClusterDecision `json:"effective"`
	Holds     []AddonFixHold          `json:"holds"`
}

// addonFixHolds is the hold listing.
type addonFixHolds struct {
	Holds []AddonFixHold `json:"holds"`
}

// AddonFixOverrideUpdate is the cluster PUT body. Reason is sent when set:
// the platform needs one when the level leaves the cluster at ankra_runs_it
// where it was not.
type AddonFixOverrideUpdate struct {
	Level  string  `json:"level"`
	Reason *string `json:"reason,omitempty"`
}

// AddonFixHoldCreate is the hold POST body; a nil ClusterID holds the chart
// across the organisation.
type AddonFixHoldCreate struct {
	ChartName string  `json:"chart_name"`
	ClusterID *string `json:"cluster_id,omitempty"`
	Reason    *string `json:"reason,omitempty"`
}

// addonFixRemoval is the body every removal carries.
type addonFixRemoval struct {
	Reason string `json:"reason"`
}

func addonFixClusterPath(clusterID string) string {
	return addonFixClustersPath + "/" + url.PathEscape(clusterID)
}

// GetAddonFixSetting reads the organisation's setting (security.read).
func (client *Client) GetAddonFixSetting(ctx context.Context) (*AddonFixSetting, error) {
	var setting AddonFixSetting
	if requestError := client.doRequest(ctx, http.MethodGet, addonFixPolicyPath, nil, &setting); requestError != nil {
		return nil, requestError
	}
	return &setting, nil
}

// PatchAddonFixSetting changes only the fields the patch names
// (security.manage; raising a column to ankra_runs_it, or loosening a limit
// while a column is ankra_runs_it, also needs an organisation owner or
// admin, and a raise needs a reason).
func (client *Client) PatchAddonFixSetting(ctx context.Context, patch AddonFixSettingPatch) (*AddonFixSetting, error) {
	var setting AddonFixSetting
	if requestError := client.doRequest(ctx, http.MethodPatch, addonFixPolicyPath, patch.Body(), &setting); requestError != nil {
		return nil, requestError
	}
	return &setting, nil
}

// GetAddonFixCluster reads one cluster's side of the setting (security.read).
// A cluster outside the caller's project, or deleted, answers 404.
func (client *Client) GetAddonFixCluster(ctx context.Context, clusterID string) (*AddonFixCluster, error) {
	var cluster AddonFixCluster
	if requestError := client.doRequest(ctx, http.MethodGet, addonFixClusterPath(clusterID), nil, &cluster); requestError != nil {
		return nil, requestError
	}
	return &cluster, nil
}

// SetAddonFixClusterOverride stores one cluster's own level (security.manage).
// A level that asks for more than the cluster's column gives is stored as
// asked and clamped; the answer says so.
func (client *Client) SetAddonFixClusterOverride(ctx context.Context, clusterID string, update AddonFixOverrideUpdate) (*AddonFixCluster, error) {
	var cluster AddonFixCluster
	if requestError := client.doRequest(ctx, http.MethodPut, addonFixClusterPath(clusterID), update, &cluster); requestError != nil {
		return nil, requestError
	}
	return &cluster, nil
}

// RemoveAddonFixClusterOverride drops one cluster's own level with the
// person's reason, so the cluster follows its column again (security.manage;
// an owner or admin while the cluster then resolves to ankra_runs_it).
// Removing a level the cluster does not have changes nothing.
func (client *Client) RemoveAddonFixClusterOverride(ctx context.Context, clusterID, reason string) (*AddonFixCluster, error) {
	var cluster AddonFixCluster
	if requestError := client.doRequest(ctx, http.MethodDelete, addonFixClusterPath(clusterID), addonFixRemoval{Reason: reason}, &cluster); requestError != nil {
		return nil, requestError
	}
	return &cluster, nil
}

// ListAddonFixHolds lists the holds the caller can see: with a cluster id,
// the holds that cover that cluster (the organisation's and its own);
// without, the organisation's holds and those on the clusters of the
// project the request reads (security.read).
func (client *Client) ListAddonFixHolds(ctx context.Context, clusterID string) ([]AddonFixHold, error) {
	path := addonFixHoldsPath
	if clusterID != "" {
		path += "?" + url.Values{"cluster_id": []string{clusterID}}.Encode()
	}
	var holds addonFixHolds
	if requestError := client.doRequest(ctx, http.MethodGet, path, nil, &holds); requestError != nil {
		return nil, requestError
	}
	if holds.Holds == nil {
		holds.Holds = []AddonFixHold{}
	}
	return holds.Holds, nil
}

// CreateAddonFixHold holds a chart (security.manage). A chart already held in
// the same scope answers the hold already there, unchanged: the second
// result is false then, true for a hold this call created.
func (client *Client) CreateAddonFixHold(ctx context.Context, create AddonFixHoldCreate) (*AddonFixHold, bool, error) {
	var hold AddonFixHold
	var isCreated bool
	if requestError := client.doRequestStatus(ctx, http.MethodPost, addonFixHoldsPath, create, &hold, func(statusCode int) {
		isCreated = statusCode == http.StatusCreated
	}); requestError != nil {
		return nil, false, requestError
	}
	return &hold, isCreated, nil
}

// RemoveAddonFixHold removes a hold with the person's reason
// (security.manage; an owner or admin while the chart would then be
// upgraded by Ankra on its own). A hold that is gone answers 404.
func (client *Client) RemoveAddonFixHold(ctx context.Context, holdID, reason string) (*AddonFixHold, error) {
	var hold AddonFixHold
	if requestError := client.doRequest(ctx, http.MethodDelete, addonFixHoldsPath+"/"+url.PathEscape(holdID), addonFixRemoval{Reason: reason}, &hold); requestError != nil {
		return nil, requestError
	}
	return &hold, nil
}
