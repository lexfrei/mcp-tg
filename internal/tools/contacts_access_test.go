package tools

import (
	"context"
	"testing"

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
