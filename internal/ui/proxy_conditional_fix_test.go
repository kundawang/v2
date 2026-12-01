// SPDX-FileCopyrightText: Copyright The Miniflux Authors. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui // import "miniflux.app/v2/internal/ui"

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"miniflux.app/v2/internal/crypto"
	"miniflux.app/v2/internal/http/response"
	"miniflux.app/v2/internal/mediaproxy"
)

// The tests in this file exercise the media proxy conditional-request fix:
// every request (including those carrying If-None-Match) must go through the
// same route decoding, HMAC signature and URL validation as a normal request,
// and a 304 may only be produced when the client validator matches the ETag
// derived from the signed proxy URL. Range requests keep their 206 partial
// content semantics. All network access goes to a local httptest source and
// the invalid-signature cases are forged by hand.

const conditionalFixTestKey = "conditional-fix-private-key"

// conditionalFixMediaBody is the deterministic payload served by the local
// HTTP source. It is longer than a typical range slice so range requests have
// something meaningful to return.
var conditionalFixMediaBody = []byte("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-zone")

type conditionalFixUpstream struct {
	server *httptest.Server
	hits   atomic.Int64
}

// startConditionalFixUpstream starts a local HTTP source that serves the given
// body as the given media type and implements the subset of Range semantics
// used by the tests (simple "bytes=start-end" and "bytes=start-" ranges).
func startConditionalFixUpstream(t *testing.T, contentType string, body []byte) *conditionalFixUpstream {
	t.Helper()

	upstream := &conditionalFixUpstream{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.hits.Add(1)

		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Accept-Ranges", "bytes")

		rangeHeader := r.Header.Get("Range")
		if rangeHeader == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, string(body))
			return
		}

		start, end, ok := parseConditionalFixRange(rangeHeader, len(body))
		if !ok {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(body)))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}

		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(body)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(body[start : end+1])
	})

	upstream.server = httptest.NewServer(handler)
	t.Cleanup(upstream.server.Close)
	return upstream
}

func parseConditionalFixRange(header string, size int) (start int, end int, ok bool) {
	const prefix = "bytes="
	if !strings.HasPrefix(header, prefix) {
		return 0, 0, false
	}

	spec := strings.TrimSpace(strings.TrimPrefix(header, prefix))
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}

	start, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || start < 0 || start >= size {
		return 0, 0, false
	}

	if strings.TrimSpace(parts[1]) == "" {
		end = size - 1
	} else {
		end, err = strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil || end < start {
			return 0, 0, false
		}
		if end >= size {
			end = size - 1
		}
	}

	return start, end, true
}

// serveConditionalFixProxy routes a request through the real media proxy
// handler using the same ServeMux route registration as the application.
func serveConditionalFixProxy(t *testing.T, targetPath string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /proxy/{encodedDigest}/{encodedURL}", (&handler{}).mediaProxy)

	req := httptest.NewRequest(http.MethodGet, targetPath, nil)
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, req)
	return recorder
}

func conditionalFixExpectedETag(mediaURL string) string {
	return `"` + crypto.HashFromBytes([]byte(mediaURL)) + `"`
}

// conditionalFixSignedPath builds a valid signed proxy path with the test key.
func conditionalFixSignedPath(mediaURL string) string {
	return mediaproxy.ProxifyRelativeURL(mediaURL)
}

// conditionalFixSign builds a proxy path with an explicit digest, useful for
// forged-signature and invalid-URL cases.
func conditionalFixSign(mediaURL string, digest []byte) string {
	encodedURL := base64.URLEncoding.EncodeToString([]byte(mediaURL))
	encodedDigest := base64.URLEncoding.EncodeToString(digest)
	return "/proxy/" + encodedDigest + "/" + encodedURL
}

func conditionalFixHMAC(mediaURL string) []byte {
	mac := hmac.New(sha256.New, []byte(conditionalFixTestKey))
	mac.Write([]byte(mediaURL))
	return mac.Sum(nil)
}

func assertConditionalFixSecurityHeaders(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()

	if csp := rec.Header().Get("Content-Security-Policy"); csp != response.ContentSecurityPolicyForUntrustedContent {
		t.Errorf(`Unexpected Content-Security-Policy, got %q instead of %q`, csp, response.ContentSecurityPolicyForUntrustedContent)
	}
	if nosniff := rec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Errorf(`Unexpected X-Content-Type-Options, got %q instead of "nosniff"`, nosniff)
	}
	if frame := rec.Header().Get("X-Frame-Options"); frame != "DENY" {
		t.Errorf(`Unexpected X-Frame-Options, got %q instead of "DENY"`, frame)
	}
}

// TestMediaProxyConditionalFix_MatchingETagReturns304 verifies the complete
// conditional-request lifecycle against a local HTTP source: a first request
// returns the media with the proxy ETag and caching headers; a request with
// the matching validator gets a body-less 304; non-matching, malformed and
// random validators fall back to a full 200 response.
func TestMediaProxyConditionalFix_MatchingETagReturns304(t *testing.T) {
	configureTestOptions(t, map[string]string{
		"MEDIA_PROXY_PRIVATE_KEY":        conditionalFixTestKey,
		"FETCHER_ALLOW_PRIVATE_NETWORKS": "1",
	})

	upstream := startConditionalFixUpstream(t, "image/png", conditionalFixMediaBody)
	mediaURL := upstream.server.URL + "/image.png"
	proxyPath := conditionalFixSignedPath(mediaURL)
	expectedETag := conditionalFixExpectedETag(mediaURL)

	// 1. Plain request: full content, caching and security headers.
	first := serveConditionalFixProxy(t, proxyPath, nil)
	if first.Code != http.StatusOK {
		t.Fatalf(`First request: unexpected status code, got %d instead of %d; body=%q`, first.Code, http.StatusOK, first.Body.String())
	}
	if first.Body.String() != string(conditionalFixMediaBody) {
		t.Errorf(`First request: unexpected body, got %q`, first.Body.String())
	}
	if etag := first.Header().Get("ETag"); etag != expectedETag {
		t.Errorf(`First request: unexpected ETag, got %q instead of %q`, etag, expectedETag)
	}
	if cacheControl := first.Header().Get("Cache-Control"); cacheControl != "public, max-age=259200, immutable" {
		t.Errorf(`First request: unexpected Cache-Control, got %q`, cacheControl)
	}
	if first.Header().Get("Expires") == "" {
		t.Error(`First request: Expires header should not be empty`)
	}
	if contentType := first.Header().Get("Content-Type"); contentType != "image/png" {
		t.Errorf(`First request: unexpected Content-Type, got %q`, contentType)
	}
	if disposition := first.Header().Get("Content-Disposition"); disposition != "inline; filename=image.png" {
		t.Errorf(`First request: unexpected Content-Disposition, got %q`, disposition)
	}
	assertConditionalFixSecurityHeaders(t, first)

	if hits := upstream.hits.Load(); hits != 1 {
		t.Fatalf(`Upstream hits after first request = %d, want 1`, hits)
	}

	// 2. Matching strong ETag: 304 with no body but the same validator and
	// caching/security headers.
	matching := serveConditionalFixProxy(t, proxyPath, map[string]string{
		"If-None-Match": expectedETag,
	})
	if matching.Code != http.StatusNotModified {
		t.Fatalf(`Matching ETag: unexpected status code, got %d instead of %d; body=%q`, matching.Code, http.StatusNotModified, matching.Body.String())
	}
	if matching.Body.Len() != 0 {
		t.Errorf(`Matching ETag: 304 response must have an empty body, got %d bytes`, matching.Body.Len())
	}
	if etag := matching.Header().Get("ETag"); etag != expectedETag {
		t.Errorf(`Matching ETag: unexpected ETag on 304, got %q instead of %q`, etag, expectedETag)
	}
	if cacheControl := matching.Header().Get("Cache-Control"); cacheControl != "public, max-age=259200, immutable" {
		t.Errorf(`Matching ETag: unexpected Cache-Control on 304, got %q`, cacheControl)
	}
	if matching.Header().Get("Expires") == "" {
		t.Error(`Matching ETag: Expires header should not be empty on 304`)
	}
	assertConditionalFixSecurityHeaders(t, matching)

	// The fixed handler validates and fetches before evaluating the condition,
	// so the local source is contacted for the revalidation as well.
	if hits := upstream.hits.Load(); hits != 2 {
		t.Errorf(`Upstream hits after matching conditional request = %d, want 2`, hits)
	}

	// 3. Weak validator with the same opaque tag also matches (If-None-Match
	// uses weak comparison).
	weak := serveConditionalFixProxy(t, proxyPath, map[string]string{
		"If-None-Match": `W/` + expectedETag,
	})
	if weak.Code != http.StatusNotModified {
		t.Errorf(`Weak ETag: unexpected status code, got %d instead of %d`, weak.Code, http.StatusNotModified)
	}
	if weak.Body.Len() != 0 {
		t.Errorf(`Weak ETag: 304 response must have an empty body`)
	}

	// 4. A list containing the current tag matches.
	listMatch := serveConditionalFixProxy(t, proxyPath, map[string]string{
		"If-None-Match": `"other-tag", ` + expectedETag + `, "another"`,
	})
	if listMatch.Code != http.StatusNotModified {
		t.Errorf(`ETag list match: unexpected status code, got %d instead of %d`, listMatch.Code, http.StatusNotModified)
	}

	// 5. Wildcard matches because the signed resource exists and was fetched.
	wildcard := serveConditionalFixProxy(t, proxyPath, map[string]string{
		"If-None-Match": `*`,
	})
	if wildcard.Code != http.StatusNotModified {
		t.Errorf(`Wildcard: unexpected status code, got %d instead of %d`, wildcard.Code, http.StatusNotModified)
	}

	// 6. A random, unrelated entity tag must not produce a cached response:
	// the proxy must return the full representation from the local source.
	randomTag := serveConditionalFixProxy(t, proxyPath, map[string]string{
		"If-None-Match": `"random-client-tag-0000"`,
	})
	if randomTag.Code != http.StatusOK {
		t.Fatalf(`Random tag: unexpected status code, got %d instead of %d`, randomTag.Code, http.StatusOK)
	}
	if randomTag.Body.String() != string(conditionalFixMediaBody) {
		t.Errorf(`Random tag: unexpected body, got %q`, randomTag.Body.String())
	}
	if etag := randomTag.Header().Get("ETag"); etag != expectedETag {
		t.Errorf(`Random tag: unexpected ETag, got %q instead of %q`, etag, expectedETag)
	}
	assertConditionalFixSecurityHeaders(t, randomTag)

	// 7. A malformed validator (not a quoted entity tag) must be ignored and
	// the full media must be returned.
	malformedTag := serveConditionalFixProxy(t, proxyPath, map[string]string{
		"If-None-Match": `this is not an etag !!!`,
	})
	if malformedTag.Code != http.StatusOK {
		t.Fatalf(`Malformed tag: unexpected status code, got %d instead of %d`, malformedTag.Code, http.StatusOK)
	}
	if malformedTag.Body.String() != string(conditionalFixMediaBody) {
		t.Errorf(`Malformed tag: unexpected body, got %q`, malformedTag.Body.String())
	}
}

// TestMediaProxyConditionalFix_RangeKeepsPartialContent ensures Range requests
// are never collapsed into a 304 by If-None-Match: the proxy forwards the
// range to the local source and relays the 206 partial response with
// Content-Range and the security headers.
func TestMediaProxyConditionalFix_RangeKeepsPartialContent(t *testing.T) {
	configureTestOptions(t, map[string]string{
		"MEDIA_PROXY_PRIVATE_KEY":        conditionalFixTestKey,
		"FETCHER_ALLOW_PRIVATE_NETWORKS": "1",
	})

	upstream := startConditionalFixUpstream(t, "video/mp4", conditionalFixMediaBody)
	mediaURL := upstream.server.URL + "/clip.mp4"
	proxyPath := conditionalFixSignedPath(mediaURL)
	expectedETag := conditionalFixExpectedETag(mediaURL)

	// Baseline ranged request without a conditional header.
	baselineRange := serveConditionalFixProxy(t, proxyPath, map[string]string{
		"Range": "bytes=0-3",
	})
	if baselineRange.Code != http.StatusPartialContent {
		t.Fatalf(`Baseline Range: unexpected status code, got %d instead of %d; body=%q`, baselineRange.Code, http.StatusPartialContent, baselineRange.Body.String())
	}
	if got := baselineRange.Body.Bytes(); string(got) != string(conditionalFixMediaBody[0:4]) {
		t.Errorf(`Baseline Range: unexpected body %q`, got)
	}
	if cr := baselineRange.Header().Get("Content-Range"); cr != "bytes 0-3/"+strconv.Itoa(len(conditionalFixMediaBody)) {
		t.Errorf(`Baseline Range: unexpected Content-Range %q`, cr)
	}
	if cl := baselineRange.Header().Get("Content-Length"); cl != "4" {
		t.Errorf(`Baseline Range: unexpected Content-Length %q`, cl)
	}
	if ar := baselineRange.Header().Get("Accept-Ranges"); ar != "bytes" {
		t.Errorf(`Baseline Range: unexpected Accept-Ranges %q`, ar)
	}
	if ct := baselineRange.Header().Get("Content-Type"); ct != "video/mp4" {
		t.Errorf(`Baseline Range: unexpected Content-Type %q`, ct)
	}
	if cd := baselineRange.Header().Get("Content-Disposition"); cd != "inline; filename=clip.mp4" {
		t.Errorf(`Baseline Range: unexpected Content-Disposition %q`, cd)
	}
	assertConditionalFixSecurityHeaders(t, baselineRange)

	// The critical branch: a Range request carrying the ETag that would
	// otherwise trigger a 304 must still return the requested partial content.
	rangedConditional := serveConditionalFixProxy(t, proxyPath, map[string]string{
		"Range":         "bytes=10-19",
		"If-None-Match": expectedETag,
	})
	if rangedConditional.Code != http.StatusPartialContent {
		t.Fatalf(`Range + matching INM: unexpected status code, got %d instead of %d; body=%q`, rangedConditional.Code, http.StatusPartialContent, rangedConditional.Body.String())
	}
	if got := rangedConditional.Body.Bytes(); string(got) != string(conditionalFixMediaBody[10:20]) {
		t.Errorf(`Range + matching INM: unexpected body %q, want %q`, got, conditionalFixMediaBody[10:20])
	}
	if cr := rangedConditional.Header().Get("Content-Range"); cr != "bytes 10-19/"+strconv.Itoa(len(conditionalFixMediaBody)) {
		t.Errorf(`Range + matching INM: unexpected Content-Range %q`, cr)
	}
	if cl := rangedConditional.Header().Get("Content-Length"); cl != "10" {
		t.Errorf(`Range + matching INM: unexpected Content-Length %q`, cl)
	}
	assertConditionalFixSecurityHeaders(t, rangedConditional)

	// A Range request with a non-matching validator behaves like a normal range.
	rangedRandomTag := serveConditionalFixProxy(t, proxyPath, map[string]string{
		"Range":         "bytes=20-",
		"If-None-Match": `"unrelated"`,
	})
	if rangedRandomTag.Code != http.StatusPartialContent {
		t.Fatalf(`Range + random INM: unexpected status code, got %d instead of %d`, rangedRandomTag.Code, http.StatusPartialContent)
	}
	wantSuffix := conditionalFixMediaBody[20:]
	if got := rangedRandomTag.Body.Bytes(); string(got) != string(wantSuffix) {
		t.Errorf(`Range + random INM: unexpected body length %d, want %d`, len(got), len(wantSuffix))
	}
	if cr := rangedRandomTag.Header().Get("Content-Range"); cr != "bytes 20-"+strconv.Itoa(len(conditionalFixMediaBody)-1)+"/"+strconv.Itoa(len(conditionalFixMediaBody)) {
		t.Errorf(`Range + random INM: unexpected Content-Range %q`, cr)
	}
}

// TestMediaProxyConditionalFix_ForgedAndMalformedRequests verifies that the
// conditional shortcut can never bypass validation: requests with an
// If-None-Match header but a malformed digest/URL, a tampered signature or an
// unsupported target scheme must receive the same 400/403 responses as
// unconditional requests and must never reach the local HTTP source.
func TestMediaProxyConditionalFix_ForgedAndMalformedRequests(t *testing.T) {
	configureTestOptions(t, map[string]string{
		"MEDIA_PROXY_PRIVATE_KEY":        conditionalFixTestKey,
		"FETCHER_ALLOW_PRIVATE_NETWORKS": "1",
	})

	upstream := startConditionalFixUpstream(t, "image/png", conditionalFixMediaBody)
	validMediaURL := upstream.server.URL + "/image.png"
	validURLSegment := base64.URLEncoding.EncodeToString([]byte(validMediaURL))
	validDigestSegment := base64.URLEncoding.EncodeToString(conditionalFixHMAC(validMediaURL))
	validProxyPath := "/proxy/" + validDigestSegment + "/" + validURLSegment
	validETag := conditionalFixExpectedETag(validMediaURL)

	// Tamper with one character of the real signature while keeping valid
	// base64 framing; the client also sends the ETag it legitimately cached.
	tamperedDigest := []byte(validDigestSegment)
	if tamperedDigest[0] == 'A' {
		tamperedDigest[0] = 'B'
	} else {
		tamperedDigest[0] = 'A'
	}
	tamperedPath := "/proxy/" + string(tamperedDigest) + "/" + validURLSegment

	scenarios := []struct {
		name           string
		path           string
		ifNoneMatch    string
		expectedStatus int
		expectedBody   string
	}{
		{
			name:           "tampered signature with matching etag",
			path:           tamperedPath,
			ifNoneMatch:    validETag,
			expectedStatus: http.StatusForbidden,
			expectedBody:   "Access Forbidden",
		},
		{
			name:           "forged random digest with any etag",
			path:           conditionalFixSign(validMediaURL, []byte("not-a-valid-hmac-digest-bytes!!")),
			ifNoneMatch:    `"whatever-client-sends"`,
			expectedStatus: http.StatusForbidden,
			expectedBody:   "Access Forbidden",
		},
		{
			name:           "malformed digest encoding",
			path:           "/proxy/!!!/" + validURLSegment,
			ifNoneMatch:    validETag,
			expectedStatus: http.StatusBadRequest,
			expectedBody:   "unable to decode this digest",
		},
		{
			name:           "malformed url encoding",
			path:           "/proxy/" + validDigestSegment + "/!!!",
			ifNoneMatch:    validETag,
			expectedStatus: http.StatusBadRequest,
			expectedBody:   "unable to decode this URL",
		},
		{
			name:           "unsupported file scheme with valid signature",
			path:           conditionalFixSign("file:///etc/passwd", conditionalFixHMAC("file:///etc/passwd")),
			ifNoneMatch:    `"` + crypto.HashFromBytes([]byte("file:///etc/passwd")) + `"`,
			expectedStatus: http.StatusBadRequest,
			expectedBody:   "invalid URL provided",
		},
		{
			name:           "unsupported ftp scheme with valid signature",
			path:           conditionalFixSign("ftp://example.org/media.png", conditionalFixHMAC("ftp://example.org/media.png")),
			ifNoneMatch:    `*`,
			expectedStatus: http.StatusBadRequest,
			expectedBody:   "invalid URL provided",
		},
		{
			name:           "valid signed url with random etag still succeeds",
			path:           validProxyPath,
			ifNoneMatch:    `"not-the-real-etag"`,
			expectedStatus: http.StatusOK,
			expectedBody:   string(conditionalFixMediaBody),
		},
		{
			name:           "valid signed url without conditional header succeeds",
			path:           validProxyPath,
			ifNoneMatch:    "",
			expectedStatus: http.StatusOK,
			expectedBody:   string(conditionalFixMediaBody),
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			headers := map[string]string{}
			if scenario.ifNoneMatch != "" {
				headers["If-None-Match"] = scenario.ifNoneMatch
			}

			recorder := serveConditionalFixProxy(t, scenario.path, headers)
			if recorder.Code != scenario.expectedStatus {
				t.Fatalf(`Unexpected status code, got %d instead of %d; body=%q`, recorder.Code, scenario.expectedStatus, recorder.Body.String())
			}
			if !strings.Contains(recorder.Body.String(), scenario.expectedBody) {
				t.Errorf(`Unexpected body %q, want it to contain %q`, recorder.Body.String(), scenario.expectedBody)
			}

			// Error responses must not carry the cached 304 semantics.
			if scenario.expectedStatus != http.StatusOK {
				if recorder.Code == http.StatusNotModified {
					t.Errorf(`Invalid conditional request must not produce a 304`)
				}
				if cc := recorder.Header().Get("Cache-Control"); strings.Contains(cc, "immutable") {
					t.Errorf(`Error response must not advertise immutable caching, got %q`, cc)
				}
			}
		})
	}

	// Only the two valid-signed success cases above may contact the source;
	// every forged or malformed request is rejected before any fetch.
	if hits := upstream.hits.Load(); hits != 2 {
		t.Errorf(`Local HTTP source received %d requests, want exactly the 2 valid signed requests`, hits)
	}
}

// TestMediaProxyConditionalFix_MissingRouteURLReturnsBadRequest calls the
// handler directly without route parameters to cover the empty-URL guard even
// when a conditional header is present.
func TestMediaProxyConditionalFix_MissingRouteURLReturnsBadRequest(t *testing.T) {
	configureTestOptions(t, map[string]string{
		"MEDIA_PROXY_PRIVATE_KEY":        conditionalFixTestKey,
		"FETCHER_ALLOW_PRIVATE_NETWORKS": "1",
	})

	req := httptest.NewRequest(http.MethodGet, "/proxy/", nil)
	req.Header.Set("If-None-Match", `"anything"`)
	recorder := httptest.NewRecorder()

	(&handler{}).mediaProxy(recorder, req)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf(`Unexpected status code, got %d instead of %d`, recorder.Code, http.StatusBadRequest)
	}
	if !strings.Contains(recorder.Body.String(), "no URL provided") {
		t.Errorf(`Unexpected body %q`, recorder.Body.String())
	}
}
