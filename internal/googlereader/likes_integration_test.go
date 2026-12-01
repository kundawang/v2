// SPDX-FileCopyrightText: Copyright The Miniflux Authors. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package googlereader_test

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"testing"

	miniflux "miniflux.app/v2/client"
)

// TestLikeStreamPaginationAndContents checks the like stream page by page, and that
// the contents endpoint reports the like state of each item.
func TestLikeStreamPaginationAndContents(t *testing.T) {
	t.Parallel()

	user := newTestUser(t)
	_, entries := subscribeToFixture(t, user)
	entryIDs := decimalItemIDs(entries)

	user.reader.postOK(t, "/reader/api/0/edit-tag", url.Values{"i": entryIDs, "a": {likeStream}})

	var firstPage itemIDsResult
	user.reader.getJSON(t, "/reader/api/0/stream/items/ids", url.Values{
		"s": {likeStream},
		"n": {"2"},
	}, &firstPage)

	// The like stream is sorted newest first.
	if expected := decimalItemIDs(miniflux.Entries{entries[2], entries[1]}); !slices.Equal(firstPage.ids(), expected) {
		t.Errorf(`Unexpected first page, got %v instead of %v`, firstPage.ids(), expected)
	}
	if firstPage.Continuation != "2" {
		t.Fatalf(`Expected the continuation "2", got %q`, firstPage.Continuation)
	}

	var lastPage itemIDsResult
	user.reader.getJSON(t, "/reader/api/0/stream/items/ids", url.Values{
		"s": {likeStream},
		"n": {"2"},
		"c": {firstPage.Continuation},
	}, &lastPage)

	if expected := decimalItemIDs(miniflux.Entries{entries[0]}); !slices.Equal(lastPage.ids(), expected) {
		t.Errorf(`Unexpected last page, got %v instead of %v`, lastPage.ids(), expected)
	}
	if lastPage.Continuation != "" {
		t.Errorf(`Expected no continuation on the last page, got %q`, lastPage.Continuation)
	}

	// Unliking the oldest entry removes it from the like stream.
	user.reader.postOK(t, "/reader/api/0/edit-tag", url.Values{"i": {entryIDs[0]}, "r": {likeStream}})
	if liked := user.likedItemIDs(t); !slices.Equal(liked, []int64{entries[2].ID, entries[1].ID}) {
		t.Errorf(`Unexpected liked entries after unliking, got %v`, liked)
	}

	var contents itemContentsResult
	user.reader.postJSON(t, "/reader/api/0/stream/items/contents", url.Values{"i": entryIDs}, &contents)

	userPrefix := fmt.Sprintf("user/%d/", user.id)
	likeCategory := userPrefix + "state/com.google/like"
	if len(contents.Items) != len(entries) {
		t.Fatalf(`Expected %d items, got %d`, len(entries), len(contents.Items))
	}
	// The items are sorted newest first, and only the entries still liked carry the like category.
	for index, item := range contents.Items {
		entry := entries[len(entries)-1-index]
		if slices.Contains(item.Categories, likeCategory) != (entry.ID != entries[0].ID) {
			t.Errorf(`Unexpected like category for entry %d: %v`, entry.ID, item.Categories)
		}
	}
}

// TestLikeEditTagIsIdempotent checks that repeating a like request, including with
// duplicate item IDs and duplicate tags, succeeds and leaves the entries as they are.
func TestLikeEditTagIsIdempotent(t *testing.T) {
	t.Parallel()

	user := newTestUser(t)
	_, entries := subscribeToFixture(t, user)
	entryID := entries[0].ID

	// The same entry is listed in every accepted item ID format.
	form := url.Values{
		"i": {
			strconv.FormatInt(entryID, 10),
			strconv.FormatInt(entryID, 10),
			longItemID(entryID),
			fmt.Sprintf("%016x", entryID),
		},
		"a": {likeStream, likeStream},
	}

	user.reader.postOK(t, "/reader/api/0/edit-tag", form)
	if liked := user.likedItemIDs(t); !slices.Equal(liked, []int64{entryID}) {
		t.Fatalf(`Expected only entry %d to be liked, got %v`, entryID, liked)
	}

	// Repeating the request keeps the same single liked entry.
	user.reader.postOK(t, "/reader/api/0/edit-tag", form)
	if liked := user.likedItemIDs(t); !slices.Equal(liked, []int64{entryID}) {
		t.Errorf(`Expected only entry %d to be liked after repeating the request, got %v`, entryID, liked)
	}

	// The same goes for unliking.
	unlike := url.Values{"i": {longItemID(entryID)}, "r": {likeStream}}
	user.reader.postOK(t, "/reader/api/0/edit-tag", unlike)
	user.reader.postOK(t, "/reader/api/0/edit-tag", unlike)
	if liked := user.likedItemIDs(t); len(liked) != 0 {
		t.Errorf(`Expected no liked entry after unliking twice, got %v`, liked)
	}
}

// TestLikeStatePerUser checks that two users like entries independently, that a user
// cannot like another user's entries, and that deleting a subscription removes its
// liked entries.
func TestLikeStatePerUser(t *testing.T) {
	t.Parallel()

	first := newTestUser(t)
	firstFeedID, firstEntries := subscribeToFixture(t, first)
	second := newTestUser(t)
	_, secondEntries := subscribeToFixture(t, second)

	first.reader.postOK(t, "/reader/api/0/edit-tag", url.Values{
		"i": {decimalItemIDs(firstEntries)[0]},
		"a": {likeStream},
	})
	second.reader.postOK(t, "/reader/api/0/edit-tag", url.Values{
		"i": {decimalItemIDs(secondEntries)[2]},
		"a": {likeStream},
	})

	if liked := first.likedItemIDs(t); !slices.Equal(liked, []int64{firstEntries[0].ID}) {
		t.Errorf(`Unexpected liked entries for the first user, got %v`, liked)
	}
	if liked := second.likedItemIDs(t); !slices.Equal(liked, []int64{secondEntries[2].ID}) {
		t.Errorf(`Unexpected liked entries for the second user, got %v`, liked)
	}

	// A user cannot like or unlike the entries of another user by ID.
	second.reader.postOK(t, "/reader/api/0/edit-tag", url.Values{
		"i": append(decimalItemIDs(firstEntries), longItemID(firstEntries[1].ID)),
		"r": {likeStream},
	})
	second.reader.postOK(t, "/reader/api/0/edit-tag", url.Values{
		"i": decimalItemIDs(firstEntries),
		"a": {likeStream},
	})
	if liked := first.likedItemIDs(t); !slices.Equal(liked, []int64{firstEntries[0].ID}) {
		t.Errorf(`Expected the liked entries of the first user to be unchanged, got %v`, liked)
	}
	if liked := second.likedItemIDs(t); !slices.Equal(liked, []int64{secondEntries[2].ID}) {
		t.Errorf(`Expected the liked entries of the second user to be unchanged, got %v`, liked)
	}

	// Removing a subscription removes its entries, including the liked ones.
	if err := first.rest.DeleteFeed(firstFeedID); err != nil {
		t.Fatal(err)
	}
	if liked := first.likedItemIDs(t); len(liked) != 0 {
		t.Errorf(`Expected no liked entry after deleting the subscription, got %v`, liked)
	}

	var contents itemContentsResult
	first.reader.postJSON(t, "/reader/api/0/stream/items/contents", url.Values{"i": decimalItemIDs(firstEntries)}, &contents)
	if len(contents.Items) != 0 {
		t.Errorf(`Expected no item contents after deleting the subscription, got %+v`, contents.Items)
	}

	// Liking the removed entries again does not bring them back.
	first.reader.postOK(t, "/reader/api/0/edit-tag", url.Values{
		"i": decimalItemIDs(firstEntries),
		"a": {likeStream},
	})
	if liked := first.likedItemIDs(t); len(liked) != 0 {
		t.Errorf(`Expected no liked entry after deleting the subscription, got %v`, liked)
	}
}

// TestLikeRequestsRejectInvalidData checks that the like stream validates its filters.
func TestLikeRequestsRejectInvalidData(t *testing.T) {
	t.Parallel()

	user := newTestUser(t)

	query := url.Values{"output": {"json"}, "s": {likeStream}, "it": {"invalid"}}
	status, body := user.reader.get(t, "/reader/api/0/stream/items/ids", query)
	requireStatus(t, status, body, http.StatusBadRequest)

	status, body = user.reader.post(t, "/reader/api/0/edit-tag", url.Values{"a": {likeStream}})
	requireStatus(t, status, body, http.StatusBadRequest)
}
