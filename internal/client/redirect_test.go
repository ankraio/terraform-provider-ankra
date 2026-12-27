// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// redirectFixture serves every address a test names from two local servers,
// one for http and one for https, so a test can use real host names and
// default ports. It records each request that arrives.
type redirectFixture struct {
	apiClient *Client
	arrived   []string
	bodies    []string
	headers   []http.Header
}

func newRedirectFixture(t *testing.T, baseURL string, statusCode int, locations map[string]string) *redirectFixture {
	t.Helper()
	fixture := &redirectFixture{}
	handler := func(scheme string) http.Handler {
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			body, readError := io.ReadAll(request.Body)
			if readError != nil {
				t.Errorf("reading the request: %v", readError)
			}
			address := scheme + "://" + request.Host + request.URL.Path
			fixture.arrived = append(fixture.arrived, request.Method+" "+address)
			fixture.bodies = append(fixture.bodies, string(body))
			fixture.headers = append(fixture.headers, request.Header.Clone())
			if location := locations[address]; location != "" {
				writer.Header().Set("Location", location)
				writer.WriteHeader(statusCode)
				return
			}
			_, _ = writer.Write([]byte(`{"answer":"yes"}`))
		})
	}
	plainServer := httptest.NewServer(handler("http"))
	t.Cleanup(plainServer.Close)
	secureServer := httptest.NewTLSServer(handler("https"))
	t.Cleanup(secureServer.Close)

	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, plainServer.Listener.Addr().String())
		},
		DialTLSContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			dialer := &tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // a local test server
			return dialer.DialContext(ctx, network, secureServer.Listener.Addr().String())
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	fixture.apiClient = NewClient(baseURL, "token", "test")
	fixture.apiClient.OrganisationID = "organisation"
	fixture.apiClient.HTTPClient.Transport = transport
	return fixture
}

func TestRedirectsWithinTheHostAreFollowed(t *testing.T) {
	for name, testCase := range map[string]struct {
		baseURL    string
		method     string
		statusCode int
		locations  map[string]string
		last       string
	}{
		"another path": {
			baseURL: "https://example.com", method: http.MethodGet, statusCode: http.StatusMovedPermanently,
			locations: map[string]string{"https://example.com/thing": "/ankra/thing"}, last: "GET https://example.com/ankra/thing"},
		"http to https": {
			baseURL: "http://example.com", method: http.MethodGet, statusCode: http.StatusMovedPermanently,
			locations: map[string]string{"http://example.com/thing": "https://example.com/thing"}, last: "GET https://example.com/thing"},
		"host name in another case": {
			baseURL: "https://example.com", method: http.MethodGet, statusCode: http.StatusFound,
			locations: map[string]string{"https://example.com/thing": "https://EXAMPLE.com/other"}, last: "GET https://EXAMPLE.com/other"},
		"host name in another case, then another path": {
			baseURL: "https://example.com", method: http.MethodGet, statusCode: http.StatusFound,
			locations: map[string]string{"https://example.com/thing": "https://EXAMPLE.com/other", "https://EXAMPLE.com/other": "/last"},
			last:      "GET https://EXAMPLE.com/last"},
		"the default port, named": {
			baseURL: "http://example.com:80", method: http.MethodGet, statusCode: http.StatusFound,
			locations: map[string]string{"http://example.com:80/thing": "https://example.com:443/thing"}, last: "GET https://example.com:443/thing"},
		"the same other port": {
			baseURL: "https://example.com:8443", method: http.MethodGet, statusCode: http.StatusFound,
			locations: map[string]string{"https://example.com:8443/thing": "https://example.com:8443/other"}, last: "GET https://example.com:8443/other"},
		"a POST answered with 307": {
			baseURL: "http://example.com", method: http.MethodPost, statusCode: http.StatusTemporaryRedirect,
			locations: map[string]string{"http://example.com/thing": "https://example.com/thing"}, last: "POST https://example.com/thing"},
		"a DELETE answered with 308": {
			baseURL: "https://example.com", method: http.MethodDelete, statusCode: http.StatusPermanentRedirect,
			locations: map[string]string{"https://example.com/thing": "/other"}, last: "DELETE https://example.com/other"},
		"three redirects": {
			baseURL: "https://example.com", method: http.MethodGet, statusCode: http.StatusFound,
			locations: map[string]string{"https://example.com/thing": "/1", "https://example.com/1": "/2", "https://example.com/2": "/3"},
			last:      "GET https://example.com/3"},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newRedirectFixture(t, testCase.baseURL, testCase.statusCode, testCase.locations)
			var requestBody any
			if testCase.method == http.MethodPost {
				requestBody = map[string]string{"name": "value"}
			}
			var answer struct {
				Answer string `json:"answer"`
			}
			if sendError := fixture.apiClient.doRequest(context.Background(), testCase.method, "/thing", requestBody, &answer); sendError != nil {
				t.Fatalf("the redirect was not followed: %v", sendError)
			}
			if answer.Answer != "yes" || len(fixture.arrived) != len(testCase.locations)+1 {
				t.Fatalf("answer %q after %v", answer.Answer, fixture.arrived)
			}
			last := len(fixture.arrived) - 1
			if fixture.arrived[last] != testCase.last {
				t.Errorf("the last request was %q, want %q", fixture.arrived[last], testCase.last)
			}
			if fixture.bodies[last] != fixture.bodies[0] {
				t.Errorf("the body arrived as %q, want %q", fixture.bodies[last], fixture.bodies[0])
			}
			if fixture.headers[last].Get("Authorization") != "Bearer token" || fixture.headers[last].Get(OrganisationHeader) != "organisation" {
				t.Error("the request lost its token or organisation on the way")
			}
		})
	}
}

func TestOtherRedirectsAreRefused(t *testing.T) {
	const start = "https://example.com/thing"
	for name, testCase := range map[string]struct {
		baseURL    string
		method     string
		statusCode int
		locations  map[string]string
		reason     string
		arrivals   int
	}{
		"another host": {
			method: http.MethodGet, statusCode: http.StatusMovedPermanently,
			locations: map[string]string{start: "https://example.org/thing"}, reason: "to https://example.org, which is not followed because it leads to another host"},
		"a subdomain": {
			method: http.MethodGet, statusCode: http.StatusMovedPermanently,
			locations: map[string]string{start: "https://www.example.com/thing"}, reason: "another host"},
		"another host for a 307 with a body": {
			method: http.MethodPost, statusCode: http.StatusTemporaryRedirect,
			locations: map[string]string{start: "https://example.org/thing"}, reason: "another host"},
		"another host for a 308 with a body": {
			method: http.MethodPut, statusCode: http.StatusPermanentRedirect,
			locations: map[string]string{start: "https://example.org/thing"}, reason: "another host"},
		"https to http on the same host": {
			method: http.MethodGet, statusCode: http.StatusFound,
			locations: map[string]string{start: "http://example.com/thing"}, reason: "it leaves https"},
		"https to http with a body": {
			method: http.MethodPost, statusCode: http.StatusTemporaryRedirect,
			locations: map[string]string{start: "http://example.com/thing"}, reason: "it leaves https"},
		"another port": {
			method: http.MethodGet, statusCode: http.StatusFound,
			locations: map[string]string{start: "https://example.com:8443/thing"}, reason: "another port"},
		"another port for https": {
			baseURL: "http://example.com:8080", method: http.MethodGet, statusCode: http.StatusFound,
			locations: map[string]string{"http://example.com:8080/thing": "https://example.com/thing"}, reason: "another port"},
		"a POST answered with 301": {
			method: http.MethodPost, statusCode: http.StatusMovedPermanently,
			locations: map[string]string{start: "/other"}, reason: "a POST request does not arrive whole"},
		"a POST answered with 302": {
			method: http.MethodPost, statusCode: http.StatusFound,
			locations: map[string]string{start: "/other"}, reason: "a POST request does not arrive whole"},
		"a POST answered with 303": {
			method: http.MethodPost, statusCode: http.StatusSeeOther,
			locations: map[string]string{start: "/other"}, reason: "a POST request does not arrive whole"},
		"a DELETE without a body answered with 301": {
			method: http.MethodDelete, statusCode: http.StatusMovedPermanently,
			locations: map[string]string{start: "/other"}, reason: "a DELETE request does not arrive whole"},
		"a fourth redirect": {
			method: http.MethodGet, statusCode: http.StatusFound,
			locations: map[string]string{start: "/1", "https://example.com/1": "/2", "https://example.com/2": "/3", "https://example.com/3": "/4"},
			reason:    "more than 3 redirects", arrivals: 4},
		"another host on the second redirect": {
			method: http.MethodGet, statusCode: http.StatusFound,
			locations: map[string]string{start: "/1", "https://example.com/1": "https://example.org/thing"}, reason: "another host", arrivals: 2},
	} {
		t.Run(name, func(t *testing.T) {
			baseURL := testCase.baseURL
			if baseURL == "" {
				baseURL = "https://example.com"
			}
			for address, location := range testCase.locations {
				testCase.locations[address] = location + "?code=word"
			}
			fixture := newRedirectFixture(t, baseURL, testCase.statusCode, testCase.locations)
			var requestBody any
			if testCase.method == http.MethodPost || testCase.method == http.MethodPut {
				requestBody = map[string]string{"name": "value"}
			}
			sendError := fixture.apiClient.doRequest(context.Background(), testCase.method, "/thing", requestBody, nil)
			var redirectError *RedirectError
			if !errors.As(sendError, &redirectError) {
				t.Fatalf("error = %v, want the redirect refused", sendError)
			}
			message := sendError.Error()
			if redirectError.StatusCode != testCase.statusCode || !strings.Contains(message, testCase.reason) || !strings.Contains(message, "set base_url (or ANKRA_BASE_URL) to") {
				t.Errorf("error = %q, want it to say %q and what to set", message, testCase.reason)
			}
			if strings.Contains(message, "code=word") {
				t.Errorf("the error repeats the query of the redirect: %q", message)
			}
			arrivals := max(testCase.arrivals, 1)
			if len(fixture.arrived) != arrivals {
				t.Errorf("%v arrived, want %d requests: a refused redirect is neither followed nor retried", fixture.arrived, arrivals)
			}
		})
	}
}

func TestRedirectRuleHoldsWithoutAttemptTimeoutAndForLogos(t *testing.T) {
	locations := map[string]string{"https://example.com/thing": "https://example.org/thing?code=word"}
	for name, send := range map[string]func(*Client) error{
		"without the attempt timeout": func(apiClient *Client) error {
			return apiClient.withoutAttemptTimeout().doRequest(context.Background(), http.MethodPost, "/thing", map[string]string{"name": "value"}, nil)
		},
		"a logo upload": func(apiClient *Client) error {
			_, uploadError := apiClient.stackProfileLogoRequest(context.Background(), http.MethodPut, "/thing", []byte("image"), "image/png")
			return uploadError
		},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newRedirectFixture(t, "https://example.com", http.StatusTemporaryRedirect, locations)
			var redirectError *RedirectError
			sendError := send(fixture.apiClient)
			if !errors.As(sendError, &redirectError) {
				t.Fatalf("error = %v, want the redirect refused", sendError)
			}
			if strings.Contains(sendError.Error(), "code=word") {
				t.Errorf("the error repeats the query of the redirect: %q", sendError)
			}
			if len(fixture.arrived) != 1 {
				t.Errorf("%v arrived, want the first request only", fixture.arrived)
			}
		})
	}
}
