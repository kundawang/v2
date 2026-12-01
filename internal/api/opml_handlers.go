// SPDX-FileCopyrightText: Copyright The Miniflux Authors. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package api // import "miniflux.app/v2/internal/api"

import (
	"errors"
	"net/http"
	"strconv"

	"miniflux.app/v2/internal/http/request"
	"miniflux.app/v2/internal/http/response"
	"miniflux.app/v2/internal/locale"
	"miniflux.app/v2/internal/reader/opml"
	"miniflux.app/v2/internal/storage"
)

func (h *handler) exportFeedsHandler(w http.ResponseWriter, r *http.Request) {
	opmlHandler := opml.NewHandler(h.store)
	opmlExport, err := opmlHandler.Export(request.UserID(r))
	if err != nil {
		response.JSONServerError(w, r, err)
		return
	}

	response.XML(w, r, opmlExport)
}

func (h *handler) importFeedsHandler(w http.ResponseWriter, r *http.Request) {
	opmlHandler := opml.NewHandler(h.store)
	userID := request.UserID(r)

	if atomicImportRequested(r) {
		result, err := opmlHandler.ImportWithOptions(userID, r.Body, opml.ImportOptions{Atomic: true})
		defer r.Body.Close()
		if err != nil {
			writeOPMLImportError(w, r, err)
			return
		}

		response.JSONCreated(w, r, importFeedsResponse{
			Message:           "Feeds imported successfully",
			Atomic:            true,
			Total:             result.Parsed,
			CreatedFeeds:      result.CreatedFeeds,
			SkippedFeeds:      result.SkippedFeeds,
			DuplicateURLs:     result.DuplicateURLs,
			CreatedCategories: result.CreatedCategories,
		})
		return
	}

	err := opmlHandler.Import(userID, r.Body)
	defer r.Body.Close()
	if err != nil {
		writeOPMLImportError(w, r, err)
		return
	}

	response.JSONCreated(w, r, importFeedsResponse{Message: "Feeds imported successfully"})
}

// atomicImportRequested reports whether the client opted into the atomic
// all-or-nothing import mode. The option is passed as the `atomic` query
// parameter (`?atomic=true`, `?atomic=1`); the default path without the
// parameter keeps the historical best-effort behavior.
func atomicImportRequested(r *http.Request) bool {
	raw := r.URL.Query().Get("atomic")
	if raw == "" {
		return false
	}
	enabled, err := strconv.ParseBool(raw)
	return err == nil && enabled
}

// writeOPMLImportError maps OPML import failures to HTTP status codes.
// A missing default category keeps the historical localized 400 response;
// invalid subscriptions in atomic mode are client errors with the detailed
// validation message; anything else (including an injected mid-import
// database failure) is a server error.
func writeOPMLImportError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, storage.ErrNoCategory) {
		response.JSONBadRequest(w, r, locale.NewLocalizedError("error.feed_category_not_found").Error())
		return
	}

	var invalidSubscription *opml.InvalidSubscriptionError
	if errors.As(err, &invalidSubscription) {
		response.JSONBadRequest(w, r, err)
		return
	}

	response.JSONServerError(w, r, err)
}
