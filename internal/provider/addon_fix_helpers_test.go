// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"errors"
	"strings"
	"testing"

	"ankra.io/terraform-provider-ankra/internal/client"
)

// TestAddonFixErrorTextNeverShowsTheBody: every refusal of the add-on fix
// routes reads as a sentence with what to do, and no response body, not
// even the request echo pydantic carries, reaches the diagnostic.
func TestAddonFixErrorTextNeverShowsTheBody(t *testing.T) {
	path := "/api/v1/org/security/addon-autofix-policy"
	for _, check := range []struct {
		name      string
		status    int
		body      string
		clusterID string
		want      []string
	}{
		{"missing permission", 403, `{"detail":"permission_denied","permission":"security.manage","scope_type":"organisation"}`, "",
			[]string{"does not carry the security.manage permission", "Nothing was changed", "answered 403"}},
		{"owner or admin", 403, `{"detail":"Only an organisation owner or admin can let Ankra upgrade add-ons on its own (ankra_runs_it). Nothing was changed."}`, "",
			[]string{"The platform refused the change: Only an organisation owner or admin", "organisation.manage"}},
		{"reason required", 422, `{"detail":"Say in one line why. Nothing was changed.","error_code":"ADDON_AUTOFIX_REASON_REQUIRED"}`, "",
			[]string{"Say in one line why", "Set reason to one line"}},
		{"validation", 422, `{"detail":[{"loc":["body","colour"],"msg":"Extra inputs are not permitted","type":"extra_forbidden","input":"secret value"}]}`, "",
			[]string{"The platform refused the request: body.colour: Extra inputs are not permitted"}},
		{"bounds", 400, `{"detail":"production_rehearsal_hours must be between 24 and 720, got 5"}`, "",
			[]string{"The platform refused a value: production_rehearsal_hours must be between 24 and 720, got 5."}},
		{"cluster out of scope", 404, `{"detail":"Cluster not found"}`, "0c1d2e3f-4a5b-4c6d-8e7f-901a2b3c4d5e",
			[]string{"not visible in the provider's organisation and project scope", "terraform state rm"}},
		{"hold gone", 404, `{"detail":"Add-on hold not found"}`, "", []string{"Not found: Add-on hold not found."}},
		{"expired token", 401, `{"detail":"permission_denied"}`, "", []string{"missing, expired or revoked"}},
		{"not JSON", 502, `<html>bad gateway</html>`, "", []string{"it did not say why", "answered 502"}},
	} {
		t.Run(check.name, func(t *testing.T) {
			text := addonFixErrorText(&client.APIError{Method: "PATCH", Path: path, StatusCode: check.status, Body: check.body}, check.clusterID)
			for _, want := range check.want {
				if !strings.Contains(text, want) {
					t.Errorf("%q does not say %q", text, want)
				}
			}
			for _, leak := range []string{"{", `"detail"`, "<html>", "secret value"} {
				if strings.Contains(text, leak) {
					t.Errorf("%q carries the response body (%q)", text, leak)
				}
			}
		})
	}
	if text := addonFixErrorText(errors.New("dial tcp: refused"), ""); text != "dial tcp: refused" {
		t.Errorf("a transport error reads %q", text)
	}
}

func TestAddonFixSettingPatchBody(t *testing.T) {
	level, blank, reason := "ankra_runs_it", "  ", "Rehearsed for a month"
	hours := int64(48)
	body := client.AddonFixSettingPatch{ProductionLevel: &level, ProductionRehearsalHours: &hours, ClearMaintenanceWindow: true, Reason: &reason}.Body()
	if len(body) != 4 || body["production_level"] != level || body["production_rehearsal_hours"] != hours ||
		body["reason"] != reason {
		t.Errorf("body = %v", body)
	}
	if window, present := body["maintenance_window"]; !present || window != nil {
		t.Errorf("ClearMaintenanceWindow sent %v (present %v); want null", window, present)
	}
	body = client.AddonFixSettingPatch{ProductionLevel: &level, Reason: &blank}.Body()
	if _, present := body["reason"]; present || len(body) != 1 {
		t.Errorf("a blank reason was sent, or another field: %v", body)
	}
	if !(client.AddonFixSettingPatch{Reason: &reason}).IsEmpty() {
		t.Error("a patch with only a reason names no field of the setting")
	}
}
