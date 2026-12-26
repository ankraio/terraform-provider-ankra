// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
)

// ProjectWAFSettings is a project's edge WAF policy. WAF is nil while the
// project has none, and Inherits then reports true: the project's zones
// follow the zones above them.
type ProjectWAFSettings struct {
	ProjectID string                        `json:"project_id"`
	WAF       *OrganisationDNSZoneWAFPolicy `json:"waf"`
	Inherits  bool                          `json:"inherits"`
	UpdatedAt *string                       `json:"updated_at"`
}

type projectWAFSettingsEnvelope struct {
	WAFSettings *ProjectWAFSettings `json:"waf_settings"`
}

func projectWAFPath(projectID string) string {
	return projectsPath + "/" + url.PathEscape(projectID) + "/waf"
}

func (client *Client) projectWAFSettings(ctx context.Context, method string, projectID string, body any) (*ProjectWAFSettings, error) {
	path := projectWAFPath(projectID)
	var envelope projectWAFSettingsEnvelope
	if requestError := client.doRequest(ctx, method, path, body, &envelope); requestError != nil {
		return nil, requestError
	}
	if envelope.WAFSettings == nil {
		return nil, missingWAFMemberError(method, path, "waf_settings")
	}
	return envelope.WAFSettings, nil
}

// GetProjectWAF reads a project's edge WAF policy. A project the
// organisation does not have, or an organisation without the edge WAF, is a
// NotFound APIError.
func (client *Client) GetProjectWAF(ctx context.Context, projectID string) (*ProjectWAFSettings, error) {
	return client.projectWAFSettings(ctx, http.MethodGet, projectID, nil)
}

// SetProjectWAF gives a project a policy, which every zone of the project
// without a policy of its own follows.
func (client *Client) SetProjectWAF(ctx context.Context, projectID string, policy OrganisationDNSZoneWAFPolicy) (*ProjectWAFSettings, error) {
	return client.projectWAFSettings(ctx, http.MethodPut, projectID, policy)
}

// InheritProjectWAF drops a project's policy.
func (client *Client) InheritProjectWAF(ctx context.Context, projectID string) (*ProjectWAFSettings, error) {
	return client.projectWAFSettings(ctx, http.MethodDelete, projectID, nil)
}

// GetProjectWAFRule finds a rule in the project's listing, which is the only
// read the platform offers. A rule that is gone is a NotFound APIError.
func (client *Client) GetProjectWAFRule(ctx context.Context, projectID string, ruleID string) (*OrganisationDNSZoneWAFRule, error) {
	path := projectWAFPath(projectID) + "/rules"
	var envelope organisationDNSZoneWAFRulesEnvelope
	if requestError := client.doRequest(ctx, http.MethodGet, path, nil, &envelope); requestError != nil {
		return nil, requestError
	}
	if envelope.Rules == nil {
		return nil, missingWAFMemberError(http.MethodGet, path, "rules")
	}
	for index := range *envelope.Rules {
		if (*envelope.Rules)[index].ID == ruleID {
			return &(*envelope.Rules)[index], nil
		}
	}
	return nil, &APIError{Method: http.MethodGet, Path: path, StatusCode: http.StatusNotFound, Body: "WAF rule " + ruleID + " not set at project " + projectID}
}

// CreateProjectWAFRule adds a rule at the project.
func (client *Client) CreateProjectWAFRule(ctx context.Context, projectID string, request OrganisationDNSZoneWAFRuleWrite) (*OrganisationDNSZoneWAFRule, error) {
	return client.writeOrganisationDNSZoneWAFRule(ctx, http.MethodPost, projectWAFPath(projectID)+"/rules", request)
}

// ReplaceProjectWAFRule replaces every field of a rule set at the project.
func (client *Client) ReplaceProjectWAFRule(ctx context.Context, projectID string, ruleID string, request OrganisationDNSZoneWAFRuleWrite) (*OrganisationDNSZoneWAFRule, error) {
	return client.writeOrganisationDNSZoneWAFRule(ctx, http.MethodPut, projectWAFPath(projectID)+"/rules/"+url.PathEscape(ruleID), request)
}

// DeleteProjectWAFRule removes a rule set at the project. A 404 is returned
// for the caller to tell "gone" from "out of scope".
func (client *Client) DeleteProjectWAFRule(ctx context.Context, projectID string, ruleID string) error {
	return client.doRequest(ctx, http.MethodDelete, projectWAFPath(projectID)+"/rules/"+url.PathEscape(ruleID), nil, nil)
}
