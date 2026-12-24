package tools

import (
	"context"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func TestContactsSearchHandler_HasMoreReflectsTheSourcePage(t *testing.T) {
	mock := &mockClient{
		users:           []telegram.User{{ID: 30, FirstName: "Bob"}},
		contactsHasMore: true,
	}
	limit := 2

	_, result, err := NewContactsSearchHandler(mock)(context.Background(), nil, ContactsSearchParams{
		Query: "bob", Limit: &limit,
	})
	if err != nil {
		t.Fatalf("search contacts: %v", err)
	}
	if result.Count != 1 || !result.HasMore {
		t.Errorf("count = %d, hasMore = %v; want 1, true after a full source page", result.Count, result.HasMore)
	}
}

func TestContactsListBlockedHandler_HasMoreReflectsTheSourcePage(t *testing.T) {
	mock := &mockClient{
		users:           []telegram.User{{ID: 30, FirstName: "Bob"}},
		contactsHasMore: true,
	}
	limit := 2

	_, result, err := NewContactsListBlockedHandler(mock)(context.Background(), nil, ContactsListBlockedParams{Limit: &limit})
	if err != nil {
		t.Fatalf("list blocked contacts: %v", err)
	}
	if result.Count != 1 || !result.HasMore {
		t.Errorf("count = %d, hasMore = %v; want 1, true after a full source page", result.Count, result.HasMore)
	}
}

func TestContactsListBlockedHandler_ContinuesFromNextOffset(t *testing.T) {
	mock := &mockClient{users: []telegram.User{{ID: 30}, {ID: 31}}, contactsHasMore: true}
	handler := NewContactsListBlockedHandler(mock)
	offset := 40

	_, result, err := handler(context.Background(), nil, ContactsListBlockedParams{Offset: &offset})
	if err != nil {
		t.Fatalf("list blocked contacts: %v", err)
	}
	if mock.lastBlockedOffset != 40 || result.NextOffset != 42 {
		t.Errorf("offset = %d, nextOffset = %d; want 40 and 42", mock.lastBlockedOffset, result.NextOffset)
	}

	mock.contactsHasMore = false

	_, result, err = handler(context.Background(), nil, ContactsListBlockedParams{Offset: &offset})
	if err != nil || result.NextOffset != 0 {
		t.Errorf("nextOffset = %d, err = %v; want none on the last page", result.NextOffset, err)
	}
}

func TestContactsListBlockedHandler_RejectsANegativeOffset(t *testing.T) {
	offset := -1

	_, _, err := NewContactsListBlockedHandler(&mockClient{})(context.Background(), nil, ContactsListBlockedParams{Offset: &offset})
	if !errors.Is(err, ErrNegativeOffset) {
		t.Errorf("err = %v, want ErrNegativeOffset", err)
	}
}
