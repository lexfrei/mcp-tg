package telegram

import (
	"context"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

type draftCaptureInvoker struct {
	req              *tg.MessagesSaveDraftRequest
	messageLengthMax int
}

func (d *draftCaptureInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	if _, ok := input.(*tg.HelpGetConfigRequest); ok {
		return encodeAndDecodeConfig(&tg.Config{MessageLengthMax: d.messageLengthMax}, output)
	}

	req, ok := input.(*tg.MessagesSaveDraftRequest)
	if !ok {
		return errUnexpectedRequest
	}

	d.req = req

	return encodeAndDecode(&tg.BoolTrue{}, output)
}

func TestSetDraft_StoresWhatTheParseModeAsksFor(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		mode, text, want string
		entities         []Entity
	}{
		"commonmark": {
			ParseModeCommonMark, "a **bold** word", "a bold word",
			[]Entity{{Type: EntityTypeBold, Offset: 2, Length: 4}},
		},
		"commonmark without markup": {ParseModeCommonMark, "a word", "a word", nil},
		"plain":                     {ParseModePlain, "a **bold** word", "a **bold** word", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			inv := &draftCaptureInvoker{}

			err := newWrapperWithInvoker(inv).SetDraft(t.Context(), InputPeer{Type: PeerUser, ID: 1}, tc.text, tc.mode, 0)
			if err != nil {
				t.Fatalf("SetDraft: %v", err)
			}

			if inv.req.Message != tc.want {
				t.Errorf("message = %q, want %q", inv.req.Message, tc.want)
			}

			got := ConvertEntities(inv.req.Entities)
			if len(got) != len(tc.entities) || (len(got) == 1 && got[0] != tc.entities[0]) {
				t.Errorf("entities = %+v, want %+v", got, tc.entities)
			}
		})
	}
}

func TestSetDraft_RefusesTextWithNoContent(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ mode, text string }{
		{ParseModeCommonMark, ">"},
		{ParseModeCommonMark, "```\n```"},
		{ParseModeCommonMark, ">\n>"},
		{ParseModePlain, " \n"},
	} {
		inv := &draftCaptureInvoker{}

		err := newWrapperWithInvoker(inv).SetDraft(t.Context(), InputPeer{Type: PeerUser, ID: 1}, tc.text, tc.mode, 0)
		if !errors.Is(err, ErrEmptyDraft) || inv.req != nil {
			t.Errorf("%s %q: err = %v, request = %+v; want ErrEmptyDraft and no request", tc.mode, tc.text, err, inv.req)
		}
	}
}

func TestSetDraft_ValidatesFormattedTextLength(t *testing.T) {
	t.Parallel()

	inv := &draftCaptureInvoker{messageLengthMax: messageLengthFastPath}
	wrapper := newWrapperWithInvoker(inv)
	peer := InputPeer{Type: PeerUser, ID: 1}
	atLimit := strings.Repeat("é", messageLengthFastPath)

	err := wrapper.SetDraft(t.Context(), peer, "**"+atLimit+"**", ParseModeCommonMark, 0)
	if err != nil || inv.req == nil || inv.req.Message != atLimit {
		t.Fatalf("expected a formatted draft at the limit to be saved, got %v", err)
	}
	inv.req = nil

	err = wrapper.SetDraft(t.Context(), peer, atLimit+"é", ParseModePlain, 0)
	if err == nil || !strings.Contains(err.Error(), "exceeds server limit") {
		t.Fatalf("expected draft length error, got %v", err)
	}
	if inv.req != nil {
		t.Fatal("oversize draft reached messages.saveDraft")
	}
}
