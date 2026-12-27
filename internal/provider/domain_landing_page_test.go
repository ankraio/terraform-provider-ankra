// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

type domainLandingFake struct {
	*routeFake
	isOff    bool
	settings map[string]any
	image    []byte
}

func newDomainLandingFake(t *testing.T) *domainLandingFake {
	fake := &domainLandingFake{routeFake: newRouteFake(t), settings: map[string]any{"mode": "ankra", "headline": "", "paragraph": "",
		"buttons": []any{}, "accent": nil, "powered_by_ankra": true, "pages_site": nil, "logo": nil, "updated_at": nil}}
	const route = "/api/v1/org/domains/landing-page"
	enabled := func(handler http.HandlerFunc) http.HandlerFunc {
		return func(writer http.ResponseWriter, request *http.Request) {
			if fake.isOff {
				writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "Not Found"})
				return
			}
			handler(writer, request)
		}
	}
	answer := func(writer http.ResponseWriter) {
		writeJSON(t, writer, http.StatusOK, map[string]any{"settings": fake.settings})
	}
	fake.handle("GET "+route, enabled(func(writer http.ResponseWriter, _ *http.Request) { answer(writer) }))
	fake.handle("PUT "+route, enabled(func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]any
		decodeJSON(t, request, &body)
		if _, isSent := body["logo"]; isSent {
			t.Error("the settings must not carry the logo")
		}
		for key, value := range body {
			fake.settings[key] = value
		}
		fake.settings["updated_at"] = "2026-12-26T10:00:00Z"
		answer(writer)
	}))
	fake.handle("GET "+route+"/logo", enabled(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(fake.image)
	}))
	fake.handle("PUT "+route+"/logo", enabled(func(writer http.ResponseWriter, request *http.Request) {
		fake.image, _ = io.ReadAll(request.Body)
		fake.settings["logo"] = map[string]any{"content_type": request.Header.Get("Content-Type"), "sha256": stackProfileLogoDigest(fake.image)}
		answer(writer)
	}))
	fake.handle("DELETE "+route+"/logo", enabled(func(writer http.ResponseWriter, _ *http.Request) {
		fake.settings["logo"], fake.image = nil, nil
		answer(writer)
	}))
	return fake
}

func TestAccDomainLandingPage(t *testing.T) {
	fake := newDomainLandingFake(t)
	fake.isOff = true
	const address = "ankra_domain_landing_page.test"
	config := func(body string) string {
		return fake.providerBlock() + "resource \"ankra_domain_landing_page\" \"test\" {\n" + body + "\n}"
	}
	custom := `  mode      = "custom"
  headline  = "Something new is coming"
  accent    = "#1f6feb"
  buttons   = [{ label = "Contact", url = "https://example.com/contact" }]`
	pagesRun(t, func() error {
		if fake.settings["mode"] != "ankra" || fake.settings["headline"] != "" || fake.settings["accent"] != nil {
			return fmt.Errorf("Ankra's page is not back: %v", fake.settings)
		}
		return nil
	},
		resource.TestStep{Config: config(`mode = "pages"`), ExpectError: regexp.MustCompile("Missing Pages site")},
		resource.TestStep{Config: config("mode = \"custom\"\nbuttons = [{ label = \"Go\", url = \"http://example.com\" }]"), ExpectError: regexp.MustCompile("https address")},
		resource.TestStep{Config: config(custom), ExpectError: regexp.MustCompile("not switched on")},
		resource.TestStep{PreConfig: func() { fake.isOff = false }, Config: config(custom), Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(address, "powered_by_ankra", "true"),
			resource.TestCheckResourceAttr(address, "buttons.0.label", "Contact"),
		)},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateId: "domain_landing_page"},
		resource.TestStep{Config: config("mode = \"pages\"\npages_site = \"handbook\""), ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionUpdate),
			Check: resource.TestCheckNoResourceAttr(address, "headline")},
		resource.TestStep{PreConfig: func() { fake.settings["mode"] = "off" }, Config: config("mode = \"pages\"\npages_site = \"handbook\""),
			ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionUpdate)},
	)
}

func TestAccDomainLandingPage_stored(t *testing.T) {
	fake := newDomainLandingFake(t)
	fake.settings["mode"], fake.settings["updated_at"] = "off", "2026-12-01T10:00:00Z"
	pagesRun(t, func() error { return nil },
		resource.TestStep{Config: fake.providerBlock() + `resource "ankra_domain_landing_page" "test" { mode = "ankra" }`, ExpectError: regexp.MustCompile("terraform import")},
		resource.TestStep{Config: fake.providerBlock() + `resource "ankra_domain_landing_page" "test" { mode = "off" }`},
	)
}

func TestAccDomainLandingPageLogo(t *testing.T) {
	fake := newDomainLandingFake(t)
	fake.settings["logo"] = map[string]any{"content_type": "image/png", "sha256": "another"}
	const address = "ankra_domain_landing_page_logo.test"
	config := func(image string) string {
		return fake.providerBlock() + fmt.Sprintf(`resource "ankra_domain_landing_page_logo" "test" {
  content_base64 = %q
  content_type   = "image/png"
}`, base64.StdEncoding.EncodeToString([]byte(image)))
	}
	pagesRun(t, func() error {
		if fake.settings["logo"] != nil {
			return fmt.Errorf("the logo is still there")
		}
		return nil
	},
		resource.TestStep{Config: config("first"), ExpectError: regexp.MustCompile("terraform import")},
		resource.TestStep{PreConfig: func() { fake.settings["logo"] = nil }, Config: config("first"),
			Check: resource.TestCheckResourceAttr(address, "content_sha256", stackProfileLogoDigest([]byte("first")))},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateId: "domain_landing_page_logo"},
		resource.TestStep{PreConfig: func() {
			fake.image = []byte("other")
			fake.settings["logo"] = map[string]any{"content_type": "image/png", "sha256": stackProfileLogoDigest(fake.image)}
		}, Config: config("second"), ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionUpdate)},
	)
}
