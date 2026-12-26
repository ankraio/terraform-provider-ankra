// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
)

// ClusterUpgradeWindowDefault is the window source of a cluster nobody chose
// an upgrade window for.
const ClusterUpgradeWindowDefault = "default"

// ClusterUpgradeWindow is the weekly window, in UTC, upgrades may start in.
type ClusterUpgradeWindow struct {
	Days          []string `json:"days"`
	StartHourUTC  int64    `json:"start_hour_utc"`
	DurationHours int64    `json:"duration_hours"`
}

// ClusterUpgradePolicy is a self-managed cluster's Kubernetes upgrade policy.
type ClusterUpgradePolicy struct {
	Window                 ClusterUpgradeWindow `json:"window"`
	WindowSource           string               `json:"window_source"`
	WindowDescription      string               `json:"window_description"`
	AutomaticPatchUpgrades bool                 `json:"automatic_patch_upgrades"`
}

// ClusterUpgradePolicyUpdate is a partial write: what is not marked set keeps
// the stored value, and a set nil returns to the platform's default.
type ClusterUpgradePolicyUpdate struct {
	IsWindowSet            bool
	Window                 *ClusterUpgradeWindow
	IsAutomaticSet         bool
	AutomaticPatchUpgrades *bool
}

// GetClusterUpgradePolicy reads the policy.
func (client *Client) GetClusterUpgradePolicy(ctx context.Context, lane, clusterID string) (*ClusterUpgradePolicy, error) {
	var policy ClusterUpgradePolicy
	if requestError := client.doRequest(ctx, http.MethodGet, clusterLanePath(lane, clusterID, "/k8s-upgrade-policy"), nil, &policy); requestError != nil {
		return nil, requestError
	}
	return &policy, nil
}

// SetClusterUpgradePolicy merges update onto the stored policy and answers
// the policy now stored.
func (client *Client) SetClusterUpgradePolicy(ctx context.Context, lane, clusterID string, update ClusterUpgradePolicyUpdate) (*ClusterUpgradePolicy, error) {
	body := map[string]any{}
	if update.IsWindowSet {
		body["window"] = update.Window
	}
	if update.IsAutomaticSet {
		body["automatic_patch_upgrades"] = update.AutomaticPatchUpgrades
	}
	var policy ClusterUpgradePolicy
	if requestError := client.doRequest(ctx, http.MethodPut, clusterLanePath(lane, clusterID, "/k8s-upgrade-policy"), body, &policy); requestError != nil {
		return nil, requestError
	}
	return &policy, nil
}
