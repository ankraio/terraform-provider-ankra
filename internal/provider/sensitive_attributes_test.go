// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// sensitiveNamePattern matches the names of attributes that hold a secret or
// free-form content, which may hold one.
var sensitiveNamePattern = regexp.MustCompile(
	`^manifest|configuration$|^env$|^inputs$|(^|_)url$|_key$|token|secret|password|passphrase|kubeconfig|helm_command`)

// freeFormContainers are nested attributes whose value member is free-form.
var freeFormContainers = []string{"env", "inputs"}

// readableAttributes are the attributes that sensitiveNamePattern matches and
// that stay readable, by the reason why.
var readableAttributes = map[string][]string{
	"an address people read in the plan; the credential for it has its own argument": {
		"ankra_ai_endpoint.base_url",
		"ankra_ai_openai_compatible.base_url",
		"ankra_application.image_registry.api_url",
		"ankra_application.image_registry.url",
		"ankra_cluster.stacks.addons.registry_url",
		"ankra_cluster.stacks.addons.repository_url",
		"ankra_helm_registry.url",
		"ankra_morpheus_credential.api_url",
		"ankra_proxmox_credential.api_url",
		"ankra_proxmox_credential.internal_api_url",
		"ankra_security_evidence_destination.config.api_base_url",
		"data.ankra_ai_endpoints.endpoints.base_url",
		"data.ankra_helm_chart.registry_url",
		"data.ankra_helm_registries.registries.url",
		"provider.base_url",
	},
	"a public or repository address that takes no credential": {
		"ankra_addon_definition.chart_links.registry_url",
		"ankra_addon_definition.documentation_url",
		"ankra_addon_definition.icon_url",
		"ankra_addon_definition.website_url",
		"ankra_application.container_image_url",
		"ankra_domain_landing_page.buttons.url",
		"ankra_pages_custom_domain.url",
		"ankra_playground.starter_url",
		"ankra_stack_profile.logo_url",
		"data.ankra_application.app_repo_url",
		"data.ankra_application.container_image_url",
		"data.ankra_applications.applications.app_repo_url",
		"data.ankra_applications.applications.container_image_url",
	},
	"the identifier or expiry of a credential, not the credential": {
		"ankra_cloudflare_credential.token_expires_at",
		"ankra_cloudflare_credential.token_id",
		"ankra_cloudflare_credential.token_kind",
		"ankra_proxmox_credential.token_id",
		"ankra_scaleway_credential.access_key",
		"data.ankra_cloudflare_credentials.credentials.token_expires_at",
		"data.ankra_cloudflare_credentials.credentials.token_kind",
	},
	"the name or id of a stored secret, not its value": {
		"ankra_ai_environment.demo_tls_secret_name",
		"ankra_application.image_registry.password_secret_name",
		"ankra_application.image_registry.pull_secret_name",
		"ankra_application.image_registry.username_secret_name",
		"ankra_managed_service.secret_references",
	},
	"the key of a catalogue entry": {
		"ankra_ai_lane_model.model_key",
		"ankra_mcp_server.adapter_key",
		"data.ankra_ai_lanes.lanes.selected_model_key",
		"data.ankra_mcp_servers.servers.adapter_key",
	},
	"a public key": {
		"ankra_ssh_key_credential.ssh_public_key",
		"data.ankra_credential.ssh_public_key",
		"data.ankra_credentials.credentials.ssh_public_key",
	},
	"job timeouts; any other member is refused": {
		"ankra_cluster.stacks.addons.job_configuration",
	},
}

// TestSensitiveAttributesAreMarked walks every schema of the provider. An
// attribute it reports either needs Sensitive, or an entry with its reason in
// readableAttributes.
func TestSensitiveAttributesAreMarked(t *testing.T) {
	server, serverError := providerserver.NewProtocol6WithError(New("test")())()
	if serverError != nil {
		t.Fatalf("building the provider server: %v", serverError)
	}
	schemas, schemaError := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if schemaError != nil {
		t.Fatalf("reading the provider schema: %v", schemaError)
	}
	unmarked := unmarkedSensitiveAttributes("provider", schemas.Provider.Block)
	for name, resourceSchema := range schemas.ResourceSchemas {
		unmarked = append(unmarked, unmarkedSensitiveAttributes(name, resourceSchema.Block)...)
	}
	for name, dataSourceSchema := range schemas.DataSourceSchemas {
		unmarked = append(unmarked, unmarkedSensitiveAttributes("data."+name, dataSourceSchema.Block)...)
	}
	slices.Sort(unmarked)

	var readable []string
	for reason, attributes := range readableAttributes {
		if reason == "" {
			t.Errorf("give the reason why these stay readable: %v", attributes)
		}
		readable = append(readable, attributes...)
	}
	for _, attribute := range unmarked {
		if !slices.Contains(readable, attribute) {
			t.Errorf("%s can hold a secret: mark it Sensitive, or add it to readableAttributes with the reason why not", attribute)
		}
	}
	for _, attribute := range readable {
		if !slices.Contains(unmarked, attribute) {
			t.Errorf("%s is in readableAttributes, but it no longer exists or it is Sensitive: remove the entry", attribute)
		}
	}
}

func TestUnmarkedSensitiveAttributes(t *testing.T) {
	block := &tfprotov6.SchemaBlock{
		Attributes: []*tfprotov6.SchemaAttribute{
			{Name: "api_key", Type: tftypes.String},
			{Name: "marked_key", Type: tftypes.String, Sensitive: true},
			{Name: "token_count", Type: tftypes.Number},
			{Name: "inputs", Type: tftypes.Map{ElementType: tftypes.String}},
			{Name: "name", Type: tftypes.String},
			{Name: "env", NestedType: &tfprotov6.SchemaObject{Attributes: []*tfprotov6.SchemaAttribute{
				{Name: "name", Type: tftypes.String}, {Name: "value", Type: tftypes.String}}}},
			{Name: "tokens", Sensitive: true, NestedType: &tfprotov6.SchemaObject{Attributes: []*tfprotov6.SchemaAttribute{
				{Name: "token", Type: tftypes.String}}}},
		},
		BlockTypes: []*tfprotov6.SchemaNestedBlock{{TypeName: "stacks", Block: &tfprotov6.SchemaBlock{
			Attributes: []*tfprotov6.SchemaAttribute{{Name: "manifest_base64", Type: tftypes.String}}}}},
	}
	expected := []string{"test.api_key", "test.inputs", "test.env.value", "test.stacks.manifest_base64"}
	if unmarked := unmarkedSensitiveAttributes("test", block); !slices.Equal(unmarked, expected) {
		t.Errorf("unmarkedSensitiveAttributes() = %v, want %v", unmarked, expected)
	}
}

func unmarkedSensitiveAttributes(address string, block *tfprotov6.SchemaBlock) []string {
	if block == nil {
		return nil
	}
	unmarked := unmarkedInAttributes(address, "", block.Attributes)
	for _, nested := range block.BlockTypes {
		unmarked = append(unmarked, unmarkedSensitiveAttributes(address+"."+nested.TypeName, nested.Block)...)
	}
	return unmarked
}

func unmarkedInAttributes(address, container string, attributes []*tfprotov6.SchemaAttribute) []string {
	var unmarked []string
	for _, attribute := range attributes {
		attributeAddress := address + "." + attribute.Name
		switch {
		case attribute.Sensitive:
		case attribute.NestedType != nil:
			unmarked = append(unmarked, unmarkedInAttributes(attributeAddress, attribute.Name, attribute.NestedType.Attributes)...)
		case !holdsText(attribute.Type):
		case sensitiveNamePattern.MatchString(attribute.Name),
			attribute.Name == "value" && slices.Contains(freeFormContainers, container):
			unmarked = append(unmarked, attributeAddress)
		}
	}
	return unmarked
}

// holdsText reports whether a value of the type can carry text: a flag, a
// number or a collection of them cannot hold a secret.
func holdsText(attributeType tftypes.Type) bool {
	switch typed := attributeType.(type) {
	case tftypes.List:
		return holdsText(typed.ElementType)
	case tftypes.Set:
		return holdsText(typed.ElementType)
	case tftypes.Map:
		return holdsText(typed.ElementType)
	}
	return !attributeType.Is(tftypes.Bool) && !attributeType.Is(tftypes.Number)
}
