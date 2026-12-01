// SPDX-FileCopyrightText: Copyright The Miniflux Authors. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ui // import "miniflux.app/v2/internal/ui"

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"miniflux.app/v2/internal/config"
	"miniflux.app/v2/internal/http/request"
	"miniflux.app/v2/internal/http/response"
	"miniflux.app/v2/internal/locale"
	"miniflux.app/v2/internal/proxyrotator"
	"miniflux.app/v2/internal/reader/fetcher"
	"miniflux.app/v2/internal/reader/opml"
	"miniflux.app/v2/internal/ui/view"
)

// formFlagEnabled reports whether a checkbox-style form field was submitted
// with a truthy value (strconv.ParseBool accepts 1, t, T, TRUE, true and
// True). A missing, empty or unparseable value means the option is disabled.
func formFlagEnabled(r *http.Request, name string) bool {
	value := strings.TrimSpace(r.FormValue(name))
	if value == "" {
		return false
	}
	enabled, err := strconv.ParseBool(value)
	return err == nil && enabled
}

func (h *handler) uploadOPML(w http.ResponseWriter, r *http.Request) {
	user, err := h.store.UserByID(request.UserID(r))
	if err != nil {
		response.HTMLServerError(w, r, err)
		return
	}

	file, fileHeader, err := r.FormFile("file")
	if err != nil {
		slog.Error("OPML file upload error",
			slog.Int64("user_id", user.ID),
			slog.Any("error", err),
		)

		response.HTMLRedirect(w, r, h.routePath("/import"))
		return
	}
	defer file.Close()

	slog.Info("OPML file uploaded",
		slog.Int64("user_id", user.ID),
		slog.String("file_name", fileHeader.Filename),
		slog.Int64("file_size", fileHeader.Size),
	)

	view := view.New(h.tpl, r)
	view.Set("menu", "feeds")
	view.Set("user", user)
	navMetadata, _ := h.store.GetNavMetadata(user.ID)
	view.Set("countUnread", navMetadata.CountUnread)
	view.Set("countErrorFeeds", navMetadata.CountErrorFeeds)

	if fileHeader.Size == 0 {
		view.Set("errorMessage", locale.NewLocalizedError("error.empty_file").Translate(user.Language))
		view.HTML(w, r, "import")
		return
	}

	opmlHandler := opml.NewHandler(h.store)
	if atomicImport := formFlagEnabled(r, "atomic"); atomicImport {
		if _, impErr := opmlHandler.ImportWithOptions(user.ID, file, opml.ImportOptions{Atomic: true}); impErr != nil {
			view.Set("errorMessage", impErr)
			view.HTML(w, r, "import")
			return
		}
	} else if impErr := opmlHandler.Import(user.ID, file); impErr != nil {
		view.Set("errorMessage", impErr)
		view.HTML(w, r, "import")
		return
	}

	response.HTMLRedirect(w, r, h.routePath("/feeds"))
}

func (h *handler) fetchOPML(w http.ResponseWriter, r *http.Request) {
	user, err := h.store.UserByID(request.UserID(r))
	if err != nil {
		response.HTMLServerError(w, r, err)
		return
	}

	opmlFileURL := strings.TrimSpace(r.FormValue("url"))
	if opmlFileURL == "" {
		response.HTMLRedirect(w, r, h.routePath("/import"))
		return
	}

	slog.Info("Fetching OPML file remotely",
		slog.Int64("user_id", user.ID),
		slog.String("opml_file_url", opmlFileURL),
	)

	view := view.New(h.tpl, r)
	view.Set("menu", "feeds")
	view.Set("user", user)
	navMetadata, _ := h.store.GetNavMetadata(user.ID)
	view.Set("countUnread", navMetadata.CountUnread)
	view.Set("countErrorFeeds", navMetadata.CountErrorFeeds)

	requestBuilder := fetcher.NewRequestBuilder().
		WithTimeout(config.Opts.HTTPClientTimeout()).
		WithProxyRotator(proxyrotator.ProxyRotatorInstance)

	responseHandler := fetcher.NewResponseHandler(requestBuilder.ExecuteRequest(opmlFileURL))
	defer responseHandler.Close()

	if localizedError := responseHandler.LocalizedError(); localizedError != nil {
		slog.Warn("Unable to fetch OPML file", slog.String("opml_file_url", opmlFileURL), slog.Any("error", localizedError.Error()))
		view.Set("errorMessage", localizedError.Translate(user.Language))
		view.HTML(w, r, "import")
		return
	}

	opmlHandler := opml.NewHandler(h.store)
	opmlBody := responseHandler.Body(config.Opts.HTTPClientMaxBodySize())
	if atomicImport := formFlagEnabled(r, "atomic"); atomicImport {
		if _, impErr := opmlHandler.ImportWithOptions(user.ID, opmlBody, opml.ImportOptions{Atomic: true}); impErr != nil {
			view.Set("errorMessage", impErr)
			view.HTML(w, r, "import")
			return
		}
	} else if impErr := opmlHandler.Import(user.ID, opmlBody); impErr != nil {
		view.Set("errorMessage", impErr)
		view.HTML(w, r, "import")
		return
	}

	response.HTMLRedirect(w, r, h.routePath("/feeds"))
}
