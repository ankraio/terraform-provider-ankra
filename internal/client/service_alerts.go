// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// ServiceAlertCondition is what a service alert watches: Signal holding for
// HoldMinutes in a row. ThresholdPercent belongs to disk_above alone.
type ServiceAlertCondition struct {
	Signal           string `json:"signal"`
	HoldMinutes      int64  `json:"hold_minutes"`
	ThresholdPercent *int64 `json:"threshold_percent,omitempty"`
}

// ServiceAlert is one alert of a service's list. Own is false, and Condition
// nil, for an organisation alert that covers the service.
type ServiceAlert struct {
	AlertID   string                        `json:"alert_id"`
	RuleID    string                        `json:"rule_id"`
	Name      string                        `json:"name"`
	Own       bool                          `json:"own"`
	Condition *ServiceAlertCondition        `json:"condition"`
	Severity  string                        `json:"severity"`
	SendTo    []ApplicationAlertDestination `json:"send_to"`
	Enabled   bool                          `json:"enabled"`
}

// ServiceAlertWrite is the body of a create or a full update. A nil Severity
// is left out: a create then stores the default, an update keeps the stored
// one.
type ServiceAlertWrite struct {
	Name      string                `json:"name"`
	Condition ServiceAlertCondition `json:"condition"`
	SendTo    []string              `json:"send_to"`
	Severity  *string               `json:"severity,omitempty"`
}

func serviceAlertsPath(instanceID string) string {
	return serviceInstancesPath + "/" + url.PathEscape(instanceID) + "/alerts"
}

// GetServiceAlert reads one of a service's own alerts from its list, the
// only read the platform has. It is a NotFound APIError only when the
// platform says so or a complete list does not hold the alert.
func (client *Client) GetServiceAlert(ctx context.Context, instanceID string, alertID string) (*ServiceAlert, error) {
	var list struct {
		Alerts    []ServiceAlert `json:"alerts"`
		Truncated bool           `json:"truncated"`
		Limit     int            `json:"limit"`
	}
	path := serviceAlertsPath(instanceID)
	if requestError := client.doRequest(ctx, http.MethodGet, path, nil, &list); requestError != nil {
		return nil, requestError
	}
	for index := range list.Alerts {
		alert := &list.Alerts[index]
		if alert.AlertID != alertID {
			continue
		}
		if !alert.Own || alert.Condition == nil {
			return nil, fmt.Errorf("alert %s covers service %s as an organisation alert, not one of the service's own alerts", alertID, instanceID)
		}
		return alert, nil
	}
	if list.Truncated {
		return nil, fmt.Errorf("alert %s is not among the first %d alerts the platform lists for service %s, so whether it still exists cannot be read",
			alertID, list.Limit, instanceID)
	}
	return nil, &APIError{Method: http.MethodGet, Path: path, StatusCode: http.StatusNotFound,
		Body: fmt.Sprintf("the service's alerts do not include %s", alertID)}
}

// CreateServiceAlert adds an alert to a service.
func (client *Client) CreateServiceAlert(ctx context.Context, instanceID string, request ServiceAlertWrite) (*ServiceAlert, error) {
	var created ServiceAlert
	if requestError := client.doRequest(ctx, http.MethodPost, serviceAlertsPath(instanceID), request, &created); requestError != nil {
		return nil, requestError
	}
	return &created, nil
}

// UpdateServiceAlert replaces one of a service's own alerts.
func (client *Client) UpdateServiceAlert(ctx context.Context, instanceID string, alertID string, request ServiceAlertWrite) (*ServiceAlert, error) {
	var updated ServiceAlert
	if requestError := client.doRequest(ctx, http.MethodPut, serviceAlertsPath(instanceID)+"/"+url.PathEscape(alertID), request, &updated); requestError != nil {
		return nil, requestError
	}
	return &updated, nil
}

// DeleteServiceAlert deletes one of a service's own alerts and its rule.
func (client *Client) DeleteServiceAlert(ctx context.Context, instanceID string, alertID string) error {
	return client.doRequest(ctx, http.MethodDelete, serviceAlertsPath(instanceID)+"/"+url.PathEscape(alertID), nil, nil)
}
