package tools

import "testing"

// A renamed property must not lose its hint silently.
func TestAddDefinitionHints_PanicsOnAMissingProperty(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("no panic for a hint aimed at a property the tool lacks")
		}
	}()

	addDefinitionHints[struct{}](NewRegistry(ToolPolicy{}), StickersSendTool())
}

// The sendAs hint is offered to every tool, and most have no such property.
func TestAddDefinitionHints_SendAsIsOptional(t *testing.T) {
	addDefinitionHints[struct{}](NewRegistry(ToolPolicy{}), DialogsListTool())
}
