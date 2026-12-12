// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	operationsFakeApplicationID = "a1b2c3d4-0000-4000-8000-000000000001"
	operationsFakeEnvironmentID = "e1e2e3e4-0000-4000-8000-000000000002"
	operationsFakeRepositoryID  = "r1r2r3r4-0000-4000-8000-000000000003"
)

// applicationOperationsFake mirrors the application operation routes
// (go/internal/appsapi): autonomy layers are replaced whole and refused when
// the expected layer is stale, the setup auto-merge write needs an
// organisation admin, and operating expectations are adopted over the
// current revision.
type applicationOperationsFake struct {
	*routeFake
	applicationLayer   map[string]any
	environmentLayers  map[string]any
	layerWrites        []map[string]any
	beforeLayerWrite   func()
	autoFixBuilds      bool
	setupAutoMerge     any
	setupWrites        int
	notAdmin           bool
	environmentName    string
	renames            int
	expectations       map[string]any
	revision           int
	databaseBackup     bool
	applicationMode    any
	workspaceProfiles  json.RawMessage
	environmentMissing bool
	autoFixWrites      int
	backupWrites       int
	provenanceWrites   int
	profileWrites      int
	expectationWrites  int
}

func newApplicationOperationsFake(t *testing.T) *applicationOperationsFake {
	fake := &applicationOperationsFake{routeFake: newRouteFake(t), autoFixBuilds: true, environmentName: "prod-eu",
		environmentLayers: map[string]any{}, workspaceProfiles: json.RawMessage(`{}`)}
	base := "/api/v1/org/applications/{application_id}"
	known := func(writer http.ResponseWriter, request *http.Request) bool {
		if request.PathValue("application_id") != operationsFakeApplicationID {
			writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "Application not found"})
			return false
		}
		return true
	}
	storeLayer := func(writer http.ResponseWriter, request *http.Request, stored any, keep func(map[string]any)) {
		var body map[string]any
		decodeJSON(t, request, &body)
		if _, isNamed := body["expected"]; !isNamed {
			t.Errorf("an autonomy layer write without expected is unconditional on the platform: %v", body)
			writeJSON(t, writer, http.StatusUnprocessableEntity, map[string]any{"detail": "expected is required"})
			return
		}
		expected, _ := json.Marshal(body["expected"])
		current, _ := json.Marshal(stored)
		if string(expected) != string(current) {
			writeJSON(t, writer, http.StatusConflict, map[string]any{"detail": "The stored layer changed since it was read."})
			return
		}
		fake.layerWrites = append(fake.layerWrites, body)
		layer := map[string]any{"level": body["level"], "areas": body["areas"], "limits": body["limits"], "widened_by_admin": false}
		keep(layer)
		writeJSON(t, writer, http.StatusOK, layer)
	}
	fake.handle("GET "+base+"/autonomy", func(writer http.ResponseWriter, request *http.Request) {
		if known(writer, request) {
			writeJSON(t, writer, http.StatusOK, map[string]any{"application_id": operationsFakeApplicationID, "read_state": "ok",
				"layers": map[string]any{"application": fake.applicationLayer, "environments": fake.environmentLayers}})
		}
	})
	changeBeforeWrite := func() {
		if change := fake.beforeLayerWrite; change != nil {
			fake.beforeLayerWrite = nil
			change()
		}
	}
	fake.handle("PUT "+base+"/autonomy", func(writer http.ResponseWriter, request *http.Request) {
		changeBeforeWrite()
		var stored any
		if fake.applicationLayer != nil {
			stored = fake.applicationLayer
		}
		storeLayer(writer, request, stored, func(layer map[string]any) { fake.applicationLayer = layer })
	})
	fake.handle("PUT "+base+"/environments/{environment_id}/autonomy", func(writer http.ResponseWriter, request *http.Request) {
		changeBeforeWrite()
		environmentID := request.PathValue("environment_id")
		storeLayer(writer, request, fake.environmentLayers[environmentID], func(layer map[string]any) { fake.environmentLayers[environmentID] = layer })
	})
	fake.handle("GET "+base+"/auto-fix-builds", func(writer http.ResponseWriter, request *http.Request) {
		if known(writer, request) {
			writeJSON(t, writer, http.StatusOK, map[string]any{"enabled": fake.autoFixBuilds})
		}
	})
	fake.handle("PUT "+base+"/auto-fix-builds", func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]any
		decodeJSON(t, request, &body)
		fake.autoFixBuilds, _ = body["enabled"].(bool)
		fake.autoFixWrites++
		writeJSON(t, writer, http.StatusOK, map[string]any{"enabled": fake.autoFixBuilds})
	})
	setupView := func() map[string]any {
		return map[string]any{"enabled": fake.setupAutoMerge, "organisation_enabled": true, "effective": fake.setupAutoMerge == nil || fake.setupAutoMerge == true}
	}
	fake.handle("GET "+base+"/auto-merge-setup-pull-requests", func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, setupView())
	})
	fake.handle("PUT "+base+"/auto-merge-setup-pull-requests", func(writer http.ResponseWriter, request *http.Request) {
		if fake.notAdmin {
			writeJSON(t, writer, http.StatusForbidden, map[string]any{"detail": "Only organisation administrators can change this."})
			return
		}
		var body map[string]any
		decodeJSON(t, request, &body)
		fake.setupAutoMerge = body["enabled"]
		fake.setupWrites++
		writeJSON(t, writer, http.StatusOK, setupView())
	})
	fake.handle("GET "+base+"/environments", func(writer http.ResponseWriter, request *http.Request) {
		if !known(writer, request) {
			return
		}
		environments := []any{}
		if !fake.environmentMissing {
			environments = append(environments, map[string]any{"id": operationsFakeEnvironmentID, "name": fake.environmentName, "role": "production"})
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"application_id": operationsFakeApplicationID, "read_state": "ok", "read_reason": "",
			"environments": environments})
	})
	fake.handle("PATCH "+base+"/environments/{environment_id}", func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]any
		decodeJSON(t, request, &body)
		fake.environmentName, _ = body["name"].(string)
		fake.renames++
		writeJSON(t, writer, http.StatusOK, map[string]any{"id": request.PathValue("environment_id"), "name": fake.environmentName})
	})
	expectationsView := func() map[string]any {
		var current any
		if fake.expectations != nil {
			current = map[string]any{"revision": fake.revision, "adopted_at": "2026-11-13T10:00:00Z", "adopted_by": "u", "expectations": fake.expectations}
		}
		return map[string]any{"application_id": operationsFakeApplicationID, "environment_id": operationsFakeEnvironmentID, "current": current,
			"enforcement": "expectations_only", "recovery_evidence": "unverified", "history": nil, "history_capped": false}
	}
	fake.handle("GET "+base+"/environments/{environment_id}/operating-expectations", func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, expectationsView())
	})
	fake.handle("PUT "+base+"/environments/{environment_id}/operating-expectations", func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]any
		decodeJSON(t, request, &body)
		expectedRevision, _ := body["expected_revision"].(float64)
		if int(expectedRevision) != fake.revision {
			writeJSON(t, writer, http.StatusConflict, map[string]any{"detail": "A newer revision was adopted."})
			return
		}
		delete(body, "expected_revision")
		fake.expectationWrites++
		fake.expectations = body
		fake.revision++
		writeJSON(t, writer, http.StatusOK, expectationsView())
	})
	backupsView := func() map[string]any {
		return map[string]any{"application_id": operationsFakeApplicationID, "application_name": "web", "database": map[string]any{"status": "detected"},
			"database_backup": fake.databaseBackup, "deployments": []any{}, "ready_vault_count": 1, "ready_vault_known": true, "warnings": []any{}}
	}
	fake.handle("GET "+base+"/backups", func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, backupsView())
	})
	fake.handle("PUT "+base+"/backups/database-backup", func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]any
		decodeJSON(t, request, &body)
		fake.databaseBackup, _ = body["enabled"].(bool)
		fake.backupWrites++
		writeJSON(t, writer, http.StatusOK, backupsView())
	})
	provenanceView := func() map[string]any {
		effective := "warn"
		if mode, set := fake.applicationMode.(string); set {
			effective = mode
		}
		return map[string]any{"application_id": operationsFakeApplicationID, "mode": effective, "source": "application",
			"application_mode": fake.applicationMode, "organisation_mode": nil}
	}
	fake.handle("GET "+base+"/provenance-policy", func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, provenanceView())
	})
	fake.handle("PUT "+base+"/provenance-policy", func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]any
		decodeJSON(t, request, &body)
		fake.applicationMode = body["mode"]
		fake.provenanceWrites++
		writeJSON(t, writer, http.StatusOK, provenanceView())
	})
	profilesPath := "/api/v1/org/pipeline-repositories/{repository_id}/workspace-profiles"
	fake.handle("GET "+profilesPath, func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, map[string]any{"repository_id": operationsFakeRepositoryID, "profiles": fake.workspaceProfiles})
	})
	fake.handle("PUT "+profilesPath, func(writer http.ResponseWriter, request *http.Request) {
		var body struct {
			Profiles json.RawMessage `json:"profiles"`
		}
		decodeJSON(t, request, &body)
		fake.workspaceProfiles = body.Profiles
		fake.profileWrites++
		writeJSON(t, writer, http.StatusOK, map[string]any{"repository_id": operationsFakeRepositoryID, "profiles": fake.workspaceProfiles})
	})
	return fake
}

func TestAccApplicationAutonomyLifecycle(t *testing.T) {
	fake := newApplicationOperationsFake(t)
	fake.autoFixBuilds = false
	config := func(areas, setup string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_autonomy" "web" {
  application_id                = %q
  level                         = "together"
  areas                         = %s
  limits                        = { production_downtime_seconds = 0, may_change_data = false }
  auto_fix_builds               = false
  setup_pull_request_auto_merge = %q
}
`, operationsFakeApplicationID, areas, setup)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if fake.applicationLayer == nil || fake.autoFixBuilds {
				return fmt.Errorf("destroy must leave every setting as it is")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(`{ ship_changes = "ankra_runs_it" }`, "off"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_application_autonomy.web", "id", operationsFakeApplicationID),
					resource.TestCheckResourceAttr("ankra_application_autonomy.web", "setup_pull_request_auto_merge_effective", "false"),
					func(_ *terraform.State) error {
						if len(fake.layerWrites) != 1 || fake.layerWrites[0]["expected"] != nil {
							return fmt.Errorf("the first write must expect no stored layer, wrote %v", fake.layerWrites)
						}
						return nil
					},
				),
			},
			{
				Config: config(`{ ship_changes = "together", keep_it_up = "ankra_runs_it" }`, "off"),
				Check: func(_ *terraform.State) error {
					if len(fake.layerWrites) != 2 || fake.layerWrites[1]["expected"] == nil {
						return fmt.Errorf("a change must start from the stored layer, wrote %v", fake.layerWrites)
					}
					if fake.setupWrites != 1 {
						return fmt.Errorf("an unchanged setup auto-merge must not be written again, written %d times", fake.setupWrites)
					}
					return nil
				},
			},
			{
				ResourceName:      "ankra_application_autonomy.web",
				ImportState:       true,
				ImportStateId:     operationsFakeApplicationID,
				ImportStateVerify: true,
			},
			{
				PreConfig:   func() { fake.notAdmin = true },
				Config:      config(`{ ship_changes = "together", keep_it_up = "ankra_runs_it" }`, "organisation"),
				ExpectError: regexp.MustCompile(`(?s)Unable to set setup pull request auto-merge.*organisation administrators`),
			},
			{
				Config:      config(`{ deploy_anything = "together" }`, "off"),
				ExpectError: regexp.MustCompile("Invalid area"),
			},
			{
				PreConfig: func() { fake.notAdmin = false },
				Config:    config(`{ ship_changes = "together", keep_it_up = "ankra_runs_it" }`, "off"),
			},
		},
	})
}

func TestAccApplicationEnvironmentLifecycle(t *testing.T) {
	fake := newApplicationOperationsFake(t)
	config := func(name string, budget int) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_environment" "production" {
  application_id = %q
  environment_id = %q
  name           = %q
  level          = "you_run_it"

  operating_expectations = {
    availability_percent = 99.9
    data_region          = "eu"
    recovery_minutes     = 60
    data_loss_minutes    = 15
    retention_days       = 30
    monthly_budget_cents = %d
  }
}
`, operationsFakeApplicationID, operationsFakeEnvironmentID, name, budget)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config("production", 50000),
				ExpectError: regexp.MustCompile(`(?s)Stored settings differ.*name: "prod-eu" -> "production"`),
			},
			{
				PreConfig: func() {
					if fake.renames != 0 || len(fake.layerWrites) != 0 {
						t.Errorf("a refused create must write nothing: %d renames, %v", fake.renames, fake.layerWrites)
					}
				},
				Config: config("prod-eu", 50000),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_application_environment.production", "role", "production"),
					resource.TestCheckResourceAttr("ankra_application_environment.production", "operating_expectations_revision", "1"),
					func(_ *terraform.State) error {
						if fake.renames != 0 || fake.environmentLayers[operationsFakeEnvironmentID] == nil {
							return fmt.Errorf("the create must store the layer and rename nothing: %d renames", fake.renames)
						}
						return nil
					},
				),
			},
			{
				Config: config("production", 80000),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_application_environment.production", "operating_expectations_revision", "2"),
					func(_ *terraform.State) error {
						if fake.renames != 1 || len(fake.layerWrites) != 1 {
							return fmt.Errorf("only the changed expectations may be written: %d renames, %d layer writes", fake.renames, len(fake.layerWrites))
						}
						return nil
					},
				),
			},
			{
				ResourceName:            "ankra_application_environment.production",
				ImportState:             true,
				ImportStateId:           operationsFakeApplicationID + "/" + operationsFakeEnvironmentID,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"operating_expectations"},
			},
			{
				PreConfig: func() { fake.environmentMissing = true },
				Config:    config("production", 80000),
				ExpectError: regexp.MustCompile(
					`(?s)Environment not found.*no environment`),
			},
		},
	})
}

func TestAccApplicationBackupProvenanceAndWorkspaceProfiles(t *testing.T) {
	fake := newApplicationOperationsFake(t)
	fake.databaseBackup = true
	config := func(mode, image string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_database_backup" "web" {
  application_id = %[1]q
  enabled        = true
}

resource "ankra_application_provenance_policy" "web" {
  application_id = %[1]q
  mode           = %[2]q
}

resource "ankra_pipeline_workspace_profiles" "web" {
  repository_id = %[3]q
  profiles_json = jsonencode({ default = { image = %[4]q, volume_size = "20Gi" } })
}
`, operationsFakeApplicationID, mode, operationsFakeRepositoryID, image)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if string(fake.workspaceProfiles) != "{}" {
				return fmt.Errorf("destroy must clear the workspace profiles, found %s", fake.workspaceProfiles)
			}
			if !fake.databaseBackup || fake.applicationMode != "enforce" {
				return fmt.Errorf("destroy must leave the backup default and the provenance mode as they are")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config("warn", "ghcr.io/ankraio/workspace:1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_application_database_backup.web", "database_status", "detected"),
					resource.TestCheckResourceAttr("ankra_application_provenance_policy.web", "effective_mode", "warn"),
				),
			},
			{
				Config: config("enforce", "ghcr.io/ankraio/workspace:2"),
				Check:  resource.TestCheckResourceAttr("ankra_application_provenance_policy.web", "mode", "enforce"),
			},
			{
				ResourceName:      "ankra_pipeline_workspace_profiles.web",
				ImportState:       true,
				ImportStateId:     operationsFakeRepositoryID,
				ImportStateVerify: true,
			},
			{
				PreConfig: func() { fake.applicationMode = nil },
				Config:    config("enforce", "ghcr.io/ankraio/workspace:2"),
				Check: func(_ *terraform.State) error {
					if fake.applicationMode != "enforce" {
						return fmt.Errorf("a mode cleared outside Terraform must be set again")
					}
					return nil
				},
			},
		},
	})
}

func TestAccApplicationAutonomyRefusesToDropAStoredLayer(t *testing.T) {
	fake := newApplicationOperationsFake(t)
	fake.applicationLayer = map[string]any{"level": "together", "areas": map[string]any{}, "limits": map[string]any{"may_change_data": false},
		"widened_by_admin": false}
	config := func(level, limits string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_autonomy" "web" {
  application_id = %q
  level          = %q
%s
}
`, operationsFakeApplicationID, level, limits)
	}
	nothingWritten := func() {
		if len(fake.layerWrites) != 0 || fake.applicationLayer["level"] != "together" {
			t.Errorf("a refused create must write nothing: %v, stored %v", fake.layerWrites, fake.applicationLayer)
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config("ankra_runs_it", ""),
				ExpectError: regexp.MustCompile(`(?s)Stored settings differ.*level: "together" -> "ankra_runs_it".*limits\.may_change_data: false -> \(not set\).*terraform\s+import`),
			},
			{
				PreConfig:   nothingWritten,
				Config:      config("ankra_runs_it", "  limits = { may_change_data = false }"),
				ExpectError: regexp.MustCompile(`(?s)Stored settings differ.*level: "together" -> "ankra_runs_it"`),
			},
			{
				PreConfig: nothingWritten,
				Config:    config("together", "  limits = { may_change_data = false }"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_application_autonomy.web", "level", "together"),
					resource.TestCheckResourceAttr("ankra_application_autonomy.web", "widened_by_admin", "false"),
					func(_ *terraform.State) error {
						if len(fake.layerWrites) != 0 || fake.autoFixWrites != 0 || fake.setupWrites != 0 {
							return fmt.Errorf("a create that matches what is stored must adopt it without writing: %v", fake.layerWrites)
						}
						return nil
					},
				),
			},
		},
	})
}

func autonomyStoredLayer(areas, limits map[string]any) map[string]any {
	return map[string]any{"level": "together", "areas": areas, "limits": limits, "widened_by_admin": false}
}

func TestAccApplicationAutonomyRefusesToDropAStoredAreaOrLimit(t *testing.T) {
	fake := newApplicationOperationsFake(t)
	fake.applicationLayer = autonomyStoredLayer(map[string]any{"keep_it_safe": "you_run_it", "ship_changes": "ankra_runs_it"},
		map[string]any{"production_downtime_seconds": 0, "may_change_data": false})
	config := func(areas, limits string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_autonomy" "web" {
  application_id  = %q
  level           = "together"
  areas           = %s
  limits          = %s
  auto_fix_builds = true
}
`, operationsFakeApplicationID, areas, limits)
	}
	nothingWritten := func() {
		if len(fake.layerWrites) != 0 || !fake.autoFixBuilds {
			t.Errorf("a refused create must write nothing: %v, automatic build fixing %v", fake.layerWrites, fake.autoFixBuilds)
		}
	}
	everyArea := `{ ship_changes = "ankra_runs_it", keep_it_safe = "you_run_it" }`
	everyLimit := `{ production_downtime_seconds = 0, may_change_data = false }`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(`{ ship_changes = "ankra_runs_it" }`, everyLimit),
				ExpectError: regexp.MustCompile(
					`(?s)Stored settings differ.*areas\.keep_it_safe: "you_run_it" -> \(not set\).*terraform\s+import`),
			},
			{
				PreConfig: nothingWritten,
				Config:    config(everyArea, `{ may_change_data = false }`),
				ExpectError: regexp.MustCompile(
					`(?s)Stored settings differ.*limits\.production_downtime_seconds: 0 -> \(not set\).*terraform\s+import`),
			},
			{
				PreConfig: nothingWritten,
				Config:    config(everyArea, everyLimit),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_application_autonomy.web", "areas.keep_it_safe", "you_run_it"),
					resource.TestCheckResourceAttr("ankra_application_autonomy.web", "limits.production_downtime_seconds", "0"),
					func(_ *terraform.State) error {
						if len(fake.layerWrites) != 0 || fake.autoFixWrites != 0 {
							return fmt.Errorf("a create that matches what is stored must adopt it without writing: %v", fake.layerWrites)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccApplicationAutonomyUpdateRefusesAnAreaStoredAfterTheLastRead(t *testing.T) {
	fake := newApplicationOperationsFake(t)
	config := func(areas string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_autonomy" "web" {
  application_id = %q
  level          = "together"
  areas          = %s
  limits         = { may_change_data = false }
}
`, operationsFakeApplicationID, areas)
	}
	changedElsewhere := autonomyStoredLayer(map[string]any{"ship_changes": "together", "keep_it_safe": "you_run_it"},
		map[string]any{"may_change_data": false, "production_downtime_seconds": 0})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config(`{ ship_changes = "together" }`)},
			{
				PreConfig:   func() { fake.beforeLayerWrite = func() { fake.applicationLayer = changedElsewhere } },
				Config:      config(`{ ship_changes = "ankra_runs_it" }`),
				ExpectError: regexp.MustCompile(`(?s)Unable to set who runs it.*stored\s+layer\s+changed`),
			},
			{
				PreConfig: func() {
					areas, _ := fake.applicationLayer["areas"].(map[string]any)
					if len(fake.layerWrites) != 1 || areas["keep_it_safe"] != "you_run_it" {
						t.Errorf("an area stored after the last read must survive, stored %v", fake.applicationLayer)
					}
				},
				Config: config(`{ ship_changes = "ankra_runs_it" }`),
			},
		},
	})
}

func TestAccApplicationEnvironmentRefusesToDropAStoredAreaOrLimit(t *testing.T) {
	fake := newApplicationOperationsFake(t)
	fake.environmentLayers[operationsFakeEnvironmentID] = autonomyStoredLayer(
		map[string]any{"keep_it_safe": "you_run_it", "ship_changes": "ankra_runs_it"},
		map[string]any{"monthly_cost_increase_cents": 5000, "may_change_data": false})
	config := func(areas, limits string, names ...string) string {
		name := "prod-eu"
		if len(names) > 0 {
			name = names[0]
		}
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_environment" "production" {
  application_id = %q
  environment_id = %q
  name           = %q
  level          = "together"
  areas          = %s
  limits         = %s
}
`, operationsFakeApplicationID, operationsFakeEnvironmentID, name, areas, limits)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(`{ ship_changes = "ankra_runs_it" }`, `{ may_change_data = false }`),
				ExpectError: regexp.MustCompile(
					`(?s)Stored settings differ.*areas\.keep_it_safe: "you_run_it" -> \(not set\).*limits\.monthly_cost_increase_cents: 5000 -> \(not set\).*terraform\s+import`),
			},
			{
				PreConfig: func() {
					if len(fake.layerWrites) != 0 || fake.renames != 0 {
						t.Errorf("a refused create must write nothing: %v, %d renames", fake.layerWrites, fake.renames)
					}
				},
				Config: config(`{ ship_changes = "ankra_runs_it", keep_it_safe = "you_run_it" }`,
					`{ may_change_data = false, monthly_cost_increase_cents = 5000 }`, "production"),
				ExpectError: regexp.MustCompile(`(?s)Stored settings differ.*name: "prod-eu" -> "production"`),
			},
			{
				PreConfig: func() {
					if len(fake.layerWrites) != 0 || fake.renames != 0 {
						t.Errorf("a refused create must write nothing: %v, %d renames", fake.layerWrites, fake.renames)
					}
				},
				Config: config(`{ ship_changes = "ankra_runs_it", keep_it_safe = "you_run_it" }`,
					`{ may_change_data = false, monthly_cost_increase_cents = 5000 }`),
				Check: func(_ *terraform.State) error {
					if len(fake.layerWrites) != 0 || fake.renames != 0 {
						return fmt.Errorf("the create must adopt the matching layer and rename nothing: %v, %d renames", fake.layerWrites, fake.renames)
					}
					return nil
				},
			},
		},
	})
}
