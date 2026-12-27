package telegram

import (
	"embed"

	"github.com/cockroachdb/errors"
)

//go:embed formatting/*.txt
var formattingTexts embed.FS

// FormattingHelp returns the rules for writing a text in the given parse mode,
// or an overview of the modes for "".
func FormattingHelp(mode string) (string, error) {
	if mode == "" {
		mode = "overview"
	}

	text, err := formattingTexts.ReadFile("formatting/" + mode + ".txt")

	return string(text), errors.Wrap(err, "reading the formatting rules")
}
