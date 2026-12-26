// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	recoveryPairID         = "5d0c0000-0000-4000-8000-000000000001"
	recoveryPrimaryCluster = "0b6f1d2e-1111-4222-8333-944445555666"
	recoveryStandbyCluster = "0b6f1d2e-2222-4222-8333-944445555666"
	recoveryRecordID       = "0b6f1d2e-3333-4222-8333-944445555666"
)

type disasterRecoveryFake struct {
	*routeFake
	isOff   bool
	pair    map[string]any
	creates int
	deletes int
}

func newDisasterRecoveryFake(t *testing.T) *disasterRecoveryFake {
	fake := &disasterRecoveryFake{routeFake: newRouteFake(t)}
	const base = "/api/v1/org/disaster-recovery/pairs"
	isRefused := func(writer http.ResponseWriter, needsPair bool) bool {
		if fake.isOff {
			writeJSON(t, writer, http.StatusForbidden, map[string]any{"detail": "Disaster recovery is not enabled for this organisation."})
			return true
		}
		if needsPair && fake.pair == nil {
			writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "Disaster recovery pair not found"})
			return true
		}
		return false
	}
	fake.handle("GET "+base, func(writer http.ResponseWriter, _ *http.Request) {
		if isRefused(writer, false) {
			return
		}
		pairs := []any{}
		if fake.pair != nil {
			pairs = append(pairs, fake.pair)
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"pairs": pairs})
	})
	fake.handle("POST "+base, func(writer http.ResponseWriter, request *http.Request) {
		if isRefused(writer, false) {
			return
		}
		if fake.pair != nil {
			writeJSON(t, writer, http.StatusConflict, map[string]any{"detail": "This stack already has a disaster recovery pair."})
			return
		}
		fake.pair = map[string]any{"dns_record_id": nil, "standby_dns_target": "", "health_check_url": "", "health_check_failure_threshold": 3}
		decodeJSON(t, request, &fake.pair)
		if _, isSent := fake.pair["automatic_failover_enabled"]; isSent {
			t.Error("automatic failover is not Terraform's to ask for")
		}
		fake.creates++
		fake.pair["id"], fake.pair["active_side"], fake.pair["primary_dns_target"], fake.pair["failed_over_at"] = recoveryPairID, "primary", "", nil
		if fake.pair["dns_record_id"] != nil {
			fake.pair["primary_dns_target"] = "primary.example.com"
		}
		fake.pair["readiness"] = map[string]any{"sync_status": "never_synced", "sync_error": "", "standby_data_as_of": nil, "recovery_point_seconds": nil,
			"latest_primary_restore_point_at": nil, "last_recovery_time_seconds": nil, "is_failover_ready": false,
			"failover_blockers": []any{"The standby has never been synced."}}
		writeJSON(t, writer, http.StatusCreated, fake.pair)
	})
	fake.handle("GET "+base+"/"+recoveryPairID, func(writer http.ResponseWriter, _ *http.Request) {
		if !isRefused(writer, true) {
			writeJSON(t, writer, http.StatusOK, fake.pair)
		}
	})
	fake.handle("DELETE "+base+"/"+recoveryPairID, func(writer http.ResponseWriter, _ *http.Request) {
		if !isRefused(writer, true) {
			fake.pair = nil
			fake.deletes++
			writer.WriteHeader(http.StatusNoContent)
		}
	})
	return fake
}

func (fake *disasterRecoveryFake) config(body string) string {
	return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_disaster_recovery_pair" "test" {
  primary_cluster_id = %q
  stack_name         = "shop"
%s
}`, recoveryPrimaryCluster, body)
}

func TestAccDisasterRecoveryPair_lifecycle(t *testing.T) {
	fake := newDisasterRecoveryFake(t)
	const address = "ankra_disaster_recovery_pair.test"
	first := fake.config(`standby_cluster_id = "` + recoveryStandbyCluster + `"`)
	second := fake.config(`standby_cluster_id = "` + recoveryStandbyCluster + `"
  dns_record_id = "` + recoveryRecordID + `"
  standby_dns_target = "standby.example.com"
  health_check_url = "https://shop.example.com/healthz"
  health_check_failure_threshold = 5`)
	allowed := strings.Replace(second, "stack_name ", "allow_replacement = true\n  stack_name ", 1)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if fake.pair != nil {
				return fmt.Errorf("the pair is still there")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: first + `
data "ankra_disaster_recovery_pair" "by_stack" {
  primary_cluster_id = ankra_disaster_recovery_pair.test.primary_cluster_id
  stack_name         = ankra_disaster_recovery_pair.test.stack_name
}
data "ankra_disaster_recovery_pair" "by_id" {
  id = ankra_disaster_recovery_pair.test.id
}`, Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(address, "health_check_failure_threshold", "3"),
				resource.TestCheckResourceAttr(address, "active_side", "primary"),
				resource.TestCheckResourceAttr("data.ankra_disaster_recovery_pair.by_stack", "id", recoveryPairID),
				resource.TestCheckResourceAttr("data.ankra_disaster_recovery_pair.by_id", "sync_status", "never_synced"),
				resource.TestCheckResourceAttr("data.ankra_disaster_recovery_pair.by_id", "is_failover_ready", "false"),
				resource.TestCheckResourceAttr("data.ankra_disaster_recovery_pair.by_id", "failover_blockers.#", "1"),
			)},
			{Config: second, ExpectError: regexp.MustCompile(`(?s)replaces the disaster recovery pair.*never\s+synced.*A\s+sync\s+is\s+refused`)},
			{Config: allowed, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(address, plancheck.ResourceActionDestroyBeforeCreate)}},
				Check: resource.TestCheckResourceAttr(address, "primary_dns_target", "primary.example.com")},
			{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateId: recoveryPairID, ImportStateVerifyIgnore: []string{"allow_replacement"}},
			{Config: second, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)}}},
			{PreConfig: func() { fake.pair["active_side"] = "standby" }, Config: second,
				Check: resource.TestCheckResourceAttr(address, "active_side", "standby")},
			{Config: second, PlanOnly: true},
			{PreConfig: func() { fake.isOff = true }, Config: second, ExpectError: regexp.MustCompile("not enabled for this")},
			{PreConfig: func() { fake.isOff = false }, Config: second, PlanOnly: true},
			{PreConfig: func() { fake.pair = nil }, Config: second, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(address, plancheck.ResourceActionCreate)}}},
		},
	})
}

func TestAccDisasterRecoveryPair_refusals(t *testing.T) {
	fake := newDisasterRecoveryFake(t)
	fake.pair = map[string]any{"id": recoveryPairID, "primary_cluster_id": recoveryPrimaryCluster, "stack_name": "other"}
	standby := `standby_cluster_id = "` + recoveryStandbyCluster + `"
`
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: fake.config(`standby_cluster_id = "` + recoveryPrimaryCluster + `"`), ExpectError: regexp.MustCompile("different cluster")},
			{Config: fake.config(standby + `standby_dns_target = "standby.example.com"`), ExpectError: regexp.MustCompile("Incomplete DNS settings")},
			{Config: fake.config(standby + `health_check_url = "http://shop.example.com"`), ExpectError: regexp.MustCompile("https URL")},
			{Config: fake.config(standby), ExpectError: regexp.MustCompile(`terraform\s+import`)},
			{Config: fake.providerBlock() + `data "ankra_disaster_recovery_pair" "test" { stack_name = "shop" }`, ExpectError: regexp.MustCompile("Ambiguous lookup")},
			{Config: fake.providerBlock() + `data "ankra_disaster_recovery_pair" "test" {
  primary_cluster_id = "` + recoveryPrimaryCluster + `"
  stack_name = "shop"
}`, ExpectError: regexp.MustCompile(`has no disaster\s+recovery pair`)},
		},
	})
	if fake.creates != 0 || fake.deletes != 0 {
		t.Fatalf("a refused configuration changed the platform: %d creates, %d deletes", fake.creates, fake.deletes)
	}
}

func TestAccDisasterRecoveryPair_failedOver(t *testing.T) {
	fake := newDisasterRecoveryFake(t)
	first := fake.config(`standby_cluster_id = "` + recoveryStandbyCluster + `"
  allow_replacement = true`)
	changed := fake.config(`standby_cluster_id = "` + recoveryStandbyCluster + `"
  allow_replacement = true
  health_check_url = "https://shop.example.com/healthz"`)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		// The failover happens after the state was written, and -refresh=false
		// keeps it out of the state: only a fresh read can see it.
		AdditionalCLIOptions: &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: first},
			{PreConfig: func() { fake.pair["active_side"] = "standby" }, Config: changed, ExpectError: regexp.MustCompile("cannot be replaced")},
			{Config: first, Destroy: true},
		},
	})
	if fake.creates != 1 || fake.deletes != 1 {
		t.Fatalf("the pair was replaced after a failover: %d creates, %d deletes", fake.creates, fake.deletes)
	}
}

func TestDisasterRecoveryPairStackName(t *testing.T) {
	response := &frameworkresource.SchemaResponse{}
	NewDisasterRecoveryPairResource().Schema(t.Context(), frameworkresource.SchemaRequest{}, response)
	stackName, isString := response.Schema.Attributes["stack_name"].(schema.StringAttribute)
	if !isString {
		t.Fatal("stack_name is not a string attribute")
	}
	for name, testCase := range map[string]struct {
		value     types.String
		isRefused bool
	}{
		"a name":                {value: types.StringValue("shop")},
		"a name with a capital": {value: types.StringValue("Shop v2")},
		"a long name":           {value: types.StringValue(strings.Repeat("a", 300))},
		"unknown":               {value: types.StringUnknown()},
		"empty":                 {value: types.StringValue(""), isRefused: true},
		"only a space":          {value: types.StringValue(" "), isRefused: true},
		"a space around it":     {value: types.StringValue("shop "), isRefused: true},
	} {
		t.Run(name, func(t *testing.T) {
			result := &validator.StringResponse{}
			for _, check := range stackName.Validators {
				check.ValidateString(t.Context(), validator.StringRequest{Path: path.Root("stack_name"), ConfigValue: testCase.value}, result)
			}
			if result.Diagnostics.HasError() != testCase.isRefused {
				t.Fatalf("refused = %t: %v", result.Diagnostics.HasError(), result.Diagnostics)
			}
		})
	}
}

func TestAccDisasterRecoveryPair_upperCaseIDs(t *testing.T) {
	fake := newDisasterRecoveryFake(t)
	upper := "0B6F1D2E-2222-4222-8333-944445555666"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: fake.config(`standby_cluster_id = "` + upper + `"`), ExpectError: regexp.MustCompile("Invalid standby_cluster_id")},
			{Config: fake.config(`standby_cluster_id = "` + recoveryStandbyCluster + `"
  standby_dns_target = "standby.example.com"
  dns_record_id = "` + upper + `"`), ExpectError: regexp.MustCompile("Invalid dns_record_id")},
			{Config: strings.Replace(fake.config(`standby_cluster_id = "`+recoveryStandbyCluster+`"`), recoveryPrimaryCluster, upper, 1),
				ExpectError: regexp.MustCompile("Invalid primary_cluster_id")},
		},
	})
	if fake.creates != 0 {
		t.Fatalf("a refused configuration created %d pairs", fake.creates)
	}
}
