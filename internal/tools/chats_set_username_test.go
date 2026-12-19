package tools

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/google/jsonschema-go/jsonschema"
)

func TestChatsSetUsername_SetsAndRemoves(t *testing.T) {
	for name, tc := range map[string]struct {
		username, sent, want string
	}{
		"set":         {"newname", "newname", "Public username of @team is @newname"},
		"set, with @": {"@newname", "newname", "Public username of @team is @newname"},
		"remove":      {"", "", "@team has no editable username"},
	} {
		mock := &mockClient{peer: channelPeerFor(1)}

		_, result, err := NewChatsSetUsernameHandler(mock)(context.Background(), nil,
			ChatsSetUsernameParams{Peer: "@team", Username: tc.username})
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", name, err)
		}

		if mock.lastUsername == nil || *mock.lastUsername != tc.sent || mock.lastPeer != channelPeerFor(1) {
			t.Errorf("%s: sent username %v to %+v, want %q", name, mock.lastUsername, mock.lastPeer, tc.sent)
		}

		if result.Output != tc.want || result.Username != tc.sent {
			t.Errorf("%s: result = %+v, want output %q", name, result, tc.want)
		}
	}
}

// Trimming a bare "@" leaves the empty string, which is the removal request.
func TestChatsSetUsername_BareAtSignIsNotARemoval(t *testing.T) {
	mock := &mockClient{peer: channelPeerFor(1)}

	_, _, err := NewChatsSetUsernameHandler(mock)(context.Background(), nil,
		ChatsSetUsernameParams{Peer: "@team", Username: "@"})
	if !errors.Is(err, ErrBareAtUsername) || !errors.Is(err, ErrValidation) {
		t.Errorf("err = %v, want ErrBareAtUsername as a validation error", err)
	}

	if mock.lastUsername != nil {
		t.Errorf("sent username %q, want no request", *mock.lastUsername)
	}
}

// An empty username removes the public one, so omitting the argument must
// not mean the same: the schema requires it, and "" has to be passed on purpose.
func TestChatsSetUsername_SchemaRequiresTheUsername(t *testing.T) {
	schema, err := jsonschema.For[ChatsSetUsernameParams](nil)
	if err != nil {
		t.Fatalf("infer schema: %v", err)
	}

	if !slices.Contains(schema.Required, "username") || !slices.Contains(schema.Required, "peer") {
		t.Errorf("required = %v, want peer and username", schema.Required)
	}
}

// A released username can be claimed by anyone and every t.me link to it
// breaks, so a repeat of the call cannot undo it.
func TestChatsSetUsernameTool_IsDestructive(t *testing.T) {
	ann := ChatsSetUsernameTool().Annotations
	if ann == nil || ann.DestructiveHint == nil || !*ann.DestructiveHint || ann.ReadOnlyHint {
		t.Errorf("annotations = %+v, want destructive", ann)
	}
}

func TestExplainMTProtoCode_UsernameRefusals(t *testing.T) {
	for code, want := range map[string]string{
		"USERNAME_OCCUPIED":              "already holds",
		"CHANNELS_ADMIN_PUBLIC_TOO_MUCH": "this account owns too many",
	} {
		got := explainMTProtoCode("rpc error code 400: " + code)
		if !strings.Contains(got, want) {
			t.Errorf("%s: explanation = %q, want it to contain %q", code, got, want)
		}
	}
}

// contacts.resolveUsername returns this code too, so advice about setting a
// username would reach every tool that resolves a peer.
func TestExplainMTProtoCode_UsernameInvalidHasNoSharedHint(t *testing.T) {
	if got := explainMTProtoCode("rpc error code 400: USERNAME_INVALID"); got != "" {
		t.Errorf("explanation = %q, want none", got)
	}
}
