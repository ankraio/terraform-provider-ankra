// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestValidationErrorDropsTheRequestEcho(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = writer.Write([]byte(`{"detail":[{"type":"string_too_short","loc":["body","password"],"msg":"too short",` +
			`"input":"hunter2-secret","ctx":{"min_length":12}}]}`))
	}))
	defer server.Close()
	requestError := NewClient(server.URL, "token", "test").doRequest(context.Background(), http.MethodPost, "/api/v1/credentials/datasource", map[string]string{}, nil)
	var apiError *APIError
	if !errors.As(requestError, &apiError) {
		t.Fatalf("expected an APIError, got %v", requestError)
	}
	if strings.Contains(apiError.Body, "hunter2-secret") || strings.Contains(apiError.Body, "min_length") {
		t.Errorf("the error body must not echo the request: %s", apiError.Body)
	}
	if !strings.Contains(apiError.Body, "too short") || !strings.Contains(apiError.Body, "password") {
		t.Errorf("the error body must keep the message and location: %s", apiError.Body)
	}
}

func TestErrorBodyWithoutAnEchoIsKept(t *testing.T) {
	for _, body := range []string{`{"detail":"Cluster not found"}`, `not json`, `{"detail":[1,2]}`, `{"detail": "a <b> & c", "count": 12345678901234567890}`, ``} {
		if redacted := redactErrorBody([]byte(body)); redacted != body {
			t.Errorf("redactErrorBody(%q) = %q, want it unchanged", body, redacted)
		}
	}
}

func TestErrorBodyDropsTheEchoAtEveryLevel(t *testing.T) {
	for _, body := range []string{
		`{"detail":[{"msg":"too short","input":"echoed","ctx":{"given":"echoed"}}]}`,
		`{"detail":{"msg":"too short","input":{"value":"echoed"}}}`,
		`{"detail":{"errors":[{"msg":"too short","ctx":"echoed"}]}}`,
		`{"msg":"too short","input":"echoed"}`,
		`[{"msg":"too short","input":"echoed"}]`,
	} {
		redacted := redactErrorBody([]byte(body))
		if strings.Contains(redacted, "echoed") || !strings.Contains(redacted, "too short") || !json.Valid([]byte(redacted)) {
			t.Errorf("redactErrorBody(%s) = %s", body, redacted)
		}
	}
}

func TestLongErrorBodyIsShortened(t *testing.T) {
	long := strings.Repeat("é", maximumErrorBodyLength)
	redacted := redactErrorBody([]byte(`{"detail":"Cluster not found <a&b>","trace":"` + long + `"}`))
	var body struct {
		Detail string `json:"detail"`
		Trace  string `json:"trace"`
	}
	if decodeError := json.Unmarshal([]byte(redacted), &body); decodeError != nil {
		t.Fatalf("a shortened JSON body must stay JSON: %v", decodeError)
	}
	if body.Detail != "Cluster not found <a&b>" || !strings.Contains(redacted, "<a&b>") {
		t.Errorf("a short text must stay as it was: %q", body.Detail)
	}
	if len(body.Trace) > maximumErrorTextLength+40 || !strings.HasSuffix(body.Trace, "more bytes)") || !utf8.ValidString(body.Trace) {
		t.Errorf("the long text was not shortened: %d bytes", len(body.Trace))
	}
	if text := redactErrorBody([]byte("<html>" + long)); len(text) > maximumErrorTextLength+40 {
		t.Errorf("a long body that is not JSON was not shortened: %d bytes", len(text))
	}
	many := `{"detail":["` + strings.Repeat(`entry","`, maximumErrorBodyLength) + `"]}`
	apiError := &APIError{Method: http.MethodGet, Path: "/", StatusCode: http.StatusBadGateway, Body: redactErrorBody([]byte(many))}
	if len(apiError.Error()) > maximumErrorBodyLength+120 {
		t.Errorf("the error message was not shortened: %d bytes", len(apiError.Error()))
	}
}
