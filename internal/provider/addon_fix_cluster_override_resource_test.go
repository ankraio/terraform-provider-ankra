// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestAccAddonFixClusterOverrideLifecycle(t *testing.T) {
	fake := newAddonFixFake(t)
	configuration := func(level, reason, removalReason string) string {
		reasonLine := ""
		if reason != "" {
			reasonLine = fmt.Sprintf("reason = %q", reason)
		}
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_cluster_override" "payments" {
  cluster_id     = %q
  level          = %q
  removal_reason = %q
  %s
}
`, addonFixFakeClusterID, level, removalReason, reasonLine)
	}
	address := "ankra_addon_fix_cluster_override.payments"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if fake.clusters[addonFixFakeClusterID].override != nil {
				return fmt.Errorf("destroy left the cluster's own level %q", *fake.clusters[addonFixFakeClusterID].override)
			}
			if last := fake.removalReasons[len(fake.removalReasons)-1]; last != "Payments follows the organisation again" {
				return fmt.Errorf("destroy sent removal reason %q", last)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: configuration("you_run_it", "", "Back to the organisation's level"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", addonFixFakeClusterID),
					resource.TestCheckResourceAttr(address, "effective_level", "you_run_it"),
					resource.TestCheckResourceAttr(address, "rule", "cluster_override"),
					resource.TestCheckResourceAttr(address, "class", "production"),
					resource.TestCheckResourceAttr(address, "class_level", "together"),
					resource.TestCheckResourceAttr(address, "is_override_clamped", "false"),
					resource.TestCheckResourceAttr(address, "updated_by", "ops@example.com"),
					func(_ *terraform.State) error {
						if len(fake.overrideBodies) != 1 || string(fake.overrideBodies[0]["level"]) != `"you_run_it"` {
							return fmt.Errorf("want one PUT of you_run_it, got %v", fake.overrideBodies)
						}
						if _, hasReason := fake.overrideBodies[0]["reason"]; hasReason {
							return fmt.Errorf("a PUT without a configured reason sent one: %v", fake.overrideBodies[0])
						}
						return nil
					},
				),
			},
			{
				Config:      configuration("ankra_runs_it", "", "Back to the organisation's level"),
				ExpectError: regexp.MustCompile(`Reason required to let Ankra run add-on fixes`),
			},
			{
				// Asking for more than the column gives is stored and clamped.
				Config: configuration("ankra_runs_it", "Payments may follow the fleet", "Back to the organisation's level"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "level", "ankra_runs_it"),
					resource.TestCheckResourceAttr(address, "effective_level", "together"),
					resource.TestCheckResourceAttr(address, "is_override_clamped", "true"),
					func(_ *terraform.State) error {
						var reason string
						_ = json.Unmarshal(fake.overrideBodies[len(fake.overrideBodies)-1]["reason"], &reason)
						if len(fake.overrideBodies) != 2 || reason != "Payments may follow the fleet" {
							return fmt.Errorf("want a second PUT with the reason, got %v", fake.overrideBodies)
						}
						return nil
					},
				),
			},
			{
				// A new removal_reason only changes what a removal sends.
				Config: configuration("ankra_runs_it", "Payments may follow the fleet", "Payments follows the organisation again"),
				Check: func(_ *terraform.State) error {
					if len(fake.overrideBodies) != 2 || len(fake.removalReasons) != 0 {
						return fmt.Errorf("a removal_reason change wrote: %v, removals %v", fake.overrideBodies, fake.removalReasons)
					}
					return nil
				},
			},
			{
				ResourceName:            address,
				ImportState:             true,
				ImportStateId:           addonFixFakeClusterID,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"reason", "removal_reason"},
			},
			{
				// Removed outside Terraform: planned to be set again.
				PreConfig: func() { fake.clusters[addonFixFakeClusterID].override = nil },
				Config:    configuration("ankra_runs_it", "Payments may follow the fleet", "Payments follows the organisation again"),
				Check: func(_ *terraform.State) error {
					if override := fake.clusters[addonFixFakeClusterID].override; override == nil || *override != "ankra_runs_it" {
						return fmt.Errorf("the removed level was not set again: %v", override)
					}
					return nil
				},
			},
			{
				// A level changed outside Terraform is drift.
				PreConfig: func() {
					strict := "you_run_it"
					fake.clusters[addonFixFakeClusterID].override = &strict
				},
				Config: configuration("ankra_runs_it", "Payments may follow the fleet", "Payments follows the organisation again"),
				Check:  resource.TestCheckResourceAttr(address, "level", "ankra_runs_it"),
			},
		},
	})
}

// TestAccAddonFixClusterOverrideCreateOverExisting: an own level set
// elsewhere is adopted when it is the configured one and never replaced by
// a create otherwise.
func TestAccAddonFixClusterOverrideCreateOverExisting(t *testing.T) {
	fake := newAddonFixFake(t)
	strict := "you_run_it"
	fake.clusters[addonFixFakeClusterID].override = &strict
	configuration := func(level string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_cluster_override" "payments" {
  cluster_id     = %q
  level          = %q
  removal_reason = "Done with the freeze"
}
`, addonFixFakeClusterID, level)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      configuration("together"),
				ExpectError: regexp.MustCompile(`(?s)Stored settings differ.*level: "you_run_it" -> "together"`),
			},
			{
				Config: configuration("you_run_it"),
				Check: func(_ *terraform.State) error {
					if len(fake.overrideBodies) != 0 {
						return fmt.Errorf("adopting a matching level wrote %v", fake.overrideBodies)
					}
					return nil
				},
			},
		},
	})
}

// TestAccAddonFixClusterOverrideOutOfScope: a cluster the provider cannot
// see is an error that says what to do, never a silent drop from state.
func TestAccAddonFixClusterOverrideOutOfScope(t *testing.T) {
	fake := newAddonFixFake(t)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + `
resource "ankra_addon_fix_cluster_override" "gone" {
  cluster_id     = "99999999-9999-4999-8999-999999999999"
  level          = "you_run_it"
  removal_reason = "Not needed"
}
`,
			ExpectError: regexp.MustCompile(`(?s)not\s+visible\s+in\s+the\s+provider's\s+organisation\s+and\s+project\s+scope.*project_id`),
		}},
	})
}

func TestAccAddonFixHoldLifecycle(t *testing.T) {
	fake := newAddonFixFake(t)
	warnings := &addonFixWarnings{}
	holdWrites := func() int {
		return fake.requestCount("POST /api/v1/org/security/addon-autofix-policy/holds") +
			fake.requestCount("DELETE /api/v1/org/security/addon-autofix-policy/holds/")
	}
	writesBeforeReason := 0
	configuration := func(reason string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_hold" "cert_manager" {
  chart_name     = "cert-manager"
  reason         = %q
  removal_reason = "The v2 migration is done"
}

resource "ankra_addon_fix_hold" "staging_redis" {
  chart_name     = "redis"
  cluster_id     = %q
  removal_reason = "Redis is upgraded with the rest again"
}
`, reason, addonFixFakeOtherClusterID)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: warnings.factories(),
		CheckDestroy: func(_ *terraform.State) error {
			if len(fake.holds) != 0 {
				return fmt.Errorf("destroy left holds %v", fake.holds)
			}
			for _, want := range []string{"The v2 migration is done", "Redis is upgraded with the rest again"} {
				if !slices.Contains(fake.removalReasons, want) {
					return fmt.Errorf("no removal sent %q: %v", want, fake.removalReasons)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: configuration("Pinned until the v2 migration"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("ankra_addon_fix_hold.cert_manager", "id"),
					resource.TestCheckNoResourceAttr("ankra_addon_fix_hold.cert_manager", "cluster_id"),
					resource.TestCheckResourceAttr("ankra_addon_fix_hold.cert_manager", "created_by", "ops@example.com"),
					resource.TestCheckResourceAttr("ankra_addon_fix_hold.staging_redis", "cluster_id", addonFixFakeOtherClusterID),
					resource.TestCheckNoResourceAttr("ankra_addon_fix_hold.staging_redis", "reason"),
					func(_ *terraform.State) error {
						if len(fake.holds) != 2 {
							return fmt.Errorf("want two holds, got %v", fake.holds)
						}
						return nil
					},
				),
			},
			{
				ResourceName:            "ankra_addon_fix_hold.staging_redis",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"removal_reason"},
			},
			{
				// Removed outside Terraform: planned to be held again.
				PreConfig: func() {
					fake.holds = slices.DeleteFunc(fake.holds, func(hold addonFixFakeHold) bool { return hold.ChartName == "cert-manager" })
				},
				Config: configuration("Pinned until the v2 migration"),
				Check: func(_ *terraform.State) error {
					if !slices.ContainsFunc(fake.holds, func(hold addonFixFakeHold) bool { return hold.ChartName == "cert-manager" }) {
						return fmt.Errorf("the removed hold was not created again: %v", fake.holds)
					}
					return nil
				},
			},
			{
				// The platform cannot change a hold's reason: a new one changes
				// state only, in place, with a warning; nothing is removed or
				// created, and the platform keeps the reason given at creation.
				PreConfig: func() {
					warnings.reset()
					writesBeforeReason = holdWrites()
				},
				Config: configuration("Pinned until the v3 migration"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_addon_fix_hold.cert_manager", "reason", "Pinned until the v3 migration"),
					func(_ *terraform.State) error {
						if writes := holdWrites(); writes != writesBeforeReason || len(fake.removalReasons) != 0 {
							return fmt.Errorf("a new reason sent %d hold writes (POST or DELETE) and removals %v",
								writes-writesBeforeReason, fake.removalReasons)
						}
						index := slices.IndexFunc(fake.holds, func(hold addonFixFakeHold) bool { return hold.ChartName == "cert-manager" })
						if index < 0 || fake.holds[index].Reason == nil || *fake.holds[index].Reason != "Pinned until the v2 migration" {
							return fmt.Errorf("the platform's hold changed: %+v", fake.holds)
						}
						return warnings.expect("The platform keeps the reason given when the hold was created; to record a new one, " +
							"remove the hold and add it again.")
					},
				),
			},
			{
				// Read keeps the reason in state: no change is planned again.
				PreConfig: func() { writesBeforeReason = holdWrites() },
				Config:    configuration("Pinned until the v3 migration"),
				Check: func(_ *terraform.State) error {
					if writes := holdWrites(); writes != writesBeforeReason {
						return fmt.Errorf("an unchanged configuration sent %d hold writes", writes-writesBeforeReason)
					}
					return nil
				},
			},
		},
	})
}

// TestAccAddonFixHoldOverExistingHold: the platform answers a chart already
// held in that scope with the hold already there. The provider adopts it
// when its reason is the configured one, and never takes over a hold made
// elsewhere for another reason, which a later destroy would remove.
func TestAccAddonFixHoldOverExistingHold(t *testing.T) {
	fake := newAddonFixFake(t)
	reason := "Breaks payments, do not upgrade"
	fake.holds = []addonFixFakeHold{{
		ID: "c0000000-0000-4000-8000-000000000001", ChartName: "redis", Reason: &reason, CreatedAt: "2026-12-18T08:00:00Z",
	}}
	configuration := func(reason string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_hold" "redis" {
  chart_name     = "redis"
  reason         = %q
  removal_reason = "No longer needed"
}
`, reason)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      configuration("Mine now"),
				ExpectError: regexp.MustCompile(`(?s)Chart already held.*c0000000-0000-4000-8000-000000000001.*terraform\s+import.*Nothing\s+was\s+changed`),
			},
			{
				PreConfig: func() {
					if len(fake.holds) != 1 || *fake.holds[0].Reason != reason || len(fake.removalReasons) != 0 {
						t.Errorf("the refused create changed the platform's holds: %+v", fake.holds)
					}
				},
				Config: configuration("Breaks payments, do not upgrade"),
				Check:  resource.TestCheckResourceAttr("ankra_addon_fix_hold.redis", "id", "c0000000-0000-4000-8000-000000000001"),
			},
		},
	})
}

// TestAccAddonFixHoldImportTakesThePlatformsReason: an import takes the
// reason the platform keeps; a configuration that differs then plans an
// in-place change of state, with the warning, not a replacement.
func TestAccAddonFixHoldImportTakesThePlatformsReason(t *testing.T) {
	fake := newAddonFixFake(t)
	warnings := &addonFixWarnings{}
	reason := "Held by the platform team"
	fake.holds = []addonFixFakeHold{{
		ID: "c0000000-0000-4000-8000-000000000002", ChartName: "redis", Reason: &reason, CreatedAt: "2026-12-18T08:00:00Z",
	}}
	configuration := fake.providerBlock() + `
resource "ankra_addon_fix_hold" "redis" {
  chart_name     = "redis"
  reason         = "Ours since the import"
  removal_reason = "No longer needed"
}
`
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: warnings.factories(),
		Steps: []resource.TestStep{
			{
				Config:             configuration,
				ResourceName:       "ankra_addon_fix_hold.redis",
				ImportState:        true,
				ImportStateId:      "c0000000-0000-4000-8000-000000000002",
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 || states[0].Attributes["reason"] != reason {
						return fmt.Errorf("the import did not take the platform's reason: %v", states)
					}
					return nil
				},
			},
			{
				PreConfig: warnings.reset,
				Config:    configuration,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_addon_fix_hold.redis", "id", "c0000000-0000-4000-8000-000000000002"),
					resource.TestCheckResourceAttr("ankra_addon_fix_hold.redis", "reason", "Ours since the import"),
					func(_ *terraform.State) error {
						if posts := fake.requestCount("POST "); posts != 0 || len(fake.removalReasons) != 0 {
							return fmt.Errorf("a reason after an import replaced the hold: %d POST, removals %v", posts, fake.removalReasons)
						}
						return warnings.expect("The platform keeps the reason given when the hold was created")
					},
				),
			},
		},
	})
}

// TestAccAddonFixHoldKeepsTheClusterIDsSpelling: the platform answers a
// cluster id in lower case; a configured id in upper case is the same
// cluster and plans nothing after the apply.
func TestAccAddonFixHoldKeepsTheClusterIDsSpelling(t *testing.T) {
	fake := newAddonFixFake(t)
	upper := strings.ToUpper(addonFixFakeOtherClusterID)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_hold" "redis" {
  chart_name     = "redis"
  cluster_id     = %q
  removal_reason = "No longer needed"
}
`, upper),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("ankra_addon_fix_hold.redis", "cluster_id", upper),
				func(_ *terraform.State) error {
					if len(fake.holds) != 1 || *fake.holds[0].ClusterID != addonFixFakeOtherClusterID {
						return fmt.Errorf("the fake did not store the id in lower case: %+v", fake.holds)
					}
					return nil
				},
			),
		}},
	})
}

// TestAccAddonFixDestroyWarnsWhenAnkraWouldRunIt: a plan that destroys a
// stricter own level, or a hold, while Ankra would then upgrade the cluster
// or chart on its own warns; the plan itself shows only a destroy.
func TestAccAddonFixDestroyWarnsWhenAnkraWouldRunIt(t *testing.T) {
	fake := newAddonFixFake(t)
	fake.storeOutsideTerraform(func(policy *addonFixFakePolicy) {
		policy.ProductionLevel = "ankra_runs_it"
		policy.NonProductionLevel = "ankra_runs_it"
	})
	warnings := &addonFixWarnings{}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: warnings.factories(),
		CheckDestroy: func(_ *terraform.State) error {
			return warnings.expect(
				"Removing this own level leaves the cluster at ankra_runs_it",
				"Removing this hold leaves cert-manager to Ankra",
				"every cluster of a column at ankra_runs_it",
				"Removing this hold leaves redis to Ankra",
				"cluster "+addonFixFakeOtherClusterID,
			)
		},
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_cluster_override" "payments" {
  cluster_id     = %q
  level          = "together"
  removal_reason = "Payments follows the organisation again"
}

resource "ankra_addon_fix_hold" "cert_manager" {
  chart_name     = "cert-manager"
  removal_reason = "The issuer migration is done"
}

resource "ankra_addon_fix_hold" "staging_redis" {
  chart_name     = "redis"
  cluster_id     = %q
  removal_reason = "Redis is upgraded with the rest again"
}
`, addonFixFakeClusterID, addonFixFakeOtherClusterID),
			Check: func(_ *terraform.State) error {
				if found := warnings.count("Removing this"); found != 0 {
					return fmt.Errorf("creating warned about a removal %d times", found)
				}
				return nil
			},
		}},
	})
}

// TestAccAddonFixClusterOverrideAdoptsStoredAnkraRunsIt: declaring the
// ankra_runs_it a cluster's own level already is raises nothing, so it
// needs no reason and writes nothing.
func TestAccAddonFixClusterOverrideAdoptsStoredAnkraRunsIt(t *testing.T) {
	fake := newAddonFixFake(t)
	level := "ankra_runs_it"
	fake.clusters[addonFixFakeClusterID].override = &level
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_cluster_override" "payments" {
  cluster_id     = %q
  level          = "ankra_runs_it"
  removal_reason = "Payments follows the organisation again"
}
`, addonFixFakeClusterID),
			Check: func(_ *terraform.State) error {
				if len(fake.overrideBodies) != 0 {
					return fmt.Errorf("adopting a stored ankra_runs_it wrote %v", fake.overrideBodies)
				}
				return nil
			},
		}},
	})
}

func TestAccAddonFixOverrideAndHoldPlanTimeValidation(t *testing.T) {
	fake := newAddonFixFake(t)
	steps := []resource.TestStep{}
	for _, check := range []struct {
		body string
		want string
	}{
		{`resource "ankra_addon_fix_cluster_override" "x" {
  cluster_id     = "not-a-uuid"
  level          = "you_run_it"
  removal_reason = "x"
}`, "Invalid identifier"},
		{`resource "ankra_addon_fix_cluster_override" "x" {
  cluster_id     = "` + addonFixFakeClusterID + `"
  level          = "never"
  removal_reason = "x"
}`, "Invalid value"},
		{`resource "ankra_addon_fix_cluster_override" "x" {
  cluster_id     = "` + addonFixFakeClusterID + `"
  level          = "you_run_it"
}`, `The argument "removal_reason" is required`},
		{`resource "ankra_addon_fix_cluster_override" "x" {
  cluster_id     = "` + addonFixFakeClusterID + `"
  level          = "you_run_it"
  removal_reason = "two\nlines"
}`, "Reason is not one line"},
		{`resource "ankra_addon_fix_hold" "x" {
  chart_name     = "Cert-Manager"
  removal_reason = "x"
}`, "Invalid chart name"},
		{`resource "ankra_addon_fix_hold" "x" {
  chart_name     = "cert-manager"
  reason         = " padded "
  removal_reason = "x"
}`, "Reason has surrounding whitespace"},
		{`resource "ankra_addon_fix_hold" "x" {
  chart_name     = "cert-manager"
  removal_reason = ""
}`, "Blank reason"},
	} {
		steps = append(steps, resource.TestStep{
			Config:      fake.providerBlock() + check.body,
			ExpectError: regexp.MustCompile(check.want),
		})
	}
	resource.ParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
	if served := fake.served(); len(served) != 0 {
		t.Errorf("plan-time refusals still sent %v", served)
	}
}

// TestAccAddonFixReplaceWarnsWhenAnkraWouldRunIt: a replacement removes the
// old hold or own level as a destroy does, so its plan warns the same way:
// a hold moved from cert-manager to ingress-nginx while a column is
// ankra_runs_it, and an own level moved from cluster A to cluster B, which
// leaves A at its ankra_runs_it column.
func TestAccAddonFixReplaceWarnsWhenAnkraWouldRunIt(t *testing.T) {
	fake := newAddonFixFake(t)
	fake.storeOutsideTerraform(func(policy *addonFixFakePolicy) { policy.ProductionLevel = "ankra_runs_it" })
	warnings := &addonFixWarnings{}
	configuration := func(chart, clusterID string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_hold" "pinned" {
  chart_name     = %q
  removal_reason = "Moved to another chart"
}

resource "ankra_addon_fix_cluster_override" "careful" {
  cluster_id     = %q
  level          = "together"
  removal_reason = "Moved to another cluster"
}
`, chart, clusterID)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: warnings.factories(),
		Steps: []resource.TestStep{
			{Config: configuration("cert-manager", addonFixFakeClusterID)},
			{
				PreConfig: warnings.reset,
				Config:    configuration("ingress-nginx", addonFixFakeOtherClusterID),
				Check: func(_ *terraform.State) error {
					if !slices.Contains(fake.removalReasons, "Moved to another chart") || !slices.Contains(fake.removalReasons, "Moved to another cluster") {
						return fmt.Errorf("the replacements did not remove the old hold and own level: %v", fake.removalReasons)
					}
					return warnings.expect(
						"Removing this hold leaves cert-manager to Ankra",
						"Removing this own level leaves the cluster at ankra_runs_it",
						"of cluster "+addonFixFakeClusterID,
					)
				},
			},
		},
	})
}

// TestAccAddonFixHoldDestroyWarnsWhenItCannotCheck: when the plan cannot
// read whether a removal leaves the chart to Ankra, it says so rather than
// staying silent.
func TestAccAddonFixHoldDestroyWarnsWhenItCannotCheck(t *testing.T) {
	fake := newAddonFixFake(t)
	warnings := &addonFixWarnings{}
	configuration := fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_hold" "cert_manager" {
  chart_name     = "cert-manager"
  removal_reason = "The issuer migration is done"
}

resource "ankra_addon_fix_hold" "staging_redis" {
  chart_name     = "redis"
  cluster_id     = %q
  removal_reason = "Redis is upgraded with the rest again"
}
`, addonFixFakeOtherClusterID)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: warnings.factories(),
		CheckDestroy: func(_ *terraform.State) error {
			if len(fake.holds) != 0 {
				return fmt.Errorf("destroy left holds %v", fake.holds)
			}
			return warnings.expect(
				"Could not check whether removing this hold leaves cert-manager to Ankra",
				"Could not check whether removing this hold leaves redis to Ankra",
				"The platform answered an error: Internal server error.",
			)
		},
		Steps: []resource.TestStep{
			{Config: configuration},
			{PreConfig: func() { fake.failSettingReads = true }, Config: configuration},
		},
	})
}

// TestAccAddonFixDestroyWarnsNothingWithoutAnkraRunsIt: with no column at
// ankra_runs_it, removing an own level or a hold leaves nothing to Ankra, so
// the plan warns nothing.
func TestAccAddonFixDestroyWarnsNothingWithoutAnkraRunsIt(t *testing.T) {
	fake := newAddonFixFake(t)
	warnings := &addonFixWarnings{}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: warnings.factories(),
		CheckDestroy: func(_ *terraform.State) error {
			if len(fake.holds) != 0 || fake.clusters[addonFixFakeClusterID].override != nil {
				return fmt.Errorf("destroy left holds %v or an own level", fake.holds)
			}
			for _, text := range []string{"Removing this", "Could not check", "own level"} {
				if found := warnings.count(text); found != 0 {
					return fmt.Errorf("a destroy with no column at ankra_runs_it warned %q %d times: %q", text, found, warnings.seen)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_cluster_override" "payments" {
  cluster_id     = %q
  level          = "you_run_it"
  removal_reason = "Payments follows the organisation again"
}

resource "ankra_addon_fix_hold" "cert_manager" {
  chart_name     = "cert-manager"
  removal_reason = "The issuer migration is done"
}

resource "ankra_addon_fix_hold" "staging_redis" {
  chart_name     = "redis"
  cluster_id     = %q
  removal_reason = "Redis is upgraded with the rest again"
}
`, addonFixFakeClusterID, addonFixFakeOtherClusterID),
		}},
	})
}
