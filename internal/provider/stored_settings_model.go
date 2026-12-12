// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"reflect"

	"github.com/hashicorp/terraform-plugin-framework/attr"
)

// configuredModelChanges compares every attribute the configuration sets with
// the same attribute of the stored model; configured and stored point to the
// resource's model struct. An attribute the platform stores as null holds
// nothing yet, so it is no change; the second result reports whether such an
// attribute is configured, which leaves something to write.
func configuredModelChanges(configured, stored any) (storedSettingChanges, bool) {
	configuredValue, storedValue := reflect.ValueOf(configured).Elem(), reflect.ValueOf(stored).Elem()
	var changes storedSettingChanges
	isWriteNeeded := false
	for index := 0; index < configuredValue.NumField(); index++ {
		name := configuredValue.Type().Field(index).Tag.Get("tfsdk")
		configuredAttribute, isConfiguredAttribute := configuredValue.Field(index).Interface().(attr.Value)
		storedAttribute, isStoredAttribute := storedValue.Field(index).Interface().(attr.Value)
		if name == "id" || !isConfiguredAttribute || !isStoredAttribute || configuredAttribute.IsNull() || configuredAttribute.IsUnknown() {
			continue
		}
		if storedAttribute.IsNull() {
			isWriteNeeded = true
			continue
		}
		if !configuredAttribute.Equal(storedAttribute) {
			changes = append(changes, storedSettingChange{name: name, stored: storedAttribute.String(), configured: configuredAttribute.String()})
		}
	}
	return changes, isWriteNeeded
}
