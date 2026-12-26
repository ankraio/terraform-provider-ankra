// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	envValueApplicationID = "0a1b2c3d-1111-4222-8333-944445555666"
	envValueEnvironmentID = "5e6f7a8b-1111-4222-8333-944445555777"
)

// envValuesFake holds the shared defaults under "" and an environment's own
// entries under its id; a nil entry is a key turned off there.
type envValuesFake struct {
	*routeFake
	entries map[string]map[string]*string
	isGone  bool
	writes  int
}

func newEnvValuesFake(t *testing.T) *envValuesFake {
	fake := &envValuesFake{routeFake: newRouteFake(t), entries: map[string]map[string]*string{"": {}, envValueEnvironmentID: {}}}
	base := "/api/v1/org/applications/" + envValueApplicationID + "/env-values"
	refuse := func(writer http.ResponseWriter, status int, detail string) {
		writeJSON(t, writer, status, map[string]any{"detail": detail})
	}
	fake.handle("GET "+base, func(writer http.ResponseWriter, request *http.Request) {
		if fake.isGone {
			refuse(writer, http.StatusNotFound, "Application not found")
			return
		}
		environmentID := request.URL.Query().Get("environment_id")
		rows := map[string]map[string]any{}
		for _, scope := range []string{"", environmentID} {
			source := "shared"
			if scope != "" {
				source = "environment"
			}
			for key, value := range fake.entries[scope] {
				status := "set"
				if value == nil {
					status = "disabled"
				}
				rows[key] = map[string]any{"key": key, "value": value, "source": source, "status": status}
			}
		}
		values := []any{}
		for _, row := range rows {
			values = append(values, row)
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"environment_id": nil, "values": values, "revision": 1})
	})
	fake.handle("PUT "+base+"/{key}", func(writer http.ResponseWriter, request *http.Request) {
		var body struct {
			Value        string `json:"value"`
			ConfirmPlain bool   `json:"confirm_plain"`
		}
		decodeJSON(t, request, &body)
		if strings.HasPrefix(body.Value, "ghp_") && !body.ConfirmPlain {
			refuse(writer, http.StatusBadRequest, "This value looks like a credential")
			return
		}
		fake.writes++
		fake.entries[request.URL.Query().Get("environment_id")][request.PathValue("key")] = &body.Value
		writeJSON(t, writer, http.StatusOK, map[string]any{"key": request.PathValue("key"), "value": body.Value, "status": "set"})
	})
	fake.handle("DELETE "+base+"/{key}", func(writer http.ResponseWriter, request *http.Request) {
		environmentID := request.URL.Query().Get("environment_id")
		if environmentID != "" {
			t.Error("the delete route turns the key off in an environment; destroy must not call it")
		}
		delete(fake.entries[environmentID], request.PathValue("key"))
		writeJSON(t, writer, http.StatusOK, map[string]any{"status": "not_set"})
	})
	fake.handle("POST "+base+"/{key}/inherit", func(writer http.ResponseWriter, request *http.Request) {
		delete(fake.entries[request.URL.Query().Get("environment_id")], request.PathValue("key"))
		writeJSON(t, writer, http.StatusOK, map[string]any{"status": "set", "source": "shared"})
	})
	return fake
}

func TestAccApplicationEnvValue(t *testing.T) {
	fake := newEnvValuesFake(t)
	config := func(shared, own, arguments string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_env_value" "shared" {
  application_id = %[1]q
  key            = "LOG_LEVEL"
  value          = %[3]q
  %[5]s
}

resource "ankra_application_env_value" "own" {
  application_id = %[1]q
  environment_id = %[2]q
  key            = "LOG_LEVEL"
  value          = %[4]q
  depends_on     = [ankra_application_env_value.shared]
}
`, envValueApplicationID, envValueEnvironmentID, shared, own, arguments)
	}
	stores := func(shared, own string) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			storedShared, storedOwn := fake.entries[""]["LOG_LEVEL"], fake.entries[envValueEnvironmentID]["LOG_LEVEL"]
			if storedShared == nil || storedOwn == nil || *storedShared != shared || *storedOwn != own {
				return fmt.Errorf("stored %v, want %s and %s", fake.entries, shared, own)
			}
			return nil
		}
	}
	set := func(environmentID string, value *string) func() {
		return func() { fake.entries[environmentID]["LOG_LEVEL"] = value }
	}
	debug, trace := "debug", "trace"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if len(fake.entries[""]) != 0 || len(fake.entries[envValueEnvironmentID]) != 0 {
				return fmt.Errorf("left behind %v", fake.entries)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: config("", "debug", ""), ExpectError: regexp.MustCompile(`1 to 8192 bytes`)},
			{Config: config("ghp_abc", "debug", ""), ExpectError: regexp.MustCompile(`looks like a credential`)},
			{PreConfig: set("", &trace), Config: config("info", "debug", ""), ExpectError: regexp.MustCompile(`"trace" -> "info"`)},
			{
				PreConfig: func() {
					delete(fake.entries[""], "LOG_LEVEL")
					fake.entries[envValueEnvironmentID]["LOG_LEVEL"] = nil
				},
				Config: config("info", "debug", ""), ExpectError: regexp.MustCompile(`turned off in environment`),
			},
			{
				PreConfig: func() { delete(fake.entries[envValueEnvironmentID], "LOG_LEVEL") },
				Config:    config("info", "debug", ""), Check: stores("info", "debug"),
			},
			{
				ResourceName: "ankra_application_env_value.shared", ImportState: true, ImportStateVerify: true,
				ImportStateId: envValueApplicationID + "/LOG_LEVEL",
			},
			{
				ResourceName: "ankra_application_env_value.own", ImportState: true, ImportStateVerify: true,
				ImportStateId: envValueApplicationID + "/" + envValueEnvironmentID + "/LOG_LEVEL",
			},
			{Config: config("ghp_abc", "debug", "confirm_plain = true"), Check: stores("ghp_abc", "debug")},
			{PreConfig: set("", &debug), Config: config("warn", "debug", ""), Check: stores("warn", "debug")},
			{
				PreConfig: func() { delete(fake.entries[envValueEnvironmentID], "LOG_LEVEL") },
				Config:    config("warn", "debug", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("ankra_application_env_value.own", plancheck.ResourceActionCreate),
					plancheck.ExpectResourceAction("ankra_application_env_value.shared", plancheck.ResourceActionNoop)}},
				Check: stores("warn", "debug"),
			},
		},
	})
}

// overviewFake is the Overview of one application, with every saved version.
type overviewFake struct {
	*routeFake
	versions []string
	isTeam   bool
}

func (fake *overviewFake) layout() map[string]any {
	if !fake.isTeam {
		return map[string]any{"on_page": "ankra", "revision": nil, "versions": len(fake.versions)}
	}
	number := len(fake.versions)
	return map[string]any{"on_page": "team", "versions": number,
		"revision": map[string]any{"id": fmt.Sprintf("revision-%d", number), "number": number, "content": fake.versions[number-1]}}
}

func (fake *overviewFake) save(content string) {
	fake.versions, fake.isTeam = append(fake.versions, content), true
}

func newOverviewFake(t *testing.T) *overviewFake {
	fake := &overviewFake{routeFake: newRouteFake(t)}
	base := "/api/v1/org/applications/" + envValueApplicationID + "/overview-layout"
	isBaseCurrent := func(writer http.ResponseWriter, request *http.Request, body map[string]any) bool {
		decodeJSON(t, request, &body)
		var current any
		if fake.isTeam {
			current = fmt.Sprintf("revision-%d", len(fake.versions))
		}
		if base, isSent := body["base_revision_id"]; !isSent || base != current {
			writeJSON(t, writer, http.StatusConflict, map[string]any{"detail": "The layout changed since you opened it", "error_code": "revision_conflict"})
			return false
		}
		return true
	}
	fake.handle("GET "+base, func(writer http.ResponseWriter, _ *http.Request) { writeJSON(t, writer, http.StatusOK, fake.layout()) })
	fake.handle("POST "+base+"/versions", func(writer http.ResponseWriter, request *http.Request) {
		body := map[string]any{}
		if !isBaseCurrent(writer, request, body) {
			return
		}
		content, _ := body["content"].(string)
		var normalised any
		if json.Unmarshal([]byte(content), &normalised) != nil {
			t.Errorf("content is no JSON: %s", content)
		}
		fake.save(content)
		writeJSON(t, writer, http.StatusCreated, fake.layout())
	})
	fake.handle("POST "+base+"/use-ankra", func(writer http.ResponseWriter, request *http.Request) {
		if isBaseCurrent(writer, request, map[string]any{}) {
			fake.isTeam = false
			writeJSON(t, writer, http.StatusOK, fake.layout())
		}
	})
	return fake
}

func TestAccApplicationOverviewLayout(t *testing.T) {
	fake := newOverviewFake(t)
	address := "ankra_application_overview_layout.test"
	config := func(title string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_overview_layout" "test" {
  application_id = %q
  content        = jsonencode({ schema_version = 2, title = %q, cards = [] })
}
`, envValueApplicationID, title)
	}
	reformatted := fake.providerBlock() + fmt.Sprintf(`
resource "ankra_application_overview_layout" "test" {
  application_id = %q
  content        = "{ \"title\": \"Shop two\",  \"cards\": [ ], \"schema_version\": 2 }"
}
`, envValueApplicationID)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if fake.isTeam || len(fake.versions) == 0 {
				return fmt.Errorf("the page shows the team's layout after destroy, or the versions are gone")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				PreConfig: func() { fake.save(`{"schema_version":2,"title":"By hand","cards":[]}`) },
				Config:    config("Shop"), ExpectError: regexp.MustCompile(`(?s)already stores an Overview layout.*Import it first`),
			},
			{PreConfig: func() { fake.isTeam = false }, Config: config("Shop"), Check: resource.TestCheckResourceAttr(address, "number", "2")},
			{ResourceName: address, ImportState: true, ImportStateId: envValueApplicationID, ImportStateVerify: true},
			{
				PreConfig: func() { fake.versions[1] = "{ \"title\": \"Shop\",\n \"cards\": [], \"schema_version\": 2 }" },
				Config:    config("Shop"), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{Config: config("Shop two"), Check: resource.TestCheckResourceAttr(address, "revision_id", "revision-3")},
			{
				Config:           reformatted,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.TestCheckResourceAttr(address, "revision_id", "revision-3"),
			},
			{
				PreConfig: func() { fake.isTeam = false },
				Config:    config("Shop two"), Check: resource.TestCheckResourceAttr(address, "number", "4"),
			},
		},
	})
}
