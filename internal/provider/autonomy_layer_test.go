// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

type memoryPrivateState map[string][]byte

func (private memoryPrivateState) GetKey(_ context.Context, key string) ([]byte, diag.Diagnostics) {
	return private[key], nil
}

func (private memoryPrivateState) SetKey(_ context.Context, key string, value []byte) diag.Diagnostics {
	private[key] = value
	return nil
}

func autonomyTestParts(t *testing.T, layer *client.AutonomyLayer) autonomyLayerParts {
	t.Helper()
	var level types.String
	var areas types.Map
	var limits types.Object
	parts := autonomyLayerParts{Level: &level, Areas: &areas, Limits: &limits}
	var diagnostics diag.Diagnostics
	autonomyLayerApply(t.Context(), parts, layer, &diagnostics)
	if diagnostics.HasError() {
		t.Fatalf("building the parts: %v", diagnostics)
	}
	return parts
}

func TestAutonomyLayerMissingSettings(t *testing.T) {
	together, cost, downtime, mayChangeData := "together", int64(5000), int64(0), false
	stored := &client.AutonomyLayer{Level: &together, Areas: map[string]string{"ship_changes": "ankra_runs_it", "keep_it_safe": "you_run_it"},
		Limits: client.AutonomyLayerLimits{MonthlyCostIncreaseCents: &cost, NonProductionDowntimeSeconds: &downtime, MayChangeData: &mayChangeData}}
	level, areas, limits := types.StringUnknown(), types.MapUnknown(types.StringType), types.ObjectUnknown(autonomyLimitsAttributeTypes)
	unset := autonomyLayerParts{Level: &level, Areas: &areas, Limits: &limits}
	nullArea := types.MapValueMust(types.StringType, map[string]attr.Value{
		"ship_changes": types.StringValue("together"), "keep_it_safe": types.StringNull()})
	nullAreaParts := autonomyTestParts(t, stored)
	nullAreaParts.Areas = &nullArea
	cases := map[string]struct {
		parts    autonomyLayerParts
		stored   *client.AutonomyLayer
		expected []string
	}{
		"nothing stored":    {parts: unset, stored: nil},
		"empty layer":       {parts: unset, stored: &client.AutonomyLayer{}},
		"everything named":  {parts: autonomyTestParts(t, stored), stored: stored},
		"null area element": {parts: nullAreaParts, stored: stored, expected: []string{`areas.keep_it_safe = "you_run_it"`}},
		"one area and one limit named": {
			parts: autonomyTestParts(t, &client.AutonomyLayer{Level: &together, Areas: map[string]string{"ship_changes": "together"},
				Limits: client.AutonomyLayerLimits{MayChangeData: &mayChangeData}}),
			stored: stored,
			expected: []string{`areas.keep_it_safe = "you_run_it"`, "limits.monthly_cost_increase_cents = 5000",
				"limits.non_production_downtime_seconds = 0"},
		},
		"nothing named": {
			parts: unset, stored: stored,
			expected: []string{`level = "together"`, `areas.keep_it_safe = "you_run_it"`, `areas.ship_changes = "ankra_runs_it"`,
				"limits.monthly_cost_increase_cents = 5000", "limits.non_production_downtime_seconds = 0", "limits.may_change_data = false"},
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			if missing := autonomyLayerMissingSettings(testCase.parts, testCase.stored); !slices.Equal(missing, testCase.expected) {
				t.Errorf("missing %q, expected %q", missing, testCase.expected)
			}
		})
	}
}

func TestAutonomyLayerUpdateWithoutARememberedLayer(t *testing.T) {
	inState := &client.AutonomyLayer{Areas: map[string]string{"ship_changes": "together"}}
	planned := &client.AutonomyLayer{Areas: map[string]string{"ship_changes": "ankra_runs_it"}}
	changed := &client.AutonomyLayer{Areas: map[string]string{"ship_changes": "together", "keep_it_safe": "you_run_it"}}
	for name, testCase := range map[string]struct {
		stored    *client.AutonomyLayer
		isWritten bool
	}{
		"unchanged layer is replaced":        {stored: inState, isWritten: true},
		"area added since the state refused": {stored: changed},
	} {
		t.Run(name, func(t *testing.T) {
			var writes []client.AutonomyLayerWrite
			store := autonomyLayerStore{
				read: func(context.Context) (*client.AutonomyLayer, error) { return testCase.stored, nil },
				write: func(_ context.Context, write client.AutonomyLayerWrite) (*client.AutonomyLayer, error) {
					writes = append(writes, write)
					return planned, nil
				},
			}
			private := memoryPrivateState{}
			var diagnostics diag.Diagnostics
			isUpdated := autonomyLayerUpdate(t.Context(), store, autonomyTestParts(t, planned), autonomyTestParts(t, inState), private, private, &diagnostics)
			if isUpdated != testCase.isWritten || diagnostics.HasError() == testCase.isWritten || (len(writes) == 1) != testCase.isWritten {
				t.Errorf("updated %v with %d writes: %v", isUpdated, len(writes), diagnostics)
			}
		})
	}
}
