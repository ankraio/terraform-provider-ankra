// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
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
	resource.Test(t, resource.TestCase{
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
	resource.Test(t, resource.TestCase{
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
	resource.Test(t, resource.TestCase{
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
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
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
				// The platform cannot change a hold: a new reason replaces it,
				// and the removal carries removal_reason.
				Config: configuration("Pinned until the v3 migration"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_addon_fix_hold.cert_manager", "reason", "Pinned until the v3 migration"),
					func(_ *terraform.State) error {
						if len(fake.removalReasons) != 1 || fake.removalReasons[0] != "The v2 migration is done" {
							return fmt.Errorf("the replacement sent removals %v", fake.removalReasons)
						}
						return nil
					},
				),
			},
		},
	})
}

// TestAccAddonFixHoldOverExistingHold: the platform answers a chart already
// held in that scope with the hold already there; the provider adopts it
// when the reason matches and refuses otherwise.
func TestAccAddonFixHoldOverExistingHold(t *testing.T) {
	fake := newAddonFixFake(t)
	reason := "Held by the platform team"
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
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      configuration("Mine now"),
				ExpectError: regexp.MustCompile(`(?s)Chart already held.*c0000000-0000-4000-8000-000000000001.*Nothing was changed`),
			},
			{
				Config: configuration("Held by the platform team"),
				Check:  resource.TestCheckResourceAttr("ankra_addon_fix_hold.redis", "id", "c0000000-0000-4000-8000-000000000001"),
			},
		},
	})
}

func TestAccAddonFixOverrideAndHoldPlanTimeValidation(t *testing.T) {
	fake := newAddonFixFake(t)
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
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config:      fake.providerBlock() + check.body,
				ExpectError: regexp.MustCompile(check.want),
			}},
		})
	}
	if served := fake.served(); len(served) != 0 {
		t.Errorf("plan-time refusals still sent %v", served)
	}
}
