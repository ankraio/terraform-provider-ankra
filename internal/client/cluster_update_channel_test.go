// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSetClusterUpdateChannelSendsTheChannel(t *testing.T) {
	var observedMethod, observedPath string
	var observedBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		observedMethod, observedPath = request.Method, request.URL.Path
		if decodeError := json.NewDecoder(request.Body).Decode(&observedBody); decodeError != nil {
			t.Errorf("decoding the request body: %v", decodeError)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"cluster_id":"c-1","channel":"fast","channels":[]}`))
	}))
	defer server.Close()

	apiClient := NewClient(server.URL, "token", "agent")
	result, setError := apiClient.SetClusterUpdateChannel(context.Background(), LaneHetzner, "c-1", KubernetesUpdateChannelFast)
	if setError != nil {
		t.Fatalf("unexpected error: %v", setError)
	}
	if observedMethod != http.MethodPut || observedPath != "/api/v1/clusters/hetzner/c-1/update-channel" {
		t.Errorf("request = %s %s", observedMethod, observedPath)
	}
	if observedBody["channel"] != "fast" {
		t.Errorf("body = %v, want channel fast", observedBody)
	}
	if result.Channel != "fast" {
		t.Errorf("channel = %q, want fast", result.Channel)
	}
}

func TestGetClusterUpgradeRecommendationReadsTheRecommendation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/api/v1/clusters/ankracloud/c-1/upgrade-recommendation" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"cluster_id":"c-1","channel":"stable","current_version":"1.32.6",` +
			`"recommended_version":"1.32.9","is_up_to_date":false,"reason":"newer patch","versions":[],"path":null}`))
	}))
	defer server.Close()

	apiClient := NewClient(server.URL, "token", "agent")
	recommendation, readError := apiClient.GetClusterUpgradeRecommendation(context.Background(), LaneAnkraCloud, "c-1")
	if readError != nil {
		t.Fatalf("unexpected error: %v", readError)
	}
	if recommendation.Channel != "stable" || recommendation.RecommendedVersion == nil || *recommendation.RecommendedVersion != "1.32.9" {
		t.Errorf("recommendation = %+v", recommendation)
	}
}

func TestClusterUpdateChannelRoutesAnswerNotFoundWhileTheFlagIsOff(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusNotFound)
		_, _ = writer.Write([]byte(`{"detail":"Not Found"}`))
	}))
	defer server.Close()

	apiClient := NewClient(server.URL, "token", "agent")
	if _, setError := apiClient.SetClusterUpdateChannel(context.Background(), LaneOVH, "c-1", KubernetesUpdateChannelStable); !IsNotFound(setError) {
		t.Errorf("set error = %v, want a 404", setError)
	}
	if _, readError := apiClient.GetClusterUpgradeRecommendation(context.Background(), LaneOVH, "c-1"); !IsNotFound(readError) {
		t.Errorf("read error = %v, want a 404", readError)
	}
}
