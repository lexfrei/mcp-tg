package tools

import (
	"context"
	"testing"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// noWebpageCases covers the three states a *bool parameter can reach a
// handler in.
func noWebpageCases() []struct {
	name  string
	param *bool
	want  bool
} {
	return []struct {
		name  string
		param *bool
		want  bool
	}{
		{name: "omitted", param: nil, want: true},
		{name: "explicit false", param: new(false), want: false},
		{name: "explicit true", param: new(true), want: true},
	}
}

func TestMessagesSendHandler_NoWebpageDefaultsToTrue(t *testing.T) {
	for _, tc := range noWebpageCases() {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockClient{message: &telegram.Message{ID: 1}}

			_, _, err := NewMessagesSendHandler(mock)(context.Background(), nil, MessagesSendParams{
				Peer: "@chat", Text: "see https://example.com", ParseMode: "plain", NoWebpage: tc.param,
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if mock.lastSendOpts.NoWebpage != tc.want {
				t.Errorf("NoWebpage = %v, want %v", mock.lastSendOpts.NoWebpage, tc.want)
			}
		})
	}
}

func TestMessagesEditHandler_NoWebpageDefaultsToTrue(t *testing.T) {
	for _, tc := range noWebpageCases() {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockClient{message: &telegram.Message{ID: 1}}

			_, _, err := NewMessagesEditHandler(mock)(context.Background(), nil, MessagesEditParams{
				Peer: "@chat", MessageID: 1, Text: "see https://example.com", ParseMode: "plain", NoWebpage: tc.param,
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if mock.lastEditNoWebpage != tc.want {
				t.Errorf("noWebpage = %v, want %v", mock.lastEditNoWebpage, tc.want)
			}
		})
	}
}
