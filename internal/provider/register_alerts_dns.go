// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// alertAndDNSResources are alert definitions, stop settings, service alerts, destinations, routes and ingest
// credentials, organisation DNS, the access gateway policies of Ankra Cloud DNS
// zones, the edge WAF of hosted zones and projects, and Ankra Tunnels.
func alertAndDNSResources() []func() resource.Resource {
	return []func() resource.Resource{
		NewAlertDestinationResource,
		NewAlertRouteResource,
		NewAlertRuleResource,
		NewAlertStopSettingResource,
		NewServiceAlertResource,
		NewAlertIngestCredentialResource,
		NewOrganisationDNSRecordResource,
		NewOrganisationCustomDNSZoneResource,
		NewOrganisationDomainResource,
		NewDNSCredentialResource,
		NewCloudflareCredentialResource,
		NewCloudflareDNSRecordResource,
		NewCloudDNSZoneAccessResource,
		NewOrganisationDNSZoneWAFResource,
		NewOrganisationDNSZoneWAFHostnameResource,
		NewOrganisationDNSZoneWAFRuleResource,
		NewProjectWAFResource,
		NewProjectWAFRuleResource,
		NewTunnelResource,
	}
}

func alertAndDNSDataSources() []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewAlertDestinationsDataSource,
		NewAlertRoutesDataSource,
		NewOrganisationDNSZoneDataSource,
		NewOrganisationDNSRecordsDataSource,
		NewOrganisationCustomDNSZonesDataSource,
		NewDNSCredentialsDataSource,
		NewCloudflareCredentialsDataSource,
		NewCloudflareDomainsDataSource,
		NewCloudflareDNSRecordsDataSource,
		NewSlackChannelsDataSource,
		NewTeamsChannelsDataSource,
		NewClusterDNSZonesDataSource,
		NewAlertIngestCredentialsDataSource,
		NewCloudDNSZonesDataSource,
		NewOrganisationDNSZoneWAFDataSource,
		NewDNSDomainsDataSource,
		NewTunnelDataSource,
	}
}
