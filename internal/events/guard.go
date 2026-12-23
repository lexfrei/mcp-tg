package events

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	methodDiscover = "server/discover"
	methodPrefix   = "events/"

	// minProtocol is the revision the extension is defined from. Revisions are
	// dates, so they compare as strings.
	minProtocol = "2026-07-28"

	nameHeader = "Mcp-Name"
)

// NewProtocolGuard returns a middleware that offers the extension only where
// it is defined. It advertises it on server/discover, which older revisions
// do not have; ServerOptions.Capabilities would show it on initialize too. It
// refuses events methods on those revisions, and checks the Mcp-Name header of
// an events/poll sent over HTTP, which the SDK does for its own methods only.
func NewProtocolGuard() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if strings.HasPrefix(method, methodPrefix) {
				err := checkRequest(method, req)
				if err != nil {
					return nil, err
				}
			}

			result, err := next(ctx, method, req)
			if method == methodDiscover {
				advertise(result)
			}

			return result, err
		}
	}
}

func advertise(result mcp.Result) {
	discovered, ok := result.(*mcp.DiscoverResult)
	if ok && discovered != nil && discovered.Capabilities != nil {
		discovered.Capabilities.AddExtension(ExtensionID, nil)
	}
}

func checkRequest(method string, req mcp.Request) error {
	versioned, ok := req.(interface{ ProtocolVersion() string })
	if !ok || versioned.ProtocolVersion() < minProtocol {
		return &jsonrpc.Error{
			Code:    jsonrpc.CodeMethodNotFound,
			Message: method + " is only supported in protocol version >= " + minProtocol,
		}
	}

	extra := req.GetExtra()
	if method != MethodPoll || extra == nil || extra.Header == nil {
		return nil
	}

	params, ok := req.GetParams().(*PollParams)
	if !ok || params == nil || !namesEvent(extra.Header, params.Name) {
		return &jsonrpc.Error{
			Code:    mcp.CodeHeaderMismatch,
			Message: "header mismatch: " + nameHeader + " must carry the event name in params.name",
		}
	}

	return nil
}

func namesEvent(header http.Header, name string) bool {
	values := header.Values(nameHeader)
	if len(values) != 1 {
		return false
	}

	encoded, wrapped := strings.CutPrefix(values[0], "=?base64?")
	encoded, closed := strings.CutSuffix(encoded, "?=")

	if !wrapped || !closed {
		return values[0] == name
	}

	decoded, err := base64.StdEncoding.DecodeString(encoded)

	return err == nil && string(decoded) == name
}
