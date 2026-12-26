// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"os"
	"testing"
	"time"
)

// TestMain shortens every poll and retry interval once, before any test runs.
// The acceptance tests run in parallel (resource.ParallelTest), so no parallel
// test may change a package variable. A test that moves clusterSettingsNow or
// sets an environment variable uses resource.Test: the testing package runs
// those one at a time, before it starts any parallel test.
func TestMain(m *testing.M) {
	applicationDeployRetryInterval = 50 * time.Millisecond
	bastionAllowedIPsPollInterval = 10 * time.Millisecond
	catalogueProvisioningPollInterval = 10 * time.Millisecond
	clusterGonePollInterval = 10 * time.Millisecond
	ssoVerificationPollInterval = 10 * time.Millisecond
	managedPoolPollInterval = 10 * time.Millisecond
	managedServicePollInterval = 10 * time.Millisecond
	managedStepErrorPatience = 0
	managedWaitPollInterval = 10 * time.Millisecond
	nodeGroupPollInterval = 10 * time.Millisecond
	pipelineRepositoryRetryInterval = 50 * time.Millisecond
	playgroundPollInterval = 10 * time.Millisecond
	os.Exit(m.Run())
}
