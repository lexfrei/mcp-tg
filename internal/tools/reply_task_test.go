package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestReplyToTask(t *testing.T) {
	voicePath := filepath.Join(t.TempDir(), "voice.ogg")

	err := os.WriteFile(voicePath, []byte("x"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	sends := map[string]func(client telegram.Client, replyTo, task *int) error{
		"text": func(client telegram.Client, replyTo, task *int) error {
			_, _, err := NewMessagesSendHandler(client)(context.Background(), nil, MessagesSendParams{
				Peer: "@team", Text: "done", ParseMode: telegram.ParseModePlain, ReplyTo: replyTo, ReplyToTask: task,
			})

			return err
		},
		"contact": func(client telegram.Client, replyTo, task *int) error {
			_, _, err := NewMessagesSendContactHandler(client)(context.Background(), nil, MessagesSendContactParams{
				Peer: "@team", Phone: "+15550100", FirstName: "Ann", ReplyTo: replyTo, ReplyToTask: task,
			})

			return err
		},
		"voice": func(client telegram.Client, replyTo, task *int) error {
			handler := NewMediaSendVoiceHandler(client, []string{filepath.Dir(voicePath)})
			req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}}

			_, _, err := handler(context.Background(), req, MediaSendVoiceParams{
				Peer: "@team", Path: voicePath, ReplyTo: replyTo, ReplyToTask: task,
			})

			return err
		},
		"checklist": func(client telegram.Client, replyTo, task *int) error {
			_, _, err := NewChecklistsCreateHandler(client)(context.Background(), nil, ChecklistsCreateParams{
				Peer: "@team", Title: "t", Tasks: []string{"a"}, ParseMode: telegram.ParseModePlain, ReplyTo: replyTo, ReplyToTask: task,
			})

			return err
		},
		"inline result": func(client telegram.Client, replyTo, task *int) error {
			_, _, err := NewInlineSendHandler(client)(context.Background(), nil, InlineSendParams{
				Peer: "@team", QueryID: "1", ResultID: "r", ReplyTo: replyTo, ReplyToTask: task,
			})

			return err
		},
	}

	for name, send := range sends {
		t.Run(name, func(t *testing.T) {
			mock := &mockClient{peer: channelPeer(), message: &telegram.Message{ID: 8}}

			err := send(mock, new(5), new(3))
			if name == "voice" {
				mock.lastSendOpts = mock.lastVoiceOpts.Send
			}

			if err != nil || mock.lastSendOpts.ReplyTo != 5 || mock.lastSendOpts.ReplyToTask != 3 {
				t.Errorf("err = %v, opts = %+v, want a reply to task 3 of message 5", err, mock.lastSendOpts)
			}

			for _, bad := range [][2]*int{{nil, new(3)}, {new(5), new(-1)}} {
				mock.lastSendOpts = telegram.SendOpts{}

				err = send(mock, bad[0], bad[1])
				if !errors.Is(err, ErrReplyToTask) || !errors.Is(err, ErrValidation) {
					t.Errorf("err = %v, want ErrReplyToTask as a validation error", err)
				}
			}
		})
	}
}
