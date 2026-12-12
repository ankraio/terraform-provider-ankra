// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// storedSettingNotSet stands for a setting the platform does not store, or
// one the configuration does not set.
const storedSettingNotSet = "(not set)"

// storedSettingChange is a setting a create would change: the value the
// platform stores and the configured one, each as the error shows it.
type storedSettingChange struct {
	name       string
	stored     string
	configured string
}

// storedSettingChanges is what a create would change in what the platform
// already stores.
//
// A resource that manages a setting the platform already holds follows one
// rule on create: when nothing is stored it writes; when the configuration
// matches what is stored it adopts it without writing; when anything differs,
// is missing from the configuration or is added to it, it refuses, because the
// plan shows only what is configured and never what it would replace.
type storedSettingChanges []storedSettingChange

// add records name when its stored and configured values differ.
func (changes *storedSettingChanges) add(name, stored, configured string) {
	if stored != configured {
		*changes = append(*changes, storedSettingChange{name: name, stored: stored, configured: configured})
	}
}

// quotedSetting formats an optional string.
func quotedSetting(value *string) string {
	if value == nil {
		return storedSettingNotSet
	}
	return strconv.Quote(*value)
}

// knownStringSetting formats a configured string; unknown or null is not set.
func knownStringSetting(value types.String) string {
	if value.IsNull() || value.IsUnknown() {
		return storedSettingNotSet
	}
	return strconv.Quote(value.ValueString())
}

// refuseCreateOverStoredSettings refuses a create that would change what the
// platform already stores, naming each setting as stored -> configured. It
// reports whether it refused.
func refuseCreateOverStoredSettings(diagnostics *diag.Diagnostics, subject, importCommand string, changes storedSettingChanges) bool {
	lines := make([]string, len(changes))
	for index, change := range changes {
		lines[index] = fmt.Sprintf("%s: %s -> %s", change.name, change.stored, change.configured)
	}
	return refuseCreateWithChanges(diagnostics, subject, importCommand, lines)
}

// refuseCreateWithChanges adds the refusal for the changes lines names; it
// reports whether there was any change to refuse.
func refuseCreateWithChanges(diagnostics *diag.Diagnostics, subject, importCommand string, lines []string) bool {
	if len(lines) == 0 {
		return false
	}
	diagnostics.AddError("Stored settings differ from the configuration",
		"The platform already stores "+subject+", and creating the resource would change it while the plan shows only what is "+
			"configured, not what it replaces:\n\n  "+strings.Join(lines, "\n  ")+
			"\n\nImport it first ("+importCommand+") so the plan shows each change, or make the configuration match what is stored. "+
			"Nothing was changed.")
	return true
}
