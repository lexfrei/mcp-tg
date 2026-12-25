package resources

import (
	"context"
	"strings"
	"testing"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type hashedPeerMock struct {
	testutil.NoopClient
}

func hashedPeer() telegram.InputPeer {
	return telegram.InputPeer{Type: telegram.PeerChannel, ID: 500, AccessHash: 5181593617004757506}
}

func (hashedPeerMock) ResolvePeer(context.Context, string) (telegram.InputPeer, error) {
	return hashedPeer(), nil
}

func (hashedPeerMock) GetDialogs(context.Context, telegram.DialogOpts) ([]telegram.Dialog, error) {
	return []telegram.Dialog{{Peer: hashedPeer()}}, nil
}

func (hashedPeerMock) GetPeerInfo(_ context.Context, peer telegram.InputPeer) (*telegram.PeerInfo, error) {
	return &telegram.PeerInfo{Peer: peer}, nil
}

func TestPeerResources_CarryNoAccessHash(t *testing.T) {
	for uri, handler := range map[string]mcp.ResourceHandler{
		"tg://dialogs":    dialogsHandler(hashedPeerMock{}),
		"tg://chat/durov": chatInfoHandler(hashedPeerMock{}),
	} {
		res, err := handler(context.Background(), &mcp.ReadResourceRequest{
			Params: &mcp.ReadResourceParams{URI: uri},
		})
		if err != nil {
			t.Fatalf("%s: %v", uri, err)
		}

		text := res.Contents[0].Text
		if !strings.Contains(text, `"id":500`) || strings.Contains(text, "accessHash") {
			t.Errorf("%s: %s, want the peer without its access hash", uri, text)
		}
	}
}
