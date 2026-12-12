// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// adoptionCase is one resource over a setting the platform already stores:
// a configuration that differs, which a create must refuse, and one that
// matches, which a create must adopt. Neither may write anything.
type adoptionCase struct {
	differing string
	refusal   string
	matching  string
}

// adoptionSteps refuses the differing configuration, then adopts the matching
// one, checking after each that writes() still reports no write.
func adoptionSteps(t *testing.T, testCase adoptionCase, writes func() string) []resource.TestStep {
	noWrites := func() error {
		if written := writes(); written != "" {
			return fmt.Errorf("a create over a stored setting wrote %s", written)
		}
		return nil
	}
	return []resource.TestStep{
		{Config: testCase.differing, ExpectError: regexp.MustCompile(`(?s)Stored settings differ from the configuration.*` + testCase.refusal + `.*terraform\s+import`)},
		{
			PreConfig: func() {
				if failure := noWrites(); failure != nil {
					t.Error(failure)
				}
			},
			Config: testCase.matching,
			Check:  func(_ *terraform.State) error { return noWrites() },
		},
	}
}

func TestAccApplicationSettingsAdoptOrRefuseOnCreate(t *testing.T) {
	type applicationCase struct {
		prepare func(fake *applicationOperationsFake)
		build   func(fake *applicationOperationsFake) adoptionCase
		writes  func(fake *applicationOperationsFake) string
	}
	cases := map[string]applicationCase{
		"autonomy flags": {
			prepare: func(fake *applicationOperationsFake) { fake.setupAutoMerge = false },
			build: func(fake *applicationOperationsFake) adoptionCase {
				config := func(autoFix bool, setup string) string {
					return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_autonomy" "web" {
  application_id                = %q
  auto_fix_builds               = %t
  setup_pull_request_auto_merge = %q
}
`, operationsFakeApplicationID, autoFix, setup)
				}
				return adoptionCase{differing: config(false, "on"),
					refusal:  `auto_fix_builds: true -> false.*setup_pull_request_auto_merge: "off" -> "on"`,
					matching: config(true, "off")}
			},
			writes: func(fake *applicationOperationsFake) string {
				if fake.autoFixWrites+fake.setupWrites+len(fake.layerWrites) == 0 {
					return ""
				}
				return fmt.Sprintf("%d build fixing, %d auto-merge and %d layer writes", fake.autoFixWrites, fake.setupWrites, len(fake.layerWrites))
			},
		},
		"environment expectations": {
			prepare: func(fake *applicationOperationsFake) {
				fake.environmentName = "production"
				fake.revision = 3
				fake.expectations = map[string]any{"availability_percent": 99.9, "data_region": "eu", "recovery_minutes": 60, "data_loss_minutes": 15,
					"retention_days": 30, "monthly_budget_cents": 50000, "routine_care": "review_required"}
			},
			build: func(fake *applicationOperationsFake) adoptionCase {
				config := func(region string) string {
					return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_environment" "production" {
  application_id = %q
  environment_id = %q
  name           = "production"

  operating_expectations = {
    availability_percent = 99.9
    data_region          = %q
    recovery_minutes     = 60
    data_loss_minutes    = 15
    retention_days       = 30
    monthly_budget_cents = 50000
  }
}
`, operationsFakeApplicationID, operationsFakeEnvironmentID, region)
				}
				return adoptionCase{differing: config("any"), refusal: `operating_expectations\.data_region: "eu" -> "any"`, matching: config("eu")}
			},
			writes: func(fake *applicationOperationsFake) string {
				if fake.revision == 3 && fake.renames == 0 && len(fake.layerWrites) == 0 {
					return ""
				}
				return fmt.Sprintf("revision %d, %d renames, %d layer writes", fake.revision, fake.renames, len(fake.layerWrites))
			},
		},
		"database backup default": {
			build: func(fake *applicationOperationsFake) adoptionCase {
				config := func(enabled bool) string {
					return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_database_backup" "web" {
  application_id = %q
  enabled        = %t
}
`, operationsFakeApplicationID, enabled)
				}
				return adoptionCase{differing: config(true), refusal: `enabled: false -> true`, matching: config(false)}
			},
			writes: func(fake *applicationOperationsFake) string {
				if fake.backupWrites == 0 {
					return ""
				}
				return fmt.Sprintf("%d database backup writes", fake.backupWrites)
			},
		},
		"provenance mode": {
			prepare: func(fake *applicationOperationsFake) { fake.applicationMode = "enforce" },
			build: func(fake *applicationOperationsFake) adoptionCase {
				config := func(mode string) string {
					return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_provenance_policy" "web" {
  application_id = %q
  mode           = %q
}
`, operationsFakeApplicationID, mode)
				}
				return adoptionCase{differing: config("warn"), refusal: `mode: "enforce" -> "warn"`, matching: config("enforce")}
			},
			writes: func(fake *applicationOperationsFake) string {
				if fake.provenanceWrites == 0 {
					return ""
				}
				return fmt.Sprintf("%d provenance writes", fake.provenanceWrites)
			},
		},
		"workspace profiles": {
			prepare: func(fake *applicationOperationsFake) {
				fake.workspaceProfiles = json.RawMessage(`{"default":{"image":"ghcr.io/acme/workspace:1","env":{"TOKEN":"secret"}}}`)
			},
			build: func(fake *applicationOperationsFake) adoptionCase {
				config := func(image string) string {
					return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_pipeline_workspace_profiles" "web" {
  repository_id = %q
  profiles_json = jsonencode({ default = { image = %q, env = { TOKEN = "secret" } } })
}
`, operationsFakeRepositoryID, image)
				}
				return adoptionCase{differing: config("ghcr.io/acme/workspace:2"), refusal: `profiles_json \(the values are sensitive and not shown\)`,
					matching: config("ghcr.io/acme/workspace:1")}
			},
			writes: func(fake *applicationOperationsFake) string {
				if fake.profileWrites == 0 {
					return ""
				}
				return fmt.Sprintf("%d workspace profile writes", fake.profileWrites)
			},
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			fake := newApplicationOperationsFake(t)
			if testCase.prepare != nil {
				testCase.prepare(fake)
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps:                    adoptionSteps(t, testCase.build(fake), func() string { return testCase.writes(fake) }),
			})
		})
	}
}

func TestRefuseCreateOverStoredSettingsHidesSensitiveValues(t *testing.T) {
	var changes storedSettingChanges
	changes.add("profiles_json", "stored-secret", "configured-secret")
	var diagnostics diag.Diagnostics
	if !refuseCreateOverStoredSettings(&diagnostics, "workspace profiles", "terraform import <address> r", changes, true) {
		t.Fatal("a change must be refused")
	}
	detail := diagnostics.Errors()[0].Detail()
	if strings.Contains(detail, "stored-secret") || strings.Contains(detail, "configured-secret") || !strings.Contains(detail, "profiles_json") {
		t.Errorf("a sensitive refusal must name the setting and show no value: %s", detail)
	}
	var none storedSettingChanges
	none.add("enabled", "true", "true")
	if refuseCreateOverStoredSettings(&diagnostics, "a default", "terraform import <address> a", none, false) || len(none) != 0 {
		t.Errorf("matching settings must not be refused: %v", none)
	}
}

func TestAccClusterSettingsAdoptOrRefuseOnCreate(t *testing.T) {
	type clusterCase struct {
		prepare func(fake *clusterOperationsFake)
		build   func(fake *clusterOperationsFake) adoptionCase
		writes  func(fake *clusterOperationsFake) string
	}
	cases := map[string]clusterCase{
		"environment": {
			prepare: func(fake *clusterOperationsFake) { fake.environments[operationsFakeImportedID] = "production" },
			build: func(fake *clusterOperationsFake) adoptionCase {
				config := func(environment, criticality string) string {
					return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_cluster_environment" "prod" {
  cluster_id  = %q
  environment = %q
  criticality = %q
}
`, operationsFakeImportedID, environment, criticality)
				}
				return adoptionCase{differing: config("sandbox", "disposable"),
					refusal:  `environment: "production" -> "sandbox".*criticality: "production" -> "disposable"`,
					matching: config("production", "production")}
			},
			writes: func(fake *clusterOperationsFake) string {
				if fake.environmentWrites == 0 {
					return ""
				}
				return fmt.Sprintf("%d environment writes", fake.environmentWrites)
			},
		},
		"state snapshot retention": {
			prepare: func(fake *clusterOperationsFake) { fake.retentionDays = 30 },
			build: func(fake *clusterOperationsFake) adoptionCase {
				config := func(days int) string {
					return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_cluster_state_snapshot_retention" "prod" {
  cluster_id     = %q
  retention_days = %d
}
`, operationsFakeImportedID, days)
				}
				return adoptionCase{differing: config(3), refusal: `retention_days: 30 -> 3`, matching: config(30)}
			},
			writes: func(fake *clusterOperationsFake) string {
				if fake.retentionWrites == 0 {
					return ""
				}
				return fmt.Sprintf("%d retention writes", fake.retentionWrites)
			},
		},
		"k3s disabled components": {
			prepare: func(fake *clusterOperationsFake) { fake.k3sComponents = []string{"traefik", "servicelb"} },
			build: func(fake *clusterOperationsFake) adoptionCase {
				config := func(components string) string {
					return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_cluster_k3s_disabled_components" "prod" {
  cluster_id = %q
  components = %s
}
`, operationsFakeHetznerID, components)
				}
				return adoptionCase{differing: config(`["traefik"]`), refusal: `components: \["servicelb", "traefik"\] -> \["traefik"\]`,
					matching: config(`["servicelb", "traefik"]`)}
			},
			writes: func(fake *clusterOperationsFake) string {
				if fake.k3sWrites == 0 {
					return ""
				}
				return fmt.Sprintf("%d k3s writes", fake.k3sWrites)
			},
		},
		"upcloud load balancer plan": {
			prepare: func(fake *clusterOperationsFake) { fake.loadBalancer = "production-small" },
			build: func(fake *clusterOperationsFake) adoptionCase {
				config := func(plan string) string {
					return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_upcloud_cluster_settings" "prod" {
  cluster_id         = %q
  load_balancer_plan = %q
}
`, operationsFakeUpcloudID, plan)
				}
				return adoptionCase{differing: config("development"), refusal: `load_balancer_plan: "production-small" -> "development"`,
					matching: config("production-small")}
			},
			writes: func(fake *clusterOperationsFake) string {
				if fake.loadBalancerWrites == 0 {
					return ""
				}
				return fmt.Sprintf("%d load balancer writes", fake.loadBalancerWrites)
			},
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			fake := newClusterOperationsFake(t)
			testCase.prepare(fake)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps:                    adoptionSteps(t, testCase.build(fake), func() string { return testCase.writes(fake) }),
			})
		})
	}
}

func TestAccClusterStateSnapshotRetentionLengthensTheDefaultOnCreate(t *testing.T) {
	fake := newClusterOperationsFake(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fake.providerBlock() + fmt.Sprintf(`
resource "ankra_cluster_state_snapshot_retention" "prod" {
  cluster_id     = %q
  retention_days = 3
}
`, operationsFakeImportedID),
				ExpectError: regexp.MustCompile(`retention_days: 7 -> 3`),
			},
			{
				Config: fake.providerBlock() + fmt.Sprintf(`
resource "ankra_cluster_state_snapshot_retention" "prod" {
  cluster_id     = %q
  retention_days = 30
}
`, operationsFakeImportedID),
				Check: func(_ *terraform.State) error {
					if fake.retentionWrites != 1 || fake.retentionDays != 30 {
						return fmt.Errorf("lengthening the default must write it once: %d writes, %d days", fake.retentionWrites, fake.retentionDays)
					}
					return nil
				},
			},
		},
	})
}
