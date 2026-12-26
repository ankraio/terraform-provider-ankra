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
