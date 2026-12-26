// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	clusterGroupFakeProduction = "0b6f1d2e-1111-4222-8333-944445555666"
	clusterGroupFakeStaging    = "0b6f1d2e-1111-4222-8333-944445555777"
	clusterGroupFakeUnknown    = "0b6f1d2e-1111-4222-8333-944445555888"
)

type clusterGroupFakeGroup struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Slug           string            `json:"slug"`
	Description    string            `json:"description"`
	MembershipMode string            `json:"membership_mode"`
	Selector       map[string]string `json:"selector,omitempty"`
	CreatedAt      string            `json:"created_at"`
	members        []string
}

// clusterGroupFake mirrors the cluster group routes (cluster
// go/internal/orgapi/orgapi.go): a create answers 200, setting a selector
// drops the members, and the members read is refused to a narrower token.
type clusterGroupFake struct {
	*routeFake
	groups           []*clusterGroupFakeGroup
	created          int
	memberWrites     int
	isMembershipDark bool
}

func newClusterGroupFake(t *testing.T) *clusterGroupFake {
	t.Helper()
	fake := &clusterGroupFake{routeFake: newRouteFake(t)}
	base := "/api/v1/org/organisation/cluster-groups"
	fake.handle("GET "+base, func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, map[string]any{"groups": append([]*clusterGroupFakeGroup{}, fake.groups...)})
	})
	fake.handle("POST "+base, func(writer http.ResponseWriter, request *http.Request) {
		var group clusterGroupFakeGroup
		decodeJSON(t, request, &group)
		if slices.ContainsFunc(fake.groups, func(stored *clusterGroupFakeGroup) bool { return stored.Slug == group.Slug }) {
			writeJSON(t, writer, http.StatusConflict, map[string]any{"detail": "A cluster group with slug '" + group.Slug + "' already exists"})
			return
		}
		fake.created++
		group.ID = fmt.Sprintf("7a000000-0000-4000-8000-%012d", fake.created)
		fake.groups = append(fake.groups, &group)
		writeJSON(t, writer, http.StatusOK, group)
	})
	fake.handle("DELETE "+base+"/{group_id}", fake.groupHandler(func(writer http.ResponseWriter, _ *http.Request, group *clusterGroupFakeGroup) {
		fake.groups = slices.DeleteFunc(fake.groups, func(stored *clusterGroupFakeGroup) bool { return stored == group })
		writeJSON(t, writer, http.StatusOK, map[string]any{"success": true})
	}))
	fake.handle("PUT "+base+"/{group_id}/members", fake.groupHandler(func(writer http.ResponseWriter, request *http.Request, group *clusterGroupFakeGroup) {
		var body struct {
			ClusterIDs []string `json:"cluster_ids"`
		}
		decodeJSON(t, request, &body)
		if slices.Contains(body.ClusterIDs, clusterGroupFakeUnknown) {
			writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "Cluster " + clusterGroupFakeUnknown + " not found in organisation"})
			return
		}
		fake.memberWrites++
		group.members = body.ClusterIDs
		writeJSON(t, writer, http.StatusOK, map[string]any{"success": true})
	}))
	fake.handle("PUT "+base+"/{group_id}/selector", fake.groupHandler(func(writer http.ResponseWriter, request *http.Request, group *clusterGroupFakeGroup) {
		var body struct {
			Selector map[string]string `json:"selector"`
		}
		decodeJSON(t, request, &body)
		group.Selector, group.MembershipMode, group.members = body.Selector, "dynamic", nil
		writeJSON(t, writer, http.StatusOK, map[string]any{"success": true})
	}))
	fake.handle("GET "+base+"/{group_id}/membership", fake.groupHandler(func(writer http.ResponseWriter, _ *http.Request, group *clusterGroupFakeGroup) {
		if fake.isMembershipDark {
			writeJSON(t, writer, http.StatusForbidden, map[string]any{"detail": "This token may not call this route"})
			return
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"cluster_ids": append([]string{}, group.members...)})
	}))
	return fake
}

func (fake *clusterGroupFake) groupHandler(serve func(http.ResponseWriter, *http.Request, *clusterGroupFakeGroup)) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		index := slices.IndexFunc(fake.groups, func(stored *clusterGroupFakeGroup) bool { return stored.ID == request.PathValue("group_id") })
		if index < 0 {
			writeJSON(fake.t, writer, http.StatusNotFound, map[string]any{"detail": "Cluster group not found"})
			return
		}
		serve(writer, request, fake.groups[index])
	}
}

func clusterGroupConfig(fake *clusterGroupFake, name string, membership string) string {
	return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_cluster_group" "test" {
  name = %q
  slug = "production"
  %s
}
`, name, membership)
}

func clusterGroupListed(clusterID string) string {
	return fmt.Sprintf("cluster_ids = [%q]", clusterID)
}

func clusterGroupAction(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("ankra_cluster_group.test", action)}}
}

func TestAccClusterGroupLifecycle(t *testing.T) {
	fake := newClusterGroupFake(t)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if len(fake.groups) != 0 {
				return fmt.Errorf("destroy left %d groups", len(fake.groups))
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: clusterGroupConfig(fake, "Production", clusterGroupListed(clusterGroupFakeProduction)),
				Check:  resource.TestCheckResourceAttr("ankra_cluster_group.test", "cluster_ids.#", "1"),
			},
			{ResourceName: "ankra_cluster_group.test", ImportState: true, ImportStateId: "production", ImportStateVerify: true},
			{ResourceName: "ankra_cluster_group.test", ImportState: true, ImportStateVerify: true},
			{
				PreConfig:        func() { fake.groups[0].members = []string{clusterGroupFakeStaging} },
				Config:           clusterGroupConfig(fake, "Production", clusterGroupListed(clusterGroupFakeProduction)),
				ConfigPlanChecks: clusterGroupAction(plancheck.ResourceActionUpdate),
				Check: func(_ *terraform.State) error {
					if !slices.Equal(fake.groups[0].members, []string{clusterGroupFakeProduction}) {
						return fmt.Errorf("the group holds %v", fake.groups[0].members)
					}
					return nil
				},
			},
			{
				Config:           clusterGroupConfig(fake, "Production", `selector = { environment = "production" }`),
				ConfigPlanChecks: clusterGroupAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_cluster_group.test", "selector.environment", "production"),
					resource.TestCheckNoResourceAttr("ankra_cluster_group.test", "cluster_ids"),
				),
			},
			{ResourceName: "ankra_cluster_group.test", ImportState: true, ImportStateVerify: true},
			{
				Config:           clusterGroupConfig(fake, "Production", "cluster_ids = []"),
				ConfigPlanChecks: clusterGroupAction(plancheck.ResourceActionDestroyBeforeCreate),
			},
			{
				Config:           clusterGroupConfig(fake, "Live", "cluster_ids = []"),
				ConfigPlanChecks: clusterGroupAction(plancheck.ResourceActionDestroyBeforeCreate),
			},
			{
				PreConfig:        func() { fake.groups = nil },
				Config:           clusterGroupConfig(fake, "Live", "cluster_ids = []"),
				ConfigPlanChecks: clusterGroupAction(plancheck.ResourceActionCreate),
			},
		},
	})
}

// TestAccClusterGroupMembersHiddenFromToken uses a token the platform does
// not show the members to: the value in state stays and plans no change.
func TestAccClusterGroupMembersHiddenFromToken(t *testing.T) {
	fake := newClusterGroupFake(t)
	fake.isMembershipDark = true
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: clusterGroupConfig(fake, "Production", clusterGroupListed(clusterGroupFakeProduction))},
			{
				Config:           clusterGroupConfig(fake, "Production", clusterGroupListed(clusterGroupFakeProduction)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: clusterGroupConfig(fake, "Production", clusterGroupListed(clusterGroupFakeStaging)),
				Check: func(_ *terraform.State) error {
					if fake.memberWrites != 2 || !slices.Equal(fake.groups[0].members, []string{clusterGroupFakeStaging}) {
						return fmt.Errorf("%d writes left %v", fake.memberWrites, fake.groups[0].members)
					}
					return nil
				},
			},
		},
	})
}

func TestAccClusterGroupRefusals(t *testing.T) {
	fake := newClusterGroupFake(t)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      clusterGroupConfig(fake, "Production", clusterGroupListed(clusterGroupFakeProduction)+"\n  selector = { environment = \"production\" }"),
				ExpectError: regexp.MustCompile(`cluster_ids conflicts with selector`),
			},
			{Config: clusterGroupConfig(fake, "Production", "selector = {}"), ExpectError: regexp.MustCompile(`Empty selector`)},
			{
				Config: fake.providerBlock() + `
resource "ankra_cluster_group" "test" {
  name = "Production"
  slug = "Production"
}
`,
				ExpectError: regexp.MustCompile(`Invalid slug`),
			},
			{
				Config:      clusterGroupConfig(fake, "Production", clusterGroupListed(clusterGroupFakeUnknown)),
				ExpectError: regexp.MustCompile(`not\s+found\s+in\s+organisation`),
			},
		},
	})
}

func TestAccClusterGroupSlugTakenPointsAtImport(t *testing.T) {
	fake := newClusterGroupFake(t)
	fake.groups = []*clusterGroupFakeGroup{{ID: "7a000000-0000-4000-8000-0000000000aa", Name: "Production", Slug: "production", MembershipMode: "dynamic",
		Selector: map[string]string{"environment": "production"}}}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: clusterGroupConfig(fake, "Production", ""), ExpectError: regexp.MustCompile(`terraform\s+import`)},
			{
				Config: fake.providerBlock() + `data "ankra_cluster_groups" "all" {}`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.ankra_cluster_groups.all", "groups.#", "1"),
					resource.TestCheckResourceAttr("data.ankra_cluster_groups.all", "groups.0.selector.environment", "production"),
					resource.TestCheckNoResourceAttr("data.ankra_cluster_groups.all", "groups.0.description"),
				),
			},
		},
	})
}
