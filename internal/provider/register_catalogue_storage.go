// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// catalogueAndStorageResources are stack profiles, backup vaults, buckets, the image registry, Ankra Pages and the domain landing page.
func catalogueAndStorageResources() []func() resource.Resource {
	return []func() resource.Resource{
		NewStackProfileResource,
		NewStackProfileVersionResource,
		NewStackProfileShareResource,
		NewStackProfileLogoResource,
		NewBackupVaultResource,
		NewStackBackupProtectionResource,
		NewObjectStorageBucketResource,
		NewRegistryProjectResource,
		NewRegistryRobotResource,
		NewRegistryRetentionResource,
		NewPagesCustomDomainResource,
		NewPagesPrimaryDomainResource,
		NewPagesSiteGrantResource,
		NewPagesSiteNetworksResource,
		NewPagesSiteHeadersResource,
		NewPagesRulesResource,
		NewDomainLandingPageResource,
		NewDomainLandingLogoResource,
	}
}

func catalogueAndStorageDataSources() []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewStackProfilesDataSource,
		NewBackupVaultsDataSource,
		NewObjectStorageBucketsDataSource,
		NewRegistryProjectsDataSource,
		NewRegistryRobotsDataSource,
		NewRegistryImagesDataSource,
	}
}
