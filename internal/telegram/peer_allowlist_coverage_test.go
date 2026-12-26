package telegram

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	viaResolvePeer  = "its peers come from ResolvePeer, which refuses an unlisted one, and its request names them"
	scopedByWrapper = "its peers come from ResolvePeer; it reads the message with a request that names no peer, " +
		"and the wrapper drops or refuses a message of any other chat"
	forwardScoped = "its peers come from ResolvePeer; outside a channel its IDs are account-wide and nothing " +
		"verified binds them to from_peer, so the wrapper reads them first and refuses an ID of any other chat"
	idChecked = "its peers come from ResolvePeer; outside a channel naming the chat does not bind a message ID to it, " +
		"so the wrapper reads the message first and refuses one of any other chat"
	pageChecked = "its peers come from ResolvePeer; outside a channel naming the chat does not bind a thread's root to it, " +
		"so the wrapper refuses a page that holds a message of any other chat"
	ownAccount     = "acts on the account's own profile or presence and names no chat"
	stickerCatalog = "reads the public sticker catalogue and names no chat"
	stickerSetList = "lists sticker sets, which are not peers, and returns nothing that names one"
)

// allowlistPassThrough is every Client method PeerAllowlist leaves to the
// embedded client, with the reason that is safe.
var allowlistPassThrough = map[string]string{
	"GetMessages":             scopedByWrapper,
	"GetHistory":              viaResolvePeer,
	"GetTopicMessages":        pageChecked,
	"GetNewestPage":           pageChecked,
	"GetPageAfter":            pageChecked,
	"SearchMessages":          pageChecked,
	"GetScheduledMessages":    viaResolvePeer,
	"GetReactions":            idChecked,
	"TranscribeAudio":         scopedByWrapper,
	"SendMessage":             idChecked,
	"EditMessage":             idChecked,
	"DeleteMessages":          scopedByWrapper,
	"DeleteScheduledMessages": viaResolvePeer,
	"DeleteHistory":           viaResolvePeer,
	"ForwardMessages":         forwardScoped,
	"PinMessage":              idChecked,
	"SendReaction":            idChecked,
	"MarkRead":                viaResolvePeer,
	"UnpinAllMessages":        idChecked,
	"GetMessageLink":          viaResolvePeer,
	"GetMessageReadBy":        idChecked,
	"SendContact":             idChecked,
	"SendFile":                idChecked,
	"SendAlbum":               idChecked,
	"DownloadMedia":           scopedByWrapper,
	"UploadFile":              "uploads a local file to the account's own storage and sends it to no chat",
	"SendVoice":               idChecked,
	"GetMediaInfo":            scopedByWrapper,
	"ViewMedia":               scopedByWrapper,
	"InlineQuery":             viaResolvePeer,
	"SendInlineResult":        idChecked,
	"GetPeerInfo":             viaResolvePeer,
	"PinDialog":               viaResolvePeer,
	"MarkDialogUnread":        viaResolvePeer,
	"GetContact":              viaResolvePeer,
	"AddContact":              viaResolvePeer,
	"DeleteContact":           viaResolvePeer,
	"GetGroupMembers":         viaResolvePeer,
	"JoinGroup":               viaResolvePeer,
	"LeaveGroup":              viaResolvePeer,
	"RenameGroup":             viaResolvePeer,
	"AddGroupMember":          viaResolvePeer,
	"RemoveGroupMember":       viaResolvePeer,
	"SetAdmin":                viaResolvePeer,
	"SetSlowMode":             viaResolvePeer,
	"GetInviteLink":           viaResolvePeer,
	"CreateInviteLink":        viaResolvePeer,
	"ListInviteLinks":         viaResolvePeer,
	"RevokeInviteLink":        viaResolvePeer,
	"BanMember":               viaResolvePeer,
	"UpgradeToSupergroup":     viaResolvePeer,
	"SetForum":                viaResolvePeer,
	"GetAdminLog":             viaResolvePeer,
	"ArchiveChat":             viaResolvePeer,
	"MuteChat":                viaResolvePeer,
	"DeleteChat":              viaResolvePeer,
	"SetChatPhoto":            viaResolvePeer,
	"SetChatAbout":            viaResolvePeer,
	"GetChatAdmins":           viaResolvePeer,
	"SetChatPermissions":      viaResolvePeer,
	"DeleteChatPhoto":         viaResolvePeer,
	"SetChatUsername":         viaResolvePeer,
	"GetSelf":                 ownAccount,
	"GetUser":                 viaResolvePeer,
	"GetUserPhotos":           viaResolvePeer,
	"SetProfileName":          ownAccount,
	"SetProfileBio":           ownAccount,
	"SetProfilePhoto":         ownAccount,
	"BlockUser":               viaResolvePeer,
	"DeleteProfilePhoto":      ownAccount,
	"GetForumTopics":          viaResolvePeer,
	"CreateForumTopic":        viaResolvePeer,
	"EditForumTopic":          idChecked,
	"DeleteForumTopic":        idChecked,
	"SearchStickerSets":       stickerCatalog,
	"ListStickerSets":         stickerSetList,
	"SearchCustomEmoji":       stickerCatalog,
	"GetCustomEmoji":          stickerCatalog,
	"GetStickerSet":           stickerCatalog,
	"SendSticker":             viaResolvePeer,
	"SetDraft":                idChecked,
	"ClearDraft":              viaResolvePeer,
	"SendTyping":              viaResolvePeer,
	"SetOnlineStatus":         ownAccount,
	"GetMessageButtons":       scopedByWrapper,
	"PressButton":             scopedByWrapper,
	"GetBotInfo":              viaResolvePeer,
	"SendPoll":                viaResolvePeer,
	"GetPoll":                 scopedByWrapper,
	"VotePoll":                scopedByWrapper,
	"SendChecklist":           idChecked,
	"MarkChecklistTasks":      scopedByWrapper,
	"AddChecklistTasks":       scopedByWrapper,
	"EditChecklist":           scopedByWrapper,
}

// PeerAllowlist embeds Client, so a method added to Client later reaches the
// wrapped client unchecked and nothing fails to compile. Every Client method
// must therefore be declared on PeerAllowlist or be listed in
// allowlistPassThrough. reflect cannot tell a declared method from a
// promoted one, so the declarations are read from the package source.
func TestPeerAllowlist_DecidesEveryClientMethod(t *testing.T) {
	declared := peerAllowlistMethods(t)
	clientType := reflect.TypeFor[Client]()
	inClient := make(map[string]bool, clientType.NumMethod())

	for method := range clientType.Methods() {
		name := method.Name
		inClient[name] = true

		_, passes := allowlistPassThrough[name]

		switch {
		case declared[name] && passes:
			t.Errorf("%s is declared on PeerAllowlist and also listed as passing through", name)
		case !declared[name] && !passes:
			t.Errorf("%s reaches the wrapped client unchecked: declare it on PeerAllowlist or "+
				"list it in allowlistPassThrough with the reason that is safe", name)
		}
	}

	for name := range allowlistPassThrough {
		if !inClient[name] {
			t.Errorf("allowlistPassThrough lists %s, which Client does not have", name)
		}
	}
}

func peerAllowlistMethods(t *testing.T) map[string]bool {
	t.Helper()

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("listing package files: %v", err)
	}

	fset := token.NewFileSet()
	declared := make(map[string]bool)

	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}

		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}

		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && receiverIs(fn, "PeerAllowlist") {
				declared[fn.Name.Name] = true
			}
		}
	}

	if !declared["ResolvePeer"] {
		t.Fatal("found no PeerAllowlist.ResolvePeer: the source scan is reading the wrong files")
	}

	return declared
}

func receiverIs(fn *ast.FuncDecl, typeName string) bool {
	if fn.Recv == nil || len(fn.Recv.List) != 1 {
		return false
	}

	recv := fn.Recv.List[0].Type
	if star, ok := recv.(*ast.StarExpr); ok {
		recv = star.X
	}

	ident, ok := recv.(*ast.Ident)

	return ok && ident.Name == typeName
}
