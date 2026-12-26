// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
)

const alertStopPolicyPath = "/api/v1/org/alerts/stop-policy"

// What happens to an alert's ticket once the alert stops firing.
const (
	AlertStopClose    = "close"
	AlertStopKeepOpen = "keep_open"
)

// Where the setting that applies comes from.
const (
	AlertStopSourceDefault = "default"
	AlertStopSourceCluster = "cluster"
)

// AlertStopSetting is one choice. QuietMinutes is nil for keep_open.
type AlertStopSetting struct {
	OnStop       string `json:"on_stop"`
	QuietMinutes *int64 `json:"quiet_minutes,omitempty"`
}

// AlertStopEffective is the choice that applies and where it comes from.
type AlertStopEffective struct {
	AlertStopSetting
	Source string `json:"source"`
}

// AlertStopEnvironment is the choice stored for one environment label.
type AlertStopEnvironment struct {
	AlertStopSetting
	Environment string `json:"environment"`
}

// AlertStopPolicy is what the organisation stores: its own choice, or the
// default when it stores none, and one per environment label.
type AlertStopPolicy struct {
	Organisation AlertStopEffective     `json:"organisation"`
	Default      AlertStopEffective     `json:"default"`
	Environments []AlertStopEnvironment `json:"environments"`
}

type clusterAlertStopPolicy struct {
	Effective AlertStopEffective `json:"effective"`
}

type alertStopEnvironmentWrite struct {
	AlertStopSetting
	Environment string `json:"environment"`
}

// GetAlertStopPolicy reads the organisation's stored choices.
func (client *Client) GetAlertStopPolicy(ctx context.Context) (*AlertStopPolicy, error) {
	var policy AlertStopPolicy
	if requestError := client.doRequest(ctx, http.MethodGet, alertStopPolicyPath, nil, &policy); requestError != nil {
		return nil, requestError
	}
	return &policy, nil
}

// SetOrganisationAlertStop stores the organisation's own choice.
func (client *Client) SetOrganisationAlertStop(ctx context.Context, setting AlertStopSetting) error {
	return client.doRequest(ctx, http.MethodPut, alertStopPolicyPath, setting, nil)
}

// SetEnvironmentAlertStop stores the choice for the clusters with an
// environment label.
func (client *Client) SetEnvironmentAlertStop(ctx context.Context, environment string, setting AlertStopSetting) error {
	return client.doRequest(ctx, http.MethodPut, alertStopPolicyPath+"/environments",
		alertStopEnvironmentWrite{AlertStopSetting: setting, Environment: environment}, nil)
}

// RemoveEnvironmentAlertStop removes the choice of an environment label.
func (client *Client) RemoveEnvironmentAlertStop(ctx context.Context, environment string) error {
	return client.doRequest(ctx, http.MethodDelete,
		alertStopPolicyPath+"/environments?"+url.Values{"environment": {environment}}.Encode(), nil, nil)
}

func clusterAlertStopPath(clusterID string) string {
	return alertStopPolicyPath + "/clusters/" + url.PathEscape(clusterID)
}

// GetClusterAlertStop reads the choice that applies to a cluster. It is the
// cluster's own only when its Source is AlertStopSourceCluster.
func (client *Client) GetClusterAlertStop(ctx context.Context, clusterID string) (*AlertStopEffective, error) {
	var policy clusterAlertStopPolicy
	if requestError := client.doRequest(ctx, http.MethodGet, clusterAlertStopPath(clusterID), nil, &policy); requestError != nil {
		return nil, requestError
	}
	return &policy.Effective, nil
}

// SetClusterAlertStop stores a cluster's own choice.
func (client *Client) SetClusterAlertStop(ctx context.Context, clusterID string, setting AlertStopSetting) error {
	return client.doRequest(ctx, http.MethodPut, clusterAlertStopPath(clusterID), setting, nil)
}

// RemoveClusterAlertStop removes a cluster's own choice.
func (client *Client) RemoveClusterAlertStop(ctx context.Context, clusterID string) error {
	return client.doRequest(ctx, http.MethodDelete, clusterAlertStopPath(clusterID), nil, nil)
}
