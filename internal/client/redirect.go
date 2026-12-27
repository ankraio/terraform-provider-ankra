// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// maximumRedirects is how many redirects one request follows.
const maximumRedirects = 3

// RedirectError reports a redirect the client did not follow.
type RedirectError struct {
	StatusCode int
	// Target is the scheme and host the redirect names, without its path or
	// query, which can hold a credential.
	Target string
	// Reason completes the sentence "the redirect is not followed because".
	Reason string
	// Remedy says what to change.
	Remedy string
}

func (redirectError *RedirectError) Error() string {
	return fmt.Sprintf("the platform address answered with a redirect (HTTP %d) to %s, which is not followed because %s: %s",
		redirectError.StatusCode, redirectError.Target, redirectError.Reason, redirectError.Remedy)
}

// checkRedirect is the CheckRedirect of the client. It follows a redirect
// within the host the request was sent to: the same host name, the same scheme
// or http to https, and the same port or the default port on each side. The
// request must also go on as it was sent; net/http repeats a write that is
// answered with 301, 302 or 303 as a GET.
func checkRedirect(request *http.Request, via []*http.Request) error {
	previous := via[len(via)-1]
	refusal := &RedirectError{
		Target: request.URL.Scheme + "://" + request.URL.Host,
		Remedy: "set base_url (or ANKRA_BASE_URL) to the address it redirects to",
	}
	if request.Response != nil {
		refusal.StatusCode = request.Response.StatusCode
	}
	if previous.URL.Scheme == request.URL.Scheme && strings.EqualFold(previous.URL.Host, request.URL.Host) {
		refusal.Remedy = "set base_url (or ANKRA_BASE_URL) to the address that answers without a redirect"
	}
	switch {
	case previous.URL.Scheme == "https" && request.URL.Scheme != "https":
		refusal.Reason = "it leaves https"
		refusal.Remedy = "correct the redirect on the platform's side, or set base_url (or ANKRA_BASE_URL) to the https address that answers without one"
	case !strings.EqualFold(previous.URL.Hostname(), request.URL.Hostname()):
		refusal.Reason = "it leads to another host"
	case previous.URL.Scheme != request.URL.Scheme && request.URL.Scheme != "https":
		refusal.Reason = "it leads to another scheme"
	case previous.URL.Port() != request.URL.Port() && (!usesDefaultPort(previous.URL) || !usesDefaultPort(request.URL)):
		refusal.Reason = "it leads to another port"
	case previous.Method != request.Method:
		refusal.Reason = "a " + previous.Method + " request does not arrive whole through it"
	case len(via) > maximumRedirects:
		refusal.Reason = fmt.Sprintf("it is more than %d redirects away", maximumRedirects)
	default:
		// Some versions of net/http compare host names by case and leave the
		// token out when a redirect only changes it.
		request.Header.Set("Authorization", previous.Header.Get("Authorization"))
		return nil
	}
	return refusal
}

func usesDefaultPort(address *url.URL) bool {
	switch address.Port() {
	case "":
		return true
	case "80":
		return address.Scheme == "http"
	case "443":
		return address.Scheme == "https"
	}
	return false
}

// requestError describes a request that got no answer. net/http puts the whole
// redirect address, path and query included, in front of a refused redirect,
// so that one is reported on its own.
func requestError(transportError error) error {
	var redirectError *RedirectError
	if errors.As(transportError, &redirectError) {
		transportError = redirectError
	}
	return fmt.Errorf("performing request: %w", transportError)
}
