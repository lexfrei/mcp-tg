package tools

import "testing"

// A renamed property must not lose its hint silently.
func TestAddDefinitionHints_PanicsOnAMissingProperty(t *testing.T) {
	defer func() {
		const want = "addDefinitionHints: tg_stickers_send has no property stickerFileId"
		if got := recover(); got != want {
			t.Errorf("panic = %v, want %q", got, want)
		}
	}()

	addDefinitionHints[struct{}](NewRegistry(ToolPolicy{}), StickersSendTool())
}

// The sendAs hint is offered to every tool, and most have no such property.
func TestAddDefinitionHints_SendAsIsOptional(t *testing.T) {
	addDefinitionHints[struct{}](NewRegistry(ToolPolicy{}), DialogsListTool())
}
