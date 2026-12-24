// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// securityResources are finding dispositions, compliance frameworks,
// per-cluster security report schedules, security baseline modes, the
// organisation's fix deadlines, compliance evidence destinations, and the
// security fixes for add-ons setting with its cluster levels and holds.
func securityResources() []func() resource.Resource {
	return []func() resource.Resource{
		NewSecurityDispositionResource,
		NewSecurityComplianceFrameworkResource,
		NewSecurityReportScheduleResource,
		NewClusterSecurityPolicyModeResource,
		NewSecuritySettingsResource,
		NewSecurityEvidenceDestinationResource,
		NewAddonFixPolicyResource,
		NewAddonFixClusterOverrideResource,
		NewAddonFixHoldResource,
	}
}

func securityDataSources() []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewSecurityComplianceFrameworksDataSource,
		NewSecurityDispositionsDataSource,
		NewAddonFixPolicyDataSource,
	}
}
