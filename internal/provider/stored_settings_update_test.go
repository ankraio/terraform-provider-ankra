// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// concurrentChange is one resource whose stored setting changes after the
// last refresh: first is applied, change moves the platform, and second must
// then be refused without a write. The plan does not refresh, so the change
// is one the plan never saw.
type concurrentChange struct {
	first   string
	second  string
	refusal string
	change  func()
	writes  func() int
}

func testConcurrentChange(t *testing.T, testCase concurrentChange) {
	var before int
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: testCase.first},
			{
				PreConfig: func() {
					before = testCase.writes()
					testCase.change()
				},
				Config:      testCase.second,
				ExpectError: regexp.MustCompile(`(?s)Stored settings changed since the last refresh.*` + testCase.refusal),
			},
			{
				PreConfig: func() {
					if after := testCase.writes(); after != before {
						t.Errorf("a refused update wrote %d times", after-before)
					}
				},
				Config: testCase.first,
			},
		},
	})
}

func TestAccApplicationSettingsRefuseAChangeSinceTheLastRefresh(t *testing.T) {
	cases := map[string]func(fake *applicationOperationsFake) concurrentChange{
		"auto_fix_builds": func(fake *applicationOperationsFake) concurrentChange {
			config := func(enabled bool) string {
				return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_autonomy" "web" {
  application_id  = %q
  auto_fix_builds = %t
}
`, operationsFakeApplicationID, enabled)
			}
			return concurrentChange{first: config(true), second: config(false), refusal: `auto_fix_builds: false -> true`,
				change: func() { fake.autoFixBuilds = false }, writes: func() int { return fake.autoFixWrites }}
		},
		"setup_pull_request_auto_merge": func(fake *applicationOperationsFake) concurrentChange {
			fake.setupAutoMerge = false
			config := func(choice string) string {
				return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_autonomy" "web" {
  application_id                = %q
  setup_pull_request_auto_merge = %q
}
`, operationsFakeApplicationID, choice)
			}
			return concurrentChange{first: config("off"), second: config("organisation"), refusal: `setup_pull_request_auto_merge: "on" -> "off"`,
				change: func() { fake.setupAutoMerge = true }, writes: func() int { return fake.setupWrites }}
		},
		"database backup": func(fake *applicationOperationsFake) concurrentChange {
			config := func(enabled bool) string {
				return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_database_backup" "web" {
  application_id = %q
  enabled        = %t
}
`, operationsFakeApplicationID, enabled)
			}
			return concurrentChange{first: config(false), second: config(true), refusal: `enabled: true -> false`,
				change: func() { fake.databaseBackup = true }, writes: func() int { return fake.backupWrites }}
		},
		"provenance mode": func(fake *applicationOperationsFake) concurrentChange {
			config := func(mode string) string {
				return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_provenance_policy" "web" {
  application_id = %q
  mode           = %q
}
`, operationsFakeApplicationID, mode)
			}
			return concurrentChange{first: config("warn"), second: config("enforce"), refusal: `mode: "off" -> "warn"`,
				change: func() { fake.applicationMode = "off" }, writes: func() int { return fake.provenanceWrites }}
		},
		"workspace profiles": func(fake *applicationOperationsFake) concurrentChange {
			config := func(image string) string {
				return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_pipeline_workspace_profiles" "web" {
  repository_id = %q
  profiles_json = jsonencode({ default = { image = %q } })
}
`, operationsFakeRepositoryID, image)
			}
			return concurrentChange{first: config("ghcr.io/acme/workspace:1"), second: config("ghcr.io/acme/workspace:2"),
				refusal: `profiles_json \(the values are sensitive and not shown\)`,
				change:  func() { fake.workspaceProfiles = json.RawMessage(`{"default":{"image":"ghcr.io/acme/workspace:9"}}`) },
				writes:  func() int { return fake.profileWrites }}
		},
		"environment name": func(fake *applicationOperationsFake) concurrentChange {
			config := func(name string) string {
				return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_environment" "production" {
  application_id = %q
  environment_id = %q
  name           = %q
}
`, operationsFakeApplicationID, operationsFakeEnvironmentID, name)
			}
			return concurrentChange{first: config("prod-eu"), second: config("production"), refusal: `name: "staging" -> "prod-eu"`,
				change: func() { fake.environmentName = "staging" }, writes: func() int { return fake.renames }}
		},
		"operating expectations": func(fake *applicationOperationsFake) concurrentChange {
			config := func(budget int) string {
				return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_environment" "production" {
  application_id = %q
  environment_id = %q

  operating_expectations = {
    availability_percent = 99.9
    data_region          = "eu"
    recovery_minutes     = 60
    data_loss_minutes    = 15
    retention_days       = 30
    monthly_budget_cents = %d
  }
}
`, operationsFakeApplicationID, operationsFakeEnvironmentID, budget)
			}
			return concurrentChange{first: config(50000), second: config(80000), refusal: `operating_expectations_revision: 5 -> 1`,
				change: func() { fake.revision = 5 }, writes: func() int { return fake.expectationWrites }}
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			testConcurrentChange(t, build(newApplicationOperationsFake(t)))
		})
	}
}

func TestAccClusterSettingsRefuseAChangeSinceTheLastRefresh(t *testing.T) {
	cases := map[string]func(fake *clusterOperationsFake) concurrentChange{
		"environment": func(fake *clusterOperationsFake) concurrentChange {
			config := func(environment string) string {
				return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_cluster_environment" "prod" {
  cluster_id  = %q
  environment = %q
}
`, operationsFakeImportedID, environment)
			}
			return concurrentChange{first: config("staging"), second: config("qa"), refusal: `environment: "sandbox" -> "staging"`,
				change: func() { fake.environments[operationsFakeImportedID] = "sandbox" }, writes: func() int { return fake.environmentWrites }}
		},
		"state snapshot retention": func(fake *clusterOperationsFake) concurrentChange {
			config := func(days int) string {
				return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_cluster_state_snapshot_retention" "prod" {
  cluster_id     = %q
  retention_days = %d
}
`, operationsFakeImportedID, days)
			}
			return concurrentChange{first: config(14), second: config(20), refusal: `retention_days: 30 -> 14`,
				change: func() { fake.retentionDays = 30 }, writes: func() int { return fake.retentionWrites }}
		},
		"k3s disabled components": func(fake *clusterOperationsFake) concurrentChange {
			config := func(components string) string {
				return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_cluster_k3s_disabled_components" "prod" {
  cluster_id = %q
  components = %s
}
`, operationsFakeHetznerID, components)
			}
			return concurrentChange{first: config(`["traefik"]`), second: config(`["traefik", "servicelb"]`),
				refusal: `components: \["coredns"\] -> \["traefik"\]`,
				change:  func() { fake.k3sComponents = []string{"coredns"} }, writes: func() int { return fake.k3sWrites }}
		},
		"upcloud load balancer plan": func(fake *clusterOperationsFake) concurrentChange {
			config := func(plan string) string {
				return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_upcloud_cluster_settings" "prod" {
  cluster_id         = %q
  load_balancer_plan = %q
}
`, operationsFakeUpcloudID, plan)
			}
			return concurrentChange{first: config("production-small"), second: config("production-medium"),
				refusal: `load_balancer_plan: "development" -> "production-small"`,
				change:  func() { fake.loadBalancer = "development" }, writes: func() int { return fake.loadBalancerWrites }}
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			testConcurrentChange(t, build(newClusterOperationsFake(t)))
		})
	}
}

func TestAccUpcloudLoadBalancerPlanFollowsWhatUpCloudRuns(t *testing.T) {
	config := func(fake *clusterOperationsFake) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_upcloud_cluster_settings" "prod" {
  cluster_id         = %q
  load_balancer_plan = "production-small"
}
`, operationsFakeUpcloudID)
	}
	noWrites := func(fake *clusterOperationsFake) func(*terraform.State) error {
		return func(*terraform.State) error {
			if fake.loadBalancerWrites != 0 {
				return fmt.Errorf("a refused plan was written %d times", fake.loadBalancerWrites)
			}
			return nil
		}
	}
	t.Run("another plan runs", func(t *testing.T) {
		fake := newClusterOperationsFake(t)
		fake.observedPlans = []string{"development"}
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: config(fake), ExpectError: regexp.MustCompile(`(?s)Stored settings differ.*\["development"\] -> \["production-small"\]`)},
				{PreConfig: func() {
					if fake.loadBalancerWrites != 0 {
						t.Errorf("a refused create wrote %d times", fake.loadBalancerWrites)
					}
				}, ResourceName: "ankra_upcloud_cluster_settings.prod", ImportState: true, ImportStateId: operationsFakeUpcloudID,
					ImportStatePersist: true, Config: config(fake)},
				{Config: config(fake), ExpectError: regexp.MustCompile(`(?s)UpCloud runs another load balancer plan.*"development"`)},
				{Config: fake.providerBlock(), Check: noWrites(fake)},
			},
		})
	})
	t.Run("the platform cannot look", func(t *testing.T) {
		fake := newClusterOperationsFake(t)
		fake.observationError = "the cluster's UpCloud credential cannot be resolved"
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{Config: config(fake), ExpectError: regexp.MustCompile(`(?s)Unable to see the cluster's load balancers.*credential\s+cannot\s+be\s+resolved`)},
				{Config: fake.providerBlock(), Check: noWrites(fake)},
			},
		})
	})
}
