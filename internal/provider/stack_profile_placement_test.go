// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const placementProfileID = "7b1d2c3e-4f5a-6b7c-8d9e-0f1a2b3c4d5e"

type stackProfilePlacementFake struct {
	*routeFake
	isOff  bool
	stored map[string]any
	writes int
}

func newStackProfilePlacementFake(t *testing.T) *stackProfilePlacementFake {
	fake := &stackProfilePlacementFake{routeFake: newRouteFake(t)}
	route := "/api/v1/org/stack-profiles/" + placementProfileID + "/placement"
	isRefused := func(writer http.ResponseWriter, needsRow bool) bool {
		detail := ""
		if fake.isOff {
			detail = "Stack profile placement is not enabled for this organisation."
		} else if needsRow && fake.stored == nil {
			detail = "This stack profile has no placement in your organisation."
		}
		if detail != "" {
			writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": detail})
		}
		return detail != ""
	}
	fake.handle("GET "+route, func(writer http.ResponseWriter, _ *http.Request) {
		if !isRefused(writer, true) {
			writeJSON(t, writer, http.StatusOK, fake.stored)
		}
	})
	fake.handle("PUT "+route, func(writer http.ResponseWriter, request *http.Request) {
		if isRefused(writer, false) {
			return
		}
		var body map[string]any
		decodeJSON(t, request, &body)
		if body["version"] == float64(9) {
			writeJSON(t, writer, http.StatusConflict, map[string]any{"detail": "Version 9 of this stack profile is deprecated."})
			return
		}
		fake.writes++
		fake.stored = body
		writeJSON(t, writer, http.StatusOK, body)
	})
	fake.handle("DELETE "+route, func(writer http.ResponseWriter, _ *http.Request) {
		if !isRefused(writer, true) {
			fake.stored = nil
			writer.WriteHeader(http.StatusNoContent)
		}
	})
	return fake
}

func (fake *stackProfilePlacementFake) config(body string) string {
	return fake.providerBlock() + `
resource "ankra_stack_profile_placement" "test" {
  profile_id = "` + placementProfileID + `"
` + body + `
}`
}

func TestAccStackProfilePlacement_lifecycle(t *testing.T) {
	fake := newStackProfilePlacementFake(t)
	const address = "ankra_stack_profile_placement.test"
	first := fake.config(`selector = { environment = "production" }`)
	second := fake.config(`selector = { environment = "production", team = "shop" }
  max_clusters = 3
  spread_by = "zone"
  version = 4
  stack_name = "shop"
  parameters = { size = "large", note = "" }`)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if fake.stored != nil {
				return errors.New("the placement is still there")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: first, Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(address, "id", placementProfileID),
				resource.TestCheckNoResourceAttr(address, "max_clusters"),
			)},
			{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateId: placementProfileID},
			{Config: second, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "parameters.note", ""),
					resource.TestCheckResourceAttr(address, "spread_by", "zone"),
				)},
			{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateId: placementProfileID},
			{Config: fake.config(`selector = { environment = "production" }
  version = 9`), ExpectError: regexp.MustCompile("deprecated")},
			{PreConfig: func() { fake.isOff = true }, Config: second, ExpectError: regexp.MustCompile(`not switched\s+on for this organisation`)},
			{PreConfig: func() { fake.isOff = false }, Config: second, PlanOnly: true},
			{PreConfig: func() { fake.stored["max_clusters"] = 8 }, Config: second,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)}}},
			{PreConfig: func() { fake.stored = nil }, Config: second,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionCreate)}}},
		},
	})
}

func TestAccStackProfilePlacement_createRefusesAStoredRule(t *testing.T) {
	fake := newStackProfilePlacementFake(t)
	fake.stored = map[string]any{"selector": map[string]any{"team": "shop"}, "max_clusters": nil, "spread_by": nil, "version": nil,
		"stack_name": nil, "parameters": []any{}}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: fake.config(`selector = {}`), ExpectError: regexp.MustCompile("1 to 16 labels")},
			{Config: fake.config(`selector = { team = "other" }`), ExpectError: regexp.MustCompile("terraform import")},
			{Config: fake.config(`selector = { team = "shop" }`)},
		},
	})
	if fake.writes != 0 {
		t.Fatalf("adopting the stored rule wrote %d times", fake.writes)
	}
}

func TestAccStackProfilePlacement_switchedOff(t *testing.T) {
	fake := newStackProfilePlacementFake(t)
	fake.isOff = true
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: fake.config(`selector = { team = "shop" }`), ExpectError: regexp.MustCompile(`not switched\s+on for this organisation`)},
		},
	})
}

func TestAccStackProfilePlacement_refusesInvalidNames(t *testing.T) {
	fake := newStackProfilePlacementFake(t)
	tooLong := strings.Repeat("a", 64)
	const selector = "selector = { team = \"shop\" }\n"
	steps := []resource.TestStep{}
	for _, refusal := range []struct{ body, message string }{
		{selector + `stack_name = "Not Valid"`, "Invalid stack_name"},
		{selector + `stack_name = "shop-"`, "Invalid stack_name"},
		{selector + `stack_name = "shop.web"`, "Invalid stack_name"},
		{selector + `stack_name = ""`, "Invalid stack_name"},
		{selector + `stack_name = "` + tooLong + `"`, "Invalid stack_name"},
		{selector + `spread_by = "Zone"`, "Invalid spread_by"},
		{selector + `spread_by = "` + tooLong + `"`, "Invalid spread_by"},
		{selector + `spread_by = "environment"`, `not\s+one`},
		{`selector = { Team = "shop" }`, `Label\s+key\s+"Team"`},
		{`selector = { ` + tooLong + ` = "shop" }`, `Label\s+key`},
		{`selector = { team = "my shop" }`, `Label\s+value\s+"my\s+shop"`},
		{`selector = { environment = "" }`, `Label\s+value`},
	} {
		steps = append(steps, resource.TestStep{Config: fake.config(refusal.body), PlanOnly: true, ExpectError: regexp.MustCompile(refusal.message)})
	}
	resource.ParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
	if fake.writes != 0 {
		t.Fatalf("a refused configuration wrote %d times", fake.writes)
	}
}

func TestAccStackProfilePlacement_acceptsTheLongestNames(t *testing.T) {
	fake := newStackProfilePlacementFake(t)
	longest := strings.Repeat("a", 63)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: fake.config(`selector = { environment = "Production", "example.com/team_name" = "Shop_1.a" }
  spread_by = "` + longest + `"
  stack_name = "` + longest + `"`),
				Check: resource.TestCheckResourceAttr("ankra_stack_profile_placement.test", "stack_name", longest)},
			{Config: fake.config(`selector = { team = "s" }
  spread_by = "z"
  stack_name = "s"`)},
		},
	})
}

func TestAccStackProfilePlacement_unknownNames(t *testing.T) {
	fake := newStackProfilePlacementFake(t)
	const address = "ankra_stack_profile_placement.test"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: `
resource "terraform_data" "name" {
  input = "shop"
}
` + fake.config(`selector = { team = terraform_data.name.output }
  spread_by = terraform_data.name.output
  stack_name = terraform_data.name.output`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue(address, tfjsonpath.New("stack_name")),
					plancheck.ExpectUnknownValue(address, tfjsonpath.New("spread_by")),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "stack_name", "shop"),
					resource.TestCheckResourceAttr(address, "selector.team", "shop"),
				)},
		},
	})
}
