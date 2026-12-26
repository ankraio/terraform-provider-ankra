// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

// isFeatureNotEnabled reports whether requestError is the 404 the platform
// answers for every route of a feature that is off for the organisation. Its
// detail is exactly "Not Found", while an object that is gone is named in the
// detail ("Project not found"). It says nothing about the object, so a read
// must not drop the resource from state and a delete must not count as done.
func isFeatureNotEnabled(requestError error) bool {
	detail, isNotFound := clusterSettingsNotFoundDetail(requestError)
	return isNotFound && detail == "Not Found"
}
