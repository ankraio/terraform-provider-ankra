// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	serviceAlertFakeInstance    = "5c000000-0000-4000-8000-000000000001"
	serviceAlertFakeDestination = "5d000000-0000-4000-8000-000000000001"
)

// serviceAlertFake mirrors the service alert routes (cluster
// go/internal/alertsapi/handlers_service_alerts.go), "Not Found" while the
// organisation's flag is off included.
type serviceAlertFake struct {
	*routeFake
	alerts     map[string]map[string]any
	created    int
	lastWrite  map[string]any
	isDisabled bool
	isGone     bool
}

func newServiceAlertFake(t *testing.T) *serviceAlertFake {
	t.Helper()
	fake := &serviceAlertFake{routeFake: newRouteFake(t), alerts: map[string]map[string]any{}}
	base := "/api/v1/org/service-admission/instances/{instance_id}/alerts"
	guard := func(serve http.HandlerFunc) http.HandlerFunc {
		return func(writer http.ResponseWriter, request *http.Request) {
			switch {
			case fake.isDisabled:
				writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "Not Found"})
			case fake.isGone || request.PathValue("instance_id") != serviceAlertFakeInstance:
				writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "Service not found"})
			default:
				serve(writer, request)
			}
		}
	}
	apply := func(alert map[string]any, request *http.Request) {
		fake.lastWrite = map[string]any{}
		decodeJSON(t, request, &fake.lastWrite)
		alert["name"] = fake.lastWrite["name"]
		alert["condition"] = fake.lastWrite["condition"]
		if severity, isSet := fake.lastWrite["severity"]; isSet {
			alert["severity"] = severity
		}
		sendTo := []map[string]any{}
		destinationIDs, _ := fake.lastWrite["send_to"].([]any)
		for _, destinationID := range destinationIDs {
			sendTo = append(sendTo, map[string]any{"integration_id": destinationID, "type": "slack", "label": "#ops"})
		}
		alert["send_to"] = sendTo
	}
	fake.handle("GET "+base, guard(func(writer http.ResponseWriter, _ *http.Request) {
		alerts := []any{map[string]any{"alert_id": "5e000000-0000-4000-8000-0000000000ff", "own": false, "name": "Every service", "condition": nil, "send_to": []any{}}}
		for _, alert := range fake.alerts {
			alerts = append(alerts, alert)
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"alerts": alerts, "truncated": false, "limit": 100})
	}))
	fake.handle("POST "+base, guard(func(writer http.ResponseWriter, request *http.Request) {
		fake.created++
		alertID := fmt.Sprintf("5e000000-0000-4000-8000-%012d", fake.created)
		alert := map[string]any{"alert_id": alertID, "rule_id": "5f000000-0000-4000-8000-000000000001", "own": true, "enabled": true, "severity": "warning"}
		apply(alert, request)
		if alert["name"] == "taken" {
			writeJSON(t, writer, http.StatusConflict, map[string]any{"detail": "An alert named taken already exists for this service."})
			return
		}
		fake.alerts[alertID] = alert
		writeJSON(t, writer, http.StatusCreated, alert)
	}))
	alertHandler := func(serve func(http.ResponseWriter, *http.Request, map[string]any)) http.HandlerFunc {
		return guard(func(writer http.ResponseWriter, request *http.Request) {
			alert := fake.alerts[request.PathValue("alert_id")]
			if alert == nil {
				writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "Alert not found"})
				return
			}
			serve(writer, request, alert)
		})
	}
	fake.handle("PUT "+base+"/{alert_id}", alertHandler(func(writer http.ResponseWriter, request *http.Request, alert map[string]any) {
		apply(alert, request)
		writeJSON(t, writer, http.StatusOK, alert)
	}))
	fake.handle("DELETE "+base+"/{alert_id}", alertHandler(func(writer http.ResponseWriter, request *http.Request, _ map[string]any) {
		delete(fake.alerts, request.PathValue("alert_id"))
		writeJSON(t, writer, http.StatusOK, map[string]any{"success": true})
	}))
	return fake
}

func serviceAlertConfig(fake *serviceAlertFake, name string, condition string, severity string) string {
	return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_service_alert" "test" {
  instance_id = %q
  name        = %q
  condition   = { %s }
  send_to     = [%q]
  %s
}
`, serviceAlertFakeInstance, name, condition, serviceAlertFakeDestination, severity)
}

func TestAccServiceAlertLifecycle(t *testing.T) {
	const notAnswering = `signal = "not_answering", hold_minutes = 5`
	const diskAbove = `signal = "disk_above", hold_minutes = 10, threshold_percent = 85`
	fake := newServiceAlertFake(t)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if len(fake.alerts) != 0 {
				return fmt.Errorf("destroy left %v", fake.alerts)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: serviceAlertConfig(fake, "Down", notAnswering, `severity = "critical"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_service_alert.test", "severity", "critical"),
					resource.TestCheckResourceAttr("ankra_service_alert.test", "enabled", "true"),
					resource.TestCheckNoResourceAttr("ankra_service_alert.test", "condition.threshold_percent"),
				),
			},
			{
				Config: serviceAlertConfig(fake, "Disk", diskAbove, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("ankra_service_alert.test", plancheck.ResourceActionUpdate)}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_service_alert.test", "severity", "critical"),
					func(_ *terraform.State) error {
						if _, isSent := fake.lastWrite["severity"]; isSent {
							return fmt.Errorf("an unset severity must be left out, so the platform keeps the stored one")
						}
						return nil
					},
				),
			},
			{
				ResourceName: "ankra_service_alert.test", ImportState: true, ImportStateVerify: true,
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					return serviceAlertFakeInstance + "/" + state.RootModule().Resources["ankra_service_alert.test"].Primary.ID, nil
				},
			},
			{
				PreConfig: func() { clear(fake.alerts) },
				Config:    serviceAlertConfig(fake, "Disk", diskAbove, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("ankra_service_alert.test", plancheck.ResourceActionCreate)}},
			},
			{
				PreConfig:   func() { fake.isDisabled = true },
				Config:      serviceAlertConfig(fake, "Disk", diskAbove, ""),
				ExpectError: regexp.MustCompile(`Service\s+alerts\s+are\s+off`),
			},
			{
				PreConfig:        func() { fake.isDisabled = false },
				Config:           serviceAlertConfig(fake, "Disk", diskAbove, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				PreConfig: func() { fake.isGone = true },
				Config:    serviceAlertConfig(fake, "Disk", diskAbove, ""),
				PlanOnly:  true, ExpectNonEmptyPlan: true,
			},
			{
				PreConfig:        func() { fake.isGone = false },
				Config:           serviceAlertConfig(fake, "Disk", diskAbove, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

func TestAccServiceAlertRefusals(t *testing.T) {
	fake := newServiceAlertFake(t)
	steps := []resource.TestStep{}
	for _, refusal := range []struct{ name, condition, expected string }{
		{"Disk", `signal = "disk_above", hold_minutes = 5`, `disk_above needs threshold_percent`},
		{"Down", `signal = "not_answering", hold_minutes = 5, threshold_percent = 80`, `threshold_percent needs signal disk_above`},
		{"Down", `signal = "slow", hold_minutes = 5`, `not_answering`},
		{"Down", `signal = "not_answering", hold_minutes = 61`, `60`},
		{"taken", `signal = "backup_failed", hold_minutes = 5`, `already\s+exists`},
	} {
		steps = append(steps, resource.TestStep{Config: serviceAlertConfig(fake, refusal.name, refusal.condition, ""), ExpectError: regexp.MustCompile(refusal.expected)})
	}
	resource.ParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
}
