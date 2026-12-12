// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"reflect"

	"github.com/hashicorp/terraform-plugin-framework/attr"
)

// storedSettingNotComparable stands for a model field this file cannot
// compare; a create or update over it is refused rather than guessed.
const storedSettingNotComparable = "(cannot be compared)"

// modelAttributes calls visit with the tfsdk name and value of each field of
// the model structs the pointers name, in field order; a field that is not an
// attr.Value is passed as nil.
func modelAttributes(model any, visit func(name string, value attr.Value)) {
	value := reflect.ValueOf(model).Elem()
	for index := 0; index < value.NumField(); index++ {
		attribute, _ := value.Field(index).Interface().(attr.Value)
		visit(value.Type().Field(index).Tag.Get("tfsdk"), attribute)
	}
}

// modelAttribute returns one named attribute of a model, nil when it is not
// an attr.Value.
func modelAttribute(model any, name string) attr.Value {
	var found attr.Value
	modelAttributes(model, func(fieldName string, value attr.Value) {
		if fieldName == name {
			found = value
		}
	})
	return found
}

// configuredModelChanges compares every attribute the configuration sets with
// the same attribute of the stored model; configured and stored point to the
// resource's model struct. An attribute the platform stores as null holds
// nothing yet, so it is no change; the second result reports whether such an
// attribute is configured, which leaves something to write. A field that is
// not an attr.Value is a change, so the create is refused.
func configuredModelChanges(configured, stored any) (storedSettingChanges, bool) {
	var changes storedSettingChanges
	isWriteNeeded := false
	modelAttributes(configured, func(name string, configuredAttribute attr.Value) {
		if name == "id" {
			return
		}
		storedAttribute := modelAttribute(stored, name)
		if configuredAttribute == nil || storedAttribute == nil {
			changes = append(changes, storedSettingChange{name: name, stored: storedSettingNotComparable, configured: storedSettingNotComparable})
			return
		}
		if configuredAttribute.IsNull() || configuredAttribute.IsUnknown() {
			return
		}
		if storedAttribute.IsNull() {
			isWriteNeeded = true
			return
		}
		if !configuredAttribute.Equal(storedAttribute) {
			changes = append(changes, storedSettingChange{name: name, stored: storedAttribute.String(), configured: configuredAttribute.String()})
		}
	})
	return changes, isWriteNeeded
}

// changedModelAttributes fills changed, a pointer to a zero model, with the
// attributes of plan that are known and differ from state: what an update
// writes. It returns their names.
func changedModelAttributes(plan, state, changed any) []string {
	var names []string
	target := reflect.ValueOf(changed).Elem()
	planValue := reflect.ValueOf(plan).Elem()
	modelAttributes(plan, func(name string, planned attr.Value) {
		if name == "id" || planned == nil || planned.IsUnknown() || planned.IsNull() {
			return
		}
		inState := modelAttribute(state, name)
		if inState != nil && planned.Equal(inState) {
			return
		}
		for index := 0; index < planValue.NumField(); index++ {
			if planValue.Type().Field(index).Tag.Get("tfsdk") == name {
				target.Field(index).Set(planValue.Field(index))
			}
		}
		names = append(names, name)
	})
	return names
}

// storedChangesSinceRefresh compares, for each attribute an update writes,
// what the platform stores now with what the last refresh saw.
func storedChangesSinceRefresh(names []string, stored, state any) storedSettingChanges {
	var changes storedSettingChanges
	for _, name := range names {
		storedAttribute, stateAttribute := modelAttribute(stored, name), modelAttribute(state, name)
		if storedAttribute == nil || stateAttribute == nil {
			changes = append(changes, storedSettingChange{name: name, stored: storedSettingNotComparable, configured: storedSettingNotComparable})
			continue
		}
		if !storedAttribute.Equal(stateAttribute) {
			changes = append(changes, storedSettingChange{name: name, stored: storedAttribute.String(), configured: stateAttribute.String()})
		}
	}
	return changes
}
