// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestCreateManagedClusterReturnsWarnings(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/clusters/managed/ankracloud_k8s" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"cluster_id":"c-1","name":"tf","provenance":"created",` +
			`"warnings":[{"code":"credit_runway_short","message":"Your credit lasts about 20 hours.","runway_hours":20}]}`))
	}))
	defer server.Close()

	created, createError := NewClient(server.URL, "token", "test").CreateManagedCluster(context.Background(),
		ManagedClusterCreate{Provider: ManagedProviderAnkraCloudK8s, Name: "tf", Location: "se-sto1"})
	if createError != nil {
		t.Fatalf("unexpected error: %v", createError)
	}
	want := []ManagedClusterWarning{{Code: "credit_runway_short", Message: "Your credit lasts about 20 hours."}}
	if created.ClusterID != "c-1" || !reflect.DeepEqual(created.Warnings, want) {
		t.Errorf("got %+v", created)
	}
}

func TestCreateManagedClusterWithoutWarnings(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"cluster_id":"c-1","name":"tf","provenance":"created"}`))
	}))
	defer server.Close()

	created, createError := NewClient(server.URL, "token", "test").CreateManagedCluster(context.Background(),
		ManagedClusterCreate{Provider: ManagedProviderDOKS, Name: "tf", Location: "fra1"})
	if createError != nil || len(created.Warnings) != 0 {
		t.Fatalf("got %+v, %v", created, createError)
	}
}

func TestChangeManagedControlPlaneSendsTierAndConfirmation(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/clusters/managed/ankracloud_k8s/c-1/control-plane" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		if decodeError := json.NewDecoder(request.Body).Decode(&body); decodeError != nil {
			t.Errorf("decoding body: %v", decodeError)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusAccepted)
		_, _ = writer.Write([]byte(`{"operation_id":"op-1"}`))
	}))
	defer server.Close()

	changed, changeError := NewClient(server.URL, "token", "test").ChangeManagedControlPlane(context.Background(),
		ManagedProviderAnkraCloudK8s, "c-1", ManagedControlPlaneChange{Tier: ManagedControlPlaneDevelopment, ConfirmAvailabilityReduction: true})
	if changeError != nil {
		t.Fatalf("unexpected error: %v", changeError)
	}
	if want := map[string]any{"tier": "development", "confirm_availability_reduction": true}; !reflect.DeepEqual(body, want) {
		t.Errorf("sent %v, want %v", body, want)
	}
	if changed.OperationID == nil || *changed.OperationID != "op-1" {
		t.Errorf("operation id %v", changed.OperationID)
	}
}

func TestChangeManagedControlPlaneWithoutRouteIsNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusNotFound)
		_, _ = writer.Write([]byte(`{"detail":"Not Found"}`))
	}))
	defer server.Close()

	_, changeError := NewClient(server.URL, "token", "test").ChangeManagedControlPlane(context.Background(),
		ManagedProviderAnkraCloudK8s, "c-1", ManagedControlPlaneChange{Tier: ManagedControlPlaneProduction})
	if !IsNotFound(changeError) {
		t.Fatalf("want a NotFound APIError, got %v", changeError)
	}
}

func TestGetManagedClusterStatusReadsPlacement(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/clusters/managed/ankracloud_k8s/c-1/status" {
			t.Errorf("unexpected request: %s", request.URL.Path)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"cluster_id":"c-1","status":"running","placement":` +
			`{"state":"pending_spread","reasons":["hypervisor_spread"],"since":"2026-11-30T08:00:00Z","billing_note":"Development price"}}`))
	}))
	defer server.Close()

	status, statusError := NewClient(server.URL, "token", "test").GetManagedClusterStatus(context.Background(), ManagedProviderAnkraCloudK8s, "c-1")
	if statusError != nil {
		t.Fatalf("unexpected error: %v", statusError)
	}
	if status.Placement == nil || status.Placement.State != "pending_spread" ||
		status.Placement.BillingNote == nil || *status.Placement.BillingNote != "Development price" {
		t.Errorf("got %+v", status.Placement)
	}
}

// TestCreateManagedClusterSendsAPIFirewallInsideProviderOptions pins where
// the create carries the API firewall: as api_firewall of the provider's own
// option object, beside the options the caller gave, with no networks as an
// empty list. Without a firewall the body is as it was.
func TestCreateManagedClusterSendsAPIFirewallInsideProviderOptions(t *testing.T) {
	cases := []struct {
		name    string
		request ManagedClusterCreate
		want    any
	}{
		{"beside other options", ManagedClusterCreate{
			Provider: ManagedProviderAnkraCloudK8s, Name: "tf", Location: "se-sto1",
			ProviderOptions: json.RawMessage(`{"control_plane":"development"}`),
			APIFirewall:     &ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{"203.0.113.0/24", "2001:db8::/48"}},
		}, map[string]any{
			"control_plane": "development",
			"api_firewall":  map[string]any{"enabled": true, "allowed_networks": []any{"203.0.113.0/24", "2001:db8::/48"}},
		}},
		{"without other options", ManagedClusterCreate{
			Provider: ManagedProviderAnkraCloudK8s, Name: "tf", Location: "se-sto1",
			APIFirewall: &ManagedAPIFirewall{Enabled: true},
		}, map[string]any{"api_firewall": map[string]any{"enabled": true, "allowed_networks": []any{}}}},
		{"no firewall keeps the options", ManagedClusterCreate{
			Provider: ManagedProviderAnkraCloudK8s, Name: "tf", Location: "se-sto1",
			ProviderOptions: json.RawMessage(`{"control_plane":"development"}`),
		}, map[string]any{"control_plane": "development"}},
		{"no firewall and no options sends no option object", ManagedClusterCreate{
			Provider: ManagedProviderAnkraCloudK8s, Name: "tf", Location: "se-sto1",
		}, nil},
	}
	for _, testCase := range cases {
		var body map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.Method != http.MethodPost || request.URL.Path != "/api/v1/clusters/managed/ankracloud_k8s" {
				t.Errorf("%s: unexpected request: %s %s", testCase.name, request.Method, request.URL.Path)
			}
			if decodeError := json.NewDecoder(request.Body).Decode(&body); decodeError != nil {
				t.Errorf("%s: decoding body: %v", testCase.name, decodeError)
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"cluster_id":"c-1","name":"tf"}`))
		}))
		_, createError := NewClient(server.URL, "token", "test").CreateManagedCluster(context.Background(), testCase.request)
		server.Close()
		if createError != nil {
			t.Fatalf("%s: unexpected error: %v", testCase.name, createError)
		}
		if got := body[ManagedProviderAnkraCloudK8s]; !reflect.DeepEqual(got, testCase.want) {
			t.Errorf("%s: sent options %v, want %v", testCase.name, got, testCase.want)
		}
		if _, isTopLevel := body["api_firewall"]; isTopLevel {
			t.Errorf("%s: api_firewall was sent outside the option object: %v", testCase.name, body)
		}
	}
}

func TestCreateManagedClusterRefusesOptionsThatAreNoObject(t *testing.T) {
	_, marshalError := json.Marshal(ManagedClusterCreate{
		Provider: ManagedProviderAnkraCloudK8s, ProviderOptions: json.RawMessage(`["control_plane"]`), APIFirewall: &ManagedAPIFirewall{Enabled: true},
	})
	if marshalError == nil {
		t.Fatal("want an error for provider options that are not a JSON object")
	}
}

func TestSetManagedAPIFirewallReplacesTheSetting(t *testing.T) {
	cases := []struct {
		name    string
		request ManagedAPIFirewall
		want    map[string]any
	}{
		{"on with networks", ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{"203.0.113.7/32", "2001:db8::/48"}},
			map[string]any{"enabled": true, "allowed_networks": []any{"203.0.113.7/32", "2001:db8::/48"}}},
		{"on with no networks", ManagedAPIFirewall{Enabled: true}, map[string]any{"enabled": true, "allowed_networks": []any{}}},
		{"off", ManagedAPIFirewall{}, map[string]any{"enabled": false, "allowed_networks": []any{}}},
	}
	for _, testCase := range cases {
		var body map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.Method != http.MethodPut || request.URL.Path != "/api/v1/clusters/managed/ankracloud_k8s/c-1/api-firewall" {
				t.Errorf("%s: unexpected request: %s %s", testCase.name, request.Method, request.URL.Path)
			}
			if decodeError := json.NewDecoder(request.Body).Decode(&body); decodeError != nil {
				t.Errorf("%s: decoding body: %v", testCase.name, decodeError)
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"cluster_id":"c-1","api_firewall":{"enabled":true,"allowed_networks":["203.0.113.7/32"]}}`))
		}))
		stored, changeError := NewClient(server.URL, "token", "test").SetManagedAPIFirewall(context.Background(),
			ManagedProviderAnkraCloudK8s, "c-1", testCase.request)
		server.Close()
		if changeError != nil {
			t.Fatalf("%s: unexpected error: %v", testCase.name, changeError)
		}
		if !reflect.DeepEqual(body, testCase.want) {
			t.Errorf("%s: sent %v, want %v", testCase.name, body, testCase.want)
		}
		if want := (ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{"203.0.113.7/32"}}); !reflect.DeepEqual(*stored, want) {
			t.Errorf("%s: stored %+v, want %+v", testCase.name, *stored, want)
		}
	}
}

func TestSetManagedAPIFirewallRefusalCarriesTheReason(t *testing.T) {
	cases := []struct {
		status int
		body   string
		reason string
	}{
		{http.StatusBadRequest, `{"detail":"allowed_networks: 10.0.0.0/8 is a private range"}`, "10.0.0.0/8 is a private range"},
		{http.StatusConflict, `{"detail":"The cluster is being deleted"}`, "The cluster is being deleted"},
	}
	for _, testCase := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.WriteHeader(testCase.status)
			_, _ = writer.Write([]byte(testCase.body))
		}))
		_, changeError := NewClient(server.URL, "token", "test").SetManagedAPIFirewall(context.Background(),
			ManagedProviderAnkraCloudK8s, "c-1", ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{"10.0.0.0/8"}})
		server.Close()
		var apiError *APIError
		if !errors.As(changeError, &apiError) || apiError.StatusCode != testCase.status || !strings.Contains(changeError.Error(), testCase.reason) {
			t.Errorf("status %d: got %v, want an APIError carrying %q", testCase.status, changeError, testCase.reason)
		}
	}
}

func TestSetManagedAPIFirewallWithoutRouteIsNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusNotFound)
		_, _ = writer.Write([]byte(`{"detail":"Not Found"}`))
	}))
	defer server.Close()

	_, changeError := NewClient(server.URL, "token", "test").SetManagedAPIFirewall(context.Background(),
		ManagedProviderAnkraCloudK8s, "c-1", ManagedAPIFirewall{})
	if !IsNotFound(changeError) {
		t.Fatalf("want a NotFound APIError, got %v", changeError)
	}
}

func TestSetManagedAPIFirewallWithoutAnAnswerIsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"cluster_id":"c-1"}`))
	}))
	defer server.Close()

	stored, changeError := NewClient(server.URL, "token", "test").SetManagedAPIFirewall(context.Background(),
		ManagedProviderAnkraCloudK8s, "c-1", ManagedAPIFirewall{Enabled: true})
	if changeError == nil {
		t.Fatalf("want an error when the platform returns no api_firewall, got %+v", stored)
	}
}

func TestGetManagedClusterStatusReadsAPIFirewall(t *testing.T) {
	cases := []struct {
		name string
		body string
		want *ManagedAPIFirewall
	}{
		{"reported", `{"status":"running","api_firewall":{"enabled":true,"allowed_networks":["203.0.113.7/32","2001:db8::/48"]}}`,
			&ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{"203.0.113.7/32", "2001:db8::/48"}}},
		{"off", `{"status":"running","api_firewall":{"enabled":false,"allowed_networks":[]}}`,
			&ManagedAPIFirewall{Enabled: false, AllowedNetworks: []string{}}},
		{"null", `{"status":"running","api_firewall":null}`, nil},
		{"absent", `{"status":"running"}`, nil},
	}
	for _, testCase := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(testCase.body))
		}))
		status, statusError := NewClient(server.URL, "token", "test").GetManagedClusterStatus(context.Background(), ManagedProviderAnkraCloudK8s, "c-1")
		server.Close()
		if statusError != nil {
			t.Fatalf("%s: unexpected error: %v", testCase.name, statusError)
		}
		if !reflect.DeepEqual(status.APIFirewall, testCase.want) {
			t.Errorf("%s: got %+v, want %+v", testCase.name, status.APIFirewall, testCase.want)
		}
	}
}
