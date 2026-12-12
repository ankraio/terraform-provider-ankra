// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccManagedClusterTransIPLifecycle creates a TransIP cluster against the
// fake platform, which places pools the way TransIP does: the create body
// carries only what TransIP takes (no cni, ha, cluster_plan or options
// block), a pool without a zone takes the cluster's location, and the next
// plan is empty though TransIP reports no root volume. A count change and a
// new pool apply in place, and destroy cancels the cluster through the
// provider delete, not a disconnect.
func TestAccManagedClusterTransIPLifecycle(t *testing.T) {
	lanesFastPolling(t)
	fake := newLanesFake(t)
	config := func(workerCount int, extraPools string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_managed_cluster" "transip" {
  provider_name      = "transip"
  name               = "tf-transip"
  credential_id      = "cred-1"
  location           = "ams0"
  kubernetes_version = "1.36.6"
  node_pools = {
    workers = { size = "node-k4", node_count = %d }
    batch = {
      size        = "node-k2"
      zone        = "rtm0"
      labels      = { role = "batch" }
      taints      = [{ key = "batch", value = "true", effect = "NoSchedule" }]
      autoscaling = { enabled = true, min_count = 1, max_count = 4 }
    }
%s
  }
}
`, workerCount, extraPools)
	}
	initial := config(3, "")
	grown := config(4, `    edge = { size = "node-k2", zone = "rtm0" }`)
	renamed := config(4, `    gateway = { size = "node-k2", zone = "rtm0" }`)
	const address = "ankra_managed_cluster.transip"

	var clusterID string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: initial,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "state", "provider_without_access"),
					resource.TestCheckResourceAttr(address, "destroy_mode", "delete_provider_cluster"),
					resource.TestCheckResourceAttr(address, "node_pools.workers.zone", "ams0"),
					resource.TestCheckResourceAttr(address, "node_pools.batch.zone", "rtm0"),
					resource.TestCheckNoResourceAttr(address, "node_pools.workers.root_volume_type"),
					resource.TestCheckNoResourceAttr(address, "node_pools.workers.root_volume_size_gb"),
					resource.TestCheckResourceAttrWith(address, "cluster_id", func(value string) error {
						clusterID = value
						return nil
					}),
					lanesCheck(func() error {
						if err := lanesExpect("transip creates", len(fake.createBodies["transip"]), 1); err != nil {
							return err
						}
						return lanesExpect("create body", fake.createBodies["transip"][0], map[string]any{
							"name": "tf-transip", "credential_id": "cred-1", "location": "ams0", "kubernetes_version": "1.36.6",
							"gitops_branch": "master",
							"node_pools": []any{
								map[string]any{
									"name": "batch", "size": "node-k2", "count": float64(1), "zone": "rtm0",
									"labels":      map[string]any{"role": "batch"},
									"taints":      []any{map[string]any{"key": "batch", "value": "true", "effect": "NoSchedule"}},
									"autoscaling": map[string]any{"enabled": true, "min_count": float64(1), "max_count": float64(4)},
								},
								map[string]any{"name": "workers", "size": "node-k4", "count": float64(3)},
							},
						})
					}),
				),
			},
			{
				// TransIP's placement, read back, plans nothing.
				Config:   initial,
				PlanOnly: true,
			},
			{
				Config: grown,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrWith(address, "cluster_id", func(value string) error {
						return lanesExpect("cluster replaced", value, clusterID)
					}),
					resource.TestCheckResourceAttr(address, "node_pools.edge.zone", "rtm0"),
					lanesCheck(func() error {
						if err := lanesExpect("pool added", fake.createBodies["pool edge"], []map[string]any{
							{"name": "edge", "size": "node-k2", "count": float64(1), "zone": "rtm0"},
						}); err != nil {
							return err
						}
						return lanesExpect("patches", fake.poolPatches, []map[string]any{{"pool": "workers", "count": float64(4)}})
					}),
				),
			},
			{
				Config:   grown,
				PlanOnly: true,
			},
			{
				// A renamed pool key deletes the old pool only once the new
				// pool's nodes, found by the label Ankra puts on every TransIP
				// pool, are Ready.
				PreConfig: func() { fake.events = nil },
				Config:    renamed,
				Check: lanesCheck(func() error {
					return lanesExpect("pool order", fake.events,
						[]string{"add pool gateway", "nodes gateway ready=False", "nodes gateway ready=True", "delete pool edge"})
				}),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			want := "DELETE /api/v1/clusters/managed/transip/" + clusterID + "?retention_policy=delete"
			if err := lanesExpect("managed deletes", fake.managedDeletes, []string{want}); err != nil {
				return err
			}
			if len(fake.clusters) != 0 {
				return fmt.Errorf("%d clusters left after destroy", len(fake.clusters))
			}
			return nil
		},
	})
}

// TestAccManagedClusterTransIPImportDefaultsToDisconnect imports a TransIP
// cluster Terraform did not order: the import id takes the transip
// provider, the first apply adopts the configuration in place, and destroy
// only disconnects it, so the cluster keeps running at TransIP.
func TestAccManagedClusterTransIPImportDefaultsToDisconnect(t *testing.T) {
	lanesFastPolling(t)
	fake := newLanesFake(t)
	existing := fake.addCluster("transip", "customer-transip", "online")
	existing.pools["workers"] = map[string]any{
		"name": "workers", "size": "node-k4", "count": 2, "labels": map[string]any{}, "taints": []any{},
		"zone": "ams0", "root_volume_type": nil, "root_volume_size_gb": nil,
	}
	config := fake.providerBlock() + `
resource "ankra_managed_cluster" "transip" {
  provider_name = "transip"
  name          = "customer-transip"
  credential_id = "cred-1"
  location      = "ams0"
  node_pools    = { workers = { size = "node-k4", node_count = 2 } }
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    lanesImportAdoptionSteps("ankra_managed_cluster.transip", "transip/"+existing.id, config),
		CheckDestroy: func(*terraform.State) error {
			if len(fake.managedDeletes) != 1 || !strings.Contains(fake.managedDeletes[0], "/transip/"+existing.id+"/disconnect") {
				return fmt.Errorf("imported TransIP cluster destroyed through %v, want a disconnect", fake.managedDeletes)
			}
			return nil
		},
	})
}

// TestAccManagedTransIPPlanTimeRefusals pins that what TransIP does not take
// stops the plan, before anything is sent: the platform refuses some of it
// and would drop the rest without a word.
func TestAccManagedTransIPPlanTimeRefusals(t *testing.T) {
	cluster := func(arguments, pools string) string {
		return fmt.Sprintf(`
resource "ankra_managed_cluster" "transip" {
  provider_name = "transip"
  name          = "tf-transip"
  credential_id = "cred-1"
  location      = "ams0"
%s
  node_pools = {
%s
  }
}
`, arguments, pools)
	}
	const workers = `    workers = { size = "node-k4" }`
	pool := func(arguments string) string {
		return fmt.Sprintf(`
resource "ankra_managed_node_pool" "extra" {
  provider_name = "transip"
  cluster_id    = "00000000-0000-0000-0000-000000000001"
  size          = "node-k2"
%s
}
`, arguments)
	}
	cases := []struct {
		name   string
		config string
		want   string
	}{
		{"cni", cluster(`  cni = "cilium"`, workers), "TransIP Kubernetes takes no `cni`"},
		{"ha", cluster(`  ha = true`, workers), "TransIP Kubernetes takes no `ha`"},
		{"cluster plan", cluster(`  cluster_plan = "premium"`, workers), "TransIP Kubernetes takes no `cluster_plan`"},
		{"provider options", cluster(`  provider_options = jsonencode({ a = 1 })`, workers), "TransIP Kubernetes takes no `provider_options`"},
		{"upper-case pool name", cluster("", `    Workers = { size = "node-k4" }`), `Invalid TransIP node pool name`},
		{"underscore pool name", cluster("", `    gpu_pool = { size = "node-k4" }`), `would list a pool described "gpu_pool" as "gpu-pool"`},
		{"root volume", cluster("", `    workers = { size = "node-k4", root_volume_size_gb = 50 }`), "TransIP Kubernetes takes no `root_volume_size_gb`"},
		{"spot", cluster("", `    workers = { size = "node-k4", spot = { enabled = true } }`), "TransIP Kubernetes takes no `spot`"},
		{"node pool name", pool(`  name = "Extra"`), `Invalid TransIP node pool name`},
		{"node pool disk", pool("  name = \"extra\"\n  root_volume_type = \"ssd\""), "TransIP Kubernetes takes no `root_volume_type`"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fake := newLanesFake(t)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      fake.providerBlock() + testCase.config,
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(testCase.want), " ", `\s+`)),
				}},
			})
			if len(fake.createBodies) != 0 || len(fake.managedDeletes) != 0 {
				t.Errorf("a refused configuration reached the platform: creates %v", fake.createBodies)
			}
		})
	}
}

// TestTransIPListedPoolName pins the platform's rule: a pool name is
// accepted only when the name its TransIP description is listed under is
// the name itself, and is not empty.
func TestTransIPListedPoolName(t *testing.T) {
	t.Parallel()
	accepted := []string{"workers", "pool-1", "a1-b2-c3", strings.Repeat("a", transIPPoolNameLimit)}
	refused := []string{"Workers", "gpu_pool", "-workers", "workers-", "a--b", " workers", strings.Repeat("a", transIPPoolNameLimit+1), ""}
	for _, name := range accepted {
		if listed := transIPListedPoolName(name); listed != name {
			t.Errorf("%q is listed as %q, want it accepted", name, listed)
		}
	}
	for _, name := range refused {
		var diagnostics diag.Diagnostics
		validateTransIPPoolName(path.Root("name"), name, &diagnostics)
		if !diagnostics.HasError() {
			t.Errorf("%q is accepted, want it refused", name)
		}
	}
}
