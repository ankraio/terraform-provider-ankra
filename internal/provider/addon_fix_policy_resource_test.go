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
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// expectPatch checks that the last PATCH the fake received named exactly
// keys.
func (fake *addonFixFake) expectPatch(count int, keys ...string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		if len(fake.patchBodies) != count {
			return fmt.Errorf("want %d PATCH requests, got %d: %v", count, len(fake.patchBodies), fake.patchBodies)
		}
		if count == 0 {
			return nil
		}
		got := patchKeys(fake.patchBodies[count-1])
		want := append([]string(nil), keys...)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			return fmt.Errorf("PATCH %d named %v; want %v", count, got, want)
		}
		return nil
	}
}

// TestAccAddonFixPolicyWritesOnlyConfiguredFields holds the rule that a
// write names only the fields the configuration sets: a change made
// elsewhere to any other field is read back and never overwritten, a
// configured field changed elsewhere is written back, and destroy writes the
// defaults back to the whole setting.
func TestAccAddonFixPolicyWritesOnlyConfiguredFields(t *testing.T) {
	fake := newAddonFixFake(t)
	first := fake.providerBlock() + `
resource "ankra_addon_fix_policy" "fixes" {
  production_level           = "you_run_it"
  production_rehearsal_hours = 48
}
`
	second := fake.providerBlock() + `
resource "ankra_addon_fix_policy" "fixes" {
  production_level           = "you_run_it"
  production_rehearsal_hours = 72
}
`
	address := "ankra_addon_fix_policy.fixes"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if !fake.samePolicy(fake.policy, addonFixFakeDefaults()) {
				return fmt.Errorf("destroy left %+v; want the defaults", fake.policy)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: first,
				Check: resource.ComposeAggregateTestCheckFunc(
					fake.expectPatch(1, "production_level", "production_rehearsal_hours"),
					resource.TestCheckResourceAttr(address, "id", "addon_fix_policy"),
					resource.TestCheckResourceAttr(address, "production_level", "you_run_it"),
					resource.TestCheckResourceAttr(address, "non_production_level", "together"),
					resource.TestCheckResourceAttr(address, "production_rehearsal_hours", "48"),
					resource.TestCheckResourceAttr(address, "max_upgrades_per_cluster_per_day", "2"),
					resource.TestCheckResourceAttr(address, "severity_floor", "high"),
					resource.TestCheckResourceAttr(address, "maintenance_window.any_time", "true"),
					resource.TestCheckNoResourceAttr(address, "maintenance_window.start_hour_utc"),
					resource.TestCheckResourceAttr(address, "is_default", "false"),
					resource.TestCheckResourceAttrSet(address, "updated_at"),
				),
			},
			{
				// Fields the configuration does not set, changed in the
				// portal: read back, no plan, nothing written.
				PreConfig: func() {
					fake.storeOutsideTerraform(func(policy *addonFixFakePolicy) {
						policy.MaxUpgradesPerClusterPerDay = 5
						policy.NonProductionLevel = "you_run_it"
						policy.MaintenanceWindow = &addonFixFakeWindow{Days: []string{"mon", "wed"}, StartHourUTC: 2, DurationHours: 4}
					})
				},
				Config: first,
				Check: resource.ComposeAggregateTestCheckFunc(
					fake.expectPatch(1, "production_level", "production_rehearsal_hours"),
					resource.TestCheckResourceAttr(address, "max_upgrades_per_cluster_per_day", "5"),
					resource.TestCheckResourceAttr(address, "non_production_level", "you_run_it"),
					resource.TestCheckResourceAttr(address, "maintenance_window.any_time", "false"),
					resource.TestCheckTypeSetElemAttr(address, "maintenance_window.days.*", "wed"),
					resource.TestCheckResourceAttr(address, "maintenance_window.duration_hours", "4"),
				),
			},
			{
				// A change to one configured field writes that field only.
				Config: second,
				Check: resource.ComposeAggregateTestCheckFunc(
					fake.expectPatch(2, "production_rehearsal_hours"),
					func(_ *terraform.State) error {
						if fake.policy.MaxUpgradesPerClusterPerDay != 5 || fake.policy.NonProductionLevel != "you_run_it" ||
							fake.policy.MaintenanceWindow == nil {
							return fmt.Errorf("the update overwrote a field it does not manage: %+v", fake.policy)
						}
						return nil
					},
				),
			},
			{
				// A configured field changed in the portal is drift and is
				// written back, alone.
				PreConfig: func() {
					fake.storeOutsideTerraform(func(policy *addonFixFakePolicy) { policy.ProductionLevel = "together" })
				},
				Config: second,
				Check: resource.ComposeAggregateTestCheckFunc(
					fake.expectPatch(3, "production_level"),
					func(_ *terraform.State) error {
						if fake.policy.ProductionLevel != "you_run_it" {
							return fmt.Errorf("drift was not corrected: production_level %q", fake.policy.ProductionLevel)
						}
						return nil
					},
				),
			},
			{
				ResourceName:            address,
				ImportState:             true,
				ImportStateId:           "anything",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"reason"},
			},
		},
	})
}

// TestAccAddonFixPolicyRaiseNeedsReason: raising a column to ankra_runs_it
// is refused at plan time without a reason, the reason goes with the write,
// keeping ankra_runs_it needs none, and a change of the reason alone writes
// nothing.
func TestAccAddonFixPolicyRaiseNeedsReason(t *testing.T) {
	fake := newAddonFixFake(t)
	configuration := func(reason string, upgrades int) string {
		reasonLine := ""
		if reason != "" {
			reasonLine = fmt.Sprintf("reason = %q", reason)
		}
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_policy" "fixes" {
  non_production_level             = "ankra_runs_it"
  max_upgrades_per_cluster_per_day = %d
  %s
}
`, upgrades, reasonLine)
	}
	address := "ankra_addon_fix_policy.fixes"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if fake.policy.NonProductionLevel != "together" {
				return fmt.Errorf("destroy left non_production_level %q", fake.policy.NonProductionLevel)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config:      configuration("", 2),
				ExpectError: regexp.MustCompile(`(?s)Reason required to let Ankra run add-on fixes.*non_production_level`),
			},
			{
				PreConfig: func() {
					if len(fake.patchBodies) != 0 {
						t.Errorf("the refused plan still wrote: %v", fake.patchBodies)
					}
				},
				Config: configuration("Staging rehearsed every fix for a month", 2),
				Check: resource.ComposeAggregateTestCheckFunc(
					fake.expectPatch(1, "non_production_level", "reason"),
					resource.TestCheckResourceAttr(address, "non_production_level", "ankra_runs_it"),
					func(_ *terraform.State) error {
						var reason string
						_ = json.Unmarshal(fake.patchBodies[0]["reason"], &reason)
						if reason != "Staging rehearsed every fix for a month" {
							return fmt.Errorf("the write carried reason %q", reason)
						}
						return nil
					},
				),
			},
			{
				// Already ankra_runs_it: a later change needs no reason.
				Config: configuration("", 1),
				Check:  fake.expectPatch(2, "max_upgrades_per_cluster_per_day"),
			},
			{
				// The reason alone changes nothing the platform stores.
				Config: configuration("Recorded for the audit", 1),
				Check:  fake.expectPatch(2, "max_upgrades_per_cluster_per_day"),
			},
		},
	})
}

// TestAccAddonFixPolicyRefusalsReadClearly: the platform's 403 for a caller
// who is not an owner or admin reads as a sentence with what to do, not as
// a response body.
func TestAccAddonFixPolicyRefusalsReadClearly(t *testing.T) {
	fake := newAddonFixFake(t)
	fake.isAdmin = false
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + `
resource "ankra_addon_fix_policy" "fixes" {
  production_level = "ankra_runs_it"
  reason           = "Every production fix rehearsed on staging first"
}
`,
			ExpectError: regexp.MustCompile(`(?s)The platform refused the change:\s+Only\s+an\s+organisation\s+owner\s+or\s+admin.*organisation\.manage.*answered\s+403`),
		}},
	})
	if fake.isStored {
		t.Errorf("a refused raise was stored: %+v", fake.policy)
	}
}

// TestAccAddonFixPolicyCreateOverStoredSetting: a create never takes over a
// setting stored elsewhere whose configured fields differ, and adopts one
// whose configured fields match, writing nothing; fields the configuration
// does not set are not compared.
func TestAccAddonFixPolicyCreateOverStoredSetting(t *testing.T) {
	fake := newAddonFixFake(t)
	fake.storeOutsideTerraform(func(policy *addonFixFakePolicy) {
		policy.ProductionLevel = "you_run_it"
		policy.MaxUpgradesPerClusterPerDay = 7
	})
	configuration := func(level string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_policy" "fixes" {
  production_level = %q
}
`, level)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      configuration("together"),
				ExpectError: regexp.MustCompile(`(?s)Stored settings differ from the configuration.*production_level: "you_run_it" -> "together".*terraform import`),
			},
			{
				Config: configuration("you_run_it"),
				Check: resource.ComposeAggregateTestCheckFunc(
					fake.expectPatch(0),
					resource.TestCheckResourceAttr("ankra_addon_fix_policy.fixes", "max_upgrades_per_cluster_per_day", "7"),
				),
			},
		},
	})
}

// TestAccAddonFixPolicyMaintenanceWindow: a window is written with its days
// in the platform's order, and any_time = true clears it with null.
func TestAccAddonFixPolicyMaintenanceWindow(t *testing.T) {
	fake := newAddonFixFake(t)
	address := "ankra_addon_fix_policy.fixes"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fake.providerBlock() + `
resource "ankra_addon_fix_policy" "fixes" {
  maintenance_window = {
    days           = ["thu", "mon"]
    start_hour_utc = 22
    duration_hours = 6
  }
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					fake.expectPatch(1, "maintenance_window"),
					resource.TestCheckResourceAttr(address, "maintenance_window.any_time", "false"),
					resource.TestCheckResourceAttr(address, "maintenance_window.start_hour_utc", "22"),
					func(_ *terraform.State) error {
						if string(fake.patchBodies[0]["maintenance_window"]) != `{"days":["mon","thu"],"start_hour_utc":22,"duration_hours":6}` {
							return fmt.Errorf("the window was sent as %s", fake.patchBodies[0]["maintenance_window"])
						}
						return nil
					},
				),
			},
			{
				Config: fake.providerBlock() + `
resource "ankra_addon_fix_policy" "fixes" {
  maintenance_window = { any_time = true }
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					fake.expectPatch(2, "maintenance_window"),
					resource.TestCheckResourceAttr(address, "maintenance_window.any_time", "true"),
					func(_ *terraform.State) error {
						if string(fake.patchBodies[1]["maintenance_window"]) != "null" || fake.policy.MaintenanceWindow != nil {
							return fmt.Errorf("any_time sent %s and left %+v", fake.patchBodies[1]["maintenance_window"], fake.policy.MaintenanceWindow)
						}
						return nil
					},
				),
			},
		},
	})
}

// TestAccAddonFixPolicyNeedsNoProject: the setting belongs to the
// organisation, so an organisation with several projects and a provider
// without project_id can manage it.
func TestAccAddonFixPolicyNeedsNoProject(t *testing.T) {
	fake := newAddonFixFake(t)
	listings := 0
	registerProjects(fake.routeFake, map[string]string{
		"platform": "11111111-1111-4111-8111-111111111111",
		"shop":     "22222222-2222-4222-8222-222222222222",
	}, &listings)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + `
resource "ankra_addon_fix_policy" "fixes" {
  severity_floor = "high"
  production_level = "you_run_it"
}
`,
			Check: resource.TestCheckResourceAttr("ankra_addon_fix_policy.fixes", "production_level", "you_run_it"),
		}},
	})
}

func TestAccAddonFixPolicyPlanTimeValidation(t *testing.T) {
	fake := newAddonFixFake(t)
	steps := []resource.TestStep{}
	for _, check := range []struct {
		body string
		want string
	}{
		{`production_level = "ankra"`, "Invalid value"},
		{`severity_floor = "low"`, "Invalid value"},
		{`production_rehearsal_hours = 23`, "Value out of range"},
		{`production_rehearsal_hours = 721`, "Value out of range"},
		{`max_upgrades_per_cluster_per_day = 0`, "Value out of range"},
		{`max_upgrades_per_cluster_per_day = 11`, "Value out of range"},
		{"reason = \"first line\\nsecond line\"\nproduction_level = \"together\"", "Reason is not one line"},
		{"reason = \"one\\u2028two\"\nproduction_level = \"together\"", "Reason is not one line"},
		{fmt.Sprintf("reason = %q\nproduction_level = \"together\"", strings.Repeat("x", 501)), "Reason too long"},
		{`reason = "   "`, "Blank reason"},
		{`maintenance_window = { days = ["Monday"], start_hour_utc = 2, duration_hours = 4 }`, "Invalid window day"},
		{`maintenance_window = { days = ["mon"], start_hour_utc = 24, duration_hours = 4 }`, "Value out of range"},
		{`maintenance_window = { days = ["mon"], start_hour_utc = 2, duration_hours = 13 }`, "Value out of range"},
		{`maintenance_window = { any_time = true, days = ["mon"] }`, "Window and any time both set"},
		{`maintenance_window = { days = ["mon"], start_hour_utc = 2 }`, "Incomplete maintenance window"},
		{`maintenance_window = { any_time = false }`, "Incomplete maintenance window"},
	} {
		steps = append(steps, resource.TestStep{
			Config:      fake.providerBlock() + "resource \"ankra_addon_fix_policy\" \"fixes\" {\n" + check.body + "\n}\n",
			ExpectError: regexp.MustCompile(check.want),
		})
	}
	resource.ParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
	if served := fake.served(); len(served) != 0 {
		t.Errorf("plan-time refusals still sent %v", served)
	}
}

// TestAccAddonFixPolicyDataSource reads the setting in force, and with a
// cluster the level it gets and the holds that cover it.
func TestAccAddonFixPolicyDataSource(t *testing.T) {
	fake := newAddonFixFake(t)
	fake.storeOutsideTerraform(func(policy *addonFixFakePolicy) {
		policy.NonProductionLevel = "ankra_runs_it"
		policy.MaintenanceWindow = &addonFixFakeWindow{Days: []string{"tue"}, StartHourUTC: 3, DurationHours: 2}
	})
	strict := "you_run_it"
	fake.clusters[addonFixFakeOtherClusterID].override = &strict
	clusterID, reason := addonFixFakeOtherClusterID, "pinned for the v2 migration"
	fake.holds = []addonFixFakeHold{
		{ID: "b0000000-0000-4000-8000-000000000001", ChartName: "cert-manager", Reason: &reason, CreatedAt: "2026-12-19T09:00:00Z"},
		{ID: "b0000000-0000-4000-8000-000000000002", ChartName: "redis", ClusterID: &clusterID, CreatedAt: "2026-12-19T09:30:00Z"},
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + fmt.Sprintf(`
data "ankra_addon_fix_policy" "organisation" {}

data "ankra_addon_fix_policy" "staging" {
  cluster_id = %q
}
`, addonFixFakeOtherClusterID),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.organisation", "production_level", "together"),
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.organisation", "non_production_level", "ankra_runs_it"),
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.organisation", "effective.non_production.level", "ankra_runs_it"),
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.organisation", "effective.non_production.rule", "organisation_class_level"),
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.organisation", "maintenance_window.start_hour_utc", "3"),
				resource.TestCheckNoResourceAttr("data.ankra_addon_fix_policy.organisation", "cluster.level"),
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.organisation", "holds.#", "1"),
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.organisation", "holds.0.chart_name", "cert-manager"),
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.staging", "cluster.level", "you_run_it"),
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.staging", "cluster.rule", "cluster_override"),
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.staging", "cluster.class", "non_production"),
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.staging", "cluster.class_level", "ankra_runs_it"),
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.staging", "cluster.override_level", "you_run_it"),
				resource.TestCheckResourceAttr("data.ankra_addon_fix_policy.staging", "holds.#", "2"),
			),
		}},
	})
}

// TestAccAddonFixPolicyWindowDaysInAnyOrder: state keeps a window's days in
// Terraform's order and the platform answers them Monday first; the check
// for a change since the refresh compares the window, not its text, so a
// new length of a mon+fri window is written.
func TestAccAddonFixPolicyWindowDaysInAnyOrder(t *testing.T) {
	fake := newAddonFixFake(t)
	configuration := func(hours int) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_policy" "fixes" {
  maintenance_window = {
    days           = ["mon", "fri"]
    start_hour_utc = 2
    duration_hours = %d
  }
}
`, hours)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: configuration(4), Check: fake.expectPatch(1, "maintenance_window")},
			{
				Config: configuration(6),
				Check: resource.ComposeAggregateTestCheckFunc(
					fake.expectPatch(2, "maintenance_window"),
					func(_ *terraform.State) error {
						if window := fake.policy.MaintenanceWindow; window == nil || window.DurationHours != 6 {
							return fmt.Errorf("the platform holds window %+v; want 6 hours", window)
						}
						return nil
					},
				),
			},
		},
	})
}

// TestAccAddonFixPolicyRefusesAChangeSinceTheRefresh: a field this apply
// would write, changed on the platform between the plan and the apply, is
// not overwritten: the apply is refused and nothing is written.
func TestAccAddonFixPolicyRefusesAChangeSinceTheRefresh(t *testing.T) {
	fake := newAddonFixFake(t)
	configuration := func(level string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_addon_fix_policy" "fixes" {
  production_level = %q
}
`, level)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: configuration("you_run_it"), Check: fake.expectPatch(1, "production_level")},
			{
				Config: configuration("together"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{addonFixBeforeApply(func() {
					fake.storeOutsideTerraform(func(policy *addonFixFakePolicy) { policy.ProductionLevel = "ankra_runs_it" })
				})}},
				ExpectError: regexp.MustCompile(`(?s)Stored settings changed since the last refresh.*production_level: "ankra_runs_it" -> "you_run_it"`),
			},
			{
				PreConfig: func() {
					if len(fake.patchBodies) != 1 || fake.policy.ProductionLevel != "ankra_runs_it" {
						t.Errorf("the refused apply wrote: %d PATCH requests, production_level %q", len(fake.patchBodies), fake.policy.ProductionLevel)
					}
				},
				// The next plan sees the change and writes over it knowingly.
				Config: configuration("together"),
				Check:  fake.expectPatch(2, "production_level"),
			},
		},
	})
}

// TestAccAddonFixPolicyCreateAfterDestroy: destroy leaves the defaults
// stored (is_default false); creating the resource again over them is not
// a take-over of someone's setting.
func TestAccAddonFixPolicyCreateAfterDestroy(t *testing.T) {
	fake := newAddonFixFake(t)
	fake.storeOutsideTerraform(func(policy *addonFixFakePolicy) { *policy = addonFixFakeDefaults() })
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + `
resource "ankra_addon_fix_policy" "fixes" {
  production_level = "you_run_it"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				fake.expectPatch(1, "production_level"),
				resource.TestCheckResourceAttr("ankra_addon_fix_policy.fixes", "production_level", "you_run_it"),
			),
		}},
	})
}

// TestAccAddonFixPolicyAdoptsStoredAnkraRunsIt: a configuration that
// declares the ankra_runs_it the organisation already stores raises
// nothing, so it needs no reason and writes nothing.
func TestAccAddonFixPolicyAdoptsStoredAnkraRunsIt(t *testing.T) {
	fake := newAddonFixFake(t)
	fake.storeOutsideTerraform(func(policy *addonFixFakePolicy) { policy.NonProductionLevel = "ankra_runs_it" })
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + `
resource "ankra_addon_fix_policy" "fixes" {
  non_production_level = "ankra_runs_it"
}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				fake.expectPatch(0),
				resource.TestCheckResourceAttr("ankra_addon_fix_policy.fixes", "non_production_level", "ankra_runs_it"),
			),
		}},
	})
}

// TestAccAddonFixLevelsMustBeKnownWhenPlanning: a level that is only known
// at apply would hide from the plan whether it lets Ankra upgrade on its
// own, so it is refused when planning.
func TestAccAddonFixLevelsMustBeKnownWhenPlanning(t *testing.T) {
	fake := newAddonFixFake(t)
	steps := []resource.TestStep{}
	for _, body := range []string{
		`resource "ankra_addon_fix_policy" "fixes" {
  production_level = timestamp() != "" ? "ankra_runs_it" : "together"
  reason           = "Known only at apply"
}`,
		`resource "ankra_addon_fix_policy" "fixes" {
  non_production_level = timestamp() != "" ? "ankra_runs_it" : "together"
}`,
		`resource "ankra_addon_fix_cluster_override" "payments" {
  cluster_id     = "` + addonFixFakeClusterID + `"
  level          = timestamp() != "" ? "ankra_runs_it" : "you_run_it"
  reason         = "Known only at apply"
  removal_reason = "Done"
}`,
	} {
		steps = append(steps, resource.TestStep{
			Config:      fake.providerBlock() + body,
			ExpectError: regexp.MustCompile(`(?s)Level not known when planning.*must be known when planning`),
		})
	}
	resource.ParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
	if len(fake.patchBodies) != 0 || len(fake.overrideBodies) != 0 {
		t.Errorf("a level not known when planning was still written: %v %v", fake.patchBodies, fake.overrideBodies)
	}
}
