// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/pem"
	"fmt"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// transIPTestKey is a PEM block shaped like a TransIP private key. The fake
// does not parse it, so its bytes are no key at all.
func transIPTestKey(label string) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("transip test key " + label)}))
}

// TestAccTransIPCredentialLifecycle creates a TransIP credential, reads it
// back although the platform never returns the login or the private key,
// rotates a new private key in place, replaces the credential when the login
// (the TransIP account) changes, imports it without either secret, and
// deletes it.
func TestAccTransIPCredentialLifecycle(t *testing.T) {
	fake := newCredentialFake(t)
	keyOne, keyTwo := transIPTestKey("one"), transIPTestKey("two")
	configuration := func(login, privateKey string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_transip_credential" "main" {
  name        = "transip-main"
  login       = %q
  private_key = %q
}
`, login, privateKey)
	}
	const address = "ankra_transip_credential.main"
	stateID := func(state *terraform.State) string { return state.RootModule().Resources[address].Primary.ID }
	var firstID string

	testresource.ParallelTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if len(fake.records) != 0 {
				return fmt.Errorf("%d credentials left after destroy", len(fake.records))
			}
			return nil
		},
		Steps: []testresource.TestStep{
			{
				Config: configuration("example-login", keyOne),
				Check: testresource.ComposeAggregateTestCheckFunc(
					credentialExpectBody(fake, map[string]any{"login": "example-login", "name": "transip-main", "private_key": keyOne}),
					testresource.TestCheckResourceAttr(address, "state", "up"),
					testresource.TestCheckResourceAttr(address, "available", "true"),
					testresource.TestCheckResourceAttr(address, "private_key", keyOne),
					func(state *terraform.State) error {
						firstID = stateID(state)
						if record := fake.records[firstID]; record == nil || record.provider != "transip" {
							return fmt.Errorf("no TransIP credential %s was stored", firstID)
						}
						return nil
					},
				),
			},
			{
				// The listing carries neither the login nor the key, and the
				// refresh keeps both as configured instead of planning a change.
				Config:   configuration("example-login", keyOne),
				PlanOnly: true,
			},
			{
				// A new private key rotates in place: the same credential, one
				// rotation carrying only the key, nothing created or deleted.
				Config: configuration("example-login", keyTwo),
				ConfigPlanChecks: testresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate),
				}},
				Check: testresource.ComposeAggregateTestCheckFunc(
					testresource.TestCheckResourceAttr(address, "private_key", keyTwo),
					func(state *terraform.State) error {
						if currentID := stateID(state); currentID != firstID {
							return fmt.Errorf("a key change replaced credential %s with %s", firstID, currentID)
						}
						if len(fake.creates) != 1 || len(fake.deletes) != 0 {
							return fmt.Errorf("a key change sent creates %v and deletes %v", fake.creates, fake.deletes)
						}
						if err := lanesExpect("rotations", fake.rotations, []map[string]any{{"private_key": keyTwo}}); err != nil {
							return err
						}
						return lanesExpect("stored key", fake.records[firstID].settings["private_key"], keyTwo)
					},
				),
			},
			{
				// Another login is another TransIP account: the credential is
				// replaced, never rotated.
				Config: configuration("other-login", keyTwo),
				ConfigPlanChecks: testresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(address, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: func(state *terraform.State) error {
					if stateID(state) == firstID {
						return fmt.Errorf("a login change kept credential %s", firstID)
					}
					if err := lanesExpect("deletes", fake.deletes, []string{firstID}); err != nil {
						return err
					}
					if len(fake.rotations) != 1 {
						return fmt.Errorf("a login change sent rotations %v", fake.rotations)
					}
					return lanesExpect("replacement body", fake.lastCreate(),
						map[string]any{"login": "other-login", "name": "transip-main", "private_key": keyTwo})
				},
			},
			{
				// An import reads what the platform lists, which is neither
				// secret.
				ResourceName: address,
				ImportState:  true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d states, want 1", len(states))
					}
					attributes := states[0].Attributes
					for _, secret := range []string{"private_key", "login"} {
						if value := attributes[secret]; value != "" {
							return fmt.Errorf("the import read %s back as %q", secret, value)
						}
					}
					return lanesExpect("imported name", attributes["name"], "transip-main")
				},
			},
		},
	})
}

// TestTransIPCredentialSchemaKeepsTheKeySecret pins the private key as a
// sensitive, required argument that is never computed, so Terraform redacts
// it and never takes a value from the platform for it.
func TestTransIPCredentialSchemaKeepsTheKeySecret(t *testing.T) {
	t.Parallel()
	index := slices.IndexFunc(providerCredentialKinds, func(kind providerCredentialKind) bool {
		return kind.typeSuffix == "transip_credential"
	})
	if index < 0 {
		t.Fatal("no transip_credential kind is registered")
	}
	var response resource.SchemaResponse
	newProviderCredentialResource(providerCredentialKinds[index])().Schema(context.Background(), resource.SchemaRequest{}, &response)
	privateKey, login := response.Schema.Attributes["private_key"], response.Schema.Attributes["login"]
	if privateKey == nil || login == nil {
		t.Fatalf("schema lacks private_key or login: %v", response.Schema.Attributes)
	}
	if !privateKey.IsSensitive() || !privateKey.IsRequired() || privateKey.IsComputed() {
		t.Errorf("private_key: sensitive %t, required %t, computed %t; want sensitive, required, not computed",
			privateKey.IsSensitive(), privateKey.IsRequired(), privateKey.IsComputed())
	}
	if !login.IsRequired() || login.IsComputed() {
		t.Errorf("login: required %t, computed %t; want required, not computed", login.IsRequired(), login.IsComputed())
	}
}
