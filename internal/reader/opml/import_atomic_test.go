// SPDX-FileCopyrightText: Copyright The Miniflux Authors. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package opml // import "miniflux.app/v2/internal/reader/opml"

import (
	"errors"
	"testing"
)

func TestBuildImportPlanDeduplicatesRepeatedURLs(t *testing.T) {
	subscriptions := []subcription{
		{Title: "First", FeedURL: "https://example.com/feed.xml", CategoryName: "News"},
		{Title: "Duplicate same category", FeedURL: "https://example.com/feed.xml", CategoryName: "News"},
		{Title: "Other feed", FeedURL: "https://example.org/feed.xml", CategoryName: "Tech"},
		{Title: "Duplicate other category", FeedURL: "https://example.com/feed.xml", CategoryName: "Other"},
		{Title: "Third", FeedURL: "https://example.net/feed.xml", CategoryName: "Tech"},
	}

	plan, duplicates := buildImportPlan(subscriptions)

	if duplicates != 2 {
		t.Fatalf("expected 2 duplicate subscriptions, got %d", duplicates)
	}

	if len(plan) != 3 {
		t.Fatalf("expected 3 unique subscriptions, got %d", len(plan))
	}

	if plan[0].FeedURL != "https://example.com/feed.xml" || plan[0].CategoryName != "News" {
		t.Fatalf("first occurrence must be preserved with its category, got %+v", plan[0])
	}
	if plan[1].FeedURL != "https://example.org/feed.xml" {
		t.Fatalf("unexpected second plan item: %+v", plan[1])
	}
	if plan[2].FeedURL != "https://example.net/feed.xml" {
		t.Fatalf("unexpected third plan item: %+v", plan[2])
	}
}

func TestBuildImportPlanWithoutDuplicates(t *testing.T) {
	subscriptions := []subcription{
		{FeedURL: "https://a.example/feed.xml"},
		{FeedURL: "https://b.example/feed.xml"},
	}

	plan, duplicates := buildImportPlan(subscriptions)
	if duplicates != 0 || len(plan) != 2 {
		t.Fatalf("expected no deduplication, got plan=%d duplicates=%d", len(plan), duplicates)
	}
}

type sentinelError string

func (e sentinelError) Error() string { return string(e) }

func TestInvalidSubscriptionErrorWrapsReason(t *testing.T) {
	reason := sentinelError("validation failed")
	err := &InvalidSubscriptionError{FeedURL: "https://example.com/feed.xml", Reason: reason}

	if err.Error() == "" {
		t.Fatal("expected non-empty error message")
	}
	if !errors.Is(err, reason) {
		t.Fatal("expected InvalidSubscriptionError to wrap the validation reason")
	}
}
