// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"ankra.io/terraform-provider-ankra/internal/client"
)

const (
	demoConfigAddress        = "ankra_application_demo_config.web"
	demoConfigTokenReference = "${SECRET_SLOT:11111111-1111-1111-1111-111111111111}"
	demoConfigOtherReference = "${SECRET_SLOT:22222222-2222-2222-2222-222222222222}"
)

func demoConfigVariable(name string, value string, isSecret bool) applicationDemoEnvironmentModel {
	return applicationDemoEnvironmentModel{Name: types.StringValue(name), Value: types.StringValue(value), Secret: types.BoolValue(isSecret)}
}

func TestApplicationDemoEnvironmentFrom(t *testing.T) {
	type answer = client.ApplicationDemoEnvironmentVariable
	type model = applicationDemoEnvironmentModel
	for name, testCase := range map[string]struct {
		answered []answer
		known    []model
		expected []model
	}{
		"an answered value replaces the known one": {
			[]answer{{Name: "PASSWORD", Value: "changed", Secret: true}},
			[]model{demoConfigVariable("PASSWORD", "configured", true)},
			[]model{demoConfigVariable("PASSWORD", "changed", true)},
		},
		"a value that is not answered is kept": {
			[]answer{{Name: "PASSWORD", Value: "***", Secret: true}},
			[]model{demoConfigVariable("PASSWORD", "configured", true)},
			[]model{demoConfigVariable("PASSWORD", "configured", true)},
		},
		"nothing is known after an import": {
			[]answer{{Name: "PASSWORD", Value: "***", Secret: true}},
			nil,
			[]model{demoConfigVariable("PASSWORD", "***", true)},
		},
		"a plain variable can hold the same text": {
			[]answer{{Name: "MASK", Value: "***"}},
			[]model{demoConfigVariable("MASK", "configured", false)},
			[]model{demoConfigVariable("MASK", "***", false)},
		},
		"a plain variable made secret elsewhere does not keep its value": {
			[]answer{{Name: "MODE", Value: "***", Secret: true}},
			[]model{demoConfigVariable("MODE", "demo", false)},
			[]model{demoConfigVariable("MODE", "***", true)},
		},
		"values follow their names through a new order": {
			[]answer{{Name: "SECOND", Value: "***", Secret: true}, {Name: "FIRST", Value: "***", Secret: true}},
			[]model{demoConfigVariable("FIRST", "one", true), demoConfigVariable("SECOND", "two", true)},
			[]model{demoConfigVariable("SECOND", "two", true), demoConfigVariable("FIRST", "one", true)},
		},
		"an added or renamed variable takes no other variable's value": {
			[]answer{{Name: "RENAMED", Value: "***", Secret: true}, {Name: "KEPT", Value: "***", Secret: true}},
			[]model{demoConfigVariable("ORIGINAL", "one", true), demoConfigVariable("KEPT", "two", true)},
			[]model{demoConfigVariable("RENAMED", "***", true), demoConfigVariable("KEPT", "two", true)},
		},
		"a reference stands for a known plain value": {
			[]answer{{Name: "PASSWORD", Value: demoConfigTokenReference, Secret: true}},
			[]model{demoConfigVariable("PASSWORD", "configured", true)},
			[]model{demoConfigVariable("PASSWORD", "configured", true)},
		},
		"another reference replaces a known one": {
			[]answer{{Name: "PASSWORD", Value: demoConfigOtherReference, Secret: true}},
			[]model{demoConfigVariable("PASSWORD", demoConfigTokenReference, true)},
			[]model{demoConfigVariable("PASSWORD", demoConfigOtherReference, true)},
		},
		"a reference is taken as answered over a hidden value": {
			[]answer{{Name: "PASSWORD", Value: demoConfigTokenReference, Secret: true}},
			[]model{demoConfigVariable("PASSWORD", "***", true)},
			[]model{demoConfigVariable("PASSWORD", demoConfigTokenReference, true)},
		},
		"a reference is taken as answered over a blank value": {
			[]answer{{Name: "PASSWORD", Value: demoConfigTokenReference, Secret: true}},
			[]model{demoConfigVariable("PASSWORD", "", true)},
			[]model{demoConfigVariable("PASSWORD", demoConfigTokenReference, true)},
		},
		"a reference is taken as answered over text around a reference": {
			[]answer{{Name: "PASSWORD", Value: demoConfigTokenReference, Secret: true}},
			[]model{demoConfigVariable("PASSWORD", "prefix-"+demoConfigOtherReference, true)},
			[]model{demoConfigVariable("PASSWORD", demoConfigTokenReference, true)},
		},
		"a reference is taken as answered over a placeholder": {
			[]answer{{Name: "PASSWORD", Value: demoConfigTokenReference, Secret: true}},
			[]model{demoConfigVariable("PASSWORD", "${{ ankra.demo_database.url }}", true)},
			[]model{demoConfigVariable("PASSWORD", demoConfigTokenReference, true)},
		},
		"text around a reference is no reference": {
			[]answer{{Name: "PASSWORD", Value: "prefix-" + demoConfigTokenReference, Secret: true}},
			[]model{demoConfigVariable("PASSWORD", "configured", true)},
			[]model{demoConfigVariable("PASSWORD", "prefix-"+demoConfigTokenReference, true)},
		},
		"a reference in a plain variable is taken as answered": {
			[]answer{{Name: "PASSWORD", Value: demoConfigTokenReference, Secret: false}},
			[]model{demoConfigVariable("PASSWORD", "configured", false)},
			[]model{demoConfigVariable("PASSWORD", demoConfigTokenReference, false)},
		},
		"a reference in a variable made secret elsewhere is taken as answered": {
			[]answer{{Name: "PASSWORD", Value: demoConfigTokenReference, Secret: true}},
			[]model{demoConfigVariable("PASSWORD", "configured", false)},
			[]model{demoConfigVariable("PASSWORD", demoConfigTokenReference, true)},
		},
		"nothing is known for an imported reference": {
			[]answer{{Name: "PASSWORD", Value: demoConfigTokenReference, Secret: true}},
			nil,
			[]model{demoConfigVariable("PASSWORD", demoConfigTokenReference, true)},
		},
		"a reference stands for no null or unknown value": {
			[]answer{{Name: "NULL", Value: demoConfigTokenReference, Secret: true}, {Name: "UNKNOWN", Value: demoConfigTokenReference, Secret: true}},
			[]model{
				{Name: types.StringValue("NULL"), Value: types.StringNull(), Secret: types.BoolValue(true)},
				{Name: types.StringValue("UNKNOWN"), Value: types.StringUnknown(), Secret: types.BoolValue(true)},
			},
			[]model{demoConfigVariable("NULL", demoConfigTokenReference, true), demoConfigVariable("UNKNOWN", demoConfigTokenReference, true)},
		},
		"a removed variable is gone": {
			nil,
			[]model{demoConfigVariable("PASSWORD", "configured", true)},
			nil,
		},
		"a repeated name keeps each value": {
			[]answer{{Name: "PASSWORD", Value: "***", Secret: true}, {Name: "PASSWORD", Value: "***", Secret: true}},
			[]model{demoConfigVariable("PASSWORD", "one", true), demoConfigVariable("PASSWORD", "two", true)},
			[]model{demoConfigVariable("PASSWORD", "one", true), demoConfigVariable("PASSWORD", "two", true)},
		},
	} {
		if environment := applicationDemoEnvironmentFrom(testCase.answered, testCase.known); !slices.Equal(environment, testCase.expected) {
			t.Errorf("%s: got %v, want %v", name, environment, testCase.expected)
		}
	}
}

func demoConfigBlock(fake *applicationFake, environment string) string {
	return fake.providerBlock() + `
resource "ankra_application_demo_config" "web" {
  application_id = "app-1"
  env = [` + environment + `]
}
`
}

func (fake *applicationFake) setStoredDemoValue(name string, value string) {
	environment, _ := fake.demos["app-1"]["env"].([]any)
	for _, entry := range environment {
		if variable, _ := entry.(map[string]any); variable["name"] == name {
			variable["value"] = value
			return
		}
	}
	fake.t.Errorf("no stored demo variable is named %s", name)
}

func (fake *applicationFake) checkStoredDemoValue(name string, expected string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		environment, _ := fake.demos["app-1"]["env"].([]any)
		for _, entry := range environment {
			if variable, _ := entry.(map[string]any); variable["name"] == name {
				if variable["value"] != expected {
					return fmt.Errorf("the platform stores %v for %s, want %s", variable["value"], name, expected)
				}
				return nil
			}
		}
		return fmt.Errorf("no stored demo variable is named %s", name)
	}
}

// Every step that applies a configuration also checks that the plan after it,
// with a refresh, is empty.
func TestAccApplicationDemoConfigKeepsValuesTheReadDoesNotAnswer(t *testing.T) {
	fake := newApplicationFake(t)
	fake.applications["app-1"] = map[string]any{"id": "app-1", "name": "web"}
	fake.hideDemoValues = true

	settled := demoConfigBlock(fake, `
    { name = "MASK", value = "***" },
    { name = "PASSWORD", value = "first", secret = true },
    { name = "TOKEN", value = "$`+demoConfigTokenReference+`", secret = true },
  `)
	rearranged := demoConfigBlock(fake, `
    { name = "ADDED", value = "new", secret = true },
    { name = "TOKEN", value = "$`+demoConfigTokenReference+`", secret = true },
    { name = "RENAMED", value = "second", secret = true },
  `)
	reduced := demoConfigBlock(fake, `
    { name = "TOKEN", value = "$`+demoConfigTokenReference+`", secret = true },
    { name = "RENAMED", value = "third", secret = true },
  `)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: settled,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(demoConfigAddress, "env.0.value", "***"),
					resource.TestCheckResourceAttr(demoConfigAddress, "env.1.value", "first"),
					resource.TestCheckResourceAttr(demoConfigAddress, "env.2.value", demoConfigTokenReference),
				),
			},
			{
				PreConfig: func() { fake.setStoredDemoValue("PASSWORD", "changed elsewhere") },
				Config:    settled,
				PlanOnly:  true,
			},
			{
				PreConfig:          func() { fake.setStoredDemoValue("TOKEN", "changed elsewhere") },
				Config:             settled,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				PreConfig: func() { fake.setStoredDemoValue("MASK", "changed elsewhere") },
				Config:    settled,
				Check: resource.ComposeAggregateTestCheckFunc(
					fake.checkStoredDemoValue("MASK", "***"),
					fake.checkStoredDemoValue("PASSWORD", "first"),
					fake.checkStoredDemoValue("TOKEN", demoConfigTokenReference),
				),
			},
			{
				Config: rearranged,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(demoConfigAddress, "env.0.value", "new"),
					resource.TestCheckResourceAttr(demoConfigAddress, "env.2.value", "second"),
					fake.checkStoredDemoValue("RENAMED", "second"),
				),
			},
			{
				PreConfig: func() { fake.hideWrittenDemoValues = true },
				Config:    reduced,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(demoConfigAddress, "env.#", "2"),
					resource.TestCheckResourceAttr(demoConfigAddress, "env.1.value", "third"),
					fake.checkStoredDemoValue("RENAMED", "third"),
				),
			},
		},
	})
}

func TestAccApplicationDemoConfigCreateAnswerWithoutValues(t *testing.T) {
	fake := newApplicationFake(t)
	fake.applications["app-1"] = map[string]any{"id": "app-1", "name": "web"}
	fake.hideDemoValues = true
	fake.hideWrittenDemoValues = true

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: demoConfigBlock(fake, `{ name = "PASSWORD", value = "configured", secret = true }`),
			Check:  resource.TestCheckResourceAttr(demoConfigAddress, "env.0.value", "configured"),
		}},
	})
}

func TestAccApplicationDemoConfigImportWithoutValues(t *testing.T) {
	testAccApplicationDemoConfigImport(t, "", "***")
}

func TestAccApplicationDemoConfigImportAnsweredAsReference(t *testing.T) {
	testAccApplicationDemoConfigImport(t, demoConfigOtherReference, demoConfigOtherReference)
}

func testAccApplicationDemoConfigImport(t *testing.T, reference string, imported string) {
	t.Helper()
	fake := newApplicationFake(t)
	fake.applications["app-1"] = map[string]any{"id": "app-1", "name": "web"}
	fake.hideDemoValues = true
	fake.demoReference = reference
	fake.demos["app-1"] = map[string]any{"database": false, "protected": false, "env": []any{
		map[string]any{"name": "PASSWORD", "value": "stored", "secret": true},
	}}
	configuration := demoConfigBlock(fake, `{ name = "PASSWORD", value = "configured", secret = true }`)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             configuration,
				ResourceName:       demoConfigAddress,
				ImportState:        true,
				ImportStateId:      "app-1",
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 || states[0].Attributes["env.0.value"] != imported {
						return fmt.Errorf("imported %v", states)
					}
					return nil
				},
			},
			{
				Config: configuration,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(demoConfigAddress, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(demoConfigAddress, "env.0.value", "configured"),
					fake.checkStoredDemoValue("PASSWORD", "configured"),
				),
			},
		},
	})
}

func TestAccApplicationDemoConfigKeepsPlainValuesAnsweredAsReferences(t *testing.T) {
	fake := newApplicationFake(t)
	fake.applications["app-1"] = map[string]any{"id": "app-1", "name": "web"}
	fake.hideDemoValues = true
	fake.hideWrittenDemoValues = true
	fake.demoReference = demoConfigOtherReference

	plain := func(value string) string {
		return demoConfigBlock(fake, `
    { name = "PASSWORD", value = "`+value+`", secret = true },
    { name = "TOKEN", value = "$`+demoConfigTokenReference+`", secret = true },
    { name = "MODE", value = "demo" },
  `)
	}

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: plain("first"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(demoConfigAddress, "env.0.value", "first"),
					resource.TestCheckResourceAttr(demoConfigAddress, "env.1.value", demoConfigTokenReference),
				),
			},
			{
				Config: plain("second"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(demoConfigAddress, "env.0.value", "second"),
					fake.checkStoredDemoValue("PASSWORD", "second"),
				),
			},
			{
				PreConfig: func() { fake.setStoredDemoValue("PASSWORD", demoConfigTokenReference) },
				Config:    plain("second"),
				PlanOnly:  true,
			},
			{
				PreConfig:          func() { fake.setStoredDemoValue("TOKEN", demoConfigOtherReference) },
				Config:             plain("second"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: plain("second"),
				Check:  fake.checkStoredDemoValue("TOKEN", demoConfigTokenReference),
			},
			{
				PreConfig:          func() { fake.setStoredDemoValue("MODE", demoConfigOtherReference) },
				Config:             plain("second"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}
