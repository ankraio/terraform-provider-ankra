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

const clusterRecordID = "0b6f1d2e-1111-4222-8333-944445555666"

// clusterRecordFake is one cluster of kind hetzner with the settings its
// record, its agent and its upgrade policy hold.
type clusterRecordFake struct {
	*routeFake
	isGone       bool
	description  string
	archivedAt   any
	isEnabled    bool
	pausedUntil  any
	hasAgent     bool
	tolerations  []any
	repositories []map[string]any
	isForbidden  bool

	isPolicyOff      bool
	window           map[string]any
	isAutomatic      bool
	policyWrites     []map[string]any
	settingsWrites   []map[string]any
	tolerationWrites int
}

func newClusterRecordFake(t *testing.T) *clusterRecordFake {
	fake := &clusterRecordFake{routeFake: newRouteFake(t), isEnabled: true, hasAgent: true, tolerations: []any{}}
	refuse := func(writer http.ResponseWriter, status int, detail string) {
		writeJSON(t, writer, status, map[string]any{"detail": detail})
	}
	fake.handle("GET /api/v1/clusters", func(writer http.ResponseWriter, _ *http.Request) {
		rows := []any{}
		if !fake.isGone {
			rows = append(rows, map[string]any{"id": clusterRecordID, "name": "shop", "kind": "hetzner", "state": "online", "description": fake.description,
				"archived_at": fake.archivedAt, "ai_insights_enabled": fake.isEnabled, "ai_insights_paused_until": fake.pausedUntil})
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"result": rows,
			"pagination": map[string]any{"total_count": len(rows), "total_pages": 1, "page": 1, "page_size": 100}})
	})
	fake.handle("PATCH /api/v1/org/clusters/imported/"+clusterRecordID+"/{setting...}", func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]any
		decodeJSON(t, request, &body)
		if fake.isGone {
			refuse(writer, http.StatusNotFound, "Cluster not found")
			return
		}
		switch request.PathValue("setting") {
		case "description":
			fake.description, _ = body["description"].(string)
			writeJSON(t, writer, http.StatusOK, map[string]any{"description": fake.description, "changed": true})
		case "archive":
			fake.archivedAt = nil
			if body["archived"] == true {
				fake.archivedAt = "2026-12-26T10:00:00Z"
			}
			writeJSON(t, writer, http.StatusOK, map[string]any{"archived_at": fake.archivedAt})
		case "ai-insights/settings":
			fake.settingsWrites = append(fake.settingsWrites, body)
			if _, isSent := body["ai_insights_paused_until"]; !isSent {
				t.Error("ai_insights_paused_until was not sent, which the platform reads as a change of the pause")
			}
			fake.isEnabled, _ = body["ai_insights_enabled"].(bool)
			fake.pausedUntil = body["ai_insights_paused_until"]
			writeJSON(t, writer, http.StatusOK, map[string]any{"ai_insights_enabled": fake.isEnabled, "ai_insights_paused_until": fake.pausedUntil, "settled_insights": 0})
		default:
			t.Errorf("unexpected setting %q", request.PathValue("setting"))
			writer.WriteHeader(http.StatusNotFound)
		}
	})
	fake.registerTolerations(t, refuse)
	fake.registerContextRepositories(t, refuse)
	fake.registerUpgradePolicy(t, refuse)
	return fake
}

func (fake *clusterRecordFake) registerTolerations(t *testing.T, refuse func(http.ResponseWriter, int, string)) {
	answer := func(writer http.ResponseWriter) {
		applyState := "not_set"
		if len(fake.tolerations) > 0 {
			applyState = "applied"
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"tolerations": fake.tolerations, "apply_state": applyState, "message": ""})
	}
	fake.handle("GET /api/v1/org/clusters/"+clusterRecordID+"/agent/tolerations", func(writer http.ResponseWriter, _ *http.Request) { answer(writer) })
	fake.handle("PUT /api/v1/org/clusters/"+clusterRecordID+"/agent/tolerations", func(writer http.ResponseWriter, request *http.Request) {
		var body struct {
			Tolerations []any `json:"tolerations"`
		}
		decodeJSON(t, request, &body)
		if !fake.hasAgent {
			refuse(writer, http.StatusNotFound, "This cluster has no registered agent")
			return
		}
		fake.tolerationWrites++
		fake.tolerations = body.Tolerations
		answer(writer)
	})
}

func (fake *clusterRecordFake) registerContextRepositories(t *testing.T, refuse func(http.ResponseWriter, int, string)) {
	base := "/api/v1/org/clusters/" + clusterRecordID + "/context-repos"
	fake.handle("GET "+base, func(writer http.ResponseWriter, _ *http.Request) {
		if fake.isForbidden {
			refuse(writer, http.StatusForbidden, "Insufficient permissions")
			return
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"items": fake.repositories})
	})
	fake.handle("POST "+base, func(writer http.ResponseWriter, request *http.Request) {
		body := map[string]any{"branch": nil, "note": nil}
		decodeJSON(t, request, &body)
		for _, repository := range fake.repositories {
			if repository["repo_name"] == body["repo_name"] {
				refuse(writer, http.StatusConflict, "This repository is already tagged on the cluster")
				return
			}
		}
		body["id"] = fmt.Sprintf("repo-%d", len(fake.repositories)+1)
		fake.repositories = append(fake.repositories, body)
		writeJSON(t, writer, http.StatusCreated, body)
	})
	fake.handle("PATCH "+base+"/{id}", func(writer http.ResponseWriter, request *http.Request) {
		for _, repository := range fake.repositories {
			if repository["id"] == request.PathValue("id") {
				decodeJSON(t, request, &repository)
				writeJSON(t, writer, http.StatusOK, repository)
				return
			}
		}
		refuse(writer, http.StatusNotFound, "Context repository not found")
	})
	fake.handle("DELETE "+base+"/{id}", func(writer http.ResponseWriter, request *http.Request) {
		for index, repository := range fake.repositories {
			if repository["id"] == request.PathValue("id") {
				fake.repositories = append(fake.repositories[:index], fake.repositories[index+1:]...)
				writer.WriteHeader(http.StatusNoContent)
				return
			}
		}
		refuse(writer, http.StatusNotFound, "Context repository not found")
	})
}

func (fake *clusterRecordFake) registerUpgradePolicy(t *testing.T, refuse func(http.ResponseWriter, int, string)) {
	answer := func(writer http.ResponseWriter) {
		window, source := fake.window, "cluster"
		if window == nil {
			window, source = map[string]any{"days": []any{"mon", "tue", "wed", "thu"}, "start_hour_utc": 2, "duration_hours": 4}, "default"
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"cluster_id": clusterRecordID, "window": window, "window_source": source,
			"window_description": "a window", "automatic_patch_upgrades": fake.isAutomatic})
	}
	path := "/api/v1/clusters/hetzner/" + clusterRecordID + "/k8s-upgrade-policy"
	fake.handle("GET "+path, func(writer http.ResponseWriter, _ *http.Request) {
		if fake.isPolicyOff {
			refuse(writer, http.StatusNotFound, "Not Found")
			return
		}
		answer(writer)
	})
	fake.handle("PUT "+path, func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]any
		decodeJSON(t, request, &body)
		fake.policyWrites = append(fake.policyWrites, body)
		if window, isSent := body["window"]; isSent {
			fake.window, _ = window.(map[string]any)
		}
		if automatic, isSent := body["automatic_patch_upgrades"]; isSent {
			fake.isAutomatic, _ = automatic.(bool)
		}
		answer(writer)
	})
}

func (fake *clusterRecordFake) config(resourceType, arguments string) string {
	return fake.providerBlock() + fmt.Sprintf("resource %q \"test\" {\n  cluster_id = %q\n  %s\n}\n", resourceType, clusterRecordID, arguments)
}

func clusterRecordCheck(name string, isAsWanted func() bool) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		if !isAsWanted() {
			return fmt.Errorf("the platform does not store %s", name)
		}
		return nil
	}
}

func clusterRecordNoChange() resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
}

func TestAccClusterDescription(t *testing.T) {
	fake := newClusterRecordFake(t)
	fake.description = importedClusterDescription
	address := "ankra_cluster_description.test"
	config := func(text string) string {
		return fake.config("ankra_cluster_description", fmt.Sprintf("description = %q", text))
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             clusterRecordCheck("no description", func() bool { return fake.description == "" }),
		Steps: []resource.TestStep{
			{Config: config(" padded "), ExpectError: regexp.MustCompile(`(?i)whitespace`)},
			{Config: config("The shop"), Check: clusterRecordCheck("the description", func() bool { return fake.description == "The shop" })},
			{ResourceName: address, ImportState: true, ImportStateId: clusterRecordID, ImportStateVerify: true},
			{Config: config("The new shop"), Check: clusterRecordCheck("the description", func() bool { return fake.description == "The new shop" })},
			{
				PreConfig: func() { fake.description = "Changed by hand" },
				Config:    config("The new shop"),
				Check:     clusterRecordCheck("the description", func() bool { return fake.description == "The new shop" }),
			},
			{PreConfig: func() { fake.isGone = true }, Config: config("The new shop"), ExpectError: regexp.MustCompile(`Cluster not found`)},
			{PreConfig: func() { fake.isGone = false }, Config: config("The new shop"), Check: resource.TestCheckResourceAttr(address, "id", clusterRecordID)},
		},
	})
}

func TestAccClusterArchive(t *testing.T) {
	fake := newClusterRecordFake(t)
	address := "ankra_cluster_archive.test"
	config := fake.config("ankra_cluster_archive", "")
	isArchived := clusterRecordCheck("an archived cluster", func() bool { return fake.archivedAt != nil })
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             clusterRecordCheck("an unarchived cluster", func() bool { return fake.archivedAt == nil }),
		Steps: []resource.TestStep{
			{Config: config, Check: resource.ComposeAggregateTestCheckFunc(isArchived, resource.TestCheckResourceAttr(address, "archived_at", "2026-12-26T10:00:00Z"))},
			{ResourceName: address, ImportState: true, ImportStateId: clusterRecordID, ImportStateVerify: true},
			{PreConfig: func() { fake.archivedAt = nil }, Config: config, Check: isArchived},
		},
	})
}

func TestAccClusterAIInsightsSettings(t *testing.T) {
	fake := newClusterRecordFake(t)
	address := "ankra_cluster_ai_insights_settings.test"
	config := func(arguments string) string { return fake.config("ankra_cluster_ai_insights_settings", arguments) }
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             clusterRecordCheck("the insights off after destroy", func() bool { return !fake.isEnabled }),
		Steps: []resource.TestStep{
			{Config: config("enabled = true\n  paused_until = \"tomorrow\""), ExpectError: regexp.MustCompile(`RFC 3339`)},
			{
				PreConfig: func() { fake.isEnabled = false },
				Config:    config("enabled = true"), ExpectError: regexp.MustCompile(`enabled: false -> true`),
			},
			{
				PreConfig: func() { fake.isEnabled = true },
				Config:    config("enabled = true\n  paused_until = \"2099-01-01T01:00:00+01:00\""),
				Check:     clusterRecordCheck("the pause", func() bool { return fake.pausedUntil == "2099-01-01T01:00:00+01:00" }),
			},
			{
				PreConfig: func() { fake.pausedUntil = "2099-01-01T00:00:00Z" },
				Config:    config("enabled = true\n  paused_until = \"2099-01-01T01:00:00+01:00\""), ConfigPlanChecks: clusterRecordNoChange(),
			},
			{
				Config: config("enabled = false\n  paused_until = \"2020-01-01T00:00:00Z\""),
				Check: clusterRecordCheck("the insights off and no pause", func() bool {
					return !fake.isEnabled && fake.pausedUntil == nil && len(fake.settingsWrites) == 2
				}),
			},
			{Config: config("enabled = false"), Check: resource.TestCheckNoResourceAttr(address, "paused_until")},
			{ResourceName: address, ImportState: true, ImportStateId: clusterRecordID, ImportStateVerify: true},
		},
	})
}

func TestAccClusterAgentTolerations(t *testing.T) {
	fake := newClusterRecordFake(t)
	address := "ankra_cluster_agent_tolerations.test"
	config := func(tolerations string) string {
		return fake.config("ankra_cluster_agent_tolerations", "tolerations = ["+tolerations+"]")
	}
	dedicated := `{ key = "dedicated", value = "infra", effect = "NoSchedule" }`
	gpu := `{ key = "gpu", operator = "Exists", effect = "NoExecute" }`
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             clusterRecordCheck("no tolerations", func() bool { return len(fake.tolerations) == 0 }),
		Steps: []resource.TestStep{
			{Config: config(""), ExpectError: regexp.MustCompile(`Set 1 to 8 tolerations`)},
			{Config: config(`{ key = "gpu", operator = "Exists", value = "a", effect = "NoExecute" }`), ExpectError: regexp.MustCompile(`Exists takes no value`)},
			{Config: config(`{ key = "gpu", effect = "Never" }`), ExpectError: regexp.MustCompile(`value must be one of`)},
			{PreConfig: func() { fake.hasAgent = false }, Config: config(gpu), ExpectError: regexp.MustCompile(`no registered agent`)},
			{
				PreConfig: func() {
					fake.hasAgent = true
					fake.tolerations = []any{map[string]any{"key": "arch", "operator": "Equal", "value": "arm64", "effect": "NoSchedule"}}
				},
				Config: config(gpu), ExpectError: regexp.MustCompile(`arch=arm64:NoSchedule -> gpu:NoExecute`),
			},
			{
				PreConfig: func() { fake.tolerations = []any{} },
				Config:    config(dedicated),
				Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(address, "apply_state", "applied"),
					resource.TestCheckTypeSetElemNestedAttrs(address, "tolerations.*", map[string]string{"key": "dedicated", "operator": "Equal", "value": "infra"})),
			},
			{ResourceName: address, ImportState: true, ImportStateId: clusterRecordID, ImportStateVerify: true},
			{Config: config(gpu + ", " + dedicated), Check: clusterRecordCheck("two tolerations in two writes", func() bool { return len(fake.tolerations) == 2 && fake.tolerationWrites == 2 })},
			{Config: config(dedicated + ", " + gpu), ConfigPlanChecks: clusterRecordNoChange()},
			{
				PreConfig: func() { fake.tolerations = []any{} },
				Config:    config(gpu), Check: clusterRecordCheck("one toleration", func() bool { return len(fake.tolerations) == 1 }),
			},
		},
	})
}

func TestAccClusterContextRepo(t *testing.T) {
	fake := newClusterRecordFake(t)
	address := "ankra_cluster_context_repo.test"
	config := func(arguments string) string {
		return fake.config("ankra_cluster_context_repo", "owner = \"acme\"\n  "+arguments)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             clusterRecordCheck("no repository", func() bool { return len(fake.repositories) == 0 }),
		Steps: []resource.TestStep{
			{Config: config(`repository = "acme/shop"`), ExpectError: regexp.MustCompile(`may hold only letters`)},
			{
				PreConfig: func() { fake.repositories = []map[string]any{{"id": "other", "repo_name": "shop"}} },
				Config:    config(`repository = "shop"`), ExpectError: regexp.MustCompile(`(?s)already tagged.*import it`),
			},
			{
				PreConfig: func() { fake.repositories = nil },
				Config:    config("repository = \"shop\"\n  branch = \"main\"\n  note = \"The chart\""),
				Check:     resource.TestCheckResourceAttr(address, "provider_name", "github"),
			},
			{ResourceName: address, ImportState: true, ImportStateId: clusterRecordID + "/repo-1", ImportStateVerify: true},
			{
				Config: config("repository = \"shop\"\n  note = \"The values\""),
				Check: clusterRecordCheck("the note without a branch", func() bool {
					return fake.repositories[0]["note"] == "The values" && fake.repositories[0]["branch"] == nil
				}),
			},
			{
				PreConfig: func() { fake.isForbidden = true },
				Config:    config("repository = \"shop\"\n  note = \"The values\""), ConfigPlanChecks: clusterRecordNoChange(),
			},
			{
				PreConfig: func() { fake.isForbidden, fake.repositories = false, nil },
				Config:    config(`repository = "shop"`),
				Check:     clusterRecordCheck("the repository again", func() bool { return len(fake.repositories) == 1 }),
			},
		},
	})
}

func TestAccClusterK8sUpgradePolicy(t *testing.T) {
	fake := newClusterRecordFake(t)
	address := "ankra_cluster_k8s_upgrade_policy.test"
	config := func(arguments string) string { return fake.config("ankra_cluster_k8s_upgrade_policy", arguments) }
	window := "window_days = [\"sun\", \"sat\"]\n  window_start_hour_utc = 1\n  window_duration_hours = 6"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: clusterRecordCheck("the default policy", func() bool {
			last := fake.policyWrites[len(fake.policyWrites)-1]
			return fake.window == nil && !fake.isAutomatic && len(last) == 2
		}),
		Steps: []resource.TestStep{
			{Config: config(""), ExpectError: regexp.MustCompile(`Nothing to manage`)},
			{Config: config(`window_days = ["sat"]`), ExpectError: regexp.MustCompile(`stored as a whole`)},
			{PreConfig: func() { fake.isPolicyOff = true }, Config: config(window), ExpectError: regexp.MustCompile(`not switched on`)},
			{
				PreConfig: func() {
					fake.isPolicyOff = false
					fake.window = map[string]any{"days": []any{"fri"}, "start_hour_utc": 3, "duration_hours": 2}
				},
				Config: config(window), ExpectError: regexp.MustCompile(`fri from 03:00 UTC for 2h -> sat,sun from 01:00`),
			},
			{
				PreConfig: func() { fake.window = nil },
				Config:    config(window),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "cluster_kind", "hetzner"),
					resource.TestCheckResourceAttr(address, "automatic_patch_upgrades", "false"),
					clusterRecordCheck("the window alone", func() bool { return len(fake.policyWrites) == 1 && len(fake.policyWrites[0]) == 1 }),
				),
			},
			{ResourceName: address, ImportState: true, ImportStateId: clusterRecordID, ImportStateVerify: true},
			{Config: config(window + "\n  automatic_patch_upgrades = true"), Check: clusterRecordCheck("automatic upgrades", func() bool { return fake.isAutomatic })},
			{PreConfig: func() { fake.isPolicyOff = true }, Config: config(window), ExpectError: regexp.MustCompile(`not switched on`)},
			{PreConfig: func() { fake.isPolicyOff = false }, Config: config(window), Check: resource.TestCheckResourceAttr(address, "automatic_patch_upgrades", "true")},
		},
	})
}

// TestAccClusterK8sUpgradePolicyKeepsWhatItOnlyReported: destroy resets the
// window Terraform wrote and leaves the automatic upgrades somebody else
// turned on.
func TestAccClusterK8sUpgradePolicyKeepsWhatItOnlyReported(t *testing.T) {
	fake := newClusterRecordFake(t)
	fake.isAutomatic = true
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             clusterRecordCheck("the automatic upgrades", func() bool { return fake.isAutomatic && fake.window == nil }),
		Steps: []resource.TestStep{{
			Config: fake.config("ankra_cluster_k8s_upgrade_policy", strings.Join([]string{`window_days = ["sat"]`, "window_start_hour_utc = 1", "window_duration_hours = 6"}, "\n  ")),
			Check:  resource.TestCheckResourceAttr("ankra_cluster_k8s_upgrade_policy.test", "automatic_patch_upgrades", "true"),
		}},
	})
}
