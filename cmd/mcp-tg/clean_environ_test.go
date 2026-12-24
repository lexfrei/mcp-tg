package main

import (
	"os"
	"slices"
	"strings"
)

// cleanEnviron is the environment for a subprocess test: the shell's, without
// the configuration variables it may export. They are removed, not blanked,
// because an empty access variable fails configuration loading.
func cleanEnviron() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "TELEGRAM_") || strings.HasPrefix(kv, "MCP_")
	})
}
