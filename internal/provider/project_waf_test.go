// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const projectWAFFakeProject = "4f6d2c10-7a3b-4c5d-8e9f-0a1b2c3d4e5f"

// projectWAFFake mirrors the project edge WAF routes (cluster
// go/internal/dnsrecordsapi/waf.go): every call is a 404 with the detail "Not
// Found" while the edge_waf flag is off, and a project rule names the project
// where a zone rule names its zone.
type projectWAFFake struct {
	*wafFake
	own          *wafFakePolicy
	policyWrites int
	isGone       bool
}

func newProjectWAFFake(t *testing.T) *projectWAFFake {
	t.Helper()
	fake := &projectWAFFake{wafFake: &wafFake{routeFake: newRouteFake(t)}}
	base := "/api/v1/org/projects/{project_id}/waf"
	fake.handle("GET "+base, fake.projectHandler(fake.writeProjectSettings))
	fake.handle("PUT "+base, fake.projectHandler(func(writer http.ResponseWriter, request *http.Request) {
		policy, isValid := fake.decodePolicy(writer, request)
		if !isValid {
			return
		}
		fake.own = &policy
		fake.policyWrites++
		fake.writeProjectSettings(writer, request)
	}))
	fake.handle("DELETE "+base, fake.projectHandler(func(writer http.ResponseWriter, request *http.Request) {
		fake.own = nil
		fake.writeProjectSettings(writer, request)
	}))
	fake.handle("GET "+base+"/rules", fake.projectHandler(func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, map[string]any{"rules": append([]map[string]any{}, fake.rules...)})
	}))
	fake.handle("POST "+base+"/rules", fake.projectHandler(func(writer http.ResponseWriter, request *http.Request) {
		input, isValid := fake.decodeRule(writer, request)
		if !isValid {
			return
		}
		fake.nextRule++
		rule := map[string]any{"id": fmt.Sprintf("9e000000-0000-4000-8000-%012d", fake.nextRule), "project_id": projectWAFFakeProject,
			"zone_id": nil, "set_at_zone": nil, "created_at": wafFakeTimestamp}
		wafFakeApplyRule(rule, input)
		fake.rules = append(fake.rules, rule)
		writeJSON(t, writer, http.StatusCreated, map[string]any{"rule": rule})
	}))
	fake.handle("PUT "+base+"/rules/{rule_id}", fake.projectHandler(func(writer http.ResponseWriter, request *http.Request) {
		index := fake.ruleIndex(request.PathValue("rule_id"))
		if index < 0 {
			writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "WAF rule not found"})
			return
		}
		input, isValid := fake.decodeRule(writer, request)
		if !isValid {
			return
		}
		wafFakeApplyRule(fake.rules[index], input)
		writeJSON(t, writer, http.StatusOK, map[string]any{"rule": fake.rules[index]})
	}))
	fake.handle("DELETE "+base+"/rules/{rule_id}", fake.projectHandler(func(writer http.ResponseWriter, request *http.Request) {
		index := fake.ruleIndex(request.PathValue("rule_id"))
		if index < 0 {
			writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "WAF rule not found"})
			return
		}
		fake.rules = slices.Delete(fake.rules, index, index+1)
		writer.WriteHeader(http.StatusNoContent)
	}))
	return fake
}

func (fake *projectWAFFake) ruleIndex(ruleID string) int {
	return slices.IndexFunc(fake.rules, func(rule map[string]any) bool { return rule["id"] == ruleID })
}

func (fake *projectWAFFake) projectHandler(serve http.HandlerFunc) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case fake.isDisabled:
			writeJSON(fake.t, writer, http.StatusNotFound, map[string]any{"detail": "Not Found"})
		case fake.isGone || request.PathValue("project_id") != projectWAFFakeProject:
			writeJSON(fake.t, writer, http.StatusNotFound, map[string]any{"detail": "Project not found"})
		default:
			serve(writer, request)
		}
	}
}

func (fake *projectWAFFake) writeProjectSettings(writer http.ResponseWriter, _ *http.Request) {
	settings := map[string]any{"project_id": projectWAFFakeProject, "waf": nil, "inherits": true, "updated_at": nil}
	if fake.own != nil {
		settings["waf"] = fake.own
		settings["inherits"] = false
		settings["updated_at"] = wafFakeTimestamp
	}
	writeJSON(fake.t, writer, http.StatusOK, map[string]any{"waf_settings": settings})
}

func projectWAFPolicyConfig(fake *projectWAFFake, mode string) string {
	return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_project_waf" "shop" {
  project_id  = %q
  mode        = %q
  sensitivity = "strict"
}
`, projectWAFFakeProject, mode)
}

func projectWAFConfig(fake *projectWAFFake, mode string, ruleBody string) string {
	return projectWAFPolicyConfig(fake, mode) + fmt.Sprintf(`
resource "ankra_project_waf_rule" "admin" {
  project_id = %q
%s}
`, projectWAFFakeProject, ruleBody)
}

const (
	projectWAFBlockRule = "  action = \"block\"\n  path_prefix = \"/wp-admin\"\n  description = \"WordPress probes\"\n"
	projectWAFSkipRule  = "  action = \"skip_rules\"\n  hostname = \"shop.acme.example\"\n  rule_ids = [942151, 920420]\n  enabled = false\n"
)

func TestAccProjectWAFLifecycle(t *testing.T) {
	fake := newProjectWAFFake(t)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if fake.own != nil || len(fake.rules) != 0 {
				return fmt.Errorf("destroy must remove the project's policy and rule, left %+v %v", fake.own, fake.rules)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: projectWAFConfig(fake, "monitor", projectWAFBlockRule),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_project_waf.shop", "id", projectWAFFakeProject),
					resource.TestCheckResourceAttr("ankra_project_waf_rule.admin", "enabled", "true"),
					resource.TestCheckNoResourceAttr("ankra_project_waf_rule.admin", "methods"),
					resource.TestCheckNoResourceAttr("ankra_project_waf_rule.admin", "hostname"),
				),
			},
			{
				Config: projectWAFConfig(fake, "block", projectWAFSkipRule),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("ankra_project_waf.shop", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("ankra_project_waf_rule.admin", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_project_waf_rule.admin", "rule_ids.#", "2"),
					resource.TestCheckResourceAttr("ankra_project_waf_rule.admin", "enabled", "false"),
					resource.TestCheckNoResourceAttr("ankra_project_waf_rule.admin", "description"),
				),
			},
			{ResourceName: "ankra_project_waf.shop", ImportState: true, ImportStateId: projectWAFFakeProject, ImportStateVerify: true},
			{
				ResourceName: "ankra_project_waf_rule.admin", ImportState: true, ImportStateVerify: true,
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					return projectWAFFakeProject + "/" + state.RootModule().Resources["ankra_project_waf_rule.admin"].Primary.ID, nil
				},
			},
			{
				PreConfig: func() {
					fake.own = nil
					fake.rules = nil
				},
				Config: projectWAFConfig(fake, "block", projectWAFSkipRule),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("ankra_project_waf.shop", plancheck.ResourceActionCreate),
					plancheck.ExpectResourceAction("ankra_project_waf_rule.admin", plancheck.ResourceActionCreate),
				}},
			},
		},
	})
}

func TestAccProjectWAFCreateAdoptsOrRefusesAStoredPolicy(t *testing.T) {
	fake := newProjectWAFFake(t)
	fake.own = &wafFakePolicy{Mode: "block", Sensitivity: "strict"}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      projectWAFPolicyConfig(fake, "off"),
				ExpectError: regexp.MustCompile(`terraform\s+import`),
			},
			{
				Config: projectWAFPolicyConfig(fake, "block"),
				Check: func(_ *terraform.State) error {
					if fake.policyWrites != 0 {
						return fmt.Errorf("adopting a matching policy must not write it, wrote %d times", fake.policyWrites)
					}
					return nil
				},
			},
		},
	})
}

// TestAccProjectWAFFlagOffKeepsState switches the feature off: that answers
// 404 for a policy that still exists, so nothing may leave state. A project
// that is gone does.
func TestAccProjectWAFFlagOffKeepsState(t *testing.T) {
	fake := newProjectWAFFake(t)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: projectWAFConfig(fake, "block", projectWAFBlockRule)},
			{
				PreConfig:   func() { fake.isDisabled = true },
				Config:      projectWAFConfig(fake, "block", projectWAFBlockRule),
				ExpectError: regexp.MustCompile(`edge_waf\s+flag`),
			},
			{
				PreConfig: func() { fake.isDisabled = false },
				Config:    projectWAFConfig(fake, "block", projectWAFBlockRule),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				PreConfig: func() { fake.isGone = true },
				Config:    projectWAFConfig(fake, "block", projectWAFBlockRule),
				PlanOnly:  true, ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAccProjectWAFRuleValidation(t *testing.T) {
	fake := newProjectWAFFake(t)
	steps := []resource.TestStep{}
	for ruleBody, refusal := range map[string]string{
		"  action = \"block\"\n":                               `ankra_project_waf`,
		"  action = \"skip_rules\"\n":                          `skip_rules needs rule_ids`,
		"  action = \"deny\"\n  path_prefix = \"/admin\"\n":    `(?s)action`,
		"  action = \"allow\"\n  sources = [\"192.0.2.7/24\"]": `(?s)192\.0\.2\.`,
	} {
		steps = append(steps, resource.TestStep{Config: projectWAFConfig(fake, "block", ruleBody+"\n"), ExpectError: regexp.MustCompile(refusal)})
	}
	resource.ParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
}

// TestAccProjectWAFDestroyWarns: without its own policy a project follows the
// zones above it, which can end inspection. A policy that is off protects
// nothing, so removing that one is quiet.
func TestAccProjectWAFDestroyWarns(t *testing.T) {
	for mode, want := range map[string]int{"block": 1, "monitor": 1, "off": 0} {
		t.Run(mode, func(subtest *testing.T) {
			fake := newProjectWAFFake(subtest)
			warnings := &addonFixWarnings{}
			resource.ParallelTest(subtest, resource.TestCase{
				ProtoV6ProviderFactories: warnings.factories(),
				Steps: []resource.TestStep{
					{Config: projectWAFPolicyConfig(fake, mode)},
					{PreConfig: warnings.reset, Config: projectWAFPolicyConfig(fake, mode), Destroy: true},
				},
			})
			if found := warnings.count("inspection stops where that zone is off"); (found > 0) != (want > 0) {
				subtest.Errorf("destroying a %s policy gave %d warnings, want warning %t", mode, found, want > 0)
			}
		})
	}
}
