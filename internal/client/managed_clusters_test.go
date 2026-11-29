// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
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
