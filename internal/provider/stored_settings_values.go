// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// boolSetting formats a boolean.
func boolSetting(value bool) string {
	return strconv.FormatBool(value)
}

// listSetting formats a set of strings in sorted order.
func listSetting(values []string) string {
	sorted := append([]string(nil), values...)
	sort.Strings(sorted)
	quoted := make([]string, len(sorted))
	for index, value := range sorted {
		quoted[index] = strconv.Quote(value)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// sameJSON reports whether two JSON documents hold the same value; a document
// that does not parse matches nothing.
func sameJSON(left, right []byte) bool {
	var leftValue, rightValue any
	if json.Unmarshal(left, &leftValue) != nil || json.Unmarshal(right, &rightValue) != nil {
		return false
	}
	return reflect.DeepEqual(leftValue, rightValue)
}

// alreadyWritten adds to an error what an earlier write of the same apply
// already changed.
func alreadyWritten(detail string, written []string) string {
	if len(written) == 0 {
		return detail
	}
	return detail + "\n\nThis apply already changed " + strings.Join(written, " and ") + " before this failed; refresh to see it."
}

// refuseCreateOverSensitiveStoredSettings refuses a create that would change
// sensitive settings the platform already stores, naming each setting and
// showing neither value.
func refuseCreateOverSensitiveStoredSettings(diagnostics *diag.Diagnostics, subject, importCommand string, changes storedSettingChanges) bool {
	lines := make([]string, len(changes))
	for index, change := range changes {
		lines[index] = change.name + " (the values are sensitive and not shown)"
	}
	return refuseCreateWithChanges(diagnostics, subject, importCommand, lines)
}

// refuseUpdateOverChangedSensitiveSettings refuses an update over sensitive
// settings changed since the last refresh, showing neither value.
func refuseUpdateOverChangedSensitiveSettings(diagnostics *diag.Diagnostics, subject string, changes storedSettingChanges) bool {
	lines := make([]string, len(changes))
	for index, change := range changes {
		lines[index] = change.name + " (the values are sensitive and not shown)"
	}
	return refuseUpdateWithChanges(diagnostics, subject, lines)
}
