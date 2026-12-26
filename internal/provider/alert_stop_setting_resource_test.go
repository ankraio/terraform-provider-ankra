// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const alertStopFakeCluster = "0b6f1d2e-1111-4222-8333-944445555666"

type alertStopFakeSetting struct {
	OnStop       string `json:"on_stop"`
	QuietMinutes *int   `json:"quiet_minutes"`
}

// alertStopFake mirrors the stop setting routes (cluster
// go/internal/alertsapi/handlers_stop_policy.go). The organisation's own
// setting has no removal.
type alertStopFake struct {
	*routeFake
	organisation *alertStopFakeSetting
	environments map[string]alertStopFakeSetting
	cluster      *alertStopFakeSetting
	isGone       bool
	writes       int
}

func newAlertStopFake(t *testing.T) *alertStopFake {
	t.Helper()
	fake := &alertStopFake{routeFake: newRouteFake(t), environments: map[string]alertStopFakeSetting{}}
	base := "/api/v1/org/alerts/stop-policy"
	quietMinutes := 15
	platformDefault := alertStopFakeSetting{OnStop: "close", QuietMinutes: &quietMinutes}
	effective := func(setting alertStopFakeSetting, source string) map[string]any {
		return map[string]any{"on_stop": setting.OnStop, "quiet_minutes": setting.QuietMinutes, "source": source, "environment": nil}
	}
	writePolicy := func(writer http.ResponseWriter) {
		organisation := effective(platformDefault, "default")
		if fake.organisation != nil {
			organisation = effective(*fake.organisation, "organisation")
		}
		environments := []map[string]any{}
		for environment, setting := range fake.environments {
			environments = append(environments, map[string]any{"environment": environment, "on_stop": setting.OnStop,
				"quiet_minutes": setting.QuietMinutes, "cluster_count": 1, "updated_at": "2026-12-26T12:00:00Z"})
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"organisation": organisation, "default": effective(platformDefault, "default"),
			"environments": environments, "clusters": []any{}, "environment_labels": []any{}})
	}
	decode := func(writer http.ResponseWriter, request *http.Request, into any, setting *alertStopFakeSetting) bool {
		decodeJSON(t, request, into)
		if (setting.OnStop == "close") != (setting.QuietMinutes != nil) {
			writeJSON(t, writer, http.StatusBadRequest, map[string]any{"detail": "quiet_minutes does not fit on_stop"})
			return false
		}
		fake.writes++
		return true
	}
	fake.handle("GET "+base, func(writer http.ResponseWriter, _ *http.Request) { writePolicy(writer) })
	fake.handle("PUT "+base, func(writer http.ResponseWriter, request *http.Request) {
		var setting alertStopFakeSetting
		if decode(writer, request, &setting, &setting) {
			fake.organisation = &setting
			writePolicy(writer)
		}
	})
	fake.handle("PUT "+base+"/environments", func(writer http.ResponseWriter, request *http.Request) {
		var body struct {
			alertStopFakeSetting
			Environment string `json:"environment"`
		}
		if decode(writer, request, &body, &body.alertStopFakeSetting) {
			fake.environments[strings.ToLower(body.Environment)] = body.alertStopFakeSetting
			writePolicy(writer)
		}
	})
	fake.handle("DELETE "+base+"/environments", func(writer http.ResponseWriter, request *http.Request) {
		delete(fake.environments, strings.ToLower(request.URL.Query().Get("environment")))
		writePolicy(writer)
	})
	serveCluster := func(writer http.ResponseWriter) {
		current := effective(platformDefault, "default")
		if fake.cluster != nil {
			current = effective(*fake.cluster, "cluster")
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"cluster_id": alertStopFakeCluster, "environment": nil, "effective": current,
			"inherited": effective(platformDefault, "default")})
	}
	clusterHandler := func(serve func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(writer http.ResponseWriter, request *http.Request) {
			if fake.isGone {
				writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "Cluster not found"})
				return
			}
			serve(writer, request)
		}
	}
	fake.handle("GET "+base+"/clusters/{cluster_id}", clusterHandler(func(writer http.ResponseWriter, _ *http.Request) { serveCluster(writer) }))
	fake.handle("PUT "+base+"/clusters/{cluster_id}", clusterHandler(func(writer http.ResponseWriter, request *http.Request) {
		var setting alertStopFakeSetting
		if decode(writer, request, &setting, &setting) {
			fake.cluster = &setting
			serveCluster(writer)
		}
	}))
	fake.handle("DELETE "+base+"/clusters/{cluster_id}", clusterHandler(func(writer http.ResponseWriter, _ *http.Request) {
		fake.cluster = nil
		serveCluster(writer)
	}))
	return fake
}

func alertStopConfig(fake *alertStopFake, scope string, setting string) string {
	return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_alert_stop_setting" "test" {
  %s
  %s
}
`, scope, setting)
}

func TestAccAlertStopSettingLifecycle(t *testing.T) {
	const keepOpen = `on_stop = "keep_open"`
	const closeAfterHour = "on_stop = \"close\"\n  quiet_minutes = 60"
	for scopeName, scope := range map[string]struct{ attribute, importID string }{
		"organisation": {"", "organisation"},
		"environment":  {`environment = "Production"`, "environment/Production"},
		"cluster":      {`cluster_id = "` + alertStopFakeCluster + `"`, "cluster/" + alertStopFakeCluster},
	} {
		t.Run(scopeName, func(t *testing.T) {
			fake := newAlertStopFake(t)
			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				CheckDestroy: func(_ *terraform.State) error {
					if len(fake.environments) != 0 || fake.cluster != nil {
						return fmt.Errorf("destroy left %v %v", fake.environments, fake.cluster)
					}
					if fake.organisation != nil && (fake.organisation.OnStop != "close" || *fake.organisation.QuietMinutes != 15) {
						return fmt.Errorf("destroy must write the default over the organisation's own setting, left %+v", fake.organisation)
					}
					return nil
				},
				Steps: []resource.TestStep{
					{
						Config: alertStopConfig(fake, scope.attribute, keepOpen),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr("ankra_alert_stop_setting.test", "id", scope.importID),
							resource.TestCheckNoResourceAttr("ankra_alert_stop_setting.test", "quiet_minutes"),
						),
					},
					{
						Config: alertStopConfig(fake, scope.attribute, closeAfterHour),
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction("ankra_alert_stop_setting.test", plancheck.ResourceActionUpdate)}},
						Check: resource.TestCheckResourceAttr("ankra_alert_stop_setting.test", "quiet_minutes", "60"),
					},
					{ResourceName: "ankra_alert_stop_setting.test", ImportState: true, ImportStateId: scope.importID, ImportStateVerify: true},
					{
						PreConfig: func() {
							fake.organisation, fake.cluster = nil, nil
							clear(fake.environments)
						},
						Config: alertStopConfig(fake, scope.attribute, closeAfterHour),
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction("ankra_alert_stop_setting.test", plancheck.ResourceActionCreate)}},
					},
				},
			})
		})
	}
}

func TestAccAlertStopSettingCreateOverStored(t *testing.T) {
	fake := newAlertStopFake(t)
	quietMinutes, defaultMinutes := 60, 15
	fake.cluster = &alertStopFakeSetting{OnStop: "close", QuietMinutes: &quietMinutes}
	cluster := `cluster_id = "` + alertStopFakeCluster + `"`
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: alertStopConfig(fake, cluster, `on_stop = "keep_open"`), ExpectError: regexp.MustCompile(`close\s+after\s+60\s+quiet\s+minutes\s+->\s+keep_open`)},
			{
				Config: alertStopConfig(fake, cluster, "on_stop = \"close\"\n  quiet_minutes = 60"),
				Check: func(_ *terraform.State) error {
					if fake.writes != 0 {
						return fmt.Errorf("adopting a matching setting must not write it, wrote %d times", fake.writes)
					}
					return nil
				},
			},
			{
				PreConfig: func() { fake.isGone = true },
				Config:    alertStopConfig(fake, cluster, "on_stop = \"close\"\n  quiet_minutes = 60"),
				PlanOnly:  true, ExpectNonEmptyPlan: true,
			},
			{
				// What a destroy leaves behind is no setting a create must refuse.
				PreConfig: func() {
					fake.isGone = false
					fake.organisation = &alertStopFakeSetting{OnStop: "close", QuietMinutes: &defaultMinutes}
				},
				Config: alertStopConfig(fake, "", `on_stop = "keep_open"`),
			},
		},
	})
}

func TestAccAlertStopSettingRefusals(t *testing.T) {
	fake := newAlertStopFake(t)
	both := "environment = \"production\"\n  cluster_id = \"" + alertStopFakeCluster + "\""
	steps := []resource.TestStep{}
	for _, refusal := range []struct{ scope, setting, expected string }{
		{"", `on_stop = "close"`, `close needs quiet_minutes`},
		{"", "on_stop = \"keep_open\"\n  quiet_minutes = 10", `quiet_minutes needs on_stop close`},
		{"", "on_stop = \"close\"\n  quiet_minutes = 4", `(?s)5.*1440`},
		{both, `on_stop = "keep_open"`, `environment conflicts with cluster_id`},
	} {
		steps = append(steps, resource.TestStep{Config: alertStopConfig(fake, refusal.scope, refusal.setting), ExpectError: regexp.MustCompile(refusal.expected)})
	}
	steps = append(steps, resource.TestStep{
		Config: alertStopConfig(fake, "", `on_stop = "keep_open"`), ResourceName: "ankra_alert_stop_setting.test",
		ImportState: true, ImportStateId: "production", ExpectError: regexp.MustCompile(`Invalid import id`),
	})
	resource.ParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
}
