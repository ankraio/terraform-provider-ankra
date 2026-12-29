// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

const (
	tunnelReasonNotFound   = "tunnel_not_found"
	tunnelReasonNameTaken  = "tunnel_name_taken"
	tunnelTokenNotReadable = "The platform returns a token only when it is minted"
)

var tunnelNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

var tunnelReasonSentences = map[string]string{
	tunnelReasonNotFound:             "There is no such tunnel in this organisation",
	tunnelReasonNameTaken:            "There is already a tunnel with this name",
	"organisation_account_not_found": "This organisation has no Ankra Cloud account yet, and a tunnel publishes hostnames of its Ankra Cloud DNS zones",
	"tunnel_managed_by_platform":     "Ankra runs this tunnel for one of your clusters, so it can be read but not changed",
	"tunnels_unavailable":            "Tunnels cannot be changed right now, try again later",
	"invalid_tunnel_name":            "The platform does not accept this tunnel name",
	"invalid_hostname":               "A hostname must be complete, such as app.example.com, and cannot be a wildcard",
	"invalid_origin_url":             "An origin must be an http or https URL without a login, query or fragment",
	"duplicate_hostname":             "Each hostname can appear only once",
	"too_many_hostnames":             "A tunnel holds at most 50 hostnames",
	"hostname_zone_not_found":        "A hostname must be in one of the organisation's verified Ankra Cloud DNS zones",
	"zone_not_verified":              "The DNS zone of this hostname is not verified yet",
	"hostname_taken":                 "Another tunnel already publishes this hostname",
	"hostname_proxied":               "A proxied DNS record already uses this hostname: turn its proxy off or delete it first",
	"hostname_has_records":           "This hostname already has an A, AAAA or CNAME record: delete the record first",
	"tunnel_limit_reached":           "There is no room for another tunnel: delete one you no longer need first",
}

// tunnelReason is the stable code of a refusal, or "" when the platform gave
// none.
func tunnelReason(requestError error) string {
	var apiError *client.APIError
	if !errors.As(requestError, &apiError) {
		return ""
	}
	var body struct {
		Detail string `json:"detail"`
		Reason string `json:"reason"`
	}
	if json.Unmarshal([]byte(apiError.Body), &body) != nil {
		return ""
	}
	if body.Reason != "" {
		return body.Reason
	}
	if _, isReason := tunnelReasonSentences[body.Detail]; isReason {
		return body.Detail
	}
	return ""
}

func tunnelErrorText(requestError error) string {
	if isFeatureNotEnabled(requestError) {
		return "Tunnels are not available for this organisation yet."
	}
	reason := tunnelReason(requestError)
	if sentence, isKnown := tunnelReasonSentences[reason]; isKnown {
		return fmt.Sprintf("%s (%s).", sentence, reason)
	}
	return cloudDNSAccessErrorText(requestError)
}

// isTunnelNotFound tells the 404 of a deleted tunnel from the 404 of an
// organisation without tunnels, which says nothing about the tunnel.
func isTunnelNotFound(requestError error) bool {
	return client.IsNotFound(requestError) && tunnelReason(requestError) == tunnelReasonNotFound
}

func tunnelHostnamesFromMap(origins map[string]string) []client.TunnelHostname {
	hostnames := make([]client.TunnelHostname, 0, len(origins))
	for _, hostname := range slices.Sorted(maps.Keys(origins)) {
		hostnames = append(hostnames, client.TunnelHostname{Hostname: hostname, OriginURL: origins[hostname]})
	}
	return hostnames
}

func tunnelHostnamesToMap(hostnames []client.TunnelHostname) map[string]string {
	origins := make(map[string]string, len(hostnames))
	for _, hostname := range hostnames {
		origins[hostname.Hostname] = hostname.OriginURL
	}
	return origins
}

func tunnelByName(tunnels []client.Tunnel, name string) *client.Tunnel {
	for index := range tunnels {
		if tunnels[index].Name == name {
			return &tunnels[index]
		}
	}
	return nil
}

type tunnelNameValidator struct{}

func (tunnelNameValidator) Description(_ context.Context) string {
	return "value must be 1 to 63 lower-case letters, digits and hyphens, starting and ending with a letter or digit"
}

func (name tunnelNameValidator) MarkdownDescription(ctx context.Context) string {
	return name.Description(ctx)
}

func (name tunnelNameValidator) ValidateString(ctx context.Context, request validator.StringRequest, response *validator.StringResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() || tunnelNamePattern.MatchString(request.ConfigValue.ValueString()) {
		return
	}
	response.Diagnostics.AddAttributeError(request.Path, "Invalid tunnel name",
		fmt.Sprintf("%q is not accepted: %s.", request.ConfigValue.ValueString(), name.Description(ctx)))
}

// tunnelHostnamesValidator accepts hostnames and origins only as the platform
// stores them, so what an apply reads back equals the configuration.
type tunnelHostnamesValidator struct{}

func (tunnelHostnamesValidator) Description(_ context.Context) string {
	return "keys must be lower-case hostnames and values http or https URLs"
}

func (hostnames tunnelHostnamesValidator) MarkdownDescription(ctx context.Context) string {
	return hostnames.Description(ctx)
}

func (tunnelHostnamesValidator) ValidateMap(_ context.Context, request validator.MapRequest, response *validator.MapResponse) {
	for hostname, element := range request.ConfigValue.Elements() {
		elementPath := request.Path.AtMapKey(hostname)
		if !pagesHostnamePattern.MatchString(hostname) {
			response.Diagnostics.AddAttributeError(elementPath, "Invalid hostname",
				fmt.Sprintf("%q is not accepted: write a complete hostname in lower case, such as app.example.com, without a trailing dot or a wildcard.", hostname))
		}
		origin, isString := element.(types.String)
		if !isString || origin.IsUnknown() {
			continue
		}
		if origin.IsNull() || !isTunnelOrigin(origin.ValueString()) {
			response.Diagnostics.AddAttributeError(elementPath, "Invalid origin URL",
				"The origin of "+hostname+" must be an http or https URL without a login, query or fragment, such as http://localhost:3000.")
		}
	}
}

func isTunnelOrigin(origin string) bool {
	parsed, parseError := url.Parse(origin)
	return parseError == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Hostname() != "" &&
		parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == "" && parsed.String() == origin
}
