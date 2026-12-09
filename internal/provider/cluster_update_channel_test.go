// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

// updateChannelFake serves the update channel routes of every lane on a
// lanesFake: the stored channel per cluster, and a recommendation that
// depends only on the channel. While isEnabled is false both routes answer
// 404, as the platform does with the kubernetes_update_channels flag off.
type updateChannelFake struct {
	isEnabled bool
	channels  map[string]string
	writes    []string
	reads     int
}

var updateChannelFakeRecommendations = map[string]any{
	"stable":    nil,
	"fast":      "1.33.4",
	"candidate": "1.34.1",
}

func newUpdateChannelFake(t *testing.T, fake *lanesFake) *updateChannelFake {
	t.Helper()
	channelFake := &updateChannelFake{isEnabled: true, channels: map[string]string{}}
	notFound := func(writer http.ResponseWriter) {
		writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "Not Found"})
	}
	fake.handle("PUT /api/v1/clusters/{lane}/{id}/update-channel", func(writer http.ResponseWriter, request *http.Request) {
		cluster := fake.clusters[request.PathValue("id")]
		if !channelFake.isEnabled || cluster == nil || cluster.kind != request.PathValue("lane") {
			notFound(writer)
			return
		}
		var body map[string]any
		decodeJSON(t, request, &body)
		channel := fmt.Sprint(body["channel"])
		channelFake.channels[cluster.id] = channel
		channelFake.writes = append(channelFake.writes, request.PathValue("lane")+":"+channel)
		writeJSON(t, writer, http.StatusOK, map[string]any{"cluster_id": cluster.id, "channel": channel})
	})
	fake.handle("GET /api/v1/clusters/{lane}/{id}/upgrade-recommendation", func(writer http.ResponseWriter, request *http.Request) {
		cluster := fake.clusters[request.PathValue("id")]
		if !channelFake.isEnabled || cluster == nil || cluster.kind != request.PathValue("lane") {
			notFound(writer)
			return
		}
		channelFake.reads++
		channel := channelFake.channels[cluster.id]
		if channel == "" {
			channel = "stable"
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{
			"cluster_id": cluster.id, "channel": channel, "current_version": "1.32.6",
			"recommended_version": updateChannelFakeRecommendations[channel],
			"is_up_to_date":       updateChannelFakeRecommendations[channel] == nil, "reason": "test",
		})
	})
	return channelFake
}

// selfManagedClusterCases are minimal configurations of every self-managed
// cluster resource.
func selfManagedClusterCases() []laneCase {
	cases := make([]laneCase, 0, len(originalLaneConfigurations)+len(newLaneCases))
	for _, original := range originalLaneConfigurations {
		cases = append(cases, laneCase{resourceType: original.resourceType, lane: original.lane, arguments: original.arguments})
	}
	return append(cases, newLaneCases...)
}

// TestAccClusterUpdateChannel pins, on every self-managed cluster resource,
// that the channel is stored at create and its recommendation recorded, that
// a new channel changes in place and reads the recommendation again, that a
// channel changed outside Terraform shows as drift, that a refresh while the
// platform answers 404 keeps the recorded channel, and that removing the
// attribute writes nothing.
func TestAccClusterUpdateChannel(t *testing.T) {
	lanesFastPolling(t)
	for _, lane := range selfManagedClusterCases() {
		t.Run(lane.resourceType, func(subtest *testing.T) {
			fake := newLanesFake(subtest)
			channelFake := newUpdateChannelFake(subtest, fake)
			address := lane.resourceType + ".test"
			config := func(channel string) string {
				return fake.providerBlock() + fmt.Sprintf(`
resource %q "test" {
  name = "tf-%s"%s%s
}
`, lane.resourceType, lane.lane, lane.arguments, channel)
			}
			resource.Test(subtest, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: config("\n  kubernetes_update_channel = \"fast\""),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(address, "kubernetes_update_channel", "fast"),
							resource.TestCheckResourceAttr(address, "kubernetes_recommended_version", "1.33.4"),
						),
					},
					{
						Config: config("\n  kubernetes_update_channel = \"candidate\""),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
						},
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(address, "kubernetes_update_channel", "candidate"),
							resource.TestCheckResourceAttr(address, "kubernetes_recommended_version", "1.34.1"),
						),
					},
					{
						PreConfig: func() {
							for clusterID := range channelFake.channels {
								channelFake.channels[clusterID] = "stable"
							}
						},
						Config:             config("\n  kubernetes_update_channel = \"candidate\""),
						PlanOnly:           true,
						ExpectNonEmptyPlan: true,
					},
					{
						Config: config("\n  kubernetes_update_channel = \"candidate\""),
						Check:  resource.TestCheckResourceAttr(address, "kubernetes_update_channel", "candidate"),
					},
					{
						PreConfig: func() { channelFake.isEnabled = false },
						Config:    config("\n  kubernetes_update_channel = \"candidate\""),
						PlanOnly:  true,
					},
					{
						PreConfig: func() { channelFake.isEnabled = true },
						Config:    config(""),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckNoResourceAttr(address, "kubernetes_update_channel"),
							resource.TestCheckNoResourceAttr(address, "kubernetes_recommended_version"),
							lanesCheck(func() error {
								return lanesExpect("channel writes", channelFake.writes,
									[]string{lane.lane + ":fast", lane.lane + ":candidate", lane.lane + ":candidate"})
							}),
						),
					},
				},
			})
		})
	}
}

// TestAccClusterUpdateChannelFlagOff pins that a create the platform refuses
// the channel for keeps the new cluster, untainted, with a warning; that the
// next plan shows the channel again; and that applying it fails with the
// flag named, without replacing the cluster.
func TestAccClusterUpdateChannelFlagOff(t *testing.T) {
	lanesFastPolling(t)
	for _, lane := range selfManagedClusterCases() {
		t.Run(lane.resourceType, func(subtest *testing.T) {
			fake := newLanesFake(subtest)
			channelFake := newUpdateChannelFake(subtest, fake)
			channelFake.isEnabled = false
			address := lane.resourceType + ".test"
			config := fake.providerBlock() + fmt.Sprintf(`
resource %q "test" {
  name                      = "tf-%s"
  kubernetes_update_channel = "fast"%s
}
`, lane.resourceType, lane.lane, lane.arguments)
			resource.Test(subtest, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:             config,
						ExpectNonEmptyPlan: true,
					},
					{
						Config: config,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
						},
						ExpectError: regexp.MustCompile(`kubernetes_update_channels`),
					},
					{
						PreConfig: func() { channelFake.isEnabled = true },
						Config:    config,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(address, "kubernetes_update_channel", "fast"),
							lanesCheck(func() error {
								return lanesExpect("clusters created", fake.created, 1)
							}),
						),
					},
				},
			})
		})
	}
}
