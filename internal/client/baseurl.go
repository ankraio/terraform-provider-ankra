// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

// AllowInsecureHTTPEnvironmentVariable set to 1 accepts plain http on a host
// that is not a loopback address. The CLI reads the same variable.
const AllowInsecureHTTPEnvironmentVariable = "ANKRA_ALLOW_INSECURE_HTTP"

// ValidateBaseURL refuses a platform address the client must not send its
// token to, by the rules of the CLI: https, or http on a loopback address,
// with a host and without user information, a query or a fragment. With
// allowInsecureHTTP, http is accepted on any host and the other rules stay. An
// empty address is valid and means DefaultBaseURL. The errors never repeat the
// address, which can hold a credential.
func ValidateBaseURL(address string, allowInsecureHTTP bool) error {
	address = strings.TrimSpace(address)
	if address == "" {
		return nil
	}
	parsed, parseError := url.Parse(address)
	if parseError != nil {
		return errors.New("it is not a valid URL")
	}
	switch {
	case parsed.Scheme != "https" && parsed.Scheme != "http":
		return errors.New("it must start with https://")
	case parsed.Hostname() == "":
		return errors.New("it must include a host")
	case parsed.User != nil:
		return errors.New("it must not contain a user name or password")
	case strings.Contains(address, "?"):
		return errors.New("it must not contain a query string")
	case strings.Contains(address, "#"):
		return errors.New("it must not contain a fragment")
	case !allowInsecureHTTP && SendsTokenUnencrypted(address):
		return errors.New("it must start with https://; http:// is accepted only for a loopback address such as " +
			"http://localhost:8080, or on any host when the environment variable " + AllowInsecureHTTPEnvironmentVariable + "=1 is set")
	}
	return nil
}

// SendsTokenUnencrypted reports whether the address is plain http on a host
// that is not a loopback address.
func SendsTokenUnencrypted(address string) bool {
	parsed, parseError := url.Parse(strings.TrimSpace(address))
	return parseError == nil && parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname())
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	address := net.ParseIP(host)
	return address != nil && address.IsLoopback()
}
