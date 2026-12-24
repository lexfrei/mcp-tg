package config_test

import (
	"os"
	"strings"
	"testing"
)

// TestMain starts every test from an empty configuration: a variable exported
// in the developer's shell would otherwise decide outcomes.
func TestMain(m *testing.M) {
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, "TELEGRAM_") && !strings.HasPrefix(name, "MCP_") {
			continue
		}

		err := os.Unsetenv(name)
		if err != nil {
			panic(err)
		}
	}

	os.Exit(m.Run())
}
