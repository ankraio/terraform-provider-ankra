// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// registryImagesFake answers the image route as the platform does
// (go/internal/helmapi/registryimages.go): pages by cursor, 404 for a
// repository a visible project does not hold and 422 for a project the
// registry cannot show. The second page repeats the first one's last image,
// as a push between the two reads makes it.
func registryImagesFake(t *testing.T) (*routeFake, *[]string) {
	fake := newRouteFake(t)
	queries := &[]string{}
	image := func(name string, pulledAt any, scan any) map[string]any {
		return map[string]any{"digest": "sha256:" + name, "tags": []string{name}, "size_bytes": 1048576,
			"pushed_at": "2026-12-08T09:00:00.000Z", "pulled_at": pulledAt, "scan": scan}
	}
	scan := func(status string, hasSummary bool, severity any, total int, counts map[string]int) map[string]any {
		return map[string]any{"status": status, "has_summary": hasSummary, "severity": severity, "total": total,
			"fixable": total / 2, "severity_counts": counts, "completed_at": nil}
	}
	fake.handle("GET /api/v1/org/registry-projects/{project}/images", func(writer http.ResponseWriter, request *http.Request) {
		*queries = append(*queries, request.URL.RawQuery)
		project, repository := request.PathValue("project"), request.URL.Query().Get("repository")
		if project == "hidden" {
			writeJSON(t, writer, http.StatusUnprocessableEntity, map[string]any{"detail": "The registry project is not visible"})
			return
		}
		if repository == "missing" {
			writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "Registry repository not found"})
			return
		}
		page := map[string]any{"project": project, "repository": repository, "path": "org-acme/" + repository,
			"images": []any{}, "total_count": nil, "next_cursor": nil}
		switch {
		case repository == "empty":
		case repository == "looping":
			page["next_cursor"] = "again"
		case request.URL.Query().Get("cursor") == "":
			untagged := image("untagged", nil, nil)
			untagged["tags"] = nil
			page["images"] = []any{
				image("counted", "2026-12-09T09:00:00.000Z", scan("succeeded", true, "High", 6, map[string]int{"High": 6})),
				image("clean", nil, scan("succeeded", true, "None", 0, nil)),
				image("uncounted", nil, scan("succeeded", false, nil, 0, map[string]int{})),
				untagged,
			}
			page["next_cursor"] = "second"
		default:
			page["images"] = []any{image("untagged", nil, nil), image("oldest", nil, scan("running", false, nil, 0, map[string]int{}))}
		}
		writeJSON(t, writer, http.StatusOK, page)
	})
	return fake, queries
}

func TestAccRegistryImagesDataSource(t *testing.T) {
	fake, queries := registryImagesFake(t)
	const address = "data.ankra_registry_images.this"
	config := func(attributes string) string {
		return fake.providerBlock() + fmt.Sprintf("data \"ankra_registry_images\" \"this\" {\n%s\n}\n", attributes)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(`repository = "storefront/api"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", "default/storefront/api"),
					resource.TestCheckResourceAttr(address, "project", "default"),
					resource.TestCheckResourceAttr(address, "path", "org-acme/storefront/api"),
					resource.TestCheckResourceAttr(address, "has_more", "false"),
					resource.TestCheckResourceAttr(address, "images.#", "5"),
					resource.TestCheckResourceAttr(address, "images.0.digest", "sha256:counted"),
					resource.TestCheckResourceAttr(address, "images.0.tags.0", "counted"),
					resource.TestCheckResourceAttr(address, "images.0.size_bytes", "1048576"),
					resource.TestCheckResourceAttr(address, "images.0.pulled_at", "2026-12-09T09:00:00.000Z"),
					resource.TestCheckResourceAttr(address, "images.0.scan.severity", "High"),
					resource.TestCheckResourceAttr(address, "images.0.scan.total", "6"),
					resource.TestCheckResourceAttr(address, "images.0.scan.fixable", "3"),
					resource.TestCheckResourceAttr(address, "images.0.scan.severity_counts.High", "6"),
					// A counted zero is a zero.
					resource.TestCheckResourceAttr(address, "images.1.scan.total", "0"),
					resource.TestCheckResourceAttr(address, "images.1.scan.severity_counts.%", "0"),
					resource.TestCheckNoResourceAttr(address, "images.1.pulled_at"),
					// The zeros of a scan without a summary are not.
					resource.TestCheckResourceAttr(address, "images.2.scan.status", "succeeded"),
					resource.TestCheckResourceAttr(address, "images.2.scan.has_summary", "false"),
					resource.TestCheckNoResourceAttr(address, "images.2.scan.total"),
					resource.TestCheckNoResourceAttr(address, "images.2.scan.fixable"),
					resource.TestCheckNoResourceAttr(address, "images.2.scan.severity_counts.%"),
					resource.TestCheckNoResourceAttr(address, "images.3.scan.status"),
					resource.TestCheckResourceAttr(address, "images.3.tags.#", "0"),
					resource.TestCheckResourceAttr(address, "images.4.digest", "sha256:oldest"),
					resource.TestCheckResourceAttr(address, "images.4.scan.status", "running"),
				),
			},
			{
				// Cut within a page, and at a page's end with another to read.
				Config: config("project = \"shared\"\nrepository = \"storefront/api\"\nmax_images = 2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", "shared/storefront/api"),
					resource.TestCheckResourceAttr(address, "images.#", "2"),
					resource.TestCheckResourceAttr(address, "has_more", "true"),
				),
			},
			{
				Config: config("repository = \"storefront/api\"\nmax_images = 4"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "images.#", "4"),
					resource.TestCheckResourceAttr(address, "has_more", "true"),
				),
			},
			{Config: config(`repository = "missing"`), ExpectError: regexp.MustCompile("Registry repository not found")},
			{Config: config("project = \"hidden\"\nrepository = \"missing\""),
				ExpectError: regexp.MustCompile(`(?s)Unable to list registry images.*project is not\s+visible`)},
			{Config: config(`repository = "looping"`), ExpectError: regexp.MustCompile("Unable to list registry images")},
			{Config: config("repository = \"empty\"\nmax_images = 0"), ExpectError: regexp.MustCompile("max_images")},
			{
				// Last, because the test destroys with its last configuration.
				Config: config(`repository = "empty"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "images.#", "0"),
					resource.TestCheckResourceAttr(address, "has_more", "false"),
				),
			},
		},
	})
	if len(*queries) < 2 || (*queries)[0] != "limit=100&repository=storefront%2Fapi" ||
		(*queries)[1] != "cursor=second&limit=100&repository=storefront%2Fapi" {
		t.Errorf("queries = %v", *queries)
	}
}
