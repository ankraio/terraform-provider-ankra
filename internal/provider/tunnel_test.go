// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const tunnelFakeManagedCluster = "0b6f1d2e-1111-4222-8333-944445555666"

type tunnelFakeHostname struct {
	Hostname  string `json:"hostname"`
	OriginURL string `json:"origin_url"`
}

type tunnelFakeTunnel struct {
	ID               string               `json:"id"`
	Name             string               `json:"name"`
	Status           string               `json:"status"`
	Hostnames        []tunnelFakeHostname `json:"hostnames"`
	Connectors       []map[string]string  `json:"connectors"`
	LastConnectedAt  *string              `json:"last_connected_at"`
	Install          map[string]any       `json:"install"`
	ManagedClusterID *string              `json:"managed_cluster_id"`
}

// tunnelFake mirrors the organisation's tunnel routes: a create and a token
// rotation are the only answers that carry a token, and a refusal's detail and
// reason are its code.
type tunnelFake struct {
	*routeFake
	tunnels    []*tunnelFakeTunnel
	minted     int
	patches    []string
	image      any
	isDark     bool
	rotateCode string
}

func newTunnelFake(t *testing.T) *tunnelFake {
	t.Helper()
	fake := &tunnelFake{routeFake: newRouteFake(t), image: "registry.example.net/ankra-tunnel:1.0.0"}
	base := "/api/v1/org/tunnels"
	fake.serve("GET "+base, func(writer http.ResponseWriter, request *http.Request) {
		// One tunnel on each page.
		position := len(request.URL.Query().Get("cursor"))
		page := map[string]any{"items": []*tunnelFakeTunnel{}, "next_cursor": nil}
		if position < len(fake.tunnels) {
			page["items"] = fake.tunnels[position : position+1]
		}
		if position+1 < len(fake.tunnels) {
			page["next_cursor"] = strings.Repeat("n", position+1)
		}
		writeJSON(t, writer, http.StatusOK, page)
	})
	fake.serve("POST "+base, func(writer http.ResponseWriter, request *http.Request) {
		var body tunnelFakeTunnel
		decodeJSON(t, request, &body)
		if body.Hostnames == nil {
			t.Error("a create must send its hostnames")
		}
		if slices.ContainsFunc(fake.tunnels, func(stored *tunnelFakeTunnel) bool { return stored.Name == body.Name }) {
			tunnelFakeRefuse(t, writer, http.StatusConflict, "tunnel_name_taken")
			return
		}
		if slices.ContainsFunc(body.Hostnames, func(hostname tunnelFakeHostname) bool { return !strings.HasSuffix(hostname.Hostname, ".example.com") }) {
			tunnelFakeRefuse(t, writer, http.StatusBadRequest, "hostname_zone_not_found")
			return
		}
		tunnel := fake.add(body.Name, body.Hostnames...)
		writeJSON(t, writer, http.StatusCreated, map[string]any{"tunnel": tunnel, "token": fake.mint()})
	})
	fake.serve("GET "+base+"/{tunnel_id}", fake.tunnelHandler(func(writer http.ResponseWriter, _ *http.Request, tunnel *tunnelFakeTunnel) {
		writeJSON(t, writer, http.StatusOK, map[string]any{"tunnel": tunnel})
	}))
	fake.serve("PATCH "+base+"/{tunnel_id}", fake.tunnelHandler(func(writer http.ResponseWriter, request *http.Request, tunnel *tunnelFakeTunnel) {
		raw, readError := io.ReadAll(request.Body)
		var body struct {
			Name      *string               `json:"name"`
			Hostnames *[]tunnelFakeHostname `json:"hostnames"`
		}
		if readError != nil || json.Unmarshal(raw, &body) != nil {
			t.Errorf("unreadable change %q (%v)", raw, readError)
		}
		fake.patches = append(fake.patches, string(raw))
		if tunnel.ManagedClusterID != nil {
			tunnelFakeRefuse(t, writer, http.StatusConflict, "tunnel_managed_by_platform")
			return
		}
		if body.Name != nil {
			tunnel.Name = *body.Name
		}
		if body.Hostnames != nil {
			tunnel.Hostnames = *body.Hostnames
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"tunnel": tunnel})
	}))
	fake.serve("DELETE "+base+"/{tunnel_id}", fake.tunnelHandler(func(writer http.ResponseWriter, _ *http.Request, tunnel *tunnelFakeTunnel) {
		fake.tunnels = slices.DeleteFunc(fake.tunnels, func(stored *tunnelFakeTunnel) bool { return stored == tunnel })
		writer.WriteHeader(http.StatusNoContent)
	}))
	fake.serve("POST "+base+"/{tunnel_id}/token/rotate", fake.tunnelHandler(func(writer http.ResponseWriter, _ *http.Request, tunnel *tunnelFakeTunnel) {
		if fake.rotateCode != "" {
			tunnelFakeRefuse(t, writer, http.StatusServiceUnavailable, fake.rotateCode)
			return
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"tunnel": tunnel, "token": fake.mint()})
	}))
	return fake
}

func (fake *tunnelFake) serve(pattern string, handler http.HandlerFunc) {
	fake.handle(pattern, func(writer http.ResponseWriter, request *http.Request) {
		if fake.isDark {
			writeJSON(fake.t, writer, http.StatusNotFound, map[string]any{"detail": "Not Found"})
			return
		}
		handler(writer, request)
	})
}

func (fake *tunnelFake) tunnelHandler(serve func(http.ResponseWriter, *http.Request, *tunnelFakeTunnel)) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		index := slices.IndexFunc(fake.tunnels, func(stored *tunnelFakeTunnel) bool { return stored.ID == request.PathValue("tunnel_id") })
		if index < 0 {
			tunnelFakeRefuse(fake.t, writer, http.StatusNotFound, "tunnel_not_found")
			return
		}
		serve(writer, request, fake.tunnels[index])
	}
}

func tunnelFakeRefuse(t *testing.T, writer http.ResponseWriter, status int, code string) {
	t.Helper()
	writeJSON(t, writer, status, map[string]any{"detail": code, "reason": code})
}

func (fake *tunnelFake) add(name string, hostnames ...tunnelFakeHostname) *tunnelFakeTunnel {
	tunnel := &tunnelFakeTunnel{ID: fmt.Sprintf("7a000000-0000-4000-8000-%012d", len(fake.tunnels)+fake.minted+1), Name: name, Status: "inactive",
		Hostnames: append([]tunnelFakeHostname{}, hostnames...), Connectors: []map[string]string{},
		Install: map[string]any{"relay_address": "relay.example.net:7443", "image": fake.image, "available": true}}
	fake.tunnels = append(fake.tunnels, tunnel)
	return tunnel
}

func (fake *tunnelFake) mint() string {
	fake.minted++
	return fmt.Sprintf("aktn_synthetic-%d", fake.minted)
}

func (fake *tunnelFake) config(name string, arguments string) string {
	return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_tunnel" "test" {
  name = %q
  %s
}
`, name, arguments)
}

const (
	tunnelTestApp  = `hostnames = { "app.example.com" = "http://localhost:3000" }`
	tunnelTestBoth = `hostnames = { "app.example.com" = "http://localhost:3000", "api.example.com" = "http://api:8080" }`
)

func tunnelAction(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("ankra_tunnel.test", action)}}
}

func (fake *tunnelFake) checkLastPatch(want string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		if len(fake.patches) == 0 || fake.patches[len(fake.patches)-1] != want {
			return fmt.Errorf("the changes sent are %q, want the last to be %s", fake.patches, want)
		}
		return nil
	}
}

func TestAccTunnelLifecycle(t *testing.T) {
	fake := newTunnelFake(t)
	token := func(want string) resource.TestCheckFunc {
		return resource.TestCheckResourceAttr("ankra_tunnel.test", "token", want)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if len(fake.tunnels) != 0 {
				return fmt.Errorf("destroy left %d tunnels", len(fake.tunnels))
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: fake.config("production", tunnelTestApp),
				Check: resource.ComposeAggregateTestCheckFunc(
					token("aktn_synthetic-1"),
					resource.TestCheckResourceAttr("ankra_tunnel.test", "status", "inactive"),
					resource.TestCheckResourceAttr("ankra_tunnel.test", "relay_address", "relay.example.net:7443"),
					resource.TestCheckResourceAttr("ankra_tunnel.test", "connector_image", "registry.example.net/ankra-tunnel:1.0.0"),
				),
			},
			{ResourceName: "ankra_tunnel.test", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"token"}},
			{ResourceName: "ankra_tunnel.test", ImportState: true, ImportStateId: "production", ImportStateVerify: true, ImportStateVerifyIgnore: []string{"token"}},
			{
				PreConfig:        func() { fake.tunnels[0].Status = "connected" },
				Config:           fake.config("production", tunnelTestApp),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.TestCheckResourceAttr("ankra_tunnel.test", "status", "connected"),
			},
			{
				Config:           fake.config("production", tunnelTestBoth),
				ConfigPlanChecks: tunnelAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(token("aktn_synthetic-1"),
					fake.checkLastPatch(`{"hostnames":[{"hostname":"api.example.com","origin_url":"http://api:8080"},{"hostname":"app.example.com","origin_url":"http://localhost:3000"}]}`)),
			},
			{
				Config:           fake.config("live", tunnelTestBoth),
				ConfigPlanChecks: tunnelAction(plancheck.ResourceActionUpdate),
				Check:            resource.ComposeAggregateTestCheckFunc(token("aktn_synthetic-1"), fake.checkLastPatch(`{"name":"live"}`)),
			},
			{
				PreConfig: func() {
					fake.tunnels[0].Hostnames = append(fake.tunnels[0].Hostnames, tunnelFakeHostname{Hostname: "extra.example.com", OriginURL: "http://extra"})
				},
				Config:           fake.config("live", tunnelTestApp),
				ConfigPlanChecks: tunnelAction(plancheck.ResourceActionUpdate),
				Check:            fake.checkLastPatch(`{"hostnames":[{"hostname":"app.example.com","origin_url":"http://localhost:3000"}]}`),
			},
			{
				Config:           fake.config("live", ""),
				ConfigPlanChecks: tunnelAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(fake.checkLastPatch(`{"hostnames":[]}`),
					resource.TestCheckNoResourceAttr("ankra_tunnel.test", "hostnames.%")),
			},
			{Config: fake.config("live", "hostnames = {}")},
			{
				PreConfig:        func() { fake.tunnels = nil },
				Config:           fake.config("live", tunnelTestApp),
				ConfigPlanChecks: tunnelAction(plancheck.ResourceActionCreate),
				Check:            token("aktn_synthetic-2"),
			},
		},
	})
}

func TestAccTunnelRotationTriggersReplaceTheTokenInPlace(t *testing.T) {
	fake := newTunnelFake(t)
	fake.image = nil
	rotated := func(value string) string {
		return tunnelTestApp + "\n  rotation_triggers = { rotated = \"" + value + "\" }"
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fake.config("production", rotated("one")),
				Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr("ankra_tunnel.test", "token", "aktn_synthetic-1"),
					resource.TestCheckNoResourceAttr("ankra_tunnel.test", "connector_image")),
			},
			{
				// A refused replacement keeps the name change and is planned again.
				PreConfig:   func() { fake.rotateCode = "tunnels_unavailable" },
				Config:      fake.config("live", rotated("two")),
				ExpectError: regexp.MustCompile(`(?s)Unable to replace the tunnel's token.*next\s+apply\s+tries\s+again`),
			},
			{
				PreConfig:        func() { fake.rotateCode = "" },
				Config:           fake.config("live", rotated("two")),
				ConfigPlanChecks: tunnelAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_tunnel.test", "token", "aktn_synthetic-2"),
					fake.checkLastPatch(`{"name":"live"}`),
					func(_ *terraform.State) error {
						if len(fake.patches) != 1 || len(fake.tunnels) != 1 {
							return fmt.Errorf("%d changes and %d tunnels, want one of each", len(fake.patches), len(fake.tunnels))
						}
						return nil
					},
				),
			},
		},
	})
}

// TestAccTunnelImportedTokenIsNullUntilReplaced imports a tunnel into state and
// then gets a token for it with rotation_triggers.
func TestAccTunnelImportedTokenIsNullUntilReplaced(t *testing.T) {
	fake := newTunnelFake(t)
	fake.add("staging")
	fake.add("production", tunnelFakeHostname{Hostname: "app.example.com", OriginURL: "http://localhost:3000"})
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fake.config("production", tunnelTestApp), ResourceName: "ankra_tunnel.test",
				ImportState: true, ImportStateId: "production", ImportStatePersist: true,
			},
			{
				Config:           fake.config("production", tunnelTestApp),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.TestCheckNoResourceAttr("ankra_tunnel.test", "token"),
			},
			{
				Config: fake.config("production", tunnelTestApp+"\n  rotation_triggers = { imported = \"yes\" }"),
				Check:  resource.TestCheckResourceAttr("ankra_tunnel.test", "token", "aktn_synthetic-1"),
			},
			{
				Config: fake.config("production", tunnelTestApp), ResourceName: "ankra_tunnel.test",
				ImportState: true, ImportStateId: "elsewhere", ExpectError: regexp.MustCompile(`no tunnel named\s+elsewhere`),
			},
		},
	})
}

// TestAccTunnelStaysInStateWhileTunnelsAreOff checks that an organisation that
// loses the feature does not read as a deleted tunnel.
func TestAccTunnelStaysInStateWhileTunnelsAreOff(t *testing.T) {
	fake := newTunnelFake(t)
	notAvailable := regexp.MustCompile(`not\s+available\s+for\s+this\s+organisation\s+yet`)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: fake.config("production", tunnelTestApp)},
			{PreConfig: func() { fake.isDark = true }, Config: fake.config("production", tunnelTestApp), ExpectError: notAvailable},
			{Config: fake.config("production", tunnelTestApp), Destroy: true, ExpectError: notAvailable},
			{
				PreConfig:        func() { fake.isDark = false },
				Config:           fake.config("production", tunnelTestApp),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

func TestAccTunnelRefusals(t *testing.T) {
	fake := newTunnelFake(t)
	managedCluster := tunnelFakeManagedCluster
	fake.add("edge").ManagedClusterID = &managedCluster
	origin := func(value string) string { return `hostnames = { "app.example.com" = "` + value + `" }` }
	invalidOrigin := regexp.MustCompile(`Invalid origin URL`)
	invalidHostname := regexp.MustCompile(`Invalid hostname`)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: fake.config("Production", ""), ExpectError: regexp.MustCompile(`Invalid tunnel name`)},
			{Config: fake.config("production", `hostnames = { "App.example.com" = "http://web" }`), ExpectError: invalidHostname},
			{Config: fake.config("production", `hostnames = { "*.example.com" = "http://web" }`), ExpectError: invalidHostname},
			{Config: fake.config("production", origin("web:8080")), ExpectError: invalidOrigin},
			{Config: fake.config("production", origin("http://user:secret@web")), ExpectError: invalidOrigin},
			{Config: fake.config("production", origin("HTTP://web")), ExpectError: invalidOrigin},
			{Config: fake.config("production", `hostnames = { "app.other.com" = "http://web" }`), ExpectError: regexp.MustCompile(`verified\s+Ankra\s+Cloud\s+DNS\s+zones`)},
			{Config: fake.config("edge", ""), ExpectError: regexp.MustCompile(`(?s)already.*terraform\s+import`)},
			{Config: fake.config("edge", ""), ResourceName: "ankra_tunnel.test", ImportState: true, ImportStateId: "edge", ImportStatePersist: true},
			{Config: fake.config("mine", ""), ExpectError: regexp.MustCompile(`read\s+but\s+not\s+changed`)},
			{PreConfig: func() { fake.tunnels = nil }, Config: fake.config("mine", "")},
		},
	})
}

func TestAccTunnelDataSource(t *testing.T) {
	fake := newTunnelFake(t)
	managedCluster, lastConnected := tunnelFakeManagedCluster, "2026-12-29T10:06:00Z"
	first := fake.add("staging")
	edge := fake.add("edge", tunnelFakeHostname{Hostname: "app.example.com", OriginURL: "http://web:8080"})
	edge.Status, edge.ManagedClusterID, edge.LastConnectedAt = "connected", &managedCluster, &lastConnected
	edge.Connectors = []map[string]string{{"name": "node-1", "remote": "192.0.2.10", "connected_at": "2026-12-29T10:05:00Z"}}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fake.providerBlock() + `
data "ankra_tunnel" "edge" { name = "edge" }
data "ankra_tunnel" "staging" { id = "` + first.ID + `" }
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.ankra_tunnel.edge", "id", edge.ID),
					resource.TestCheckResourceAttr("data.ankra_tunnel.edge", "status", "connected"),
					resource.TestCheckResourceAttr("data.ankra_tunnel.edge", "hostnames.app.example.com", "http://web:8080"),
					resource.TestCheckResourceAttr("data.ankra_tunnel.edge", "connectors.0.remote", "192.0.2.10"),
					resource.TestCheckResourceAttr("data.ankra_tunnel.edge", "managed_cluster_id", managedCluster),
					resource.TestCheckResourceAttr("data.ankra_tunnel.edge", "last_connected_at", lastConnected),
					resource.TestCheckNoResourceAttr("data.ankra_tunnel.edge", "token"),
					resource.TestCheckResourceAttr("data.ankra_tunnel.staging", "name", "staging"),
					resource.TestCheckResourceAttr("data.ankra_tunnel.staging", "hostnames.%", "0"),
				),
			},
			{Config: fake.providerBlock() + `data "ankra_tunnel" "none" {}`, ExpectError: regexp.MustCompile(`Set exactly one of id and name`)},
			{Config: fake.providerBlock() + `data "ankra_tunnel" "none" { name = "elsewhere" }`, ExpectError: regexp.MustCompile(`no tunnel named\s+elsewhere`)},
		},
	})
}
