// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// addonFixFake stands in for the platform's add-on security fix routes
// (ankraio/cluster securityapi/handlers_addonautofix.go and usecase
// security/addonautofixpolicy.go), with the rules that matter to the
// provider: PATCH is a merge patch that refuses unknown members, null on a
// field other than maintenance_window and a body naming no field; raising a
// column to ankra_runs_it needs an owner or admin and a reason; loosening a
// limit while a column is ankra_runs_it needs an owner or admin; a cluster's
// own level is stored as asked and clamped to its column; a hold answers 201
// when created and 200 with the hold already there; every removal needs a
// one-line reason. No real organisation is ever called.
type addonFixFake struct {
	*routeFake
	policy   addonFixFakePolicy
	isStored bool
	// isAdmin is the caller's standing as an organisation owner or admin.
	isAdmin bool
	// failSettingReads makes the reads of the setting and of a cluster's
	// side of it answer 500, as a platform that is down would.
	failSettingReads bool
	clusters         map[string]*addonFixFakeCluster
	holds            []addonFixFakeHold
	nextHold         int
	writes           int
	// patchBodies, overrideBodies and removalReasons record what the
	// provider sent.
	patchBodies    []map[string]json.RawMessage
	overrideBodies []map[string]json.RawMessage
	holdBodies     []map[string]json.RawMessage
	removalReasons []string
}

type addonFixFakeWindow struct {
	Days          []string `json:"days"`
	StartHourUTC  int64    `json:"start_hour_utc"`
	DurationHours int64    `json:"duration_hours"`
}

type addonFixFakePolicy struct {
	ProductionLevel             string              `json:"production_level"`
	NonProductionLevel          string              `json:"non_production_level"`
	MaintenanceWindow           *addonFixFakeWindow `json:"maintenance_window"`
	SeverityFloor               string              `json:"severity_floor"`
	ProductionRehearsalHours    int64               `json:"production_rehearsal_hours"`
	MaxUpgradesPerClusterPerDay int64               `json:"max_upgrades_per_cluster_per_day"`
}

type addonFixFakeCluster struct {
	purpose  string
	override *string
}

type addonFixFakeHold struct {
	ID        string  `json:"id"`
	ClusterID *string `json:"cluster_id"`
	ChartName string  `json:"chart_name"`
	Reason    *string `json:"reason"`
	CreatedAt string  `json:"created_at"`
	CreatedBy *string `json:"created_by"`
}

const (
	addonFixFakeClusterID      = "0c1d2e3f-4a5b-4c6d-8e7f-901a2b3c4d5e"
	addonFixFakeOtherClusterID = "1d2e3f4a-5b6c-4d7e-8f90-a1b2c3d4e5f6"
)

func addonFixFakeDefaults() addonFixFakePolicy {
	return addonFixFakePolicy{
		ProductionLevel: "together", NonProductionLevel: "together", SeverityFloor: "high",
		ProductionRehearsalHours: 24, MaxUpgradesPerClusterPerDay: 2,
	}
}

var addonFixFakeLevels = []string{"you_run_it", "together", "ankra_runs_it"}

func addonFixFakeRank(level string) int {
	return slices.Index(addonFixFakeLevels, level)
}

func newAddonFixFake(t *testing.T) *addonFixFake {
	fake := &addonFixFake{
		routeFake: newRouteFake(t),
		policy:    addonFixFakeDefaults(),
		isAdmin:   true,
		clusters: map[string]*addonFixFakeCluster{
			addonFixFakeClusterID:      {purpose: "production"},
			addonFixFakeOtherClusterID: {purpose: "confirmed_non_production"},
		},
	}
	base := "/api/v1/org/security/addon-autofix-policy"
	fake.handle("GET "+base, func(writer http.ResponseWriter, _ *http.Request) {
		if fake.failSettingReads {
			fake.detail(writer, http.StatusInternalServerError, "Internal server error")
			return
		}
		writeJSON(t, writer, http.StatusOK, fake.settingResponse())
	})
	fake.handle("PATCH "+base, fake.patchPolicy)
	fake.handle("PUT "+base, func(writer http.ResponseWriter, _ *http.Request) {
		t.Errorf("the provider sent a PUT of the whole setting; every write must be a PATCH")
		writer.WriteHeader(http.StatusMethodNotAllowed)
	})
	fake.handle("GET "+base+"/clusters/{cluster_id}", func(writer http.ResponseWriter, request *http.Request) {
		clusterID := addonFixFakeID(request.PathValue("cluster_id"))
		if fake.failSettingReads {
			fake.detail(writer, http.StatusInternalServerError, "Internal server error")
			return
		}
		if fake.cluster(writer, clusterID) == nil {
			return
		}
		writeJSON(t, writer, http.StatusOK, fake.clusterResponse(clusterID))
	})
	fake.handle("PUT "+base+"/clusters/{cluster_id}", fake.setOverride)
	fake.handle("DELETE "+base+"/clusters/{cluster_id}", fake.removeOverride)
	fake.handle("GET "+base+"/holds", fake.listHolds)
	fake.handle("POST "+base+"/holds", fake.createHold)
	fake.handle("DELETE "+base+"/holds/{hold_id}", fake.removeHold)
	return fake
}

// storeOutsideTerraform is a change made in the portal or with the CLI.
func (fake *addonFixFake) storeOutsideTerraform(change func(policy *addonFixFakePolicy)) {
	change(&fake.policy)
	fake.isStored = true
}

func (fake *addonFixFake) settingResponse() map[string]any {
	rule := "organisation_default"
	var updatedAt, updatedBy any
	if fake.isStored {
		rule = "organisation_class_level"
		updatedAt, updatedBy = fmt.Sprintf("2026-12-20T10:%02d:00Z", fake.writes), "ops@example.com"
	}
	return map[string]any{
		"production_level":                 fake.policy.ProductionLevel,
		"non_production_level":             fake.policy.NonProductionLevel,
		"maintenance_window":               fake.policy.MaintenanceWindow,
		"severity_floor":                   fake.policy.SeverityFloor,
		"production_rehearsal_hours":       fake.policy.ProductionRehearsalHours,
		"max_upgrades_per_cluster_per_day": fake.policy.MaxUpgradesPerClusterPerDay,
		"is_default":                       !fake.isStored,
		"updated_at":                       updatedAt,
		"updated_by":                       updatedBy,
		"defaults":                         addonFixFakeDefaults(),
		"effective": map[string]any{
			"production":     map[string]any{"level": fake.policy.ProductionLevel, "rule": rule},
			"non_production": map[string]any{"level": fake.policy.NonProductionLevel, "rule": rule},
		},
	}
}

func (fake *addonFixFake) detail(writer http.ResponseWriter, status int, detail string) {
	writeJSON(fake.t, writer, status, map[string]any{"detail": detail})
}

func (fake *addonFixFake) reasonRequired(writer http.ResponseWriter, detail string) {
	writeJSON(fake.t, writer, http.StatusUnprocessableEntity, map[string]any{
		"detail": detail, "error_code": "ADDON_AUTOFIX_REASON_REQUIRED",
	})
}

func (fake *addonFixFake) validation(writer http.ResponseWriter, location []any, kind, message string) {
	writeJSON(fake.t, writer, http.StatusUnprocessableEntity, map[string]any{
		"detail": []map[string]any{{"loc": location, "type": kind, "msg": message, "input": "echoed request value"}},
	})
}

// readReason reads an optional one-line reason; blank is none.
func readReason(raw json.RawMessage) (string, bool) {
	var reason *string
	if json.Unmarshal(raw, &reason) != nil || reason == nil {
		return "", true
	}
	trimmed := strings.TrimSpace(*reason)
	if strings.ContainsAny(trimmed, "\n\r\v\f\u0085\u2028\u2029") || len([]rune(trimmed)) > 500 {
		return "", false
	}
	return trimmed, true
}

func (fake *addonFixFake) patchPolicy(writer http.ResponseWriter, request *http.Request) {
	var body map[string]json.RawMessage
	decodeJSON(fake.t, request, &body)
	fake.patchBodies = append(fake.patchBodies, body)
	fields := []string{"production_level", "non_production_level", "maintenance_window", "severity_floor",
		"production_rehearsal_hours", "max_upgrades_per_cluster_per_day"}
	isAnyField := false
	for member, raw := range body {
		if member == "reason" {
			continue
		}
		if !slices.Contains(fields, member) {
			fake.validation(writer, []any{"body", member}, "extra_forbidden", "Extra inputs are not permitted")
			return
		}
		if member != "maintenance_window" && string(raw) == "null" {
			fake.validation(writer, []any{"body", member}, "value_error", member+" cannot be cleared: leave it out to keep what is stored")
			return
		}
		isAnyField = true
	}
	if !isAnyField {
		fake.validation(writer, []any{"body"}, "value_error", "name at least one field to change. Nothing was changed.")
		return
	}
	reason, isReasonValid := readReason(body["reason"])
	if !isReasonValid {
		fake.detail(writer, http.StatusBadRequest, "reason must be one line of at most 500 characters")
		return
	}
	before := fake.policy
	after := before
	for _, level := range []struct {
		field  string
		target *string
	}{{"production_level", &after.ProductionLevel}, {"non_production_level", &after.NonProductionLevel}} {
		if raw, present := body[level.field]; present {
			_ = json.Unmarshal(raw, level.target)
			if !slices.Contains(addonFixFakeLevels, *level.target) {
				fake.detail(writer, http.StatusBadRequest, level.field+" must be one of you_run_it, together, ankra_runs_it")
				return
			}
		}
	}
	if raw, present := body["maintenance_window"]; present {
		after.MaintenanceWindow = nil
		if string(raw) != "null" {
			var window addonFixFakeWindow
			if json.Unmarshal(raw, &window) != nil || len(window.Days) == 0 {
				fake.detail(writer, http.StatusBadRequest, "maintenance_window must be null or an object with days, start_hour_utc and duration_hours")
				return
			}
			after.MaintenanceWindow = &window
		}
	}
	if raw, present := body["severity_floor"]; present {
		_ = json.Unmarshal(raw, &after.SeverityFloor)
	}
	if raw, present := body["production_rehearsal_hours"]; present {
		_ = json.Unmarshal(raw, &after.ProductionRehearsalHours)
	}
	if raw, present := body["max_upgrades_per_cluster_per_day"]; present {
		_ = json.Unmarshal(raw, &after.MaxUpgradesPerClusterPerDay)
	}
	if after.ProductionRehearsalHours < 24 || after.ProductionRehearsalHours > 720 {
		fake.detail(writer, http.StatusBadRequest, "production_rehearsal_hours must be between 24 and 720")
		return
	}
	if after.MaxUpgradesPerClusterPerDay < 1 || after.MaxUpgradesPerClusterPerDay > 10 {
		fake.detail(writer, http.StatusBadRequest, "max_upgrades_per_cluster_per_day must be between 1 and 10")
		return
	}
	raises := (after.ProductionLevel == "ankra_runs_it" && before.ProductionLevel != "ankra_runs_it") ||
		(after.NonProductionLevel == "ankra_runs_it" && before.NonProductionLevel != "ankra_runs_it")
	runsIt := after.ProductionLevel == "ankra_runs_it" || after.NonProductionLevel == "ankra_runs_it"
	loosens := (before.MaintenanceWindow != nil && !fake.sameWindow(before.MaintenanceWindow, after.MaintenanceWindow)) ||
		after.MaxUpgradesPerClusterPerDay > before.MaxUpgradesPerClusterPerDay ||
		after.ProductionRehearsalHours < before.ProductionRehearsalHours
	if raises && !fake.isAdmin {
		fake.detail(writer, http.StatusForbidden,
			"Only an organisation owner or admin can let Ankra upgrade add-ons on its own (ankra_runs_it). Nothing was changed.")
		return
	}
	if runsIt && loosens && !fake.isAdmin {
		fake.detail(writer, http.StatusForbidden,
			"Only an organisation owner or admin can loosen the limits while Ankra upgrades add-ons on its own (ankra_runs_it). Nothing was changed.")
		return
	}
	if raises && reason == "" {
		fake.reasonRequired(writer, "Say in one line why: after this change, Ankra upgrades add-ons on its own (ankra_runs_it) "+
			"on every cluster the column covers, and the reason is kept in the audit log. Nothing was changed.")
		return
	}
	if !fake.isStored || !fake.samePolicy(before, after) {
		fake.policy = after
		fake.isStored = true
		fake.writes++
	}
	writeJSON(fake.t, writer, http.StatusOK, fake.settingResponse())
}

func (fake *addonFixFake) sameWindow(left, right *addonFixFakeWindow) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.StartHourUTC == right.StartHourUTC && left.DurationHours == right.DurationHours && slices.Equal(left.Days, right.Days)
}

func (fake *addonFixFake) samePolicy(left, right addonFixFakePolicy) bool {
	return left.ProductionLevel == right.ProductionLevel && left.NonProductionLevel == right.NonProductionLevel &&
		left.SeverityFloor == right.SeverityFloor && left.ProductionRehearsalHours == right.ProductionRehearsalHours &&
		left.MaxUpgradesPerClusterPerDay == right.MaxUpgradesPerClusterPerDay &&
		fake.sameWindow(left.MaintenanceWindow, right.MaintenanceWindow)
}

// addonFixFakeID is a cluster id as the platform parses it: a UUID, case
// ignored, written back in lower case.
func addonFixFakeID(clusterID string) string {
	return strings.ToLower(strings.TrimSpace(clusterID))
}

func (fake *addonFixFake) cluster(writer http.ResponseWriter, clusterID string) *addonFixFakeCluster {
	cluster, found := fake.clusters[addonFixFakeID(clusterID)]
	if !found {
		fake.detail(writer, http.StatusNotFound, "Cluster not found")
		return nil
	}
	return cluster
}

// decision resolves a cluster's level before holds, with override standing
// in for its own level.
func (fake *addonFixFake) decision(cluster *addonFixFakeCluster, override *string) map[string]any {
	class, classLevel := "production", fake.policy.ProductionLevel
	if cluster.purpose == "confirmed_non_production" {
		class, classLevel = "non_production", fake.policy.NonProductionLevel
	}
	rule := "organisation_default"
	if fake.isStored {
		rule = "organisation_class_level"
	}
	level, isClamped := classLevel, false
	if override != nil {
		switch {
		case addonFixFakeRank(*override) < addonFixFakeRank(classLevel):
			level, rule = *override, "cluster_override"
		case addonFixFakeRank(*override) > addonFixFakeRank(classLevel):
			isClamped = true
		}
	}
	return map[string]any{
		"level": level, "rule": rule, "class": class, "purpose": cluster.purpose, "class_level": classLevel,
		"cluster_override": override, "is_override_clamped": isClamped,
	}
}

func (fake *addonFixFake) clusterHolds(clusterID string) []addonFixFakeHold {
	holds := []addonFixFakeHold{}
	for _, hold := range fake.holds {
		if hold.ClusterID == nil || *hold.ClusterID == clusterID {
			holds = append(holds, hold)
		}
	}
	return holds
}

func (fake *addonFixFake) clusterResponse(clusterID string) map[string]any {
	cluster := fake.clusters[clusterID]
	var override any
	if cluster.override != nil {
		override = map[string]any{"level": *cluster.override, "updated_at": "2026-12-20T11:00:00Z", "updated_by": "ops@example.com"}
	}
	return map[string]any{
		"cluster_id": clusterID, "override": override, "effective": fake.decision(cluster, cluster.override),
		"holds": fake.clusterHolds(clusterID),
	}
}

func (fake *addonFixFake) setOverride(writer http.ResponseWriter, request *http.Request) {
	clusterID := addonFixFakeID(request.PathValue("cluster_id"))
	cluster := fake.cluster(writer, clusterID)
	if cluster == nil {
		return
	}
	var body map[string]json.RawMessage
	decodeJSON(fake.t, request, &body)
	fake.overrideBodies = append(fake.overrideBodies, body)
	var level string
	_ = json.Unmarshal(body["level"], &level)
	if !slices.Contains(addonFixFakeLevels, level) {
		fake.detail(writer, http.StatusBadRequest, "level must be one of you_run_it, together, ankra_runs_it")
		return
	}
	reason, isReasonValid := readReason(body["reason"])
	if !isReasonValid {
		fake.detail(writer, http.StatusBadRequest, "reason must be one line")
		return
	}
	before, after := fake.decision(cluster, cluster.override)["level"], fake.decision(cluster, &level)["level"]
	if after == "ankra_runs_it" && before != "ankra_runs_it" {
		if !fake.isAdmin {
			fake.detail(writer, http.StatusForbidden,
				"Only an organisation owner or admin can let Ankra upgrade add-ons on its own (ankra_runs_it). Nothing was changed.")
			return
		}
		if reason == "" {
			fake.reasonRequired(writer, "Say in one line why. Nothing was changed.")
			return
		}
	}
	cluster.override = &level
	writeJSON(fake.t, writer, http.StatusOK, fake.clusterResponse(clusterID))
}

// removalReason reads a removal's required reason, answering 400 for none.
func (fake *addonFixFake) removalReason(writer http.ResponseWriter, request *http.Request) (string, bool) {
	var body map[string]json.RawMessage
	decodeJSON(fake.t, request, &body)
	reason, isValid := readReason(body["reason"])
	if !isValid || reason == "" {
		fake.detail(writer, http.StatusBadRequest, "reason is required: say in one line why it is removed")
		return "", false
	}
	return reason, true
}

func (fake *addonFixFake) removeOverride(writer http.ResponseWriter, request *http.Request) {
	clusterID := addonFixFakeID(request.PathValue("cluster_id"))
	cluster := fake.cluster(writer, clusterID)
	if cluster == nil {
		return
	}
	reason, isRead := fake.removalReason(writer, request)
	if !isRead {
		return
	}
	if cluster.override != nil && fake.decision(cluster, nil)["level"] == "ankra_runs_it" && !fake.isAdmin {
		fake.detail(writer, http.StatusForbidden, "Only an organisation owner or admin can remove this: without it, Ankra would "+
			"upgrade these add-ons on its own (ankra_runs_it). Nothing was changed.")
		return
	}
	fake.removalReasons = append(fake.removalReasons, reason)
	cluster.override = nil
	writeJSON(fake.t, writer, http.StatusOK, fake.clusterResponse(clusterID))
}

func (fake *addonFixFake) listHolds(writer http.ResponseWriter, request *http.Request) {
	clusterID := addonFixFakeID(request.URL.Query().Get("cluster_id"))
	if clusterID == "" {
		writeJSON(fake.t, writer, http.StatusOK, map[string]any{"holds": append([]addonFixFakeHold{}, fake.holds...)})
		return
	}
	if fake.cluster(writer, clusterID) == nil {
		return
	}
	writeJSON(fake.t, writer, http.StatusOK, map[string]any{"holds": fake.clusterHolds(clusterID)})
}

func (fake *addonFixFake) createHold(writer http.ResponseWriter, request *http.Request) {
	var body map[string]json.RawMessage
	decodeJSON(fake.t, request, &body)
	fake.holdBodies = append(fake.holdBodies, body)
	var create struct {
		ChartName string  `json:"chart_name"`
		ClusterID *string `json:"cluster_id"`
		Reason    *string `json:"reason"`
	}
	raw, _ := json.Marshal(body)
	_ = json.Unmarshal(raw, &create)
	chartName := strings.ToLower(strings.TrimSpace(create.ChartName))
	if chartName == "" {
		fake.detail(writer, http.StatusBadRequest, "chart_name is required")
		return
	}
	if create.ClusterID != nil {
		lowered := addonFixFakeID(*create.ClusterID)
		create.ClusterID = &lowered
		if fake.cluster(writer, lowered) == nil {
			return
		}
	}
	for _, hold := range fake.holds {
		sameScope := (hold.ClusterID == nil && create.ClusterID == nil) ||
			(hold.ClusterID != nil && create.ClusterID != nil && *hold.ClusterID == *create.ClusterID)
		if hold.ChartName == chartName && sameScope {
			writeJSON(fake.t, writer, http.StatusOK, hold)
			return
		}
	}
	fake.nextHold++
	createdBy := "ops@example.com"
	hold := addonFixFakeHold{
		ID:        fmt.Sprintf("a0000000-0000-4000-8000-%012d", fake.nextHold),
		ClusterID: create.ClusterID, ChartName: chartName, Reason: create.Reason,
		CreatedAt: "2026-12-20T12:00:00Z", CreatedBy: &createdBy,
	}
	fake.holds = append(fake.holds, hold)
	writeJSON(fake.t, writer, http.StatusCreated, hold)
}

func (fake *addonFixFake) removeHold(writer http.ResponseWriter, request *http.Request) {
	holdID := request.PathValue("hold_id")
	index := slices.IndexFunc(fake.holds, func(hold addonFixFakeHold) bool { return hold.ID == holdID })
	reason, isRead := fake.removalReason(writer, request)
	if !isRead {
		return
	}
	if index < 0 {
		fake.detail(writer, http.StatusNotFound, "Add-on hold not found")
		return
	}
	hold := fake.holds[index]
	leavesRunning := fake.policy.ProductionLevel == "ankra_runs_it" || fake.policy.NonProductionLevel == "ankra_runs_it"
	if hold.ClusterID != nil {
		cluster := fake.clusters[*hold.ClusterID]
		leavesRunning = fake.decision(cluster, cluster.override)["level"] == "ankra_runs_it"
	}
	if leavesRunning && !fake.isAdmin {
		fake.detail(writer, http.StatusForbidden, "Only an organisation owner or admin can remove this: without it, Ankra would "+
			"upgrade these add-ons on its own (ankra_runs_it). Nothing was changed.")
		return
	}
	fake.removalReasons = append(fake.removalReasons, reason)
	fake.holds = slices.Delete(fake.holds, index, index+1)
	writeJSON(fake.t, writer, http.StatusOK, hold)
}

// patchKeys lists the members of a recorded PATCH body, sorted.
func patchKeys(body map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(body))
	for key := range body {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// addonFixWarnings records the warnings the provider hands Terraform while
// planning and applying, so an acceptance test can check one:
// terraform-plugin-testing checks errors only.
type addonFixWarnings struct {
	mutex sync.Mutex
	seen  []string
}

func (warnings *addonFixWarnings) record(diagnostics []*tfprotov6.Diagnostic) {
	warnings.mutex.Lock()
	defer warnings.mutex.Unlock()
	for _, diagnostic := range diagnostics {
		if diagnostic != nil && diagnostic.Severity == tfprotov6.DiagnosticSeverityWarning {
			warnings.seen = append(warnings.seen, diagnostic.Summary+": "+diagnostic.Detail)
		}
	}
}

// reset forgets what was recorded so far.
func (warnings *addonFixWarnings) reset() {
	warnings.mutex.Lock()
	defer warnings.mutex.Unlock()
	warnings.seen = nil
}

// count is how many recorded warnings contain text.
func (warnings *addonFixWarnings) count(text string) int {
	warnings.mutex.Lock()
	defer warnings.mutex.Unlock()
	found := 0
	for _, warning := range warnings.seen {
		if strings.Contains(warning, text) {
			found++
		}
	}
	return found
}

// expect checks that a recorded warning contains each of texts.
func (warnings *addonFixWarnings) expect(texts ...string) error {
	for _, text := range texts {
		if warnings.count(text) == 0 {
			warnings.mutex.Lock()
			seen := append([]string(nil), warnings.seen...)
			warnings.mutex.Unlock()
			return fmt.Errorf("no warning said %q; warnings: %q", text, seen)
		}
	}
	return nil
}

// factories is testAccProtoV6ProviderFactories with the warnings recorded.
func (warnings *addonFixWarnings) factories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"ankra": func() (tfprotov6.ProviderServer, error) {
			server, serverError := providerserver.NewProtocol6WithError(New("test")())()
			if serverError != nil {
				return nil, serverError
			}
			return addonFixRecordingServer{ProviderServer: server, warnings: warnings}, nil
		},
	}
}

type addonFixRecordingServer struct {
	tfprotov6.ProviderServer
	warnings *addonFixWarnings
}

func (server addonFixRecordingServer) PlanResourceChange(ctx context.Context, request *tfprotov6.PlanResourceChangeRequest) (*tfprotov6.PlanResourceChangeResponse, error) {
	response, planError := server.ProviderServer.PlanResourceChange(ctx, request)
	if response != nil {
		server.warnings.record(response.Diagnostics)
	}
	return response, planError
}

func (server addonFixRecordingServer) ApplyResourceChange(ctx context.Context, request *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	response, applyError := server.ProviderServer.ApplyResourceChange(ctx, request)
	if response != nil {
		server.warnings.record(response.Diagnostics)
	}
	return response, applyError
}

// addonFixBeforeApply is a pre-apply plan check that changes the fake
// between the plan and the apply of a step: the testing framework applies
// the saved plan without refreshing, as `terraform apply plan.tfplan` does.
type addonFixBeforeApply func()

func (change addonFixBeforeApply) CheckPlan(_ context.Context, _ plancheck.CheckPlanRequest, _ *plancheck.CheckPlanResponse) {
	change()
}

// requestCount is how many served requests start with prefix ("POST /api/...").
func (fake *addonFixFake) requestCount(prefix string) int {
	count := 0
	for _, served := range fake.served() {
		if strings.HasPrefix(served, prefix) {
			count++
		}
	}
	return count
}
