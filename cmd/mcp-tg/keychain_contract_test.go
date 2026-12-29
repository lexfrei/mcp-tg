package main

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"testing"
)

var goModKeychain = regexp.MustCompile(`(?m)^\tgithub\.com/lexfrei/keychain v(\d+)\.(\d+)\.(\d+)$`)

// keychainSplitsLongSecrets reports whether the go.mod text requires a
// lexfrei/keychain release that stores a long secret as several items. It is
// false too when no plain release of the module is required.
func keychainSplitsLongSecrets(gomod []byte) bool {
	match := goModKeychain.FindSubmatch(gomod)
	if match == nil {
		return false
	}

	required := make([]int, 0, len(match)-1)

	for _, field := range match[1:] {
		number, err := strconv.Atoi(string(field))
		if err != nil {
			return false
		}

		required = append(required, number)
	}

	return slices.Compare(required, []int{1, 3, 0}) >= 0
}

// TestKeychainRequirement_KeepsTheSessionOffTheCommandLine pins the library
// at v1.3.0 or newer. Below it the macOS backend hands a secret longer than
// about 3 KB to security(1) as an argument, where every local user can read
// it, and a session is longer than that. Nothing else would turn red on a
// downgrade: the session would still be stored and read back.
func TestKeychainRequirement_KeepsTheSessionOffTheCommandLine(t *testing.T) {
	gomod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}

	if !keychainSplitsLongSecrets(gomod) {
		t.Error("go.mod does not require github.com/lexfrei/keychain v1.3.0 or newer; " +
			"an older one passes the session to security(1) on the command line")
	}
}

func TestKeychainSplitsLongSecrets_ComparesVersionsAsNumbers(t *testing.T) {
	cases := map[string]bool{
		"v1.2.0":  false,
		"v1.2.99": false,
		"v0.9.0":  false,
		"v1.3.0":  true,
		"v1.3.1":  true,
		"v1.10.0": true,
		"v2.0.0":  true,
		// Not a plain release: the pin has nothing to compare.
		"v1.3.0-rc.1": false,
	}

	for version, want := range cases {
		gomod := []byte("require (\n\tgithub.com/lexfrei/keychain " + version + "\n)\n")
		if got := keychainSplitsLongSecrets(gomod); got != want {
			t.Errorf("%s: splits long secrets = %v, want %v", version, got, want)
		}
	}

	if keychainSplitsLongSecrets([]byte("require (\n\tgithub.com/gotd/td v0.180.0\n)\n")) {
		t.Error("a go.mod without the module must not satisfy the pin")
	}
}
