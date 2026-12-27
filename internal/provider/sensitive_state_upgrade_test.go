// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// readableProviderServer is the provider with one attribute readable, as it
// was before the attribute was marked sensitive.
type readableProviderServer struct {
	tfprotov6.ProviderServer
	resourceType  string
	attributePath []string
}

func (server readableProviderServer) GetProviderSchema(ctx context.Context, request *tfprotov6.GetProviderSchemaRequest) (*tfprotov6.GetProviderSchemaResponse, error) {
	response, schemaError := server.ProviderServer.GetProviderSchema(ctx, request)
	if schemaError != nil {
		return nil, schemaError
	}
	attribute := schemaAttributeAt(response.ResourceSchemas[server.resourceType].Block, server.attributePath)
	if attribute == nil || !attribute.Sensitive {
		return nil, fmt.Errorf("%s has no sensitive attribute at %v", server.resourceType, server.attributePath)
	}
	attribute.Sensitive = false
	return response, nil
}

func schemaAttributeAt(block *tfprotov6.SchemaBlock, attributePath []string) *tfprotov6.SchemaAttribute {
	for len(attributePath) > 1 {
		var nested *tfprotov6.SchemaBlock
		for _, blockType := range block.BlockTypes {
			if blockType.TypeName == attributePath[0] {
				nested = blockType.Block
			}
		}
		if nested == nil {
			break
		}
		block, attributePath = nested, attributePath[1:]
	}
	attributes := block.Attributes
	for {
		var found *tfprotov6.SchemaAttribute
		for _, attribute := range attributes {
			if attribute.Name == attributePath[0] {
				found = attribute
			}
		}
		if found == nil || len(attributePath) == 1 {
			return found
		}
		if found.NestedType == nil {
			return nil
		}
		attributes, attributePath = found.NestedType.Attributes, attributePath[1:]
	}
}

// TestAccSensitiveMarkingKeepsStateAsItIs writes a state with the attribute
// readable, and plans over it with the attribute sensitive: the plan is empty.
func TestAccSensitiveMarkingKeepsStateAsItIs(t *testing.T) {
	applicationConfig := func(resourceType, body string) func(*testing.T) string {
		return func(t *testing.T) string {
			fake := newApplicationFake(t)
			fake.applications["app-1"] = map[string]any{"id": "app-1", "name": "web"}
			fake.repositories["repository-app"] = map[string]any{
				"id": "repository-app", "provider": "github", "owner": "acme", "name": "web", "application_id": "app-1"}
			return fake.providerBlock() + fmt.Sprintf("resource %q \"test\" {\n  application_id = \"app-1\"\n%s\n}\n", resourceType, body)
		}
	}
	for _, testCase := range []struct {
		resourceType  string
		attributePath []string
		config        func(*testing.T) string
		versionChecks []tfversion.TerraformVersionCheck
	}{
		{
			resourceType:  "ankra_cluster",
			attributePath: []string{"stacks", "manifests", "manifest_base64"},
			config: func(t *testing.T) string {
				_, server := newMockPlatform(t)
				t.Cleanup(server.Close)
				return clusterConfig(server.URL, "token-a", "6.0.0")
			},
		},
		{
			resourceType:  "ankra_application_demo_config",
			attributePath: []string{"env", "value"},
			config:        applicationConfig("ankra_application_demo_config", `  env = [{ name = "MODE", value = "demo" }]`),
		},
		{
			resourceType:  "ankra_application_deployment",
			attributePath: []string{"inputs"},
			config: applicationConfig("ankra_application_deployment",
				"  cluster_id = \"cluster-1\"\n  inputs     = { ingress_host = \"web.acme.dev\" }"),
		},
		{
			resourceType:  "ankra_pipeline_schedule",
			attributePath: []string{"inputs"},
			config:        applicationConfig("ankra_pipeline_schedule", "  cron   = \"@daily\"\n  inputs = { suite = \"full\" }"),
		},
		{
			resourceType:  "ankra_mcp_server",
			attributePath: []string{"url"},
			config: func(t *testing.T) string {
				return newMCPFake(t).providerBlock() + `
resource "ankra_mcp_server" "test" {
  name      = "sentry"
  transport = "http"
  url       = "https://mcp.example.com/mcp"
}
`
			},
		},
		{
			resourceType:  "ankra_security_evidence_destination",
			attributePath: []string{"config", "url"},
			config:        evidenceDestinationConfig,
			versionChecks: []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		},
	} {
		t.Run(testCase.resourceType, func(t *testing.T) {
			before := map[string]func() (tfprotov6.ProviderServer, error){
				"ankra": func() (tfprotov6.ProviderServer, error) {
					server, serverError := providerserver.NewProtocol6WithError(New("test")())()
					return readableProviderServer{ProviderServer: server, resourceType: testCase.resourceType, attributePath: testCase.attributePath}, serverError
				},
			}
			config := testCase.config(t)
			resource.Test(t, resource.TestCase{
				TerraformVersionChecks: testCase.versionChecks,
				Steps: []resource.TestStep{
					{ProtoV6ProviderFactories: before, Config: config},
					{
						ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
						Config:                   config,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
						},
					},
				},
			})
		})
	}
}

func evidenceDestinationConfig(t *testing.T) string {
	fake := newRouteFake(t)
	destinations := []any{}
	fake.handle("GET /api/v1/org/security/evidence/destinations", func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, map[string]any{"result": destinations})
	})
	fake.handle("POST /api/v1/org/security/evidence/destinations", func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]any
		decodeJSON(t, request, &body)
		destination := map[string]any{
			"id": credentialFakeDestinationID, "organisation_id": "org", "name": body["name"], "kind": body["kind"], "config": body["config"],
			"enabled": true, "credential_configured": true, "created_at": "2026-11-13T10:00:00Z", "created_by": nil,
			"updated_at": "2026-11-13T10:00:00Z", "revoked_at": nil,
		}
		destinations = append(destinations, destination)
		writeJSON(t, writer, http.StatusCreated, destination)
	})
	fake.handle("POST /api/v1/org/security/evidence/destinations/{id}/revoke", func(writer http.ResponseWriter, _ *http.Request) {
		revoked := destinations[0]
		destinations = []any{}
		writeJSON(t, writer, http.StatusOK, revoked)
	})
	return fake.providerBlock() + `
resource "ankra_security_evidence_destination" "test" {
  name                  = "relay"
  kind                  = "webhook"
  config                = { url = "https://relay.example.com/evidence" }
  credential_wo         = { signing_secret = "value" }
  credential_wo_version = 1
}
`
}
