// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTunnelAnswersThatAreIncompleteAreErrors(t *testing.T) {
	for name, testCase := range map[string]struct {
		body string
		call func(apiClient *Client) error
	}{
		"read without a tunnel": {`{}`, func(apiClient *Client) error {
			_, requestError := apiClient.GetTunnel(context.Background(), "one")
			return requestError
		}},
		"create without a token": {`{"tunnel":{"id":"one"}}`, func(apiClient *Client) error {
			_, requestError := apiClient.CreateTunnel(context.Background(), TunnelCreate{Name: "production"})
			return requestError
		}},
		"rotation without a tunnel": {`{"token":"aktn_synthetic"}`, func(apiClient *Client) error {
			_, requestError := apiClient.RotateTunnelToken(context.Background(), "one")
			return requestError
		}},
		"repeated page": {`{"items":[],"next_cursor":"again"}`, func(apiClient *Client) error {
			_, requestError := apiClient.ListTunnels(context.Background())
			return requestError
		}},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(writer, testCase.body) }))
			defer server.Close()
			requestError := testCase.call(&Client{BaseURL: server.URL, Token: "synthetic", HTTPClient: server.Client()})
			if requestError == nil || strings.Contains(requestError.Error(), "aktn_") {
				t.Fatalf("answered %v", requestError)
			}
		})
	}
}
