// SPDX-FileCopyrightText: Copyright The Miniflux Authors. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
)

func TestImportWithOptionsAtomic(t *testing.T) {
	expectedPayload := []byte("<opml/>")
	expectedResult := &ImportResult{
		Message:           "Feeds imported successfully",
		Atomic:            true,
		Total:             3,
		CreatedFeeds:      2,
		SkippedFeeds:      1,
		DuplicateURLs:     0,
		CreatedCategories: 1,
	}

	client := NewClientWithOptions(
		"http://mf",
		WithHTTPClient(
			newFakeHTTPClient(t, func(t *testing.T, req *http.Request) *http.Response {
				expectRequest(
					t,
					http.MethodPost,
					"http://mf/v1/import?atomic=true",
					func(r io.Reader) {
						body, err := io.ReadAll(r)
						if err != nil {
							t.Fatalf("Unable to read request body: %v", err)
						}
						if !bytes.Equal(body, expectedPayload) {
							t.Fatalf("expected payload %q, got %q", expectedPayload, body)
						}
					},
					req,
				)
				return jsonResponseFrom(t, http.StatusCreated, http.Header{"Content-Type": []string{"application/json"}}, expectedResult)
			})))

	result, err := client.ImportAtomic(context.Background(), io.NopCloser(bytes.NewBuffer(expectedPayload)))
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if result == nil || *result != *expectedResult {
		t.Fatalf("Expected result %+v, got %+v", expectedResult, result)
	}
}

func TestImportWithOptionsDefaultDoesNotAddQueryParameter(t *testing.T) {
	client := NewClientWithOptions(
		"http://mf",
		WithHTTPClient(
			newFakeHTTPClient(t, func(t *testing.T, req *http.Request) *http.Response {
				expectRequest(t, http.MethodPost, "http://mf/v1/import", nil, req)
				return jsonResponseFrom(t, http.StatusCreated, http.Header{}, ImportResult{Message: "Feeds imported successfully"})
			})))

	result, err := client.ImportWithOptions(context.Background(), io.NopCloser(bytes.NewBufferString("<opml/>")), ImportOptions{})
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if result == nil || result.Atomic {
		t.Fatalf("expected a non-atomic result, got %+v", result)
	}
}

func TestImportAtomicBadRequest(t *testing.T) {
	client := NewClientWithOptions(
		"http://mf",
		WithHTTPClient(
			newFakeHTTPClient(t, func(t *testing.T, req *http.Request) *http.Response {
				expectRequest(t, http.MethodPost, "http://mf/v1/import?atomic=true", nil, req)
				return jsonResponseFrom(t, http.StatusBadRequest, http.Header{}, errorResponse{ErrorMessage: "opml: invalid feed settings"})
			})))

	_, err := client.ImportAtomic(context.Background(), io.NopCloser(bytes.NewBufferString("<opml/>")))
	if !errors.Is(err, ErrBadRequest) {
		t.Fatalf("expected ErrBadRequest, got %v", err)
	}
}
