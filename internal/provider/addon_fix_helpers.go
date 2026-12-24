// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"

	"ankra.io/terraform-provider-ankra/internal/client"
)

// addonFixConsentHint says who may let Ankra upgrade add-ons on its own; a
// 403 from the add-on fix routes that is not a missing permission is one of
// these rules.
const addonFixConsentHint = "Letting Ankra upgrade add-ons on its own (ankra_runs_it; " + addonFixTrialToday + ") is the " +
	"organisation's consent. Raising a column to " +
	"ankra_runs_it, loosening a limit while a column is ankra_runs_it, and removing a hold or a cluster's own level " +
	"when Ankra would then upgrade those add-ons on its own need an organisation owner or admin, through a token that " +
	"carries organisation.manage when it is a scoped token. A token or member confined to one project cannot change the " +
	"organisation's setting or an organisation-wide hold."

// addonFixReasonHint is what to do about a 422 ADDON_AUTOFIX_REASON_REQUIRED.
const addonFixReasonHint = "Set reason to one line (at most 500 characters) saying why, and apply again."

// addonFixErrorBody is the JSON the security routes answer an error with:
// a detail that is a sentence or pydantic's list of validation errors, and
// for some refusals an error_code or the missing permission.
type addonFixErrorBody struct {
	Detail     json.RawMessage `json:"detail"`
	ErrorCode  string          `json:"error_code"`
	Permission string          `json:"permission"`
}

// addonFixValidationEntry is one entry of pydantic's detail list.
type addonFixValidationEntry struct {
	Location []any  `json:"loc"`
	Message  string `json:"msg"`
}

// addonFixReadError reads an error body into its detail sentence, error code
// and missing permission. A body that is not that JSON reads as no detail:
// the raw body never reaches a diagnostic.
func addonFixReadError(body string) (string, string, string) {
	var parsed addonFixErrorBody
	if json.Unmarshal([]byte(body), &parsed) != nil {
		return "", "", ""
	}
	var sentence string
	if json.Unmarshal(parsed.Detail, &sentence) == nil {
		return strings.TrimSpace(sentence), parsed.ErrorCode, parsed.Permission
	}
	var entries []addonFixValidationEntry
	if json.Unmarshal(parsed.Detail, &entries) != nil {
		return "", parsed.ErrorCode, parsed.Permission
	}
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		location := make([]string, 0, len(entry.Location))
		for _, step := range entry.Location {
			location = append(location, fmt.Sprint(step))
		}
		lines = append(lines, strings.Join(location, ".")+": "+entry.Message)
	}
	return strings.Join(lines, "; "), parsed.ErrorCode, parsed.Permission
}

// addonFixErrorText explains an error from the add-on fix routes in words:
// what the platform refused and why, never the raw response body. clusterID,
// when set, lets a 404 that only means the cluster is outside the
// provider's scope say so.
func addonFixErrorText(err error, clusterID string) string {
	var apiError *client.APIError
	if !errors.As(err, &apiError) {
		return err.Error()
	}
	detail, errorCode, permission := addonFixReadError(apiError.Body)
	if clusterID != "" && addonFixIsClusterNotFound(err) {
		return fmt.Sprintf("Cluster %s is not visible in the provider's organisation and project scope: the platform answered "+
			"%q. Set the provider's project_id (or organisation_id) to the scope that holds the cluster; if the cluster was "+
			"deleted, remove this resource with `terraform state rm`.", clusterID, detail)
	}
	request := fmt.Sprintf("(%s %s answered %d.)", apiError.Method, addonFixPathWithoutQuery(apiError.Path), apiError.StatusCode)
	switch apiError.StatusCode {
	case http.StatusUnauthorized:
		return "The API token is missing, expired or revoked. " + request
	case http.StatusForbidden:
		if permission != "" {
			return fmt.Sprintf("The token does not carry the %s permission this needs. Nothing was changed. %s", permission, request)
		}
		return fmt.Sprintf("The platform refused the change: %s\n\n%s %s",
			addonFixSentence(addonFixOrDefault(detail, "the caller may not make this change.")), addonFixConsentHint, request)
	case http.StatusUnprocessableEntity:
		if errorCode == client.AddonFixReasonRequiredErrorCode {
			return fmt.Sprintf("%s\n\n%s %s", addonFixSentence(addonFixOrDefault(detail, "A reason is required for this change.")),
				addonFixReasonHint, request)
		}
		return fmt.Sprintf("The platform refused the request: %s %s", addonFixSentence(addonFixOrDefault(detail, "it did not say why.")), request)
	case http.StatusBadRequest:
		return fmt.Sprintf("The platform refused a value: %s %s", addonFixSentence(addonFixOrDefault(detail, "it did not say which.")), request)
	case http.StatusNotFound:
		return fmt.Sprintf("Not found: %s %s", addonFixSentence(addonFixOrDefault(detail, "the platform has no such object.")), request)
	}
	return fmt.Sprintf("The platform answered an error: %s %s", addonFixSentence(addonFixOrDefault(detail, "it did not say why.")), request)
}

// addonFixIsClusterNotFound reports the 404 the cluster routes answer for a
// cluster outside the caller's organisation and project, or deleted.
func addonFixIsClusterNotFound(err error) bool {
	var apiError *client.APIError
	if !errors.As(err, &apiError) || apiError.StatusCode != http.StatusNotFound {
		return false
	}
	detail, _, _ := addonFixReadError(apiError.Body)
	return strings.EqualFold(detail, "cluster not found")
}

// addonFixDiagnosticsText is the errors of diagnostics as one sentence.
func addonFixDiagnosticsText(diagnostics diag.Diagnostics) string {
	parts := []string{}
	for _, entry := range diagnostics.Errors() {
		parts = append(parts, addonFixSentence(entry.Summary()+": "+entry.Detail()))
	}
	return addonFixOrDefault(strings.Join(parts, " "), "the provider has no client to read with.")
}

func addonFixOrDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// addonFixSentence ends a detail with a full stop when it has none.
func addonFixSentence(detail string) string {
	if strings.HasSuffix(detail, ".") || strings.HasSuffix(detail, "?") || strings.HasSuffix(detail, "!") {
		return detail
	}
	return detail + "."
}

func addonFixPathWithoutQuery(path string) string {
	if index := strings.IndexByte(path, '?'); index >= 0 {
		return path[:index]
	}
	return path
}

// addonFixBreaksLine reports a character the platform counts as a line
// break in a reason: LF, VT, FF, CR, U+0085 and the line and paragraph
// separators.
func addonFixBreaksLine(character rune) bool {
	switch character {
	case '\n', '\v', '\f', '\r', '\u0085':
		return true
	}
	return unicode.In(character, unicode.Zl, unicode.Zp)
}

// addonFixReasonValidator holds a reason to the platform's rules: not blank,
// at most maximum characters once trimmed, and, when isOneLine, no line
// break. isTrimmed also refuses surrounding whitespace, for a reason the
// platform stores trimmed and reads back.
type addonFixReasonValidator struct {
	maximum   int
	isOneLine bool
	isTrimmed bool
}

func (reason addonFixReasonValidator) Description(_ context.Context) string {
	description := fmt.Sprintf("value must not be blank and must be at most %d characters", reason.maximum)
	if reason.isOneLine {
		description += ", on one line"
	}
	if reason.isTrimmed {
		description += ", without surrounding whitespace"
	}
	return description
}

func (reason addonFixReasonValidator) MarkdownDescription(ctx context.Context) string {
	return reason.Description(ctx)
}

func (reason addonFixReasonValidator) ValidateString(_ context.Context, request validator.StringRequest, response *validator.StringResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	value := request.ConfigValue.ValueString()
	trimmed := strings.TrimSpace(value)
	switch {
	case trimmed == "":
		response.Diagnostics.AddAttributeError(request.Path, "Blank reason",
			"The reason must say why in words; a blank one counts as none. Leave the attribute out instead, or write the reason.")
	case reason.isOneLine && strings.ContainsFunc(trimmed, addonFixBreaksLine):
		response.Diagnostics.AddAttributeError(request.Path, "Reason is not one line",
			"The platform keeps the reason as one line in the audit log, so it cannot contain a line break.")
	case utf8.RuneCountInString(trimmed) > reason.maximum:
		response.Diagnostics.AddAttributeError(request.Path, "Reason too long",
			fmt.Sprintf("The reason is %d characters; the platform takes at most %d.", utf8.RuneCountInString(trimmed), reason.maximum))
	case reason.isTrimmed && trimmed != value:
		response.Diagnostics.AddAttributeError(request.Path, "Reason has surrounding whitespace",
			"The platform stores the reason trimmed, so surrounding whitespace would read back as a change. Remove it.")
	}
}

// addonFixChartNamePattern is a chart name as the platform keys a hold:
// trimmed and lower-cased, at most 250 characters of a-z, 0-9, '.', '_' and
// '-'.
var addonFixChartNamePattern = regexp.MustCompile(`^[a-z0-9._-]{1,250}$`)

// addonFixChartNameValidator refuses a chart name the platform would refuse
// or store differently (it lower-cases and trims), which would read back as
// a replacement.
type addonFixChartNameValidator struct{}

func (addonFixChartNameValidator) Description(_ context.Context) string {
	return "value must be at most 250 characters of a-z, 0-9, '.', '_' and '-'"
}

func (chartName addonFixChartNameValidator) MarkdownDescription(ctx context.Context) string {
	return chartName.Description(ctx)
}

func (chartName addonFixChartNameValidator) ValidateString(ctx context.Context, request validator.StringRequest, response *validator.StringResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	if !addonFixChartNamePattern.MatchString(request.ConfigValue.ValueString()) {
		response.Diagnostics.AddAttributeError(request.Path, "Invalid chart name",
			fmt.Sprintf("%q is not a chart name the platform keeps as written: %s, in lower case.",
				request.ConfigValue.ValueString(), chartName.Description(ctx)))
	}
}
