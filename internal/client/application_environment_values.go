// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
)

const (
	// ApplicationEnvValueFromEnvironment is the source of a value an
	// environment holds itself; any other source is the shared default.
	ApplicationEnvValueFromEnvironment = "environment"
	// ApplicationEnvValueSet is the status of a key that has a value.
	ApplicationEnvValueSet = "set"
	// ApplicationEnvValueDisabled is the status of a key turned off in an
	// environment, which gets neither its own nor the shared value.
	ApplicationEnvValueDisabled = "disabled"
	// OverviewLayoutByTeam says that the Overview shows a layout the team
	// saved, not Ankra's own.
	OverviewLayoutByTeam = "team"
)

// ApplicationEnvValue is one plain environment variable of an application.
type ApplicationEnvValue struct {
	Key    string  `json:"key"`
	Value  *string `json:"value"`
	Source *string `json:"source"`
	Status string  `json:"status"`
}

func applicationEnvValuePath(applicationID, environmentID, suffix string) string {
	path := "/api/v1/org/applications/" + url.PathEscape(applicationID) + "/env-values" + suffix
	if environmentID != "" {
		path += "?" + url.Values{"environment_id": {environmentID}}.Encode()
	}
	return path
}

// GetApplicationEnvValue reads one key as the environment sees it, or the
// shared default when environmentID is empty. It answers nil when the key has
// no entry there.
func (client *Client) GetApplicationEnvValue(ctx context.Context, applicationID, environmentID, key string) (*ApplicationEnvValue, error) {
	var listed struct {
		Values []ApplicationEnvValue `json:"values"`
	}
	if requestError := client.doRequest(ctx, http.MethodGet, applicationEnvValuePath(applicationID, environmentID, ""), nil, &listed); requestError != nil {
		return nil, requestError
	}
	for index := range listed.Values {
		if listed.Values[index].Key == key {
			return &listed.Values[index], nil
		}
	}
	return nil, nil
}

// SetApplicationEnvValue stores the value. The platform refuses, with 400, a
// value that looks like a credential unless isConfirmedPlain.
func (client *Client) SetApplicationEnvValue(ctx context.Context, applicationID, environmentID, key, value string, isConfirmedPlain bool) error {
	body := struct {
		Value        string `json:"value"`
		ConfirmPlain bool   `json:"confirm_plain"`
	}{value, isConfirmedPlain}
	return client.doRequest(ctx, http.MethodPut, applicationEnvValuePath(applicationID, environmentID, "/"+url.PathEscape(key)), body, nil)
}

// RemoveApplicationEnvValue removes a shared default, or an environment's own
// value so that the shared default applies there again. The delete route on an
// environment would turn the key off there instead.
func (client *Client) RemoveApplicationEnvValue(ctx context.Context, applicationID, environmentID, key string) error {
	if environmentID == "" {
		return client.doRequest(ctx, http.MethodDelete, applicationEnvValuePath(applicationID, "", "/"+url.PathEscape(key)), nil, nil)
	}
	return client.doRequest(ctx, http.MethodPost, applicationEnvValuePath(applicationID, environmentID, "/"+url.PathEscape(key)+"/inherit"), nil, nil)
}

// ApplicationOverviewLayout is what an application's Overview page shows:
// Ankra's own layout, or the revision the team saved last.
type ApplicationOverviewLayout struct {
	OnPage   string                             `json:"on_page"`
	Revision *ApplicationOverviewLayoutRevision `json:"revision"`
}

// ApplicationOverviewLayoutRevision is one saved version of a layout.
type ApplicationOverviewLayoutRevision struct {
	ID      string `json:"id"`
	Number  int64  `json:"number"`
	Content string `json:"content"`
}

func applicationOverviewLayoutPath(applicationID, suffix string) string {
	return "/api/v1/org/applications/" + url.PathEscape(applicationID) + "/overview-layout" + suffix
}

// GetApplicationOverviewLayout reads what the Overview shows.
func (client *Client) GetApplicationOverviewLayout(ctx context.Context, applicationID string) (*ApplicationOverviewLayout, error) {
	var layout ApplicationOverviewLayout
	if requestError := client.doRequest(ctx, http.MethodGet, applicationOverviewLayoutPath(applicationID, ""), nil, &layout); requestError != nil {
		return nil, requestError
	}
	return &layout, nil
}

// SaveApplicationOverviewLayout saves a new version on top of the revision
// the caller read (nil on Ankra's layout). The platform refuses, with 409, a
// save over a revision somebody else saved since.
func (client *Client) SaveApplicationOverviewLayout(ctx context.Context, applicationID, content string, baseRevisionID *string) (*ApplicationOverviewLayout, error) {
	body := struct {
		Content        string  `json:"content"`
		BaseRevisionID *string `json:"base_revision_id"`
	}{content, baseRevisionID}
	var layout ApplicationOverviewLayout
	if requestError := client.doRequest(ctx, http.MethodPost, applicationOverviewLayoutPath(applicationID, "/versions"), body, &layout); requestError != nil {
		return nil, requestError
	}
	return &layout, nil
}

// UseAnkraOverviewLayout puts Ankra's own layout back. The saved versions
// stay.
func (client *Client) UseAnkraOverviewLayout(ctx context.Context, applicationID string, baseRevisionID *string) error {
	body := struct {
		BaseRevisionID *string `json:"base_revision_id"`
	}{baseRevisionID}
	return client.doRequest(ctx, http.MethodPost, applicationOverviewLayoutPath(applicationID, "/use-ankra"), body, nil)
}
