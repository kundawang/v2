// SPDX-FileCopyrightText: Copyright The Miniflux Authors. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package api // import "miniflux.app/v2/internal/api"

import (
	"miniflux.app/v2/internal/model"
)

type feedIconResponse struct {
	ID       int64  `json:"id"`
	MimeType string `json:"mime_type"`
	Data     string `json:"data"`
}

type entriesResponse struct {
	Total   int           `json:"total"`
	Entries model.Entries `json:"entries"`
}

type integrationsStatusResponse struct {
	HasIntegrations bool `json:"has_integrations"`
}

type entryIDResponse struct {
	ID int64 `json:"id"`
}

type entryIDsResponse struct {
	Total    int     `json:"total"`
	EntryIDs []int64 `json:"entry_ids"`
}

type entryContentResponse struct {
	Content     string `json:"content"`
	ReadingTime int    `json:"reading_time"`
}

type entryImportRequest struct {
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Content     string   `json:"content"`
	Author      string   `json:"author"`
	CommentsURL string   `json:"comments_url"`
	PublishedAt int64    `json:"published_at"`
	Status      string   `json:"status"`
	Starred     bool     `json:"starred"`
	Tags        []string `json:"tags"`
	ExternalID  string   `json:"external_id"`
}

type entryShareResponse struct {
	ShareCode string `json:"share_code"`
}

type feedCreationResponse struct {
	FeedID int64 `json:"feed_id"`
}

type importFeedsResponse struct {
	Message string `json:"message"`

	// Atomic is true when the import ran in the all-or-nothing transaction
	// mode. The counters below are only populated for atomic imports.
	Atomic bool `json:"atomic,omitempty"`

	// Total is the number of subscription outlines parsed from the OPML.
	Total int `json:"total,omitempty"`

	// CreatedFeeds is the number of feeds created by the import.
	CreatedFeeds int `json:"created_feeds,omitempty"`

	// SkippedFeeds is the number of subscriptions skipped because the feed
	// URL already existed for the user.
	SkippedFeeds int `json:"skipped_feeds,omitempty"`

	// DuplicateURLs is the number of repeated feed URLs de-duplicated
	// within the same OPML document.
	DuplicateURLs int `json:"duplicate_urls,omitempty"`

	// CreatedCategories is the number of categories created by the import.
	CreatedCategories int `json:"created_categories,omitempty"`
}

type versionResponse struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildDate string `json:"build_date"`
	GoVersion string `json:"go_version"`
	Compiler  string `json:"compiler"`
	Arch      string `json:"arch"`
	OS        string `json:"os"`
}
