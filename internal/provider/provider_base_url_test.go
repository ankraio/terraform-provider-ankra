// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"ankra.io/terraform-provider-ankra/internal/client"
)

func TestProviderBaseURL(t *testing.T) {
	for name, testCase := range map[string]struct {
		configured  any
		environment string
		expected    string
		refusal     string
	}{
		"unset":                       {expected: client.DefaultBaseURL},
		"configured":                  {configured: "https://platform.example.com/", expected: "https://platform.example.com"},
		"with spaces and a path":      {configured: " https://example.com:8443/ankra/ ", expected: "https://example.com:8443/ankra"},
		"from the environment":        {environment: "https://platform.example.com", expected: "https://platform.example.com"},
		"configured over environment": {configured: "https://platform.example.com", environment: "http://example.com", expected: "https://platform.example.com"},
		"loopback":                    {configured: "http://127.0.0.1:8080", expected: "http://127.0.0.1:8080"},
		"http":                        {configured: "http://platform.example.com", refusal: "must start with https://"},
		"http from the environment":   {environment: "http://platform.example.com", refusal: "ANKRA_BASE_URL"},
		"user name":                   {configured: "https://person:word@example.com", refusal: "user name or password"},
		"query":                       {configured: "https://example.com?option=1", refusal: "query"},
		"fragment":                    {configured: "https://example.com#part", refusal: "fragment"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, variable := range []string{organisationIDEnvironmentVariable, projectIDEnvironmentVariable} {
				t.Setenv(variable, "")
			}
			t.Setenv(baseURLEnvironmentVariable, testCase.environment)
			t.Setenv(tokenEnvironmentVariable, "token")
			providerInstance := New("test")()
			schemaResponse := &provider.SchemaResponse{}
			providerInstance.Schema(context.Background(), provider.SchemaRequest{}, schemaResponse)
			values := map[string]tftypes.Value{}
			attributeTypes := map[string]tftypes.Type{}
			for attribute := range schemaResponse.Schema.Attributes {
				attributeTypes[attribute] = tftypes.String
				values[attribute] = tftypes.NewValue(tftypes.String, nil)
			}
			values["base_url"] = tftypes.NewValue(tftypes.String, testCase.configured)
			response := &provider.ConfigureResponse{}
			providerInstance.Configure(context.Background(), provider.ConfigureRequest{Config: tfsdk.Config{
				Schema: schemaResponse.Schema, Raw: tftypes.NewValue(tftypes.Object{AttributeTypes: attributeTypes}, values)}}, response)
			if testCase.refusal != "" {
				if len(response.Diagnostics.Errors()) != 1 || response.ResourceData != nil {
					t.Fatalf("the address must be refused before a client exists: %v", response.Diagnostics)
				}
				detail := response.Diagnostics.Errors()[0].Detail()
				if !strings.Contains(detail, testCase.refusal) || strings.Contains(detail, "person") {
					t.Errorf("refusal = %q, want it to mention %q and not the address", detail, testCase.refusal)
				}
				return
			}
			if response.Diagnostics.HasError() {
				t.Fatalf("the address was refused: %v", response.Diagnostics)
			}
			apiClient, isClient := response.ResourceData.(*client.Client)
			if !isClient {
				t.Fatal("the provider configured no client")
			}
			if apiClient.BaseURL != testCase.expected {
				t.Errorf("the provider calls %q, want %q", apiClient.BaseURL, testCase.expected)
			}
		})
	}
}
