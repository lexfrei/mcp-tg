package completions

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDocsCompletionNumbers_MatchTheCode(t *testing.T) {
	if listingTTL != time.Minute {
		t.Fatalf("the docs say the listing is reused for a minute, listingTTL is %s", listingTTL)
	}

	raw, err := os.ReadFile("../../docs/guides/resources.md")
	if err != nil {
		t.Fatal(err)
	}

	for _, claim := range []string{
		fmt.Sprintf("up to %d dialogs", maxCompletions),
		fmt.Sprintf("more than %d dialogs match", maxCompletions),
		fmt.Sprintf("the first %d dialogs of the main chat list", listingSize),
		fmt.Sprintf("the first %d of the archive", listingSize),
		fmt.Sprintf("more than %d seconds", listingArchiveTimeout/time.Second),
		"reused for a minute",
	} {
		if !strings.Contains(string(raw), claim) {
			t.Errorf("docs/guides/resources.md no longer says %q", claim)
		}
	}
}
