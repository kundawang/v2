// SPDX-FileCopyrightText: Copyright The Miniflux Authors. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package opml // import "miniflux.app/v2/internal/reader/opml"

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strings"

	"miniflux.app/v2/internal/model"
	"miniflux.app/v2/internal/storage"
	"miniflux.app/v2/internal/validator"
)

// ImportOptions controls the behavior of an OPML import.
type ImportOptions struct {
	// Atomic enables the all-or-nothing import mode. The whole document is
	// parsed and every subscription is validated before any change is
	// committed. All new categories and feeds are then created inside a
	// single transaction that commits once; any failure rolls every row
	// created by this import back. Feeds that already exist for the user
	// keep being skipped and are never modified or deleted.
	//
	// When false (the zero value), ImportWithOptions behaves like the
	// historical Import method: categories and feeds are committed one by
	// one as the document is processed.
	Atomic bool
}

// ImportResult summarizes the outcome of an OPML import.
type ImportResult struct {
	// Atomic reports whether the import used the single-transaction path.
	Atomic bool

	// Parsed is the number of subscription outlines found in the document.
	Parsed int

	// DuplicateURLs is the number of subscriptions whose feed URL repeated
	// an earlier subscription in the same document and were de-duplicated.
	DuplicateURLs int

	// CreatedFeeds is the number of feeds created by this import.
	CreatedFeeds int

	// SkippedFeeds is the number of subscriptions not created because the
	// feed URL already existed for the user (including a feed created by a
	// concurrent import while the transaction was running).
	SkippedFeeds int

	// CreatedCategories is the number of categories created by this import.
	CreatedCategories int
}

// InvalidSubscriptionError marks a subscription that failed validation. In
// atomic mode the error is returned before the import writes anything, so the
// caller can answer with a client error instead of a server error.
type InvalidSubscriptionError struct {
	FeedURL string
	Reason  error
}

func (e *InvalidSubscriptionError) Error() string {
	return fmt.Sprintf(`opml: invalid feed settings for %q: %v`, e.FeedURL, e.Reason)
}

// Unwrap exposes the underlying validation error.
func (e *InvalidSubscriptionError) Unwrap() error {
	return e.Reason
}

// ImportWithOptions parses an OPML document and imports its subscriptions.
// See ImportOptions for the available modes.
func (h *Handler) ImportWithOptions(userID int64, data io.Reader, options ImportOptions) (*ImportResult, error) {
	if !options.Atomic {
		// Preserve the historical code path and its exact behavior.
		if err := h.Import(userID, data); err != nil {
			return nil, err
		}
		return &ImportResult{Atomic: false}, nil
	}

	subscriptions, err := parse(data)
	if err != nil {
		return nil, err
	}

	return h.importAtomic(userID, subscriptions)
}

// ImportAtomic is a convenience wrapper around ImportWithOptions with
// ImportOptions{Atomic: true}.
func (h *Handler) ImportAtomic(userID int64, data io.Reader) (*ImportResult, error) {
	return h.ImportWithOptions(userID, data, ImportOptions{Atomic: true})
}

// importAtomic runs the all-or-nothing import.
func (h *Handler) importAtomic(userID int64, subscriptions []subcription) (*ImportResult, error) {
	plan, duplicateCount := buildImportPlan(subscriptions)

	result := &ImportResult{
		Atomic:        true,
		Parsed:        len(subscriptions),
		DuplicateURLs: duplicateCount,
	}

	// Phase 1: parse is already done. Validate every unique subscription
	// against the database-free rules before opening a transaction, so a
	// late invalid entry rejects the whole import with no writes at all.
	for _, subscription := range plan {
		request := feedCreationRequestFromSubscription(subscription, 0)
		if validationErr := validator.ValidateFeedSettings(request); validationErr != nil {
			return nil, &InvalidSubscriptionError{
				FeedURL: subscription.FeedURL,
				Reason:  validationErr.Error(),
			}
		}
	}

	// Phase 2: resolve categories and insert feeds inside one transaction.
	// The transaction commits only after every subscription succeeded.
	err := h.store.WithTransaction(func(tx *sql.Tx) error {
		categoryCache := make(map[string]*model.Category)

		for _, subscription := range plan {
			// Existing subscriptions keep the historical skip rule. The
			// check runs inside the transaction and therefore also sees
			// rows inserted earlier by this import and rows committed by
			// concurrent transactions under READ COMMITTED.
			exists, err := h.store.FeedURLExistsTx(tx, userID, subscription.FeedURL)
			if err != nil {
				return fmt.Errorf(`opml: unable to check existing feed %q: %w`, subscription.FeedURL, err)
			}
			if exists {
				result.SkippedFeeds++
				continue
			}

			category, err := h.resolveCategoryTx(tx, userID, subscription.CategoryName, categoryCache, result)
			if err != nil {
				return err
			}

			feed := &model.Feed{
				UserID:      userID,
				Title:       subscription.Title,
				FeedURL:     subscription.FeedURL,
				SiteURL:     subscription.SiteURL,
				Description: subscription.Description,
				Category:    category,
			}
			applySubscriptionSettings(feed, subscription)

			created, err := h.store.CreateFeedTx(tx, feed)
			if err != nil {
				return fmt.Errorf(`opml: unable to create this feed: %q: %w`, subscription.FeedURL, err)
			}
			if !created {
				// A concurrent import won the (user_id, feed_url) race. The
				// subscription now exists; skip it without touching the
				// existing row.
				result.SkippedFeeds++
				continue
			}

			result.CreatedFeeds++
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return result, nil
}

// resolveCategoryTx resolves the category of a subscription inside the import
// transaction. Categories referenced by several subscriptions in the same
// file are resolved once per case-insensitive name.
func (h *Handler) resolveCategoryTx(tx *sql.Tx, userID int64, categoryName string, cache map[string]*model.Category, result *ImportResult) (*model.Category, error) {
	if categoryName == "" {
		if category, ok := cache[""]; ok {
			return category, nil
		}

		category, err := h.store.FirstCategoryTx(tx, userID)
		if err != nil {
			if errors.Is(err, storage.ErrNoCategory) {
				return nil, storage.ErrNoCategory
			}
			return nil, fmt.Errorf("opml: unable to find first category: %w", err)
		}
		cache[""] = category
		return category, nil
	}

	cacheKey := strings.ToLower(categoryName)
	if category, ok := cache[cacheKey]; ok {
		return category, nil
	}

	category, created, err := h.store.GetOrCreateCategoryTx(tx, userID, categoryName)
	if err != nil {
		return nil, fmt.Errorf(`opml: unable to resolve category %q: %w`, categoryName, err)
	}
	if created {
		result.CreatedCategories++
	}
	cache[cacheKey] = category
	return category, nil
}

// buildImportPlan removes subscriptions that repeat a feed URL already seen in
// the same document, preserving document order and the first occurrence. It
// returns the de-duplicated plan and the number of removed duplicates.
func buildImportPlan(subscriptions []subcription) ([]subcription, int) {
	plan := make([]subcription, 0, len(subscriptions))
	seenURLs := make(map[string]struct{}, len(subscriptions))
	duplicateCount := 0

	for _, subscription := range subscriptions {
		if _, seen := seenURLs[subscription.FeedURL]; seen {
			duplicateCount++
			continue
		}
		seenURLs[subscription.FeedURL] = struct{}{}
		plan = append(plan, subscription)
	}

	return plan, duplicateCount
}

// feedCreationRequestFromSubscription builds the validator request for an
// OPML subscription. categoryID may be zero for database-free validation.
func feedCreationRequestFromSubscription(s subcription, categoryID int64) *model.FeedCreationRequest {
	return &model.FeedCreationRequest{
		FeedURL:                     s.FeedURL,
		CategoryID:                  categoryID,
		UserAgent:                   s.UserAgent,
		Crawler:                     s.Crawler,
		IgnoreEntryUpdates:          s.IgnoreEntryUpdates,
		Disabled:                    s.Disabled,
		NoMediaPlayer:               s.NoMediaPlayer,
		IgnoreHTTPCache:             s.IgnoreHTTPCache,
		AllowSelfSignedCertificates: s.AllowSelfSignedCertificates,
		FetchViaProxy:               s.FetchViaProxy,
		HideGlobally:                s.HideGlobally,
		DisableHTTP2:                s.DisableHTTP2,
		ScraperRules:                s.ScraperRules,
		RewriteRules:                s.RewriteRules,
		BlocklistRules:              s.BlocklistRules,
		KeeplistRules:               s.KeeplistRules,
		BlockFilterEntryRules:       s.BlockFilterEntryRules,
		KeepFilterEntryRules:        s.KeepFilterEntryRules,
		UrlRewriteRules:             s.UrlRewriteRules,
	}
}
