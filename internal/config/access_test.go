package config_test

import (
	"os"
	"slices"
	"testing"

	"github.com/cockroachdb/errors"

	"github.com/lexfrei/mcp-tg/v2/internal/config"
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

// unsetAccess unsets every access variable, so one exported in the shell
// running the tests cannot decide the outcome in place of the one under test.
func unsetAccess(t *testing.T) {
	t.Helper()

	for _, name := range []string{"TELEGRAM_ALLOWED_PEERS", "TELEGRAM_READ_ONLY", "TELEGRAM_TOOLS", "TELEGRAM_DISABLED_TOOLS"} {
		unsetEnv(t, name)
	}
}

func TestLoad_AccessDefaultsImposeNothing(t *testing.T) {
	setValidCredentials(t)
	unsetAccess(t)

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
// boundary and getting none; it must fail rather than read as "unset". That
// includes an empty value, which is what a blanked NAME= line in an env file
// or a template that expands to nothing produces.
func TestLoad_AccessListWithNoEntriesFails(t *testing.T) {
	for _, tc := range []struct{ name, value string }{
		{"TELEGRAM_ALLOWED_PEERS", " , ,"},
		{"TELEGRAM_ALLOWED_PEERS", ""},
		{"TELEGRAM_TOOLS", " , ,"},
		{"TELEGRAM_TOOLS", ""},
		{"TELEGRAM_DISABLED_TOOLS", " , ,"},
		{"TELEGRAM_DISABLED_TOOLS", ""},
	} {
		t.Run(tc.name+"="+tc.value, func(t *testing.T) {
			setValidCredentials(t)
			unsetAccess(t)
			t.Setenv(tc.name, tc.value)

			_, err := config.Load()
			if !errors.Is(err, config.ErrAccessListEmpty) {
				t.Fatalf("err = %v, want ErrAccessListEmpty", err)
			}
		})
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

// An empty TELEGRAM_READ_ONLY is not false: reading it so would drop a
// TELEGRAM_READ_ONLY=true whose value a template failed to fill in.
func TestLoad_ReadOnlyInvalidFails(t *testing.T) {
	for _, value := range []string{"sometimes", ""} {
		t.Run("TELEGRAM_READ_ONLY="+value, func(t *testing.T) {
			setValidCredentials(t)
			unsetAccess(t)
			t.Setenv("TELEGRAM_READ_ONLY", value)

			_, err := config.Load()
			if !errors.Is(err, config.ErrInvalidReadOnly) {
				t.Fatalf("err = %v, want ErrInvalidReadOnly", err)
			}
		})
	}
}
