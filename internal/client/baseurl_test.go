// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"strings"
	"testing"
)

func TestValidateBaseURLKeepsValidAddressesAsTheyWere(t *testing.T) {
	for address, expected := range map[string]string{
		"":                                    DefaultBaseURL,
		"https://platform.ankra.app":          "https://platform.ankra.app",
		"https://platform.ankra.app/":         "https://platform.ankra.app",
		"https://platform.example.com:8443":   "https://platform.example.com:8443",
		"https://example.com/ankra/":          "https://example.com/ankra",
		"https://example.com/a%2Fb":           "https://example.com/a%2Fb",
		"https://Platform.Example.com/Ankra/": "https://Platform.Example.com/Ankra",
		"HTTPS://platform.example.com":        "HTTPS://platform.example.com",
		"https://192.0.2.10":                  "https://192.0.2.10",
		"https://[2001:db8::1]:8443":          "https://[2001:db8::1]:8443",
		"http://localhost:8080":               "http://localhost:8080",
		"http://LOCALHOST:8080/":              "http://LOCALHOST:8080",
		"http://127.0.0.1:9000":               "http://127.0.0.1:9000",
		"http://127.8.9.1":                    "http://127.8.9.1",
		"http://[::1]:9000":                   "http://[::1]:9000",
	} {
		for _, allowInsecureHTTP := range []bool{false, true} {
			if validationError := ValidateBaseURL(address, allowInsecureHTTP); validationError != nil {
				t.Errorf("ValidateBaseURL(%q, %t) = %v, want it accepted", address, allowInsecureHTTP, validationError)
			}
		}
		if SendsTokenUnencrypted(address) {
			t.Errorf("SendsTokenUnencrypted(%q) = true, want false", address)
		}
		if baseURL := NewClient(address, "token", "test").BaseURL; baseURL != expected {
			t.Errorf("the client for %q calls %q, want %q", address, baseURL, expected)
		}
	}
}

func TestValidateBaseURLRefusals(t *testing.T) {
	for address, expected := range map[string]string{
		"http://platform.example.com":            "https://",
		"HTTP://platform.example.com":            "https://",
		"http://192.0.2.10":                      "https://",
		"http://localhost.example.com":           "https://",
		"http://127.0.0.1.example.com":           "https://",
		"platform.example.com":                   "https://",
		"platform.example.com:8443":              "https://",
		"ftp://platform.example.com":             "https://",
		"https://":                               "host",
		"https:platform.example.com":             "host",
		"https://:8443":                          "host",
		"https://person:word@example.com":        "user name or password",
		"https://person@example.com":             "user name or password",
		"http://person:word@localhost":           "user name or password",
		"https://example.com?option=1":           "query",
		"https://example.com/?":                  "query",
		"https://example.com#part":               "fragment",
		"https://example.com/#":                  "fragment",
		"https://person:word@example.com:port/x": "not a valid URL",
	} {
		validationError := ValidateBaseURL(address, false)
		if validationError == nil {
			t.Errorf("ValidateBaseURL(%q) accepted it", address)
			continue
		}
		if !strings.Contains(validationError.Error(), expected) {
			t.Errorf("ValidateBaseURL(%q) = %q, want it to mention %q", address, validationError, expected)
		}
		if strings.Contains(validationError.Error(), "word@") || strings.Contains(validationError.Error(), "person") {
			t.Errorf("ValidateBaseURL(%q) repeats the address: %q", address, validationError)
		}
	}
}

func TestValidateBaseURLAllowsInsecureHTTPWhenAsked(t *testing.T) {
	for _, address := range []string{"http://platform.example.com", "HTTP://platform.example.com:8080/ankra/", "http://192.0.2.10"} {
		validationError := ValidateBaseURL(address, false)
		if validationError == nil || !strings.Contains(validationError.Error(), "ANKRA_ALLOW_INSECURE_HTTP=1") {
			t.Errorf("ValidateBaseURL(%q, false) = %v, want a refusal that names the variable", address, validationError)
		}
		if allowedError := ValidateBaseURL(address, true); allowedError != nil {
			t.Errorf("ValidateBaseURL(%q, true) = %v, want it accepted", address, allowedError)
		}
		if !SendsTokenUnencrypted(address) {
			t.Errorf("SendsTokenUnencrypted(%q) = false, want true", address)
		}
	}
	for _, address := range []string{
		"http://person:word@example.com", "http://person@example.com", "http://example.com?option=1", "http://example.com/?",
		"http://example.com#part", "http://", "ftp://example.com", "example.com",
	} {
		if ValidateBaseURL(address, true) == nil {
			t.Errorf("ValidateBaseURL(%q, true) accepted it", address)
		}
	}
}
