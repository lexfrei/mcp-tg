package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

var errPlainPremiumText = errors.New("plain text PREMIUM_ACCOUNT_REQUIRED")

func TestMessagesTranscribeAudioHandler_ReturnsCompletedText(t *testing.T) {
	waitSeconds := 1
	mock := &mockClient{
		peer: telegram.InputPeer{Type: telegram.PeerChannel, ID: 500},
		transcription: &telegram.Transcription{
			Status:          telegram.TranscriptionStatusCompleted,
			MessageID:       42,
			Type:            telegram.MessageTypeVoice,
			TranscriptionID: 77,
			Text:            "hello from voice",
		},
	}
	handler := NewMessagesTranscribeAudioHandler(mock)

	_, res, err := handler(context.Background(), nil, MessagesTranscribeAudioParams{
		Peer:        "@chat",
		MessageID:   42,
		WaitSeconds: &waitSeconds,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Status != telegram.TranscriptionStatusCompleted {
		t.Errorf("Status = %q, want completed", res.Status)
	}

	if res.Text != "hello from voice" {
		t.Errorf("Text = %q, want voice text", res.Text)
	}

	if res.Type != telegram.MessageTypeVoice {
		t.Errorf("Type = %q, want voice", res.Type)
	}

	if mock.lastTranscribeID != 42 {
		t.Errorf("lastTranscribeID = %d, want 42", mock.lastTranscribeID)
	}

	if mock.lastWait != time.Second {
		t.Errorf("lastWait = %s, want 1s", mock.lastWait)
	}

	if !strings.Contains(res.Output, "transcription:\nhello from voice") {
		t.Errorf("Output missing transcription text, got:\n%s", res.Output)
	}
}

func TestMessagesTranscribeAudioHandler_ReturnsVideoNoteType(t *testing.T) {
	mock := &mockClient{
		peer: telegram.InputPeer{Type: telegram.PeerChannel, ID: 500},
		transcription: &telegram.Transcription{
			Status:          telegram.TranscriptionStatusCompleted,
			MessageID:       51555,
			Type:            telegram.MessageTypeVideoNote,
			TranscriptionID: 77,
			Text:            "hello from video note",
		},
	}
	handler := NewMessagesTranscribeAudioHandler(mock)

	_, res, err := handler(context.Background(), nil, MessagesTranscribeAudioParams{
		Peer:      "@chat",
		MessageID: 51555,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Type != telegram.MessageTypeVideoNote {
		t.Errorf("Type = %q, want video_note", res.Type)
	}
	if !strings.Contains(res.Output, "type: video_note") {
		t.Errorf("Output missing video_note type, got:\n%s", res.Output)
	}
}

func TestMessagesTranscribeAudioHandler_ZeroMessageID(t *testing.T) {
	mock := &mockClient{}
	handler := NewMessagesTranscribeAudioHandler(mock)

	result, _, err := handler(context.Background(), nil, MessagesTranscribeAudioParams{Peer: "@chat"})
	if err == nil {
		t.Fatal("expected validation error for zero message ID")
	}

	if result == nil || !result.IsError {
		t.Error("result.IsError should be true")
	}
}

func TestMessagesTranscribeAudioHandler_RejectsInvalidWaitSeconds(t *testing.T) {
	tests := []struct {
		name        string
		waitSeconds int
	}{
		{name: "negative", waitSeconds: -1},
		{name: "above maximum", waitSeconds: 121},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockClient{}
			handler := NewMessagesTranscribeAudioHandler(mock)

			result, _, err := handler(context.Background(), nil, MessagesTranscribeAudioParams{
				Peer:        "@chat",
				MessageID:   42,
				WaitSeconds: &tt.waitSeconds,
			})
			if err == nil {
				t.Fatal("expected validation error for invalid waitSeconds")
			}

			if result == nil || !result.IsError {
				t.Error("result.IsError should be true")
			}
		})
	}
}

func TestMessagesTranscribeAudioHandler_DoesNotMapPlainStringErrors(t *testing.T) {
	mock := &mockClient{
		peer:          telegram.InputPeer{Type: telegram.PeerChannel, ID: 500},
		transcribeErr: errPlainPremiumText,
	}
	handler := NewMessagesTranscribeAudioHandler(mock)

	result, _, err := handler(context.Background(), nil, MessagesTranscribeAudioParams{
		Peer:      "@chat",
		MessageID: 42,
	})
	if err == nil {
		t.Fatal("expected plain string error to remain a tool error")
	}

	if result == nil || !result.IsError {
		t.Error("result.IsError should be true")
	}
}

func TestMessagesTranscribeAudioHandler_MapsTelegramStatuses(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "premium required",
			err:  tgerr.New(403, tg.ErrPremiumAccountRequired),
			want: telegram.TranscriptionStatusPremiumRequired,
		},
		{
			name: "not transcribable",
			err:  tgerr.New(400, tg.ErrMsgVoiceMissing),
			want: telegram.TranscriptionStatusNotTranscribable,
		},
		{
			name: "failed",
			err:  tgerr.New(400, tg.ErrTranscriptionFailed),
			want: telegram.TranscriptionStatusFailed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockClient{
				peer:          telegram.InputPeer{Type: telegram.PeerChannel, ID: 500},
				transcribeErr: tt.err,
			}
			handler := NewMessagesTranscribeAudioHandler(mock)

			result, res, err := handler(context.Background(), nil, MessagesTranscribeAudioParams{
				Peer:      "@chat",
				MessageID: 42,
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if result != nil && result.IsError {
				t.Errorf("%s should be returned as a structured status, not an MCP tool error", tt.want)
			}

			if res.Status != tt.want {
				t.Errorf("Status = %q, want %q", res.Status, tt.want)
			}

			if res.TranscriptionID != "" {
				t.Errorf("TranscriptionID = %q, want none", res.TranscriptionID)
			}
		})
	}
}

// The reported failure, end to end: a voice message whose transcription
// Telegram could not generate answers INTERDC_102_CALL_ERROR. It is not one of
// the statuses the tool reports structurally — nothing is known about the
// message — so it stays a tool error, and it must arrive marked ErrServerError
// so the caller reads "Telegram is broken right now, try again" rather than a
// bare rpc code it will treat as a permanent refusal.
func TestMessagesTranscribeAudioHandler_ServerErrorStaysARetryableToolError(t *testing.T) {
	mock := &mockClient{
		peer:          telegram.InputPeer{Type: telegram.PeerChannel, ID: 4405002039},
		transcribeErr: fmt.Errorf("transcribing audio: %w", tgerr.New(500, "INTERDC_102_CALL_ERROR")),
	}
	handler := NewMessagesTranscribeAudioHandler(mock)

	result, _, err := handler(context.Background(), nil, MessagesTranscribeAudioParams{
		Peer:      "@chat",
		MessageID: 320,
	})
	if err == nil {
		t.Fatal("a Telegram server error must stay a tool error, not a transcription status")
	}

	if !errors.Is(err, ErrServerError) {
		t.Errorf("expected the error marked ErrServerError, got: %v", err)
	}

	if result == nil || !result.IsError {
		t.Error("result.IsError should be true")
	}
}

// Decoding into any parses a JSON number as float64.
func TestTranscriptionResult_IDSurvivesAFloat64Decoder(t *testing.T) {
	assertDecimalString(t, transcriptionResult(&telegram.Transcription{TranscriptionID: 5181593617004757506}),
		"transcriptionId", "5181593617004757506")
}

func TestPhotoItem_IDSurvivesAFloat64Decoder(t *testing.T) {
	assertDecimalString(t, photoToItem(&telegram.Photo{ID: 5181593617004757506}), "id", "5181593617004757506")
}

func assertDecimalString(t *testing.T, value any, field, want string) {
	t.Helper()

	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded map[string]any

	err = json.Unmarshal(raw, &decoded)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if got := decoded[field]; got != want {
		t.Errorf("%s = %v (%T), want the string %s", field, got, got, want)
	}
}
