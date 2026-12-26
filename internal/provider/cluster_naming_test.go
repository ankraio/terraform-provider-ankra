// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccClusterRenamesInPlace: a new name or description on every kind of
// cluster resource is an update that keeps the cluster, never a replacement.
func TestAccClusterRenamesInPlace(t *testing.T) {
	lanes := append([]laneCase{
		{resourceType: "ankra_hetzner_cluster", lane: "hetzner", arguments: `
  credential_id = "cred-1"
  location      = "fsn1"`},
		{resourceType: "ankra_digitalocean_cluster", lane: "digitalocean", arguments: `
  credential_id         = "cred-1"
  region                = "fra1"
  ssh_key_credential_id = "ssh-1"`},
		{resourceType: "ankra_upcloud_cluster", lane: "upcloud", arguments: `
  credential_id         = "cred-1"
  zone                  = "de-fra1"
  ssh_key_credential_id = "ssh-1"`},
		{resourceType: "ankra_ovh_cluster", lane: "ovh", arguments: `
  credential_id         = "cred-1"
  region                = "GRA11"
  ssh_key_credential_id = "ssh-1"`},
		{resourceType: "ankra_scaleway_cluster", lane: "scaleway", arguments: `
  credential_id         = "cred-1"
  region                = "fr-par"
  zone                  = "fr-par-1"
  ssh_key_credential_id = "ssh-1"`},
		{resourceType: "ankra_managed_cluster", lane: "doks", arguments: `
  provider_name = "doks"
  credential_id = "cred-1"
  location      = "fra1"
  node_pools    = { default = { size = "s-2vcpu-4gb" } }`},
	}, newLaneCases...)
	for _, lane := range lanes {
		if lane.lane == "ankracloud" {
			continue
		}
		t.Run(lane.resourceType, func(subtest *testing.T) {
			fake := newLanesFake(subtest)
			address := lane.resourceType + ".test"
			config := func(name, description string) string {
				return fake.providerBlock() + fmt.Sprintf("resource %q \"test\" {\n  name = %q\n  %s%s\n}\n", lane.resourceType, name, description, lane.arguments)
			}
			update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)}}
			unchanged := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
			describe := func(description string) func() {
				return func() { fake.clusters["00000000-0000-0000-0000-000000000001"].description = description }
			}
			stored := func(name, description string) resource.TestCheckFunc {
				return resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "name", name),
					resource.TestCheckResourceAttr(address, "cluster_id", "00000000-0000-0000-0000-000000000001"),
					func(_ *terraform.State) error {
						cluster := fake.clusters["00000000-0000-0000-0000-000000000001"]
						if cluster == nil || cluster.name != name || cluster.description != description || fake.created != 1 {
							return fmt.Errorf("stored %+v after %d creates, want %s %q", cluster, fake.created, name, description)
						}
						return nil
					})
			}
			resource.ParallelTest(subtest, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config("tf-one", ""), Check: stored("tf-one", "")},
					{Config: config("tf-two", `description = "The shop"`), ConfigPlanChecks: update, Check: stored("tf-two", "The shop")},
					{PreConfig: describe("Edited in Ankra"), Config: config("tf-two", `description = "The shop"`), ConfigPlanChecks: update,
						Check: stored("tf-two", "The shop")},
					{PreConfig: describe(""), Config: config("tf-two", `description = " The shop "`), ConfigPlanChecks: update,
						Check: stored("tf-two", "The shop")},
					{Config: config("tf-two", ""), ConfigPlanChecks: update, Check: stored("tf-two", "")},
					{PreConfig: describe("Edited in Ankra"), Config: config("tf-two", ""), ConfigPlanChecks: unchanged,
						Check: stored("tf-two", "Edited in Ankra")},
				},
			})
		})
	}
}

// TestAccClusterRenameRefused: a cluster the platform cannot rename keeps its
// name and is not replaced.
func TestAccClusterRenameRefused(t *testing.T) {
	fake := newLanesFake(t)
	config := func(name string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_ankracloud_cluster" "test" {
  name               = %q
  zone               = "se-sto1"
  bastion_plan       = "small"
  control_plane_plan = "medium"
  worker_plan        = "medium"
}
`, name)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("tf-one")},
			{Config: config("tf-two"), ExpectError: regexp.MustCompile(`keeps its name, and nothing was replaced`)},
			{Config: config("tf-one"), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		},
	})
	if fake.created != 1 {
		t.Errorf("creates = %d, want 1", fake.created)
	}
}

// TestAccImportedClusterRename: ankra_cluster renames in place without
// importing again, and reports the refusal for a connected repository.
func TestAccImportedClusterRename(t *testing.T) {
	platform, server := newMockPlatform(t)
	defer server.Close()
	config := func(name string) string {
		return strings.Replace(clusterConfig(server.URL, "token-a", "6.0.0"), `= "dev"`, fmt.Sprintf("= %q", name), 1)
	}
	setRefused := func(isRefused bool) func() {
		return func() {
			platform.mutex.Lock()
			defer platform.mutex.Unlock()
			platform.refuseRename = isRefused
		}
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("dev"), Check: resource.TestCheckResourceAttr("ankra_cluster.test", "cluster_id", "cluster-1")},
			{PreConfig: setRefused(true), Config: config("prod"), ExpectError: regexp.MustCompile(`connected to a Git repository`)},
			{
				PreConfig: setRefused(false),
				Config:    config("prod"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("ankra_cluster.test", plancheck.ResourceActionUpdate)}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_cluster.test", "cluster_name", "prod"),
					resource.TestCheckResourceAttr("ankra_cluster.test", "cluster_id", "cluster-1"),
					func(_ *terraform.State) error {
						if imports, deletes := platform.counts(); imports != 1 || deletes != 0 {
							return fmt.Errorf("imports = %d, deletes = %d, want 1 and 0", imports, deletes)
						}
						return nil
					},
				),
			},
		},
	})
}
