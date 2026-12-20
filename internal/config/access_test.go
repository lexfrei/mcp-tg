package config_test

import (
	"os"
	"slices"
	"testing"

	"github.com/cockroachdb/errors"

	"github.com/lexfrei/mcp-tg/internal/config"
)

func setValidCredentials(t *testing.T) {
	t.Helper()

	t.Setenv("TELEGRAM_APP_ID", "12345")
	t.Setenv("TELEGRAM_APP_HASH", "test")
}

// unsetEnv removes name for the rest of the test and restores it afterwards.
// t.Setenv(name, "") is not a substitute: it leaves the variable set, and an
// empty boundary is an error, not an absent one.
func unsetEnv(t *testing.T, name string) {
	t.Helper()

	t.Setenv(name, "")

	err := os.Unsetenv(name)
	if err != nil {
		t.Fatalf("unset %s: %v", name, err)
	}
}

func TestLoad_AccessDefaultsImposeNothing(t *testing.T) {
	setValidCredentials(t)

	for _, name := range []string{"TELEGRAM_ALLOWED_PEERS", "TELEGRAM_READ_ONLY", "TELEGRAM_TOOLS", "TELEGRAM_DISABLED_TOOLS"} {
		unsetEnv(t, name)
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	access := cfg.Access
	if access.ReadOnly || access.AllowedPeers != nil || access.Tools != nil || access.DisabledTools != nil {
		t.Errorf("Access = %+v, want the zero value", access)
	}
}

func TestLoad_AccessListsAreSplitAndTrimmed(t *testing.T) {
	setValidCredentials(t)
	t.Setenv("TELEGRAM_ALLOWED_PEERS", " @durov , -1001234567890,,me_friend ")
	t.Setenv("TELEGRAM_TOOLS", "tg_messages_list,tg_messages_send")
	t.Setenv("TELEGRAM_DISABLED_TOOLS", "tg_messages_delete")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	wantPeers := []string{"@durov", "-1001234567890", "me_friend"}
	if !slices.Equal(cfg.Access.AllowedPeers, wantPeers) {
		t.Errorf("AllowedPeers = %q, want %q", cfg.Access.AllowedPeers, wantPeers)
	}

	if !slices.Equal(cfg.Access.Tools, []string{"tg_messages_list", "tg_messages_send"}) {
		t.Errorf("Tools = %q", cfg.Access.Tools)
	}

	if !slices.Equal(cfg.Access.DisabledTools, []string{"tg_messages_delete"}) {
		t.Errorf("DisabledTools = %q", cfg.Access.DisabledTools)
	}
}

// A list that is set but holds no entries is an operator asking for a
// boundary and getting none; it must fail rather than read as "unset". For
// the peer allowlist that includes an empty value, which is what a blanked
// NAME= line in an env file produces.
func TestLoad_AccessListWithNoEntriesFails(t *testing.T) {
	for _, tc := range []struct{ name, value string }{
		{"TELEGRAM_ALLOWED_PEERS", " , ,"},
		{"TELEGRAM_ALLOWED_PEERS", ""},
		{"TELEGRAM_TOOLS", " , ,"},
		{"TELEGRAM_DISABLED_TOOLS", " , ,"},
	} {
		t.Run(tc.name+"="+tc.value, func(t *testing.T) {
			setValidCredentials(t)
			t.Setenv(tc.name, tc.value)

			_, err := config.Load()
			if !errors.Is(err, config.ErrAccessListEmpty) {
				t.Fatalf("err = %v, want ErrAccessListEmpty", err)
			}
		})
	}
}

// The tool lists keep reading an empty value as unset: an empty TELEGRAM_TOOLS
// registers every tool and an empty TELEGRAM_DISABLED_TOOLS hides none.
func TestLoad_EmptyToolListsMeanNoList(t *testing.T) {
	setValidCredentials(t)
	t.Setenv("TELEGRAM_TOOLS", "")
	t.Setenv("TELEGRAM_DISABLED_TOOLS", "")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.Access.Tools != nil || cfg.Access.DisabledTools != nil {
		t.Errorf("Tools = %q, DisabledTools = %q, want both nil", cfg.Access.Tools, cfg.Access.DisabledTools)
	}
}

func TestLoad_ReadOnly(t *testing.T) {
	setValidCredentials(t)
	t.Setenv("TELEGRAM_READ_ONLY", "true")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !cfg.Access.ReadOnly {
		t.Error("ReadOnly = false, want true")
	}
}

func TestLoad_ReadOnlyInvalidFails(t *testing.T) {
	setValidCredentials(t)
	t.Setenv("TELEGRAM_READ_ONLY", "sometimes")

	_, err := config.Load()
	if !errors.Is(err, config.ErrInvalidReadOnly) {
		t.Fatalf("err = %v, want ErrInvalidReadOnly", err)
	}
}
