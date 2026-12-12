// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const organisationDNSZonesPath = "/api/v1/org/dns/zones"

// OrganisationDNSZoneWAFPolicy is an edge WAF policy: Mode is "block",
// "monitor" or "off", Sensitivity "standard" (OWASP Core Rule Set paranoia
// level 1) or "strict" (level 2).
type OrganisationDNSZoneWAFPolicy struct {
	Mode        string `json:"mode"`
	Sensitivity string `json:"sensitivity"`
}

// OrganisationDNSZoneWAFEffectivePolicy is the policy a zone's hostnames
// without one of their own get. Source is "zone", with SourceZone the zone it
// was set at, or "default" for block/standard with no zone setting it.
type OrganisationDNSZoneWAFEffectivePolicy struct {
	Mode        string  `json:"mode"`
	Sensitivity string  `json:"sensitivity"`
	Source      string  `json:"source"`
	SourceZone  *string `json:"source_zone"`
}

// OrganisationDNSZoneWAFHostname is one hostname's own policy and the zone it
// was set at.
type OrganisationDNSZoneWAFHostname struct {
	Hostname  string                       `json:"hostname"`
	WAF       OrganisationDNSZoneWAFPolicy `json:"waf"`
	SetAtZone string                       `json:"set_at_zone"`
	UpdatedAt string                       `json:"updated_at"`
}

// OrganisationDNSZoneWAFSettings is everything that decides a zone's edge
// WAF. Inherits reports that the zone has no policy of its own and follows
// the nearest zone above it.
type OrganisationDNSZoneWAFSettings struct {
	ZoneID    string                                `json:"zone_id"`
	ZoneName  string                                `json:"zone_name"`
	WAF       OrganisationDNSZoneWAFPolicy          `json:"waf"`
	Inherits  bool                                  `json:"inherits"`
	Effective OrganisationDNSZoneWAFEffectivePolicy `json:"effective"`
	Hostnames []OrganisationDNSZoneWAFHostname      `json:"hostnames"`
}

// OrganisationDNSZoneWAFRule is an edge WAF rule or exception, and the zone
// it was set at.
type OrganisationDNSZoneWAFRule struct {
	ID          string   `json:"id"`
	ZoneID      string   `json:"zone_id"`
	SetAtZone   string   `json:"set_at_zone"`
	Hostname    *string  `json:"hostname"`
	Description string   `json:"description"`
	Action      string   `json:"action"`
	PathPrefix  *string  `json:"path_prefix"`
	Methods     []string `json:"methods"`
	Sources     []string `json:"sources"`
	RuleIDs     []int64  `json:"rule_ids"`
	Enabled     bool     `json:"enabled"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

// OrganisationDNSZoneWAFRuleWrite is the body of a rule create or replace. A
// replace sets every field, so a member left out takes its default.
type OrganisationDNSZoneWAFRuleWrite struct {
	Action      string   `json:"action"`
	Hostname    string   `json:"hostname,omitempty"`
	Description string   `json:"description,omitempty"`
	PathPrefix  string   `json:"path_prefix,omitempty"`
	Methods     []string `json:"methods,omitempty"`
	Sources     []string `json:"sources,omitempty"`
	RuleIDs     []int64  `json:"rule_ids,omitempty"`
	Enabled     *bool    `json:"enabled,omitempty"`
}

type organisationDNSZoneWAFSettingsEnvelope struct {
	WAFSettings *OrganisationDNSZoneWAFSettings `json:"waf_settings"`
}

type organisationDNSZoneWAFRuleEnvelope struct {
	Rule *OrganisationDNSZoneWAFRule `json:"rule"`
}

type organisationDNSZoneWAFRulesEnvelope struct {
	Rules *[]OrganisationDNSZoneWAFRule `json:"rules"`
}

// SameDNSZoneName reports whether two DNS names are the same, ignoring case
// and a trailing dot, the way the platform resolves a zone name.
func SameDNSZoneName(first string, second string) bool {
	return strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(first), "."), strings.TrimSuffix(strings.TrimSpace(second), "."))
}

func organisationDNSZoneWAFPath(zone string) string {
	return organisationDNSZonesPath + "/" + url.PathEscape(zone) + "/waf"
}

func missingWAFMemberError(method string, path string, member string) error {
	return fmt.Errorf("the platform answered %s %s without %s", method, path, member)
}

func (client *Client) organisationDNSZoneWAFSettings(ctx context.Context, method string, path string, body any) (*OrganisationDNSZoneWAFSettings, error) {
	var envelope organisationDNSZoneWAFSettingsEnvelope
	if requestError := client.doRequest(ctx, method, path, body, &envelope); requestError != nil {
		return nil, requestError
	}
	if envelope.WAFSettings == nil {
		return nil, missingWAFMemberError(method, path, "waf_settings")
	}
	return envelope.WAFSettings, nil
}

// GetOrganisationDNSZoneWAF reads a zone's edge WAF settings by the zone's
// DNS name: the organisation zone or one of its cluster zones. A zone the
// organisation does not host, or an organisation without the edge WAF, is a
// NotFound APIError.
func (client *Client) GetOrganisationDNSZoneWAF(ctx context.Context, zone string) (*OrganisationDNSZoneWAFSettings, error) {
	return client.organisationDNSZoneWAFSettings(ctx, http.MethodGet, organisationDNSZoneWAFPath(zone), nil)
}

// SetOrganisationDNSZoneWAF gives a zone a policy of its own, ending any
// inheritance.
func (client *Client) SetOrganisationDNSZoneWAF(ctx context.Context, zone string, policy OrganisationDNSZoneWAFPolicy) (*OrganisationDNSZoneWAFSettings, error) {
	return client.organisationDNSZoneWAFSettings(ctx, http.MethodPut, organisationDNSZoneWAFPath(zone), policy)
}

// InheritOrganisationDNSZoneWAF drops a zone's own policy, so it follows the
// nearest zone above it.
func (client *Client) InheritOrganisationDNSZoneWAF(ctx context.Context, zone string) (*OrganisationDNSZoneWAFSettings, error) {
	return client.organisationDNSZoneWAFSettings(ctx, http.MethodDelete, organisationDNSZoneWAFPath(zone), nil)
}

// SetOrganisationDNSZoneWAFHostname gives one hostname, the zone name or a
// name below it, a policy that wins over every zone policy.
func (client *Client) SetOrganisationDNSZoneWAFHostname(ctx context.Context, zone string, hostname string, policy OrganisationDNSZoneWAFPolicy) (*OrganisationDNSZoneWAFSettings, error) {
	return client.organisationDNSZoneWAFSettings(ctx, http.MethodPut, organisationDNSZoneWAFPath(zone)+"/hostnames/"+url.PathEscape(hostname), policy)
}

// RemoveOrganisationDNSZoneWAFHostname drops the hostname policy set at the
// zone.
func (client *Client) RemoveOrganisationDNSZoneWAFHostname(ctx context.Context, zone string, hostname string) (*OrganisationDNSZoneWAFSettings, error) {
	return client.organisationDNSZoneWAFSettings(ctx, http.MethodDelete, organisationDNSZoneWAFPath(zone)+"/hostnames/"+url.PathEscape(hostname), nil)
}

// ListOrganisationDNSZoneWAFRules lists every rule that applies at or below
// the zone, set there or at a zone above it, broadest zone first.
func (client *Client) ListOrganisationDNSZoneWAFRules(ctx context.Context, zone string) ([]OrganisationDNSZoneWAFRule, error) {
	path := organisationDNSZoneWAFPath(zone) + "/rules"
	var envelope organisationDNSZoneWAFRulesEnvelope
	if requestError := client.doRequest(ctx, http.MethodGet, path, nil, &envelope); requestError != nil {
		return nil, requestError
	}
	if envelope.Rules == nil {
		return nil, missingWAFMemberError(http.MethodGet, path, "rules")
	}
	return *envelope.Rules, nil
}

// GetOrganisationDNSZoneWAFRule finds a rule set at the zone in the zone's
// listing, which is the only read the platform offers. A rule that is gone,
// or that was set at another zone, is a NotFound APIError.
func (client *Client) GetOrganisationDNSZoneWAFRule(ctx context.Context, zone string, ruleID string) (*OrganisationDNSZoneWAFRule, error) {
	rules, listError := client.ListOrganisationDNSZoneWAFRules(ctx, zone)
	if listError != nil {
		return nil, listError
	}
	for index := range rules {
		if rules[index].ID == ruleID && SameDNSZoneName(rules[index].SetAtZone, zone) {
			return &rules[index], nil
		}
	}
	return nil, &APIError{Method: http.MethodGet, Path: organisationDNSZoneWAFPath(zone) + "/rules", StatusCode: http.StatusNotFound, Body: "WAF rule " + ruleID + " not set at zone " + zone}
}

func (client *Client) writeOrganisationDNSZoneWAFRule(ctx context.Context, method string, path string, request OrganisationDNSZoneWAFRuleWrite) (*OrganisationDNSZoneWAFRule, error) {
	var envelope organisationDNSZoneWAFRuleEnvelope
	if requestError := client.doRequest(ctx, method, path, request, &envelope); requestError != nil {
		return nil, requestError
	}
	if envelope.Rule == nil {
		return nil, missingWAFMemberError(method, path, "rule")
	}
	return envelope.Rule, nil
}

// CreateOrganisationDNSZoneWAFRule adds a rule at the zone.
func (client *Client) CreateOrganisationDNSZoneWAFRule(ctx context.Context, zone string, request OrganisationDNSZoneWAFRuleWrite) (*OrganisationDNSZoneWAFRule, error) {
	return client.writeOrganisationDNSZoneWAFRule(ctx, http.MethodPost, organisationDNSZoneWAFPath(zone)+"/rules", request)
}

// ReplaceOrganisationDNSZoneWAFRule replaces every field of a rule set at the
// zone.
func (client *Client) ReplaceOrganisationDNSZoneWAFRule(ctx context.Context, zone string, ruleID string, request OrganisationDNSZoneWAFRuleWrite) (*OrganisationDNSZoneWAFRule, error) {
	return client.writeOrganisationDNSZoneWAFRule(ctx, http.MethodPut, organisationDNSZoneWAFPath(zone)+"/rules/"+url.PathEscape(ruleID), request)
}

// DeleteOrganisationDNSZoneWAFRule removes a rule set at the zone. A 404 is
// returned for the caller to tell "gone" from "out of scope".
func (client *Client) DeleteOrganisationDNSZoneWAFRule(ctx context.Context, zone string, ruleID string) error {
	return client.doRequest(ctx, http.MethodDelete, organisationDNSZoneWAFPath(zone)+"/rules/"+url.PathEscape(ruleID), nil, nil)
}
