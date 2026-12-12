// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"ankra.io/terraform-provider-ankra/internal/client"
)

// managedAnkraCloudConfig is an Ankra Cloud Kubernetes cluster with the given
// provider_options expression.
func managedAnkraCloudConfig(fake *lanesFake, options string) string {
	return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_managed_cluster" "cloud" {
  provider_name    = "ankracloud_k8s"
  name             = "tf-cloud"
  location         = "se-sto1"
  provider_options = %s
  node_pools       = { default = { size = "c2-4g", node_count = 1 } }
}
`, options)
}

// TestAccManagedClusterControlPlaneChangesInPlace pins that changing only
// control_plane of an Ankra Cloud Kubernetes cluster updates it in place
// through POST .../control-plane, confirming the availability reduction
// going production to development, and that any other options change still
// replaces it. Placement is read from the managed status.
func TestAccManagedClusterControlPlaneChangesInPlace(t *testing.T) {
	lanesFastPolling(t)
	fake := newLanesFake(t)
	fake.placement = map[string]any{
		"state": "pending_spread", "reasons": []any{"hypervisor_spread"}, "since": "2026-11-30T08:00:00Z",
		"billing_note": "Charged at the Development price until it is spread across hypervisors.",
	}
	production := managedAnkraCloudConfig(fake, `jsonencode({ control_plane = "production" })`)
	development := managedAnkraCloudConfig(fake, `jsonencode({ control_plane = "development" })`)
	developmentOnOwnNetwork := managedAnkraCloudConfig(fake, `jsonencode({ control_plane = "development", private_network_id = "pn-1" })`)

	var clusterID string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: production,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_managed_cluster.cloud", "placement_state", "pending_spread"),
					resource.TestCheckResourceAttr("ankra_managed_cluster.cloud", "placement_billing_note",
						"Charged at the Development price until it is spread across hypervisors."),
					resource.TestCheckResourceAttrWith("ankra_managed_cluster.cloud", "cluster_id", func(value string) error {
						clusterID = value
						return nil
					}),
				),
			},
			{
				PreConfig: func() {
					fake.placement = map[string]any{"state": "placed", "reasons": []any{}, "since": nil, "billing_note": nil}
				},
				Config: development,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("ankra_managed_cluster.cloud", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrWith("ankra_managed_cluster.cloud", "cluster_id", func(value string) error {
						return lanesExpect("cluster replaced", value, clusterID)
					}),
					lanesCheck(func() error {
						return lanesExpect("control-plane changes", fake.controlPlaneChanges, []map[string]any{
							{"tier": "development", "confirm_availability_reduction": true},
						})
					}),
				),
			},
			{
				// The refresh records the new placement; the same tier plans nothing.
				Config: development,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_managed_cluster.cloud", "placement_state", "placed"),
					resource.TestCheckNoResourceAttr("ankra_managed_cluster.cloud", "placement_billing_note"),
				),
			},
			{
				Config: developmentOnOwnNetwork,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("ankra_managed_cluster.cloud", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: lanesCheck(func() error { return lanesExpect("control-plane changes", len(fake.controlPlaneChanges), 1) }),
			},
		},
	})
}

// TestAccManagedClusterControlPlaneWithoutRouteFails pins that a platform
// without the tier route fails the apply clearly and replaces nothing: the
// cluster is created once and deleted once, by the final destroy. A platform
// that does not report placement leaves it null.
func TestAccManagedClusterControlPlaneWithoutRouteFails(t *testing.T) {
	lanesFastPolling(t)
	fake := newLanesFake(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: managedAnkraCloudConfig(fake, `jsonencode({})`),
				Check:  resource.TestCheckNoResourceAttr("ankra_managed_cluster.cloud", "placement_state"),
			},
			{
				PreConfig:   func() { fake.controlPlaneRouteMissing = true },
				Config:      managedAnkraCloudConfig(fake, `jsonencode({ control_plane = "development" })`),
				ExpectError: regexp.MustCompile(`cannot change a control-plane tier in place yet`),
			},
			{
				// Nothing was recorded, so the change is still planned, in place.
				Config:             managedAnkraCloudConfig(fake, `jsonencode({ control_plane = "development" })`),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if err := lanesExpect("creates", len(fake.createBodies["ankracloud_k8s"]), 1); err != nil {
				return err
			}
			return lanesExpect("deletes", len(fake.managedDeletes), 1)
		},
	})
}

// TestAccManagedClusterControlPlaneWithDevClusterRefused pins that
// control_plane together with dev_cluster is refused at validation, as the
// platform refuses it.
func TestAccManagedClusterControlPlaneWithDevClusterRefused(t *testing.T) {
	fake := newLanesFake(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      managedAnkraCloudConfig(fake, `jsonencode({ control_plane = "production", dev_cluster = true })`),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`control_plane with dev_cluster`),
		}},
	})
}

// TestAccManagedClusterRefusedCreateFailsFast pins that a create the
// provider refused ends the wait at once instead of waiting out the create
// timeout: the platform does not retry a refusal.
func TestAccManagedClusterRefusedCreateFailsFast(t *testing.T) {
	lanesFastPolling(t)
	fake := newLanesFake(t)
	fake.managedStepErrorReads = 100000
	fake.managedStepError = map[string]any{"step_name": "create_kubernetes_cluster",
		"message": "Refused by the provider: the zone has no room for a production control plane"}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      managedCreateConfig(fake),
			ExpectError: regexp.MustCompile(`(?s)The provider refused the cluster.*the zone\s+has no room`),
		}},
	})
}

// TestAccManagedClusterStoppedSetupFailsFast pins that a create whose setup
// stopped at a failed operation ends the wait at once and names it.
func TestAccManagedClusterStoppedSetupFailsFast(t *testing.T) {
	lanesFastPolling(t)
	fake := newLanesFake(t)
	fake.managedStepErrorReads = 100000
	fake.managedSetupStopped = map[string]any{
		"execution_id": "33333333-0000-0000-0000-000000000003", "status": "failed", "error_excerpt": "invalid credential",
		"stopped_at": "2026-11-30T08:00:00Z", "setup_attempts": 1, "setup_retry_paused": false, "setup_retries_paused_until": nil,
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      managedCreateConfig(fake),
			ExpectError: regexp.MustCompile(`(?s)Cluster create stopped.*33333333-0000-0000-0000-000000000003.*invalid\s+credential`),
		}},
	})
}

// managedCreateConfig is a DOKS cluster whose create timeout is short, so a
// wait that does not fail fast ends in a timeout, not the expected error.
func managedCreateConfig(fake *lanesFake) string {
	return fake.providerBlock() + `
resource "ankra_managed_cluster" "doks" {
  provider_name = "doks"
  name          = "tf-doks"
  credential_id = "cred-1"
  location      = "fra1"
  node_pools    = { default = { size = "s-2vcpu-4gb" } }
  timeouts {
    create = "20s"
  }
}
`
}

// TestAccManagedClusterCreateWarningsDoNotFail pins that the create's
// warnings leave the create successful.
func TestAccManagedClusterCreateWarningsDoNotFail(t *testing.T) {
	lanesFastPolling(t)
	fake := newLanesFake(t)
	fake.createWarnings = []any{map[string]any{"code": "credit_runway_short", "message": "Your credit lasts about 20 hours."}}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: managedAnkraCloudConfig(fake, `null`),
			Check:  resource.TestCheckResourceAttr("ankra_managed_cluster.cloud", "state", "provider_without_access"),
		}},
	})
}

func TestAddManagedClusterWarningsBecomeDiagnosticWarnings(t *testing.T) {
	var diagnostics diag.Diagnostics
	addManagedClusterWarnings([]client.ManagedClusterWarning{
		{Code: "credit_runway_short", Message: "Your credit lasts about 20 hours."},
		{Message: "Uncoded."},
	}, &diagnostics)
	if diagnostics.HasError() || diagnostics.WarningsCount() != 2 {
		t.Fatalf("want two warnings and no error, got %v", diagnostics)
	}
	if summary := diagnostics[0].Summary(); summary != "Ankra platform warning (credit_runway_short)" {
		t.Errorf("summary %q", summary)
	}
	if detail := diagnostics[0].Detail(); detail != "Your credit lasts about 20 hours." {
		t.Errorf("detail %q", detail)
	}
	addManagedClusterWarnings(nil, &diagnostics)
	if diagnostics.WarningsCount() != 2 {
		t.Errorf("no warnings added nothing, got %d", diagnostics.WarningsCount())
	}
}

func TestManagedControlPlaneTier(t *testing.T) {
	cases := []struct {
		name    string
		options map[string]any
		want    string
	}{
		{"unset is production", map[string]any{}, client.ManagedControlPlaneProduction},
		{"named", map[string]any{"control_plane": "development"}, client.ManagedControlPlaneDevelopment},
		{"dev cluster has none", map[string]any{"dev_cluster": true}, ""},
	}
	for _, testCase := range cases {
		if got := managedControlPlaneTier(testCase.options); got != testCase.want {
			t.Errorf("%s: got %q, want %q", testCase.name, got, testCase.want)
		}
	}
	if !managedOptionsDifferOnlyInControlPlane(map[string]any{"public_ipv4": true}, map[string]any{"public_ipv4": true, "control_plane": "development"}) {
		t.Error("a control_plane change alone was not recognised")
	}
	if managedOptionsDifferOnlyInControlPlane(map[string]any{}, map[string]any{"public_ipv4": false}) {
		t.Error("a public_ipv4 change was taken for a control_plane change")
	}
	if !isAvailabilityReduction(client.ManagedControlPlaneProduction, client.ManagedControlPlaneDevelopment) ||
		isAvailabilityReduction(client.ManagedControlPlaneDevelopment, client.ManagedControlPlaneProduction) {
		t.Error("only production to development reduces availability")
	}
}
