package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/gotd/td/tg"
	"github.com/lexfrei/mcp-tg/v2/internal/config"
	"github.com/lexfrei/mcp-tg/v2/internal/events"
	"github.com/lexfrei/mcp-tg/v2/internal/middleware"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/text/unicode/norm"
	"gopkg.in/yaml.v3"
)

// The documentation site is built from docs/ and published to
// mcp-tg.lexfrei.dev. The pages below make claims the code can contradict,
// so each one is pinned here. README.md keeps only the claims it makes
// itself.
const (
	docsToolsPage    = "../../docs/tools.md"
	docsSearchPage   = "../../docs/guides/search.md"
	docsMessagesPage = "../../docs/guides/messages.md"
	docsEventsPage   = "../../docs/guides/events.md"
	readmePage       = "../../README.md"
	mkdocsConfig     = "../../mkdocs.yml"

	// Split from any page path on purpose: docsSiteURL needs the domain
	// and a path together to match, so a test can compose a fixture link
	// from this without the repo-wide URL scan picking the fixture up.
	docsSiteBase = "https://mcp-tg.lexfrei.dev/"
)

var (
	docsToolBullet = regexp.MustCompile("^- `(tg_[a-z0-9_]+)`")
	docsToolsTitle = regexp.MustCompile(`^## Tools \((\d+)\)`)
)

// readDocsPage reads a documentation page, failing the test with the path
// so a moved page names itself instead of surfacing as a bare ENOENT.
func readDocsPage(t *testing.T, path string) string {
	t.Helper()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	return string(raw)
}

// docsToolSection parses the tool page's "## Tools" section and returns the
// count claimed in the heading plus every tool name documented as a
// bullet. Bullets outside the section (e.g. the annotation table notes)
// must not count — that is exactly how the documented numbers drifted
// by five without anyone noticing.
func docsToolSection(t *testing.T) (int, []string) {
	t.Helper()

	file, err := os.Open(docsToolsPage)
	if err != nil {
		t.Fatalf("open %s: %v", docsToolsPage, err)
	}
	defer file.Close()

	var (
		claimed int
		names   []string
		inTools bool
	)

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()

		if strings.HasPrefix(line, "## ") {
			match := docsToolsTitle.FindStringSubmatch(line)
			inTools = match != nil

			if match != nil {
				claimed, _ = strconv.Atoi(match[1])
			}

			continue
		}

		if !inTools {
			continue
		}

		if match := docsToolBullet.FindStringSubmatch(line); match != nil {
			names = append(names, match[1])
		}
	}

	if err := scanner.Err(); err != nil {
		t.Fatalf("scan %s: %v", docsToolsPage, err)
	}

	return claimed, names
}

// TestDocsToolList_MatchesRegisteredTools pins the documented tool list
// against the registered server: every registered tool must be
// documented, no documented tool may be stale, and the heading count
// must match reality.
func TestDocsToolList_MatchesRegisteredTools(t *testing.T) {
	registered := listRegisteredTools(t)

	registeredNames := make(map[string]bool, len(registered))
	for _, tool := range registered {
		registeredNames[tool.Name] = true
	}

	claimed, documented := docsToolSection(t)

	if claimed != len(registered) {
		t.Errorf("%s heading claims %d tools, server registers %d", docsToolsPage, claimed, len(registered))
	}

	documentedNames := make(map[string]bool, len(documented))
	for _, name := range documented {
		if documentedNames[name] {
			t.Errorf("%s documents %s twice", docsToolsPage, name)
		}

		documentedNames[name] = true

		if !registeredNames[name] {
			t.Errorf("%s documents %s, but no such tool is registered", docsToolsPage, name)
		}
	}

	for name := range registeredNames {
		if !documentedNames[name] {
			t.Errorf("registered tool %s is missing from the %s tool list", name, docsToolsPage)
		}
	}
}

var docsAnnotationRow = regexp.MustCompile(`(?m)^\| (read-only|idempotent|write|destructive) \| (\d+) \|`)

// TestDocsAnnotationTable_MatchesTheCensus pins the per-bucket counts the
// tool page publishes against the census constants, which
// TestToolCensus_MatchesTheDocumentedCounts in turn pins against the
// registered server. Without this hop the page is free to drift: the
// heading count is checked above, but the four bucket numbers were not
// checked anywhere, which is how they sat one short for a whole release
// while they lived in prose.
func TestDocsAnnotationTable_MatchesTheCensus(t *testing.T) {
	body := readDocsPage(t, docsToolsPage)

	want := map[string]int{
		"read-only":   wantReadOnlyTools,
		"idempotent":  wantIdempotentTools,
		"write":       wantWriteTools,
		"destructive": wantDestructiveTools,
	}

	documented := make(map[string]int, len(want))

	for _, row := range docsAnnotationRow.FindAllStringSubmatch(body, -1) {
		count, err := strconv.Atoi(row[2])
		if err != nil {
			t.Fatalf("%s annotation row %q carries no count: %v", docsToolsPage, row[1], err)
		}

		documented[row[1]] = count
	}

	for bucket, count := range want {
		got, ok := documented[bucket]
		if !ok {
			t.Errorf("%s no longer documents the %s bucket count", docsToolsPage, bucket)

			continue
		}

		if got != count {
			t.Errorf("%s claims %d %s tools, the census says %d", docsToolsPage, got, bucket, count)
		}
	}
}

// censusClaim is one way a page can restate a number the server owns:
// the prose form ("78 tools", "the full 78-tool reference", "4
// resources") and the protocol-table form ("| Resources | 4 (...)"),
// which states the count without ever naming the noun beside it.
//
// prose marks the forms every census page is required to carry. The
// table rows are not: only the protocol-support table on the index has
// them, so demanding them everywhere would fail the README for a table
// it was never meant to have.
type censusClaim struct {
	subject string
	pattern *regexp.Regexp
	want    int
	prose   bool
}

func docsCensusClaims() []censusClaim {
	return []censusClaim{
		{"tools", regexp.MustCompile(`(\d+)[ -]tools?\b`), wantToolsTotal, true},
		{"tools table row", regexp.MustCompile(`(?m)^\| Tools \| (\d+)`), wantToolsTotal, false},
		{"resources", regexp.MustCompile(`(\d+) resources?\b`), wantResources, true},
		{"resources table row", regexp.MustCompile(`(?m)^\| Resources \| (\d+)`), wantResources, false},
		{"prompts", regexp.MustCompile(`(\d+) prompts?\b`), wantPrompts, true},
		{"prompts table row", regexp.MustCompile(`(?m)^\| Prompts \| (\d+)`), wantPrompts, false},
	}
}

// The surfaces that advertise the totals rather than documenting a
// subset. mkdocs.yml earns its place: site_description becomes the
// <meta name="description"> of every page Material renders, so a stale
// number there is what a search engine quotes for the whole site.
//
// A guide page is deliberately absent — it is free to write "the 6 tools
// that take sendAs", a different number by construction.
var docsCensusPages = []string{readmePage, "../../docs/index.md", "../../mkdocs.yml"}

// TestDocsCensusCounts_MatchTheServer pins every restatement of the tool,
// resource and prompt totals. Only the tool page's own "## Tools (N)"
// heading was ever read by a test; the same numbers also sit in two
// landing blurbs, a docs link, the protocol-support table and the site
// description, so adding a tool would update one and leave five wrong.
func TestDocsCensusCounts_MatchTheServer(t *testing.T) {
	for _, page := range docsCensusPages {
		body := readDocsPage(t, page)

		for _, claim := range docsCensusClaims() {
			for _, match := range claim.pattern.FindAllStringSubmatch(body, -1) {
				claimed, err := strconv.Atoi(match[1])
				if err != nil {
					t.Fatalf("%s: unparseable %s count %q: %v", page, claim.subject, match[0], err)
				}

				if claimed != claim.want {
					t.Errorf("%s claims %q (%s), but the server registers %d", page, match[0], claim.subject, claim.want)
				}
			}
		}
	}
}

// TestDocsCensusCounts_AreActuallyStated guards the test above from
// passing vacuously: a page that drops a number entirely, or rewords it
// past the pattern, would otherwise match nothing and stay green — the
// exact failure mode the pin exists to prevent. Every prose claim is
// checked, not just the tool total: rewording "4 resources" alone would
// silently retire that count's pin on that page.
func TestDocsCensusCounts_AreActuallyStated(t *testing.T) {
	for _, page := range docsCensusPages {
		body := readDocsPage(t, page)

		for _, claim := range docsCensusClaims() {
			if !claim.prose {
				continue
			}

			if !claim.pattern.MatchString(body) {
				t.Errorf("%s no longer states its %s total, so nothing pins it there", page, claim.subject)
			}
		}
	}
}

var mkdocsAnchorValidation = regexp.MustCompile(`(?m)^\s+anchors: warn$`)

// TestMkdocsValidation_FailsOnDeadAnchors pins the validation block that
// gives `mkdocs build --strict` its teeth. --strict fails the build on
// warnings, but MkDocs reports a dead anchor, an unrecognized link and a
// page missing from the nav at INFO by default — so without this block a
// link to a renamed heading builds green and ships a 404. Verified
// against mkdocs-material 9.7.6: the anchor probe exits 0 without it and
// 1 with it.
func TestMkdocsValidation_FailsOnDeadAnchors(t *testing.T) {
	config := readDocsPage(t, mkdocsConfig)

	if !mkdocsAnchorValidation.MatchString(config) {
		t.Errorf("%s no longer sets validation.anchors: warn — --strict stops catching dead anchors", mkdocsConfig)
	}

	for _, needle := range []string{"unrecognized_links: warn", "omitted_files: warn", "not_found: warn"} {
		if !strings.Contains(config, needle) {
			t.Errorf("%s no longer sets validation %s", mkdocsConfig, needle)
		}
	}
}

var docsToolSubsection = regexp.MustCompile(`^### .*\((\d+)\)`)

// toolSubsection is one "### Messages (16)" group: the subtotal the
// heading claims, and the bullets actually listed under it.
type toolSubsection struct {
	name    string
	claimed int
	bullets int
}

// docsToolSubsections walks the Tools section and pairs every category
// heading with the bullets beneath it.
func docsToolSubsections(t *testing.T) []toolSubsection {
	t.Helper()

	var (
		sections []toolSubsection
		inTools  bool
	)

	for line := range strings.SplitSeq(readDocsPage(t, docsToolsPage), "\n") {
		if strings.HasPrefix(line, "## ") {
			inTools = docsToolsTitle.MatchString(line)

			continue
		}

		if !inTools {
			continue
		}

		if match := docsToolSubsection.FindStringSubmatch(line); match != nil {
			claimed, err := strconv.Atoi(match[1])
			if err != nil {
				t.Fatalf("%s: unparseable subtotal in %q: %v", docsToolsPage, line, err)
			}

			sections = append(sections, toolSubsection{name: line, claimed: claimed})

			continue
		}

		if docsToolBullet.MatchString(line) && len(sections) > 0 {
			sections[len(sections)-1].bullets++
		}
	}

	return sections
}

// TestDocsToolSubsections_MatchTheirBullets pins the per-category
// subtotals. The "## Tools (N)" heading directly above them is pinned
// against the server, which made the gap worse rather than better: a
// contributor adding a tool gets a red build until the total and the
// bullet agree, learns the page is guarded, and has no reason to suspect
// the number in the heading beside it is not.
func TestDocsToolSubsections_MatchTheirBullets(t *testing.T) {
	sections := docsToolSubsections(t)
	if len(sections) == 0 {
		t.Fatalf("%s no longer groups tools under '### Name (N)' headings", docsToolsPage)
	}

	sum := 0

	for _, section := range sections {
		sum += section.claimed

		if section.claimed != section.bullets {
			t.Errorf("%s: %q claims %d tools, lists %d", docsToolsPage, section.name, section.claimed, section.bullets)
		}
	}

	if sum != wantToolsTotal {
		t.Errorf("%s subtotals sum to %d, the server registers %d tools", docsToolsPage, sum, wantToolsTotal)
	}
}

var (
	goModDirective   = regexp.MustCompile(`(?m)^go (\d+\.\d+(?:\.\d+)?)$`)
	docsGoRequires   = regexp.MustCompile(`Go (\d+\.\d+(?:\.\d+)?)\+`)
	docsBuildingPage = "../../docs/building.md"
)

// TestDocsGoVersion_MatchesGoMod pins the documented minimum Go version
// against go.mod. Since Go 1.21 the `go` directive is a hard minimum, not
// a hint — a reader on the version the docs named would be told to
// upgrade by the toolchain, or silently have a second one downloaded.
// The page claimed 1.26.1 while go.mod required 1.26.5.
func TestDocsGoVersion_MatchesGoMod(t *testing.T) {
	gomod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}

	required := goModDirective.FindSubmatch(gomod)
	if required == nil {
		t.Fatal("go.mod carries no `go` directive")
	}

	documented := docsGoRequires.FindStringSubmatch(readDocsPage(t, docsBuildingPage))
	if documented == nil {
		t.Fatalf("%s no longer states a minimum Go version", docsBuildingPage)
	}

	if want := string(required[1]); documented[1] != want {
		t.Errorf("%s requires Go %s+, go.mod requires %s", docsBuildingPage, documented[1], want)
	}
}

var docsConfigPage = "../../docs/getting-started/configuration.md"

var (
	goEnvRead  = regexp.MustCompile(`os\.(?:Getenv|LookupEnv)\("([A-Z][A-Z0-9_]*)"\)`)
	docsEnvRow = regexp.MustCompile("(?m)^\\| `([A-Z][A-Z0-9_]*)` \\|")
)

var (
	docsFloodAttempts = regexp.MustCompile(`up to (\d+) attempts in total`)
	docsFloodCap      = regexp.MustCompile(`A delay longer than (\d+) seconds is not slept`)
	docsDeadline      = regexp.MustCompile(`no answer within (\d+) seconds`)
	licenseYear       = regexp.MustCompile(`Copyright \(c\) (\d{4})`)
	mkdocsCopyright   = regexp.MustCompile(`(?m)^copyright:.*?(\d{4}(?:-\d{4})?) `)
)

// TestDocsFloodRetries_MatchTheMiddleware pins the retry claim against the
// constant that governs it. maxFloodRetries bounds ATTEMPTS, not retries — the
// loop returns at attempt == maxFloodRetries-1 without sleeping — so "retry up
// to 3 times" overstated it by one, and the middleware's own test asserting
// maxFloodRetries-1 WARN lines is the proof. A number the code owns, published
// and checked by nothing.
func TestDocsFloodRetries_MatchTheMiddleware(t *testing.T) {
	claim := docsFloodAttempts.FindStringSubmatch(readDocsPage(t, docsIndexPage))
	if claim == nil {
		t.Fatalf("%s no longer states the FLOOD_WAIT attempt count", docsIndexPage)
	}

	documented, err := strconv.Atoi(claim[1])
	if err != nil {
		t.Fatalf("%s: unparseable attempt count %q: %v", docsIndexPage, claim[0], err)
	}

	if documented != maxFloodRetries {
		t.Errorf("%s claims %d FLOOD_WAIT attempts, the middleware makes %d",
			docsIndexPage, documented, maxFloodRetries)
	}
}

// TestDocsRequestDeadline_MatchesTheCode pins the response deadline the docs
// promise against requestTimeout, and checks the page still tells the reader
// to look before repeating the call.
func TestDocsRequestDeadline_MatchesTheCode(t *testing.T) {
	page := readDocsPage(t, docsIndexPage)

	claim := docsDeadline.FindStringSubmatch(page)
	if claim == nil {
		t.Fatalf("%s no longer states the response deadline", docsIndexPage)
	}

	documented, err := strconv.Atoi(claim[1])
	if err != nil {
		t.Fatalf("%s: unparseable deadline %q: %v", docsIndexPage, claim[0], err)
	}

	if want := int(requestTimeout / time.Second); documented != want {
		t.Errorf("%s claims a %ds deadline, requestTimeout is %ds", docsIndexPage, documented, want)
	}

	if !strings.Contains(page, "check whether it took effect before repeating it") {
		t.Errorf("%s must say a missed deadline asks for a check before a repeat", docsIndexPage)
	}
}

var loginWaitDecl = regexp.MustCompile(`(?m)^const loginWait = (\d+) \* time\.Second$`)

// TestDocsUnreachableTelegram_MatchesTheCode pins how long the docs say a call
// waits for the first connection, and the error it then ends in.
func TestDocsUnreachableTelegram_MatchesTheCode(t *testing.T) {
	const docsPage = "../../docs/getting-started/authentication.md"

	source, err := os.ReadFile("../../internal/telegram/login.go")
	if err != nil {
		t.Fatalf("read login.go: %v", err)
	}

	wait := loginWaitDecl.FindSubmatch(source)
	if wait == nil {
		t.Fatal("login.go no longer declares loginWait in seconds")
	}

	message, _, _ := strings.Cut(telegram.ErrNotConnected.Error(), ",")
	claim := "waits up to " + string(wait[1]) + " seconds for the first connection and then fails with `" + message + "`"

	if !strings.Contains(readDocsPage(t, docsPage), claim) {
		t.Errorf("%s does not state %q, derived from loginWait and ErrNotConnected", docsPage, claim)
	}
}

// TestDocsFloodCap_MatchesTheMiddleware pins the longest in-call FLOOD_WAIT
// sleep the docs promise against maxFloodSleep.
func TestDocsFloodCap_MatchesTheMiddleware(t *testing.T) {
	claim := docsFloodCap.FindStringSubmatch(readDocsPage(t, docsIndexPage))
	if claim == nil {
		t.Fatalf("%s no longer states the FLOOD_WAIT sleep cap", docsIndexPage)
	}

	documented, err := strconv.Atoi(claim[1])
	if err != nil {
		t.Fatalf("%s: unparseable cap %q: %v", docsIndexPage, claim[0], err)
	}

	if want := int(maxFloodSleep / time.Second); documented != want {
		t.Errorf("%s claims a %ds FLOOD_WAIT cap, maxFloodSleep is %ds", docsIndexPage, documented, want)
	}
}

var mkdocsSiteURL = regexp.MustCompile(`(?m)^site_url:\s*https://([^/\s]+)`)

// TestDocsCNAME_MatchesTheSiteURL pins the two places the domain is written.
// docs/CNAME is inert for a workflow-published site — it ships for parity and
// so the domain is in git if publishing ever moves back to a branch — but an
// inert file that disagrees with site_url is worse than none: whoever reads it
// reads the wrong domain, and the test suite would not care.
func TestDocsCNAME_MatchesTheSiteURL(t *testing.T) {
	cname := strings.TrimSpace(readDocsPage(t, "../../docs/CNAME"))

	site := mkdocsSiteURL.FindStringSubmatch(readDocsPage(t, mkdocsConfig))
	if site == nil {
		t.Fatalf("%s carries no site_url", mkdocsConfig)
	}

	if cname != site[1] {
		t.Errorf("docs/CNAME says %q, %s publishes to %q", cname, mkdocsConfig, site[1])
	}

	// The contract tests resolve published links against this host too.
	if !strings.Contains(docsSiteBase, site[1]) {
		t.Errorf("docsSiteBase is %q, but the site publishes to %q — the URL pin would check the wrong host",
			docsSiteBase, site[1])
	}
}

// TestMkdocsCopyright_MatchesTheLicense pins the footer every published page
// carries against the licence it restates. It read 2025-2026 in a project whose
// first commit is 2026 — a claim contradicted by a file two directories up.
func TestMkdocsCopyright_MatchesTheLicense(t *testing.T) {
	license := licenseYear.FindStringSubmatch(readDocsPage(t, "../../LICENSE"))
	if license == nil {
		t.Fatal("LICENSE carries no copyright year")
	}

	site := mkdocsCopyright.FindStringSubmatch(readDocsPage(t, mkdocsConfig))
	if site == nil {
		t.Fatalf("%s carries no copyright year", mkdocsConfig)
	}

	// A range is fine as long as it ends where the licence stands.
	if !strings.HasSuffix(site[1], license[1]) {
		t.Errorf("%s says %q, LICENSE says %s", mkdocsConfig, site[1], license[1])
	}
}

// TestDocsEnvVars_MatchTheCode pins the environment table's completeness
// against the code that reads the variables — in both directions, because
// each direction fails differently: a new variable that never reaches the
// table is undiscoverable, and a removed one that stays in the table sends
// somebody configuring a setting that does nothing.
//
// This was the last enumeration on the site with no pin. The tool list, the
// census, the filter/type/scope values and the resource URIs were all checked
// against their source while this one — twelve rows, exhaustive, and exactly
// the kind of claim the code can contradict — rested on being correct today.
// `tg_chats_admins` is what unpinned-but-currently-correct turns into.
func TestDocsEnvVars_MatchTheCode(t *testing.T) {
	read := make(map[string]bool)

	err := filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() {
			if skippedWalkDirs[entry.Name()] {
				return filepath.SkipDir
			}

			return nil
		}

		// Non-test source only: a test may set any variable it likes.
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		source, err := os.ReadFile(path)
		if err != nil {
			return errors.Wrapf(err, "read %s", path)
		}

		for _, match := range goEnvRead.FindAllStringSubmatch(string(source), -1) {
			read[match[1]] = true
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walk source: %v", err)
	}

	documented := make(map[string]bool)
	for _, row := range docsEnvRow.FindAllStringSubmatch(readDocsPage(t, docsConfigPage), -1) {
		documented[row[1]] = true
	}

	if len(read) == 0 || len(documented) == 0 {
		t.Fatalf("found %d env reads and %d documented rows — this test has stopped checking anything",
			len(read), len(documented))
	}

	for name := range read {
		if !documented[name] {
			t.Errorf("the server reads %s, but %s does not document it", name, docsConfigPage)
		}
	}

	for name := range documented {
		if !read[name] {
			t.Errorf("%s documents %s, which no code reads — removed?", docsConfigPage, name)
		}
	}
}

// TestDocsDownloadDir_DoesNotClaimAnAbsoluteDefault pins the one env var
// whose default cannot be written as a literal path. The code builds it
// from os.TempDir(), which returns $TMPDIR whenever it is set — on EVERY
// Unix, not just macOS — and falls back to /tmp only when it is not.
// macOS launchd sets it; a plain container does not (this project's own
// image is FROM scratch with two ENVs, neither of them TMPDIR), and
// neither do Linux CI runners. Windows has neither path. The page
// claimed /tmp/mcp-tg/downloads flatly, which is wrong wherever TMPDIR
// is set — but note this test pins the SHAPE of the claim, not its
// truth: it rejects an absolute path and cannot tell whether the prose
// replacing it is true of the world. That part is on the reader.
func TestDocsDownloadDir_DoesNotClaimAnAbsoluteDefault(t *testing.T) {
	row := regexp.MustCompile(`(?m)^\|\s*` + "`TELEGRAM_DOWNLOAD_DIR`" + `\s*\|.*$`).
		FindString(readDocsPage(t, docsConfigPage))
	if row == "" {
		t.Fatalf("%s no longer documents TELEGRAM_DOWNLOAD_DIR", docsConfigPage)
	}

	// Any absolute path, not just the literal that was wrong: /var/tmp/...
	// would be equally unsupportable, and banning one spelling pins the
	// typo rather than the claim.
	for _, value := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(row, -1) {
		if strings.HasPrefix(value[1], "/") && strings.Contains(value[1], "mcp-tg") {
			t.Errorf("%s states the absolute default %s for TELEGRAM_DOWNLOAD_DIR; the code uses "+
				"os.TempDir(), which honours $TMPDIR on every Unix", docsConfigPage, value[0])
		}
	}
}

var (
	docsAccountWideTools = regexp.MustCompile(`The tools that can only act on the whole account, ` +
		`or reach a chat without naming it as a peer, are not offered at all: (.*?)\. A folder edit`)
	docsToolToken = regexp.MustCompile("`([a-z0-9_*]+)`")
)

// The hidden-tool list is an enumeration like the registered tool census:
// adding an account-wide method without updating the page must fail here.
func TestDocsAccountWideTools_MatchRegistration(t *testing.T) {
	all := listToolsUnder(t, &config.Access{})
	restricted := listToolsUnder(t, &config.Access{AllowedPeers: []string{"@friend"}})
	visible := make(map[string]bool, len(restricted))
	for _, tool := range restricted {
		visible[tool.Name] = true
	}

	hidden := make(map[string]bool)
	for _, tool := range all {
		if !visible[tool.Name] {
			hidden[tool.Name] = true
		}
	}

	match := docsAccountWideTools.FindStringSubmatch(readDocsPage(t, docsConfigPage))
	if match == nil {
		t.Fatalf("%s no longer has the account-wide tool sentence", docsConfigPage)
	}

	documented := make(map[string]bool)
	for _, token := range docsToolToken.FindAllStringSubmatch(match[1], -1) {
		name := token[1]
		if !strings.HasSuffix(name, "_*") {
			documented[name] = true

			continue
		}

		prefix := strings.TrimSuffix(name, "*")
		matched := false
		for _, tool := range all {
			if strings.HasPrefix(tool.Name, prefix) {
				documented[tool.Name] = true
				matched = true
			}
		}
		if !matched {
			t.Errorf("%s uses %s, which matches no registered tool", docsConfigPage, name)
		}
	}

	for name := range hidden {
		if !documented[name] {
			t.Errorf("%s does not list %s among the tools hidden by TELEGRAM_ALLOWED_PEERS", docsConfigPage, name)
		}
	}
	for name := range documented {
		if !hidden[name] {
			t.Errorf("%s calls %s account-wide, but the server still offers it with TELEGRAM_ALLOWED_PEERS", docsConfigPage, name)
		}
	}
}

var (
	allowlistDialogPageDecl = regexp.MustCompile(`(?m)^const allowlistDialogsPage = (\d+)$`)
	allowlistDialogCapDecl  = regexp.MustCompile(`(?m)^const allowlistDialogsMaxPages = (\d+)$`)
	allowlistRetryFirstDecl = regexp.MustCompile(`(?m)^const allowlistRetryFirst = (\d+) \* time\.Second$`)
	allowlistRetryMaxDecl   = regexp.MustCompile(`(?m)^const allowlistRetryMax = (\d+) \* time\.Minute$`)
	listingArchiveDecl      = regexp.MustCompile(`(?m)^\s*listingArchiveTimeout = (\d+) \* time\.Second$`)
)

// The dialog walk's published cap and the failed-entry retry wait come from
// declarations in another package, so a missing or renamed declaration
// fails loudly.
func TestDocsAccessControlNumbers_MatchTheCode(t *testing.T) {
	peerSource := readDocsPage(t, "../../internal/telegram/peer_allowlist.go")
	page := readDocsPage(t, docsConfigPage)

	number := func(source string, decl *regexp.Regexp, name string) int {
		t.Helper()
		match := decl.FindStringSubmatch(source)
		if match == nil {
			t.Fatalf("%s is no longer declared by its documentation pin", name)
		}
		value, err := strconv.Atoi(match[1])
		if err != nil {
			t.Fatalf("%s has a non-numeric declaration: %v", name, err)
		}

		return value
	}

	pageSize := number(peerSource, allowlistDialogPageDecl, "allowlistDialogsPage")
	maxPages := number(peerSource, allowlistDialogCapDecl, "allowlistDialogsMaxPages")
	total, pages := strconv.Itoa(pageSize*maxPages), strconv.Itoa(maxPages)
	for _, claim := range []string{
		"stops at " + total + " dialogs",
		"to " + total + " dialogs, up to " + pages + " requests per call",
		"At the " + total + "-dialog cap",
	} {
		if !strings.Contains(page, claim) {
			t.Errorf("%s does not state %q, derived from allowlistDialogsPage and allowlistDialogsMaxPages", docsConfigPage, claim)
		}
	}

	retryFirst := strconv.Itoa(number(peerSource, allowlistRetryFirstDecl, "allowlistRetryFirst"))
	retryMax := strconv.Itoa(number(peerSource, allowlistRetryMaxDecl, "allowlistRetryMax"))
	for _, claim := range []string{
		"no sooner than " + retryFirst + " seconds after the failure",
		"doubles with each further refusal up to " + retryMax + " minutes",
		"retried " + retryFirst + " seconds later every time",
	} {
		if !strings.Contains(page, claim) {
			t.Errorf("%s does not state %q, derived from allowlistRetryFirst and allowlistRetryMax", docsConfigPage, claim)
		}
	}

	listing := readDocsPage(t, "../../internal/completions/listing.go")
	claim := "cut off after " + strconv.Itoa(number(listing, listingArchiveDecl, "listingArchiveTimeout")) + " seconds"
	if !strings.Contains(page, claim) {
		t.Errorf("%s does not state %q, derived from listingArchiveTimeout", docsConfigPage, claim)
	}
}

// The peers page tells a caller how often the contacts and the dialogs are
// read, how long a failed dialog scan holds the next one off, and how long a
// list has to be for the scan to stop short.
func TestDocsDialogScanNumbers_MatchTheCode(t *testing.T) {
	const pagePath = "../../docs/guides/peers.md"

	source := readDocsPage(t, "../../internal/telegram/wrapper.go")
	page := readDocsPage(t, pagePath)

	number := func(decl string) int {
		t.Helper()

		match := regexp.MustCompile(`(?m)^\s*` + decl).FindStringSubmatch(source)
		if match == nil {
			t.Fatalf("wrapper.go no longer declares %q", decl)
		}

		value, err := strconv.Atoi(match[1])
		if err != nil {
			t.Fatalf("%q: %v", decl, err)
		}

		return value
	}

	if throttle := number(`warmDialogsThrottle = (\d+) \* time\.Second$`); throttle != 60 {
		t.Errorf("%s says a minute, warmDialogsThrottle is %ds", pagePath, throttle)
	}

	lookup := readDocsPage(t, "../../internal/telegram/user_lookup.go")
	if !strings.Contains(lookup, "contactsInterval = time.Minute\n") || !strings.Contains(page, "contact list, at most once a minute") {
		t.Errorf("%s and contactsInterval disagree on how often the contacts are read", pagePath)
	}

	if !regexp.MustCompile(`(?m)^\s*warmScanInterval\s+= time\.Hour$`).MatchString(source) ||
		!strings.Contains(page, "is not repeated for an hour") {
		t.Errorf("%s and warmScanInterval disagree on how long a scan stands", pagePath)
	}

	scanCap := number(`warmDialogsPageLimit = (\d+)$`) * number(`warmDialogsMaxPages = (\d+)$`)
	for _, claim := range []string{
		"the next one waits " + strconv.Itoa(number(`warmRetryFirst = (\d+) \* time\.Second$`)) + " seconds, " +
			"and longer after each further failure, up to a minute",
		"more than " + strconv.Itoa(scanCap) + " chats",
	} {
		if !strings.Contains(page, claim) {
			t.Errorf("%s does not state %q", pagePath, claim)
		}
	}
}

const (
	docsValidateWorkflow = "../../.github/workflows/docs-validate.yaml"
	docsDeployWorkflow   = "../../.github/workflows/docs.yaml"
)

// requiredDocsSteps are the gates the documentation PR check must run.
// Both see what no Go test can: the site build covers relative links and
// anchors inside docs/ (TestDocsSiteURLs_ResolveToPages reads absolute URLs
// only), and the Markdown lint covers what its config has always described.
var requiredDocsSteps = []string{"mkdocs build --strict", "markdownlint-cli2-action"}

// workflowTrigger parses a workflow and returns its `on.pull_request` mapping.
// GitHub requires a mapping (or null) there; anything else is an invalid
// workflow file, which never runs and therefore gates nothing.
func workflowTrigger(t *testing.T, path string) (map[string]any, bool) {
	t.Helper()

	var parsed struct {
		// `on` is YAML 1.1's boolean true, which is why it needs the explicit tag.
		On map[string]any `yaml:"on"`
	}

	if err := yaml.Unmarshal([]byte(readDocsPage(t, path)), &parsed); err != nil {
		t.Errorf("%s is not valid YAML, so GitHub would reject it and the gate would never run: %v", path, err)

		return nil, false
	}

	trigger, present := parsed.On["pull_request"]
	if !present {
		t.Errorf("%s does not trigger on pull_request, so it gates no PR", path)

		return nil, false
	}

	switch value := trigger.(type) {
	case nil:
		return map[string]any{}, true
	case map[string]any:
		return value, true
	default:
		t.Errorf("%s has on.pull_request as %T, but GitHub requires a mapping — "+
			"the file is invalid and the workflow never runs", path, trigger)

		return nil, false
	}
}

// TestDocsGates_RunOnPullRequests pins both gates into the documentation
// validation workflow, and pins the paths that must trigger it: a filter
// that misses a file the build reads means the gate does not run for the
// change that breaks it.
//
// Note the limit of what a file can pin: whether this check is REQUIRED to
// merge is a branch-protection setting, not a file in the repository.
func TestDocsGates_RunOnPullRequests(t *testing.T) {
	body := readDocsPage(t, docsValidateWorkflow)

	for _, step := range requiredDocsSteps {
		if !strings.Contains(body, step) {
			t.Errorf("%s no longer runs %q — a broken docs build would reach master unseen",
				docsValidateWorkflow, step)
		}
	}

	// Parsed, not grepped. A substring check for "paths:" passed while the
	// workflow was structurally invalid — `on.pull_request` had been left as a
	// list of orphaned path strings, which GitHub rejects outright, so the gate
	// would never have run at all and every text-level guard still went green.
	pullRequest, ok := workflowTrigger(t, docsValidateWorkflow)
	if !ok {
		return
	}

	// No paths filter, load-bearing rather than stylistic: GitHub leaves a
	// workflow skipped by a filter in a Pending check, and a merge blocked on a
	// required check that never reports is blocked forever — so a filtered
	// workflow cannot be required at all.
	if _, filtered := pullRequest["paths"]; filtered {
		t.Errorf("%s filters its trigger by paths, so its check can never be required — "+
			"a broken docs build would merge green", docsValidateWorkflow)
	}
}

var mkdocsQuietFlag = regexp.MustCompile(`mkdocs build[^\n]*\s(--quiet|-q)\b`)

// TestMkdocsBuild_IsNotQuiet pins the site build against --quiet, which
// silently disables --strict: --strict fails on the WARNING COUNT, and
// --quiet suppresses the warnings before they are counted. Verified on
// 9.7.6 and 9.8.3, same dead anchor either way:
//
//	mkdocs build --strict           -> exit 1
//	mkdocs build --strict --quiet   -> exit 0
//
// The temptation is concrete rather than theoretical: mkdocs-material
// prints a large banner on every build (an end-of-life notice in 9.8.3),
// which is exactly the noise somebody reaches for --quiet to silence — and
// the gate would go on reporting success while checking nothing. --quiet
// does not even remove that banner, only the warnings.
//
// TestDocsGates_RunOnPullRequests cannot see this: `mkdocs build --strict
// --quiet` still contains the string it looks for.
func TestMkdocsBuild_IsNotQuiet(t *testing.T) {
	for _, workflow := range []string{docsValidateWorkflow, docsDeployWorkflow} {
		if match := mkdocsQuietFlag.FindString(readDocsPage(t, workflow)); match != "" {
			t.Errorf("%s runs %q — --quiet suppresses the warnings --strict counts, "+
				"so the build reports success while catching nothing", workflow, match)
		}
	}
}

const claudeMD = "../../CLAUDE.md"

var (
	claudeWorkflowRef = regexp.MustCompile(`\.github/workflows/([A-Za-z0-9._-]+\.ya?ml)`)
	docsPageRef       = regexp.MustCompile(`docs/[A-Za-z0-9._/-]+\.md`)
	claudeTestRef     = regexp.MustCompile(`\x60(Test[A-Za-z0-9_]+)\x60`)
	goTestFunc        = regexp.MustCompile(`(?m)^func (Test[A-Za-z0-9_]+)\(`)
)

// TestClaudeMD_ReferencesResolve pins the contributor guide against the tree
// it describes. It is the one document here that makes checkable claims and
// was checked by nothing — so when the docs workflows were reshaped, its
// paragraph went on describing a `pages.yml` that no longer existed and four
// test names that had been renamed, in a file whose whole subject is that
// documentation must not be allowed to say things the code contradicts.
//
// Three claim kinds a test can settle offline: workflow files it names must
// exist, test identifiers it names must be defined, and docs pages it names
// must be there — a page that moved took six references with it and the
// guard, reading only the first two kinds, waved them through.
func TestClaudeMD_ReferencesResolve(t *testing.T) {
	body := readDocsPage(t, claudeMD)

	defined := make(map[string]bool)

	err := filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() {
			if skippedWalkDirs[entry.Name()] {
				return filepath.SkipDir
			}

			return nil
		}

		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}

		source, err := os.ReadFile(path)
		if err != nil {
			return errors.Wrapf(err, "read %s", path)
		}

		for _, fn := range goTestFunc.FindAllStringSubmatch(string(source), -1) {
			defined[fn[1]] = true
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walk tests: %v", err)
	}

	for _, ref := range claudeWorkflowRef.FindAllStringSubmatch(body, -1) {
		if _, err := os.Stat("../../.github/workflows/" + ref[1]); err != nil {
			t.Errorf("%s names .github/workflows/%s, which does not exist", claudeMD, ref[1])
		}
	}

	named := 0

	for _, ref := range claudeTestRef.FindAllStringSubmatch(body, -1) {
		named++

		if !defined[ref[1]] {
			t.Errorf("%s names %s, which is not a test in this tree — renamed or removed?", claudeMD, ref[1])
		}
	}

	if named == 0 {
		t.Errorf("%s no longer names any test — this check has stopped checking anything", claudeMD)
	}

	checkDocsPageRefs(t, claudeMD, body)
}

var (
	goModDirectRequire = regexp.MustCompile(`(?m)^\t([^\s]+) v[^\s]+$`)
	// The names a bullet lists BEFORE its em dash — the reason text after it
	// mentions plenty of things that are not modules.
	claudeDependency = regexp.MustCompile(`(?m)^- (.+?) —`)
	backtickedName   = regexp.MustCompile("`([^`]+)`")
)

// TestClaudeMD_DocumentsEveryDirectDependency pins the dependency list against
// go.mod's direct requires. The list gives each dependency a reason, which is
// the only place a reader learns why a module is here at all — and it drifted
// in the very commit that added one, because nothing read it. A test-only
// dependency still counts: Go has no such category, so it is direct like any
// other and must earn its line.
func TestClaudeMD_DocumentsEveryDirectDependency(t *testing.T) {
	gomod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}

	body := readDocsPage(t, claudeMD)

	section := body[strings.Index(body, "## Dependencies"):]

	documented := make(map[string]bool)

	for _, bullet := range claudeDependency.FindAllStringSubmatch(section, -1) {
		// One bullet may cover two modules ("zap + logzap").
		for _, name := range backtickedName.FindAllStringSubmatch(bullet[1], -1) {
			documented[name[1]] = true
		}
	}

	direct, indirect := directRequires(string(gomod))

	for _, module := range direct {
		if !documented[module] {
			t.Errorf("%s does not document the direct dependency %s — every one carries its reason there",
				claudeMD, module)
		}
	}

	// The reverse: a bullet for a module that is no longer required, or that is
	// only indirect, describes a dependency this code does not have.
	for module := range documented {
		if indirect[module] {
			t.Errorf("%s documents %s as a dependency, but go.mod has it as indirect", claudeMD, module)
		}
	}
}

// directRequires returns go.mod's non-indirect module paths, plus the set of
// indirect ones.
func directRequires(gomod string) ([]string, map[string]bool) {
	var direct []string

	indirect := make(map[string]bool)

	for line := range strings.SplitSeq(gomod, "\n") {
		match := goModDirectRequire.FindStringSubmatch(line)
		if match == nil {
			if strings.Contains(line, "// indirect") {
				if fields := strings.Fields(line); len(fields) > 0 {
					indirect[fields[0]] = true
				}
			}

			continue
		}

		direct = append(direct, match[1])
	}

	return direct, indirect
}

// TestSourceComments_ReferenceRealDocsPages pins the docs paths named in Go
// comments and test messages. Two of them pointed at a page that had moved,
// one inside a failure message — misdirecting a reader at exactly the moment
// they are debugging.
func TestSourceComments_ReferenceRealDocsPages(t *testing.T) {
	err := filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() {
			if skippedWalkDirs[entry.Name()] {
				return filepath.SkipDir
			}

			return nil
		}

		if !strings.HasSuffix(path, ".go") {
			return nil
		}

		source, err := os.ReadFile(path)
		if err != nil {
			return errors.Wrapf(err, "read %s", path)
		}

		checkDocsPageRefs(t, path, string(source))

		return nil
	})
	if err != nil {
		t.Fatalf("walk source: %v", err)
	}
}

// checkDocsPageRefs asserts every docs/<page>.md named in a body exists.
func checkDocsPageRefs(t *testing.T, path, body string) {
	t.Helper()

	for _, ref := range docsPageRef.FindAllString(body, -1) {
		// A glob is a pattern, not a path.
		if strings.Contains(ref, "*") {
			continue
		}

		if _, err := os.Stat("../../" + ref); err != nil {
			t.Errorf("%s names %s, which does not exist — moved?", path, ref)
		}
	}
}

var actionUses = regexp.MustCompile(`(?m)^\s*uses:\s*([^\s@]+)@([^\s]+)(\s*#\s*(\S+))?`)

// TestDocsWorkflows_PinActionsBySHA pins every action the docs workflows use
// to a full commit SHA carrying a version comment, as the rest of this
// repository does. These workflows publish the site and run on master with
// `pages: write` and `id-token: write`, so a moving tag would let a retagged
// action execute unreviewed code with those permissions.
func TestDocsWorkflows_PinActionsBySHA(t *testing.T) {
	sha := regexp.MustCompile(`^[0-9a-f]{40}$`)
	checked := 0

	for _, workflow := range []string{docsValidateWorkflow, docsDeployWorkflow} {
		for _, use := range actionUses.FindAllStringSubmatch(readDocsPage(t, workflow), -1) {
			checked++

			action, ref, comment := use[1], use[2], use[4]

			if !sha.MatchString(ref) {
				t.Errorf("%s pins %s@%s, which is a moving ref — use a full commit SHA", workflow, action, ref)
			}

			if comment == "" {
				t.Errorf("%s pins %s by SHA with no version comment — nobody can tell what it is", workflow, action)
			}
		}
	}

	if checked == 0 {
		t.Error("no actions found in the docs workflows — this test has stopped checking anything")
	}
}

const (
	requirementsDocs   = "../../requirements-docs.txt"
	requirementsSource = "../../requirements-docs.in"
)

var (
	mkdocsMaterialPin = regexp.MustCompile(`mkdocs-material==(\d+\.\d+\.\d+)`)

	// A top-level requirement line in a pip-compile lock: the package, then its
	// pin. Hash continuations are indented, so they never match.
	lockRequirement  = regexp.MustCompile(`(?m)^([A-Za-z0-9][A-Za-z0-9._\[\]-]*)(==[^\s\\]+)?`)
	pipInstallDirect = regexp.MustCompile(`(?m)^\s*pip install\s+(?:--upgrade\s+)?mkdocs`)
)

// The docs that tell a human how to build the site. They must defer to the
// requirements file rather than restate a version: a second copy is a second
// thing to bump, which is the drift this whole file exists to stop.
var pipInstallSites = []string{"../../CLAUDE.md", readmePage}

// TestDocsRequirements_AreFullyLocked pins the ENTIRE dependency tree, not just
// the four packages mkdocs.yml names. Pinning only those left ~33 underneath
// them floating, and one of them owns our output: python-markdown ships the toc
// slugify that slugifyHeading mirrors, so a release changing it would move every
// anchor on the published site while the Go test — which hardcodes the expected
// slugs and never runs mkdocs — stayed green. The twelve absolute URLs in README
// are checked by that test alone, so they would rot silently.
//
// Every requirement therefore carries an exact pin AND a hash, and the claim
// "pinned, like every action SHA" becomes true rather than aspirational.
func TestDocsRequirements_AreFullyLocked(t *testing.T) {
	lock := readDocsPage(t, requirementsDocs)

	pinned := 0

	for _, line := range lockRequirement.FindAllStringSubmatch(lock, -1) {
		if strings.HasPrefix(line[0], "#") {
			continue
		}

		if line[2] == "" {
			t.Errorf("%s lists %q without an exact pin — the lock must pin everything it resolves",
				requirementsDocs, line[1])

			continue
		}

		pinned++
	}

	if pinned == 0 {
		t.Fatalf("%s pins nothing — this test has stopped checking anything", requirementsDocs)
	}

	// Hashes are what make the pin a fact rather than a name: without them pip
	// accepts whatever the index serves under that version.
	if hashes := strings.Count(lock, "--hash=sha256:"); hashes < pinned {
		t.Errorf("%s pins %d packages but carries %d hashes — regenerate with --generate-hashes",
			requirementsDocs, pinned, hashes)
	}

	// The source the lock is compiled from must exist, or nobody can regenerate it.
	source := readDocsPage(t, requirementsSource)

	sourcePin := mkdocsMaterialPin.FindStringSubmatch(source)
	lockPin := mkdocsMaterialPin.FindStringSubmatch(lock)

	switch {
	case sourcePin == nil:
		t.Errorf("%s does not pin mkdocs-material", requirementsSource)
	case lockPin == nil:
		t.Errorf("%s does not pin mkdocs-material", requirementsDocs)
	case sourcePin[1] != lockPin[1]:
		t.Errorf("%s asks for mkdocs-material %s, the lock resolves %s — regenerate it",
			requirementsSource, sourcePin[1], lockPin[1])
	}

	for _, site := range pipInstallSites {
		body := readDocsPage(t, site)

		if match := pipInstallDirect.FindString(body); match != "" {
			t.Errorf("%s runs %q instead of installing the locked requirements — "+
				"a second copy of the version is a second thing to bump", site, match)
		}
	}
}

var (
	// A tool named anywhere in prose: `tg_messages_send`, or a family
	// glob like `tg_messages_*`.
	docsToolMention = regexp.MustCompile("`(tg_[a-z0-9_]*?)(\\*?)`")
	docsDir         = "../../docs"
)

// docsPages returns every published page plus the README. It walks rather
// than globs: a page in a subdirectory (docs/<section>/<page>.md) is a legal
// nav entry, and a glob would drop it silently — the scan would still
// find mentions elsewhere, so the vacuity guard would not notice.
func docsPages(t *testing.T) []string {
	t.Helper()

	var pages []string

	err := filepath.WalkDir(docsDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if !entry.IsDir() && strings.HasSuffix(path, ".md") {
			pages = append(pages, path)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", docsDir, err)
	}

	if len(pages) == 0 {
		t.Fatalf("no pages found under %s", docsDir)
	}

	return append(pages, readmePage)
}

// TestDocsToolMentions_NameRealTools pins every tool named in prose, not
// just the bullets in the tool list. The list is what
// TestDocsToolList_MatchesRegisteredTools reads, and a name outside it
// was checked by nothing — which is exactly how `tg_chats_admins`, a
// tool that has never existed, sat in the peer-identifier section
// telling readers to call it.
//
// A family glob (`tg_messages_*`) passes when at least one registered
// tool carries the prefix, so a whole family being renamed still fails.
func TestDocsToolMentions_NameRealTools(t *testing.T) {
	registered := listRegisteredTools(t)

	names := make(map[string]bool, len(registered))
	for _, tool := range registered {
		names[tool.Name] = true
	}

	mentioned := 0

	for _, page := range docsPages(t) {
		body := readDocsPage(t, page)

		for _, match := range docsToolMention.FindAllStringSubmatch(body, -1) {
			mentioned++

			name, glob := match[1], match[2] == "*"

			if glob {
				if !anyToolHasPrefix(names, name) {
					t.Errorf("%s mentions `%s*`, but no registered tool starts with %q", page, name, name)
				}

				continue
			}

			if !names[name] {
				t.Errorf("%s mentions `%s`, but no such tool is registered", page, name)
			}
		}
	}

	if mentioned == 0 {
		t.Error("no tool mentions found across the docs — this test has stopped checking anything")
	}
}

func anyToolHasPrefix(names map[string]bool, prefix string) bool {
	for name := range names {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}

	return false
}

var docsSiteURL = regexp.MustCompile(`https://mcp-tg\.lexfrei\.dev/((?:[\w-]+/)*[\w-]+)/?(?:#([\w-]+))?`)

var (
	docsHeading   = regexp.MustCompile(`(?m)^#{1,6} +(.+?)\s*$`)
	docsCodeFence = regexp.MustCompile("(?s)```.*?```")
	slugDrop      = regexp.MustCompile(`[^\w\s-]`)
	slugSeparator = regexp.MustCompile(`[-\s]+`)
)

// slugifyHeading mirrors python-markdown's toc slugify, which is what
// MkDocs actually anchors with — all three of its steps:
//
//	value = unicodedata.normalize('NFKD', value)
//	value = value.encode('ascii', 'ignore').decode('ascii')
//	value = re.sub(r'[^\w\s-]', '', value).strip().lower()
//	return re.sub(r'[-\s]+', '-', value)
//
// Each step is load-bearing and each was wrong at some point here.
//
// The NFKD fold runs FIRST and turns an accented letter into its ASCII
// base: `Café` slugs as `cafe`, not `caf`. Go's `\w` is ASCII-only, so
// dropping this step deletes the letter instead of folding it — which
// fails a correct link and passes a dead one, in both directions.
//
// `\w` keeps the underscore, so `tg_messages_list` anchors as itself
// rather than as `tg-messages-list`. In a repository where every
// identifier is snake_case, guessing otherwise is the same bug again.
//
// The strip happens BEFORE the separator collapse, so an em dash
// vanishes and leaves the spaces around it to collapse into one hyphen.
// That one is why `Recovery — revoked session` works.
func slugifyHeading(text string) string {
	folded := foldToASCII(text)
	stripped := strings.ToLower(strings.TrimSpace(slugDrop.ReplaceAllString(folded, "")))

	return slugSeparator.ReplaceAllString(stripped, "-")
}

// foldToASCII is python's NFKD + ascii-ignore: decompose, then drop
// everything non-ASCII, which leaves the base letter of an accented rune
// behind and removes runes that have no ASCII base at all.
func foldToASCII(text string) string {
	var out strings.Builder

	for _, r := range norm.NFKD.String(text) {
		if r < utf8.RuneSelf {
			out.WriteRune(r)
		}
	}

	return out.String()
}

// headingSlugs renders a page's real anchors. Fenced code blocks are cut
// first: a `# comment` inside a ```bash fence is not a heading, but it
// matches the heading pattern exactly, so leaving it in mints anchors
// that do not exist and lets a link to one pass.
func headingSlugs(t *testing.T, page string) map[string]bool {
	t.Helper()

	body := docsCodeFence.ReplaceAllString(readDocsPage(t, page), "")

	slugs := make(map[string]bool)

	for _, heading := range docsHeading.FindAllStringSubmatch(body, -1) {
		slugs[slugifyHeading(heading[1])] = true
	}

	return slugs
}

// TestSlugifyHeading_MatchesMkdocs pins the slug rules against what
// MkDocs actually emits. Verified against a real build: each want below
// is the id= MkDocs put on the rendered heading.
func TestSlugifyHeading_MatchesMkdocs(t *testing.T) {
	for _, tc := range []struct {
		heading string
		want    string
	}{
		{"Transport modes", "transport-modes"},
		{"Recovery — revoked session", "recovery-revoked-session"},
		{"Markdown — Known Limitations", "markdown-known-limitations"},
		{"Posting as a channel (`sendAs`)", "posting-as-a-channel-sendas"},
		// The underscore survives: \w includes it. Guessing otherwise
		// would fail every correct link to an identifier heading.
		{"`tg_messages_list`", "tg_messages_list"},
		{"snake_case values", "snake_case-values"},
		// An accented letter FOLDS to its ASCII base rather than being
		// dropped — python normalizes NFKD and encodes ascii/ignore
		// before the substitutions. Both verified against a real build.
		{"Café configuration", "cafe-configuration"},
		{"Naïve resolver", "naive-resolver"},
	} {
		if got := slugifyHeading(tc.heading); got != tc.want {
			t.Errorf("slugifyHeading(%q) = %q, MkDocs anchors it as %q", tc.heading, got, tc.want)
		}
	}
}

// TestHeadingSlugs_IgnoreFencedComments pins the fence stripping: a shell
// comment inside a code block matches the heading pattern, and counting
// it as an anchor is a false PASS — a link to that non-existent anchor
// would sail through and 404 on the site.
func TestHeadingSlugs_IgnoreFencedComments(t *testing.T) {
	slugs := headingSlugs(t, "../../docs/getting-started/installation.md")

	if slugs["the-same-file-feeds-this-shell-so-login-sees-the-credentials-too"] {
		t.Error("headingSlugs treats a # comment inside a fenced block as a heading")
	}

	if !slugs["homebrew-macos-linux"] {
		t.Error("headingSlugs lost a real heading while stripping fences")
	}
}

// skippedWalkDirs are the directories the URL walk must not descend
// into: other branches' checkouts and build output.
var skippedWalkDirs = map[string]bool{".git": true, ".claude": true, "site": true, "node_modules": true}

// TestDocsTransport_NamesTheImplementedOne pins the docs against the HTTP
// handler the server actually builds. SSE and Streamable HTTP are two
// distinct MCP transports in the SDK, not two names for one: HTTP+SSE is
// the superseded 2024-11-05 transport, and a client told to use it GETs
// an endpoint event that StreamableHTTPHandler answers with a rejection.
//
// The pages advertised "HTTP/SSE" in the protocol-support table — the
// exact place an integrator reads a transport off — while every worked
// example says `--transport http`. Whoever believed the table got a
// connect failure that names nothing.
func TestDocsTransport_NamesTheImplementedOne(t *testing.T) {
	if serverUsesHandler(t, "NewSSEHandler") {
		return // If the server ever serves SSE, the docs may say so.
	}

	for _, page := range docsPages(t) {
		// The word, not the substring: ADDRESSES is not a transport.
		if regexp.MustCompile(`\bSSE\b`).MatchString(readDocsPage(t, page)) {
			t.Errorf("%s advertises SSE, but the server builds a Streamable HTTP handler and "+
				"never calls mcp.NewSSEHandler — they are different transports", page)
		}
	}
}

// serverUsesHandler reports whether any non-test Go file in the tree
// calls the named SDK constructor.
func serverUsesHandler(t *testing.T, constructor string) bool {
	t.Helper()

	found := false

	err := filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() {
			if skippedWalkDirs[entry.Name()] {
				return filepath.SkipDir
			}

			return nil
		}

		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		body, err := os.ReadFile(path)
		if err != nil {
			return errors.Wrapf(err, "read %s", path)
		}

		if strings.Contains(string(body), "mcp."+constructor+"(") {
			found = true
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walk source: %v", err)
	}

	return found
}

// existingDocsPages is the set of real page paths, spelled as they are on
// disk. Walked once: the URL scan asks per link.
var existingDocsPages = func() func(*testing.T) map[string]bool {
	var pages map[string]bool

	return func(t *testing.T) map[string]bool {
		t.Helper()

		if pages != nil {
			return pages
		}

		pages = make(map[string]bool)

		err := filepath.WalkDir(docsDir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if !entry.IsDir() && strings.HasSuffix(path, ".md") {
				pages[path] = true
			}

			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", docsDir, err)
		}

		return pages
	}
}()

// checkDocsSiteURLs asserts every published docs URL in one file points
// at a page that exists, and at a heading that exists when it carries an
// anchor. Returns how many it checked.
func checkDocsSiteURLs(t *testing.T, path, body string) int {
	t.Helper()

	checked := 0

	for _, match := range docsSiteURL.FindAllStringSubmatch(body, -1) {
		checked++

		// use_directory_urls serves a path from either docs/<path>.md or
		// docs/<path>/index.md — a section landing is the latter, so both
		// spellings must be tried before calling a link dead.
		page := "../../docs/" + match[1] + ".md"
		index := "../../docs/" + match[1] + "/index.md"

		// Membership in the real page set, NOT os.Stat: macOS is
		// case-insensitive, so a differently-cased os.Stat happily
		// resolves docs/getting-started/installation.md and a link that 404s on the
		// (case-sensitive) site passes on a maintainer's laptop while
		// failing on Linux CI. Comparing names keeps both honest.
		pages := existingDocsPages(t)

		switch {
		case pages[page]:
		case pages[index]:
			page = index
		default:
			t.Errorf("%s links to %s, but neither %s nor %s exists", path, match[0], page, index)

			continue
		}

		if anchor := match[2]; anchor != "" && !headingSlugs(t, page)[anchor] {
			t.Errorf("%s links to %s, but %s has no heading slugging to #%s", path, match[0], page, anchor)
		}
	}

	return checked
}

// TestCheckDocsSiteURLs_AcceptsAndRejects covers the URL matcher itself,
// which the two helper tests around it never exercised. Both directions
// matter and both were broken by an anchor charset that disagreed with
// slugifyHeading: a correct link to an underscore heading failed, and a
// dead anchor that starts with an uppercase letter passed by matching
// the optional group empty.
func TestCheckDocsSiteURLs_AcceptsAndRejects(t *testing.T) {
	// Composed rather than written out, because
	// TestDocsSiteURLs_ResolveToPages scans every .go file in the tree —
	// this one included. A literal dead link here is indistinguishable
	// from a real one, and would fail the very scan it is fixture for.
	link := func(anchor string) string {
		return docsSiteBase + "guides/messages/" + "#" + anchor
	}

	// A real heading on that page. `_`-bearing slugs are legal, so a link
	// like this is CORRECT and must not be reported.
	t.Run("live anchor is accepted", func(t *testing.T) {
		if got := countURLErrors(t, link("message-output-format")); got != 0 {
			t.Errorf("a correct link reported %d errors", got)
		}
	})

	// MkDocs slugs headings lowercase, so none of these can exist. A
	// contributor pasting a heading verbatim writes the first one.
	for _, anchor := range []string{"Message-Output-Format", "NOPE", "no-such-heading"} {
		t.Run("dead anchor is rejected: "+anchor, func(t *testing.T) {
			if got := countURLErrors(t, link(anchor)); got == 0 {
				t.Errorf("dead anchor #%s passed the check", anchor)
			}
		})
	}

	// No trailing slash. use_directory_urls serves a page as
	// <page>/index.html, so this redirects to /no-such-page/ and 404s —
	// it must be checked, not skipped for lacking the slash.
	t.Run("slashless dead page is rejected", func(t *testing.T) {
		if got := countURLErrors(t, docsSiteBase+"no-such-page"); got == 0 {
			t.Error("a slash-less link to a missing page passed the check")
		}
	})

	// The same shape, alive, must still pass.
	t.Run("slashless live page is accepted", func(t *testing.T) {
		if got := countURLErrors(t, docsSiteBase+"guides/messages"); got != 0 {
			t.Errorf("a correct slash-less link reported %d errors", got)
		}
	})
}

// countURLErrors reports whether checkDocsSiteURLs rejected one link: 1
// if it raised any error, 0 if it accepted it. Not a count — the probe
// only records that it failed — but the callers only ask "did it bite?".
func countURLErrors(t *testing.T, link string) int {
	t.Helper()

	probe := &testing.T{}
	checkDocsSiteURLs(probe, "probe.md", link)

	if probe.Failed() {
		return 1
	}

	return 0
}

// TestDocsSiteURLs_ResolveToPages pins every published docs URL — in Go
// source and in the Markdown that is not built by mkdocs — against a page
// and a heading that exist.
//
// Two surfaces need it and neither is covered elsewhere. The
// revoked-session error hands a locked-out operator such a URL as its
// only recovery instruction, so a renamed page ships a 404 inside the one
// message whose job is telling them what to do. And the README carries
// twelve of them, anchors included: it is the entry point on GitHub, and
// mkdocs never builds it, so mkdocs.yml's link validation cannot see it.
func TestDocsSiteURLs_ResolveToPages(t *testing.T) {
	checked := 0

	err := filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		// .claude/worktrees holds whole checkouts of this repository on
		// other branches, whose URLs are not this branch's problem and
		// whose pages may not exist here; site/ is build output. Skipping
		// every dot-directory would be simpler but would also skip
		// .github, whose issue and PR templates may link to the docs.
		if entry.IsDir() {
			if skippedWalkDirs[entry.Name()] {
				return filepath.SkipDir
			}

			return nil
		}

		if !strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, ".md") {
			return nil
		}

		body, err := os.ReadFile(path)
		if err != nil {
			return errors.Wrapf(err, "read %s", path)
		}

		checked += checkDocsSiteURLs(t, path, string(body))

		return nil
	})
	if err != nil {
		t.Fatalf("walk source: %v", err)
	}

	if checked == 0 {
		t.Error("no docs-site URLs found in source — this test has stopped checking anything")
	}
}

// backtickedValues pulls every `value` out of a documented list.
func backtickedValues(list string) []string {
	found := regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(list, -1)

	names := make([]string, 0, len(found))
	for _, match := range found {
		names = append(names, match[1])
	}

	slices.Sort(names)

	return names
}

var docsTypeValues = regexp.MustCompile(`Values are ([^.]+)\.`)

// TestDocsTypeValues_MatchMessageTypes pins the documented `type` values
// against telegram.MessageTypes. docs/guides/search.md's structurally identical
// `filter` list has been pinned against SearchFilters all along, and its
// docstring names the reason — "the same drift-by-hand failure mode as
// the tool census" — while this list, one page over, was read by nothing.
func TestDocsTypeValues_MatchMessageTypes(t *testing.T) {
	match := docsTypeValues.FindStringSubmatch(readDocsPage(t, docsMessagesPage))
	if match == nil {
		t.Fatalf("%s no longer contains a 'Values are ...' type list", docsMessagesPage)
	}

	documented := backtickedValues(match[1])

	want := telegram.MessageTypes()
	slices.Sort(want)

	if !slices.Equal(documented, want) {
		t.Errorf("%s documents type values %v, code labels %v", docsMessagesPage, documented, want)
	}
}

var docsServiceActions = regexp.MustCompile(`(?m)^Actions: ([^.]+)\.`)

// TestDocsServiceMessages_MatchTheCode pins the documented service actions and
// fields against what a service message can carry, both ways.
func TestDocsServiceMessages_MatchTheCode(t *testing.T) {
	body := readDocsPage(t, docsMessagesPage)

	match := docsServiceActions.FindStringSubmatch(body)
	if match == nil {
		t.Fatalf("%s no longer lists the service actions", docsMessagesPage)
	}

	want := telegram.ServiceActions()
	slices.Sort(want)

	if documented := backtickedValues(match[1]); !slices.Equal(documented, want) {
		t.Errorf("%s documents service actions %v, code has %v", docsMessagesPage, documented, want)
	}

	var tags []string

	for field := range reflect.TypeFor[telegram.ServiceAction]().Fields() {
		tag, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		tags = append(tags, tag)
	}

	documented := docsFieldTable(t, body, "## Service Messages")

	slices.Sort(tags)
	slices.Sort(documented)

	if !slices.Equal(documented, tags) {
		t.Errorf("%s documents service fields %v, the code serializes %v", docsMessagesPage, documented, tags)
	}
}

// TestDocsGiftValues_MatchTheCode pins the documented gift kinds, gift origins
// and offer states against what a service message can carry.
func TestDocsGiftValues_MatchTheCode(t *testing.T) {
	body := readDocsPage(t, docsMessagesPage)

	for label, want := range map[string][]string{
		"Gift kinds":   telegram.ServiceGiftKinds(),
		"Gift origins": telegram.ServiceGiftOrigins(),
		"Offer states": telegram.ServiceOfferStates(),
	} {
		match := regexp.MustCompile(`(?m)^` + label + `: ([^.]+)\.`).FindStringSubmatch(body)
		if match == nil {
			t.Errorf("%s no longer lists the %s", docsMessagesPage, label)

			continue
		}

		slices.Sort(want)

		if documented := backtickedValues(match[1]); !slices.Equal(documented, want) {
			t.Errorf("%s documents %s %v, code has %v", docsMessagesPage, label, documented, want)
		}
	}
}

var docsScopeValues = regexp.MustCompile(`takes ` + "`scope`" + ` \(([^)]+)\)`)

// TestDocsScopeValues_MatchTheCode pins the documented global-search
// scopes against the constants IsSearchScope accepts — the same class as
// the filter and type lists.
func TestDocsScopeValues_MatchTheCode(t *testing.T) {
	match := docsScopeValues.FindStringSubmatch(readDocsPage(t, docsSearchPage))
	if match == nil {
		t.Fatalf("%s no longer documents the scope values", docsSearchPage)
	}

	documented := backtickedValues(match[1])

	for _, scope := range documented {
		if !telegram.IsSearchScope(scope) {
			t.Errorf("%s documents scope %q, which the code rejects", docsSearchPage, scope)
		}
	}

	want := []string{telegram.SearchScopeChannels, telegram.SearchScopeGroups, telegram.SearchScopeUsers}
	slices.Sort(want)

	if !slices.Equal(documented, want) {
		t.Errorf("%s documents scopes %v, code accepts %v", docsSearchPage, documented, want)
	}
}

var (
	docsResourcesPage = "../../docs/guides/resources.md"
	docsBulletName    = regexp.MustCompile("(?m)^- `([^`]+)` —")
	docsIndexPage     = "../../docs/index.md"
	docsMiddlewareRow = regexp.MustCompile(`(?m)^\| Middleware \| ([^|]+?) \|`)
)

// The prose label the protocol table uses for each middleware, keyed by
// the constructor that installs it.
var middlewareLabels = map[string]string{
	"NewAuthGuard":     "auth guard",
	"NewSessionGuard":  "session guard",
	"NewLogging":       "request logging",
	"NewBoolCoercer":   "bool coercion",
	"NewProtocolGuard": "events protocol guard",
}

// installedMiddlewareNames recovers the constructor name behind each
// installed middleware. Go names a closure after the function that
// returned it, so `NewSessionGuard`'s middleware reports
// "...receivingMiddlewares.NewSessionGuard.func4" — which is what makes
// the identities checkable rather than only the count.
func installedMiddlewareNames(t *testing.T) []string {
	t.Helper()

	installed := receivingMiddlewares(
		discardLogger(), tools.BoolFieldRegistry{}, make(chan struct{}), nil, middleware.NewSessionHealth(),
	)

	names := make([]string, 0, len(installed))

	for _, mw := range installed {
		full := runtime.FuncForPC(reflect.ValueOf(mw).Pointer()).Name()

		match := regexp.MustCompile(`\.(New[A-Za-z]+)\.func\d+$`).FindStringSubmatch(full)
		if match == nil {
			t.Fatalf("cannot recover a constructor name from %q", full)
		}

		names = append(names, match[1])
	}

	return names
}

// TestDocsMiddlewareRow_NamesTheInstalledOnes pins the protocol table's
// middleware row against what receivingMiddlewares installs — by name,
// not merely by count. The row listed three while the server installs
// four: it predates the session guard, and nothing read it even though
// the numbers beside it in that table are pinned.
//
// Counting alone would still miss a rename, which is the same hole the
// resource and prompt check closes one test over.
func TestDocsMiddlewareRow_NamesTheInstalledOnes(t *testing.T) {
	row := docsMiddlewareRow.FindStringSubmatch(readDocsPage(t, docsIndexPage))
	if row == nil {
		t.Fatalf("%s no longer carries a Middleware row", docsIndexPage)
	}

	documented := strings.ToLower(row[1])
	installed := installedMiddlewareNames(t)

	for _, name := range installed {
		label, known := middlewareLabels[name]
		if !known {
			t.Errorf("the server installs %s, which the docs have no label for — "+
				"add one here and to the %s Middleware row", name, docsIndexPage)

			continue
		}

		if !strings.Contains(documented, label) {
			t.Errorf("%s does not list %q, installed by %s", docsIndexPage, label, name)
		}
	}

	if listed := strings.Split(row[1], ","); len(listed) != len(installed) {
		t.Errorf("%s lists %d middlewares (%q), the server installs %d",
			docsIndexPage, len(listed), row[1], len(installed))
	}
}

// TestDocsResourcesAndPrompts_NameTheRegisteredOnes pins the URIs and
// names the page prints, not merely how many there are. The census
// counts 4 and 3 off a live session and throws the identities away, so
// renaming tg://dialogs to tg://chats would keep the count at 4 and leave
// the page advertising a URI that resolves to nothing.
func TestDocsResourcesAndPrompts_NameTheRegisteredOnes(t *testing.T) {
	sections := strings.Split(readDocsPage(t, docsResourcesPage), "## ")

	documented := make(map[string]bool)

	for _, section := range sections {
		if strings.HasPrefix(section, "Resources") || strings.HasPrefix(section, "Prompts") {
			for _, match := range docsBulletName.FindAllStringSubmatch(section, -1) {
				documented[match[1]] = true
			}
		}
	}

	if len(documented) == 0 {
		t.Fatalf("%s no longer lists resources or prompts", docsResourcesPage)
	}

	registered := registeredResourceAndPromptNames(t)

	names := make(map[string]bool, len(registered))
	for _, name := range registered {
		names[name] = true

		if !documented[name] {
			t.Errorf("%s does not document the registered %q", docsResourcesPage, name)
		}
	}

	// Both directions, like the tool list: a bullet naming a URI that no
	// longer exists is as wrong as a missing one, and nothing else can
	// see it — TestDocsToolMentions_NameRealTools only reads `tg_*`
	// names, never a `tg://` URI or a prompt name.
	for name := range documented {
		if !names[name] {
			t.Errorf("%s documents %q, which is not registered", docsResourcesPage, name)
		}
	}
}

var docsFilterValues = regexp.MustCompile(`Values: ([^.]+)\.`)

// TestDocsWaitPage_MatchesTheCode pins how many messages the page says one read
// of tg_messages_wait takes.
func TestDocsWaitPage_MatchesTheCode(t *testing.T) {
	claim := fmt.Sprintf("normally read oldest first, up to %d at a time", telegram.PageAfterLimit)
	if !strings.Contains(readDocsPage(t, docsResourcesPage), claim) {
		t.Errorf("%s does not state %q", docsResourcesPage, claim)
	}
}

var waitLastLookGraceDecl = regexp.MustCompile(`(?m)^\s*waitLastLookGrace = (\d+) \* time\.Second$`)

// TestDocsWaitGrace_MatchesTheCode pins how far past its timeout the page says
// a wait may run.
func TestDocsWaitGrace_MatchesTheCode(t *testing.T) {
	const source = "../../internal/tools/messages_wait.go"

	match := waitLastLookGraceDecl.FindStringSubmatch(readRepoFile(t, source))
	if match == nil {
		t.Fatalf("%s no longer declares waitLastLookGrace in seconds", source)
	}

	claim := "gets up to " + match[1] + " more seconds"
	if !strings.Contains(readDocsPage(t, docsResourcesPage), claim) {
		t.Errorf("%s does not state %q", docsResourcesPage, claim)
	}
}

var waitProgressIntervalDecl = regexp.MustCompile(`(?m)^\s*waitProgressInterval = (\d+) \* time\.Second$`)

// TestDocsWaitProgress_MatchesTheCode pins how often the page says a wait
// reports progress.
func TestDocsWaitProgress_MatchesTheCode(t *testing.T) {
	const source = "../../internal/tools/messages_wait.go"

	match := waitProgressIntervalDecl.FindStringSubmatch(readRepoFile(t, source))
	if match == nil {
		t.Fatalf("%s no longer declares waitProgressInterval in seconds", source)
	}

	claim := "sends a progress notification every " + match[1] + " seconds"
	if !strings.Contains(readDocsPage(t, docsResourcesPage), claim) {
		t.Errorf("%s does not state %q", docsResourcesPage, claim)
	}
}

// eventPayloadHeadings are the sections of the events page that describe the
// payload of each event type.
var eventPayloadHeadings = map[string]string{
	events.MessageReceived:        "### Message payload",
	events.ServiceMessageReceived: "### Service message payload",
}

var docsEventLine = regexp.MustCompile("(?m)^- Name: `([^`]+)`\n- Delivery: `([^`]+)`$")

// TestDocsEvents_MatchTheRegisteredEvent pins the events a client is told
// about on the page to the ones events/list returns, both ways.
func TestDocsEvents_MatchTheRegisteredEvent(t *testing.T) {
	body := readDocsPage(t, docsEventsPage)
	chat := &eventsChat{history: []telegram.Message{{ID: 10, FromID: 7}, {ID: 9, FromID: 7, Text: strings.Repeat("x", 5000)}}}
	session := connectEventsInMemory(t, eventsServer(t, chat, loggedIn()), newestProtocol)
	types := listEvents(t, session)

	lines := docsEventLine.FindAllStringSubmatch(body, -1)
	documented := make([][]string, len(lines))

	for idx, match := range lines {
		documented[idx] = match[1:]
	}

	registered := make([][]string, len(types))
	for idx, event := range types {
		registered[idx] = []string{event.Name, strings.Join(event.Delivery, "`, `")}
	}

	if !reflect.DeepEqual(documented, registered) {
		t.Errorf("%s documents events %v, the server lists %v", docsEventsPage, documented, registered)
	}

	required := regexp.MustCompile("(?m)^\\| `([a-zA-Z]+)` \\| yes \\|").FindAllStringSubmatch(body, -1)

	for _, event := range types {
		checkDocumentedProperties(t, docsFieldTable(t, body, "### Arguments"), event.InputSchema)
		checkDocumentedProperties(t, docsFieldTable(t, body, eventPayloadHeadings[event.Name]), event.PayloadSchema)

		if len(required) != 1 || !slices.Equal(event.InputSchema.Required, required[0][1:]) {
			t.Errorf("%s marks %v required, the schema of %s %v", docsEventsPage, required, event.Name, event.InputSchema.Required)
		}
	}

	row := "| Events | `" + strings.Join(eventNames(types), "` and `") + "` by poll,"
	if !strings.Contains(readDocsPage(t, docsIndexPage), row) {
		t.Errorf("%s does not state %q", docsIndexPage, row)
	}

	checkDocumentedPolling(t, body, session)
}

func checkDocumentedPolling(t *testing.T, body string, session *mcp.ClientSession) {
	t.Helper()

	source, err := os.ReadFile("../../internal/events/poll.go")
	if err != nil {
		t.Fatalf("read the poller: %v", err)
	}

	if !strings.Contains(string(source), "peerTTL = time.Hour\n") || !strings.Contains(body, "reused for an hour") {
		t.Errorf("%s and peerTTL disagree on how long a username lookup is reused", docsEventsPage)
	}

	unresolved := regexp.MustCompile(`(?m)^\s*unresolvedPollMs = (\d+)$`).FindSubmatch(source)
	if unresolved == nil {
		t.Fatal("poll.go no longer declares unresolvedPollMs")
	}

	cursor := "7:8"

	result, err := pollEvents(session, events.MethodPoll, &cursor)
	if err != nil {
		t.Fatalf("poll: %v", err)
	}

	text, _ := eventField(t, result.Events[0], "text").(string)

	for _, claim := range []string{
		fmt.Sprintf("`nextPollMs` suggests %d milliseconds", result.NextPollMs),
		fmt.Sprintf("A first poll for them fails with `%d`", jsonrpc.CodeInternalError),
		fmt.Sprintf("returns the same cursor and suggests %s milliseconds in `nextPollMs`", unresolved[1]),
		fmt.Sprintf("The first %d characters", utf8.RuneCountInString(strings.TrimSuffix(text, "…"))),
		fmt.Sprintf("the newest %d messages", telegram.DefaultLimit),
		fmt.Sprintf("the next %d messages", telegram.PageAfterLimit),
	} {
		if !strings.Contains(body, claim) {
			t.Errorf("%s does not state %q", docsEventsPage, claim)
		}
	}
}

func checkDocumentedProperties(t *testing.T, documented []string, schema *jsonschema.Schema) {
	t.Helper()

	want := slices.Sorted(maps.Keys(schema.Properties))
	if got := slices.Sorted(slices.Values(documented)); !slices.Equal(got, want) {
		t.Errorf("%s documents %v, the schema has %v", docsEventsPage, got, want)
	}
}

// TestDocsFilterValues_MatchSearchFilters pins the documented filter
// value list against telegram.SearchFilters, the single source of
// truth — the same drift-by-hand failure mode as the tool census.
func TestDocsFilterValues_MatchSearchFilters(t *testing.T) {
	body := readDocsPage(t, docsSearchPage)

	match := docsFilterValues.FindStringSubmatch(body)
	if match == nil {
		t.Fatalf("%s no longer contains a 'Values: ...' filter list", docsSearchPage)
	}

	documented := regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(match[1], -1)

	names := make([]string, 0, len(documented))
	for _, m := range documented {
		names = append(names, m[1])
	}

	slices.Sort(names)

	if want := telegram.SearchFilters(); !slices.Equal(names, want) {
		t.Errorf("%s documents filter values %v, code accepts %v", docsSearchPage, names, want)
	}
}

// TestServerInstructions_MentionTheCompoundCursor pins the MCP server
// instructions — the first documentation an MCP client reads — to the
// global search cursor contract. They described plain offsetId
// pagination while the tool already demanded the full compound cursor,
// steering clients straight into ErrPartialCursor.
func TestServerInstructions_MentionTheCompoundCursor(t *testing.T) {
	opts := newServerOptions(testutil.NoopClient{}, telegram.NewSubscriptionBroker(), tools.ToolPolicy{}, discardLogger())

	for _, field := range []string{"offsetRate", "nextRate", "nextOffsetId", "nextOffsetPeer"} {
		if !strings.Contains(opts.Instructions, field) {
			t.Errorf("server instructions no longer mention the cursor field %s", field)
		}
	}
}

// customEmojiSpelling is the markup an MCP client has to learn from the
// server itself: it never sees the docs site.
const customEmojiSpelling = "](tg://emoji?id=<document id>)"

// TestServerInstructions_MentionRequiredParseMode pins the parseMode
// contract in the first documentation an MCP client reads.
func TestServerInstructions_MentionRequiredParseMode(t *testing.T) {
	opts := newServerOptions(testutil.NoopClient{}, telegram.NewSubscriptionBroker(), tools.ToolPolicy{}, discardLogger())

	for _, needle := range append(quotedParseModes(), "parseMode", "entitiesParsed", "CONTAINED formatting", customEmojiSpelling) {
		if !strings.Contains(opts.Instructions, needle) {
			t.Errorf("server instructions no longer mention %s", needle)
		}
	}
}

// TestDocsParseMode_MatchesTheContract pins the message page to the
// shipped contract: every enum value named, the retired alias absent.
func TestDocsParseMode_MatchesTheContract(t *testing.T) {
	body := readDocsPage(t, docsMessagesPage)

	for _, needle := range append(quotedParseModes(), "allowRawMarkdown", "entitiesParsed", "<https://autolink>") {
		if !strings.Contains(body, needle) {
			t.Errorf("%s no longer mentions %s", docsMessagesPage, needle)
		}
	}

	if strings.Contains(body, "legacy alias for") {
		t.Errorf("%s still documents the retired 'markdown' alias as usable", docsMessagesPage)
	}

	if !strings.Contains(body, "**Breaking change") {
		t.Errorf("%s no longer carries the parse-mode migration note", docsMessagesPage)
	}

	for _, note := range versionlessNotes(body) {
		t.Errorf("%s carries %q, which names no version — on an unversioned site "+
			"'this release' means whenever the page is read", docsMessagesPage, note)
	}

	// The word-opening rule applies to doubled markers and links only —
	// backticks, fences and autolink brackets trigger anywhere. A page
	// that claims otherwise sends people to debug a lint that is working
	// as designed.
	if !strings.Contains(body, "trigger wherever they appear") {
		t.Errorf("%s no longer scopes the lint's word-opening rule correctly", docsMessagesPage)
	}
}

// versionlessNotes returns the change notes of a page that name no version.
// The site always serves master, so "in this release" means whatever the
// reader loads it in.
func versionlessNotes(body string) []string {
	notes := regexp.MustCompile(`\*\*(?:Breaking change|Changed)[^*]*\*\*`).FindAllString(body, -1)

	return slices.DeleteFunc(notes, regexp.MustCompile(`v\d+\.\d+\.\d+`).MatchString)
}

func TestVersionlessNotes(t *testing.T) {
	const page = "**Breaking change in v1.2.0.** a\n**Breaking change in this release.** b\n" +
		"**Changed in v2.1.0.** c\n**Changed in this release.** d\n"

	want := []string{"**Breaking change in this release.**", "**Changed in this release.**"}
	if got := versionlessNotes(page); !slices.Equal(got, want) {
		t.Errorf("versionlessNotes = %q, want %q", got, want)
	}
}

// TestDocsCustomEmoji_ExamplesParse pins the custom emoji spelling the
// messages page teaches against the parser: every complete example on it
// must pass validation and come out as a custom emoji entity carrying the
// id it was written with. A parser that stopped accepting the spelling
// would otherwise send the examples as a literal "!" and a link.
func TestDocsCustomEmoji_ExamplesParse(t *testing.T) {
	body := readDocsPage(t, docsMessagesPage)

	examples := regexp.MustCompile(`!\[[^\]\n]*\]\(tg://emoji\?id=(\d+)\)`).FindAllStringSubmatch(body, -1)
	if len(examples) == 0 {
		t.Fatalf("%s no longer shows a custom emoji example", docsMessagesPage)
	}

	for _, example := range examples {
		validErr := telegram.ValidateMarkdown(example[0])
		if validErr != nil {
			t.Errorf("%s: example %s is rejected: %v", docsMessagesPage, example[0], validErr)

			continue
		}

		_, entities := telegram.ParseMarkdown(example[0])
		if len(entities) != 1 {
			t.Errorf("%s: example %s parsed into %d entities, want 1", docsMessagesPage, example[0], len(entities))

			continue
		}

		emoji, ok := entities[0].(*tg.MessageEntityCustomEmoji)
		if !ok || strconv.FormatInt(emoji.DocumentID, 10) != example[1] {
			t.Errorf("%s: example %s parsed into %#v, want a custom emoji with id %s",
				docsMessagesPage, example[0], entities[0], example[1])
		}
	}

	for _, code := range []string{"DOCUMENT_INVALID", "custom:<document_id>"} {
		if !strings.Contains(body, code) {
			t.Errorf("%s no longer mentions %s in the custom emoji section", docsMessagesPage, code)
		}
	}
}

// The syntax blocks of the Bot API's modes are whole messages, so the parser has
// to take them and find in them everything the page says they show.
func TestDocsBotAPIModes_SyntaxBlocksParse(t *testing.T) {
	counts := map[string]int{
		telegram.EntityTypeBold: 2, telegram.EntityTypeItalic: 2, telegram.EntityTypeUnderline: 1, telegram.EntityTypeStrike: 2,
		telegram.EntityTypeSpoiler: 1, telegram.EntityTypeTextURL: 1, telegram.EntityTypeMentionName: 1,
		telegram.EntityTypeCustomEmoji: 1, telegram.EntityTypeDateTime: 1, telegram.EntityTypeCode: 1, telegram.EntityTypePre: 2,
		telegram.EntityTypeBlockquote: 2,
	}
	// The html block shows every tag that has a second or a third name with each.
	aliases := map[string]int{
		telegram.EntityTypeBold: 1, telegram.EntityTypeItalic: 1, telegram.EntityTypeUnderline: 1, telegram.EntityTypeStrike: 2,
		telegram.EntityTypeSpoiler: 1,
	}

	for mode, block := range map[string]string{
		telegram.ParseModeMarkdownV2: "(?s)#### MarkdownV2\n.*?````text\n(.*?)\n````",
		telegram.ParseModeHTML:       "(?s)#### HTML\n.*?```html\n(.*?)\n```",
	} {
		_, entities, err := telegram.ParseText(messagesPageRule(t, block)[1], mode)
		if err != nil {
			t.Errorf("%s: the %s block is refused: %v", docsMessagesPage, mode, err)

			continue
		}

		found := map[string]int{}
		for _, entity := range telegram.ConvertEntities(entities) {
			found[entity.Type]++
		}

		for kind, want := range counts {
			if mode == telegram.ParseModeHTML {
				want += aliases[kind]
			}

			if found[kind] != want {
				t.Errorf("%s: the %s block holds %d %s entities, want %d", docsMessagesPage, mode, found[kind], kind, want)
			}
		}
	}
}

func TestDocsBotAPIModes_StatedExamplesHold(t *testing.T) {
	refused := messagesPageRule(t, "with an error such as `(markdownv2: [^`]+)`")[1]

	_, _, err := telegram.ParseText("a b .", telegram.ParseModeMarkdownV2)
	if err == nil || "markdownv2: "+err.Error() != refused {
		t.Errorf("%s shows the error %q, the parser answers %v", docsMessagesPage, refused, err)
	}

	pair := messagesPageRule(t, "put an empty bold between them: `([^`]+)`")[1]

	plain, entities, err := telegram.ParseText(pair, telegram.ParseModeMarkdownV2)
	if err != nil || plain != "italic underline" || len(entities) != 2 {
		t.Errorf("%s: %s gives %q with %d entities: %v", docsMessagesPage, pair, plain, len(entities), err)
	}

	warned := messagesPageRule(t, "In `([^`]+)` the text is sent readable.*as in `([^`]+)`.*"+
		"are refused here: an empty spoiler, as in `([^`]+)`,.*holds `([^`]+)` alone")

	for _, source := range []string{warned[3], warned[4] + "\nSECRET\n" + warned[4]} {
		if plain, _, err := telegram.ParseText(source, telegram.ParseModeMarkdownV2); err == nil {
			t.Errorf("%s says %q is refused, the parser gives %q", docsMessagesPage, source, plain)
		}
	}

	for source, hidden := range map[string]bool{warned[1]: false, warned[2]: true} {
		plain, entities, err := telegram.ParseText(source, telegram.ParseModeMarkdownV2)

		isSpoiler := slices.ContainsFunc(telegram.ConvertEntities(entities), func(ent telegram.Entity) bool {
			return ent.Type == telegram.EntityTypeSpoiler
		})
		if err != nil || !strings.Contains(plain, "SECRET") || isSpoiler != hidden {
			t.Errorf("%s: %q gives %q, hidden: %v, %v, want hidden: %v", docsMessagesPage, source, plain, isSpoiler, err, hidden)
		}
	}

	addresses := messagesPageRule(t, "gets a `/`: `([^`]+)` is sent as `([^`]+)`.*so `([^`]+)` stays as it is.*IPv6 address, as in `([^`]+)`")
	for address, want := range map[string]string{addresses[1]: addresses[2], addresses[3]: addresses[3], addresses[4]: addresses[4]} {
		_, entities, err := telegram.ParseText("[a]("+address+")", telegram.ParseModeMarkdownV2)
		if sent := telegram.ConvertEntities(entities); err != nil || len(sent) != 1 || sent[0].URL != want {
			t.Errorf("%s says %s is sent as %s, the parser gives %+v, %v", docsMessagesPage, address, want, sent, err)
		}
	}

	kept := messagesPageRule(t, "is sent as written, so `([^`]+)` and `([^`]+)` stay as they are")
	for _, text := range kept[1:] {
		if plain, _, err := telegram.ParseText(text, telegram.ParseModeHTML); plain != text || err != nil {
			t.Errorf("%s says %q stays as it is, the parser gives %q, %v", docsMessagesPage, text, plain, err)
		}
	}
}

// The page shows these as texts to send, so a copy of one has to give what the
// page says.
func TestDocsBotAPIModes_AddressesAndEscapesHold(t *testing.T) {
	bare := messagesPageRule(t, "A link without an address, `([^`]+)` in `markdownv2` or `([^`]+)` in `html`, takes its text for one")
	for mode, source := range map[string]string{telegram.ParseModeMarkdownV2: bare[1], telegram.ParseModeHTML: bare[2]} {
		plain, entities, err := telegram.ParseText(source, mode)
		if sent := telegram.ConvertEntities(entities); err != nil || len(sent) != 1 || sent[0].URL != "http://"+plain+"/" {
			t.Errorf("%s says %s takes its text for the address, the parser gives %+v, %v", docsMessagesPage, source, sent, err)
		}
	}

	logins := messagesPageRule(t, "so `([^`]+)` and `([^`]+)` are refused.*`([^`]+)` is sent as it is")
	for _, address := range logins[1:3] {
		if plain, _, err := telegram.ParseText("[a]("+address+")", telegram.ParseModeMarkdownV2); err == nil {
			t.Errorf("%s says %s is refused, the parser gives %q", docsMessagesPage, address, plain)
		}
	}

	_, entities, err := telegram.ParseText("[a]("+logins[3]+")", telegram.ParseModeMarkdownV2)
	if sent := telegram.ConvertEntities(entities); err != nil || len(sent) != 1 || sent[0].URL != logins[3] {
		t.Errorf("%s says %s is sent as it is, the parser gives %+v, %v", docsMessagesPage, logins[3], sent, err)
	}

	lowered := messagesPageRule(t, "is put in lower case, so `([^`]+)` is read as `([^`]+)`")
	_, entities, err = telegram.ParseText(`<tg-time unix="1" `+lowered[1]+`>a</tg-time>`, telegram.ParseModeHTML)
	if sent := telegram.ConvertEntities(entities); err != nil || len(sent) != 1 || sent[0].DateTimeFormat != lowered[2] {
		t.Errorf("%s says %s is read as %s, the parser gives %+v, %v", docsMessagesPage, lowered[1], lowered[2], sent, err)
	}

	path := messagesPageRule(t, "`([^`]+)` arrives as `([^`]+)`, and `([^`]+)` as `([^`]+)`")
	for source, want := range map[string]string{path[1]: path[2], path[3]: path[4]} {
		if plain, _, err := telegram.ParseText(source, telegram.ParseModeMarkdownV2); err != nil || plain != want {
			t.Errorf("%s says %s arrives as %s, the parser gives %q, %v", docsMessagesPage, source, want, plain, err)
		}
	}

	query := messagesPageRule(t, "in an address too: there `([^`]+)` stands for `([^`]+)`, and the parameter is written `([^`]+)`")
	for source, want := range map[string]string{query[1]: query[2], query[3]: query[1]} {
		_, entities, err := telegram.ParseText(`<a href="https://example.com/?a=1`+source+`">a</a>`, telegram.ParseModeHTML)
		if sent := telegram.ConvertEntities(entities); err != nil || len(sent) != 1 || sent[0].URL != "https://example.com/?a=1"+want {
			t.Errorf("%s says %s stands for %s, the parser gives %+v, %v", docsMessagesPage, source, want, sent, err)
		}
	}
}

// guideLimitations maps each known limitation of the guide to the words of
// tg_formatting_help that state it.
func guideLimitations() map[string]string {
	return map[string]string{
		"Nested blockquotes":                           "A quote inside a quote keeps its mark",
		"Nested emphasis":                              "Where marks of the same character meet, a style can be lost",
		"Hard line breaks via two trailing spaces":     "Two spaces at the end of a line add no line break",
		"Inline code and autolinks inside a link text": "A link text takes styles but no code",
		"Blanks to fill in":                            "A blank to fill in can be read as marks",
		"A loose `||` beside a spoiler":                "A loose || next to a word can still pair with the wrong one",
		"An unpaired `*` before another list item":     "An unpaired * can pair with a later one",
		"Underscores next to a letter or digit":        "_ and __ inside a word are no marks",
	}
}

func distinctMatches(pattern, text string) []string {
	matches := regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1)
	found := make([]string, 0, len(matches))

	for _, match := range matches {
		found = append(found, match[1])
	}

	slices.Sort(found)

	return slices.Compact(found)
}

// The guide and the texts of tg_formatting_help are written for different
// readers, so only the facts that can be extracted from both are compared.
func TestDocsFormattingHelp_AgreesWithTheGuide(t *testing.T) {
	help := map[string]string{}

	for _, mode := range parseModeValues() {
		text, err := telegram.FormattingHelp(mode)
		if err != nil {
			t.Fatal(err)
		}

		help[mode] = text
	}

	marks := func(mode string) string { return messagesHelpMarks(t, help[mode]) }

	const tag = `<([a-z][a-z-]*)`

	block := messagesPageRule(t, "(?s)#### HTML\n.*?```html\n(.*?)\n```")[1]
	if guide, tool := distinctMatches(tag, block), distinctMatches(tag, marks("html")); !slices.Equal(guide, tool) {
		t.Errorf("the guide shows the tags %v, tg_formatting_help %v", guide, tool)
	}

	reserved := messagesPageRule(t, "In text, each of ``([^ ]+)`` needs one")[1]
	if listed := strings.Join(strings.Split(reserved, ""), " "); !strings.Contains(help["markdownv2"], "each of "+listed+" that") {
		t.Errorf("tg_formatting_help does not list the reserved characters %s of the guide", listed)
	}

	for mode, pattern := range map[string]string{
		"markdownv2": "(?s)#### MarkdownV2\n.*?````text\n(.*?)\n````", "html": "(?s)#### HTML\n.*?```html\n(.*?)\n```",
	} {
		_, entities, err := telegram.ParseText(messagesPageRule(t, pattern)[1], mode)
		if err != nil {
			t.Fatal(err)
		}

		var kinds []string
		for _, entity := range telegram.ConvertEntities(entities) {
			kinds = append(kinds, entity.Type)
		}

		slices.Sort(kinds)

		if tool := distinctMatches(`[\[,] ?([a-z_]+) "`, marks(mode)); !slices.Equal(slices.Compact(kinds), tool) {
			t.Errorf("%s: the guide shows the kinds %v, tg_formatting_help %v", mode, slices.Compact(kinds), tool)
		}
	}

	section := messagesPageRule(t, "(?s)## Markdown — Known Limitations\n(.*)")[1]
	limitations := guideLimitations()

	for _, title := range distinctMatches(`(?m)^- \*\*(.+?)\*\*`, section) {
		if stated, ok := limitations[title]; !ok || !strings.Contains(help["commonmark"], stated) {
			t.Errorf("tg_formatting_help does not state the limitation %q of the guide", title)
		}
	}
}

func messagesHelpMarks(t *testing.T, text string) string {
	t.Helper()

	section := regexp.MustCompile(`(?s)\nMARKS\n(.*?)\n\n`).FindStringSubmatch(text)
	if section == nil {
		t.Fatal("a text of tg_formatting_help has no list of marks")
	}

	return section[1]
}

func TestDocsMarkdownSourceCap_MatchesTheCode(t *testing.T) {
	want := fmt.Sprintf("may hold at most %d characters including its markup", telegram.MaxMarkdownSource)

	if !strings.Contains(readDocsPage(t, docsMessagesPage), want) {
		t.Errorf("%s does not say that a text with markup %s", docsMessagesPage, want)
	}
}

// messagesPageRule returns the sentence of the messages page that rule
// matches, failing when the page no longer states it.
func messagesPageRule(t *testing.T, rule string) []string {
	t.Helper()

	match := regexp.MustCompile(rule).FindStringSubmatch(readDocsPage(t, docsMessagesPage))
	if match == nil {
		t.Fatalf("%s no longer states the rule %s", docsMessagesPage, rule)
	}

	return match
}

func TestDocsCustomEmoji_DefaultPlaceholderMatchesTheParser(t *testing.T) {
	documented := messagesPageRule(t, "An empty placeholder, `[^`]+`, is sent as `([^`]+)`")[1]

	if sent, _ := telegram.ParseMarkdown("![](tg://emoji?id=5)"); sent != documented {
		t.Errorf("%s says an empty placeholder is sent as %q, the parser sends %q", docsMessagesPage, documented, sent)
	}
}

func TestDocsCustomEmoji_PlaceholderRulesMatchTheParser(t *testing.T) {
	rule := messagesPageRule(t, "A placeholder that holds a letter, a space, ASCII text or markup is therefore rejected "+
		"before the request, with exceptions for the emoji that contain such characters, `([^`]+)` and keycaps such as `([^`]+)`")

	for _, exception := range rule[1:] {
		err := telegram.ValidateMarkdown("![" + exception + "](tg://emoji?id=5)")
		if err != nil {
			t.Errorf("%s excepts %q, the parser refuses it: %v", docsMessagesPage, exception, err)
		}
	}

	for _, placeholder := range []string{"\u044F", "\U0001F916 ", "robot", "**\U0001F916**"} {
		err := telegram.ValidateMarkdown("![" + placeholder + "](tg://emoji?id=5)")
		if !errors.Is(err, telegram.ErrCustomEmojiPlaceholder) {
			t.Errorf("%s says %q is refused, ValidateMarkdown = %v", docsMessagesPage, placeholder, err)
		}
	}
}

func TestDocsCustomEmoji_LinkExampleIsRefused(t *testing.T) {
	example := messagesPageRule(t, "cannot be part of a link's text: `([^`]+)` is rejected before the request")[1]

	err := telegram.ValidateMarkdown(example)
	if !errors.Is(err, telegram.ErrCustomEmojiInLink) {
		t.Errorf("%s says %s is refused, ValidateMarkdown = %v", docsMessagesPage, example, err)
	}
}

func TestDocsLinks_LoginExamplesMatchTheValidator(t *testing.T) {
	rule := messagesPageRule(t, "is refused before the request, as in .*, so `([^`]+)` and `([^`]+)` are refused.*"+
		"in front: `([^`]+)` is not refused.*without a text, `([^`]+)`, is not refused either")

	for _, refused := range rule[1:3] {
		err := telegram.ValidateMarkdown(refused)
		if err == nil {
			t.Errorf("%s says %s is refused, ValidateMarkdown accepts it", docsMessagesPage, refused)
		}
	}

	for _, accepted := range rule[3:] {
		err := telegram.ValidateMarkdown(accepted)
		if err != nil {
			t.Errorf("%s says %s is not refused, ValidateMarkdown = %v", docsMessagesPage, accepted, err)
		}
	}
}

func TestDocsParseMode_NamesTheTextTools(t *testing.T) {
	want := parseModeTools()
	slices.Sort(want)

	for _, rule := range []string{
		`The text tools \([^)]*\) require`,
		`It works wherever text is parsed: [^\n]*?\.`,
	} {
		sentence := messagesPageRule(t, rule)[0]

		documented := regexp.MustCompile("tg_[a-z_]+").FindAllString(sentence, -1)
		slices.Sort(documented)

		if !slices.Equal(documented, want) {
			t.Errorf("%s: %q names %v, the tools with parseMode are %v", docsMessagesPage, rule, documented, want)
		}
	}
}

// A saved draft has no server echo, so the page must not promise its count.
func TestDocsParseMode_DraftsReportNoEntityCount(t *testing.T) {
	messagesPageRule(t, "`tg_drafts_set` reports no `entitiesParsed`")

	if raw, err := json.Marshal(tools.DraftsSetResult{}); err != nil || strings.Contains(string(raw), "entitiesParsed") {
		t.Errorf("the tg_drafts_set result is %s (err %v), %s says it reports no entitiesParsed", raw, err, docsMessagesPage)
	}
}

// Telegram owns the number and may change it, so the page has to name the
// setting that carries it.
func TestDocsCustomEmoji_NamesThePerMessageLimit(t *testing.T) {
	messagesPageRule(t, "`message_animated_emoji_max`")
}

// TestDocsMajorVersion_MatchesTheModulePath pins any promise the docs
// make about versioning against what the module can actually carry: a
// vN>=2 tag requires a matching /vN suffix in go.mod, or `go install
// ...@vN` fails while `@latest` silently keeps resolving to v1.
//
// It reads every published page, not just the README. The versioning
// rationale it guards moved to docs/guides/messages.md with the parse-mode
// break, so a README-only check now watches a page that makes no such
// claim — and a future v2.0.0 promise would be written where the
// versioning discussion actually lives, out of its sight. Pin the claim
// where it lives, which is this branch's whole thesis.
func TestDocsMajorVersion_MatchesTheModulePath(t *testing.T) {
	gomod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}

	hasSuffix := regexp.MustCompile(`(?m)^module .+/v[2-9]\d*$`).Match(gomod)
	promise := regexp.MustCompile(`v[2-9]\d*\.0\.0`)

	for _, page := range docsPages(t) {
		if promise.MatchString(readDocsPage(t, page)) && !hasSuffix {
			t.Errorf("%s promises a major version the module path cannot carry — "+
				"add the /vN suffix to go.mod or drop the promise", page)
		}
	}
}

// resolveRepliesParam is the parameter the reply-parent enrichment is
// spelled with on the wire, and replyParentLimitDecl locates the rune cap
// it applies. The cap lives unexported in another package, so the number
// is read from the declaration rather than referenced — a rename or a
// move fails the test loudly instead of silently pinning nothing.
const (
	resolveRepliesParam  = "resolveReplies"
	resolveRepliesSource = "../../internal/tools/resolve_replies.go"
	toolHelpersSource    = "../../internal/tools/helpers.go"
	messagesListSource   = "../../internal/tools/messages_list.go"
)

var (
	replyParentLimitDecl  = regexp.MustCompile(`(?m)^const replyParentTextLimit = (\d+)$`)
	getMessagesCapDecl    = regexp.MustCompile(`(?m)^const getMessagesMaxIDs = (\d+)$`)
	maxIDsPerRequestDecl  = regexp.MustCompile(`(?m)^const maxIDsPerRequest = (\d+)$`)
	messagesListLimitDecl = regexp.MustCompile(`(?m)^const maxMessagesListLimit = (\d+)$`)
)

// docsToolsAccepting returns the tools the messages page lists as accepting
// param, parsed from the sentence that introduces it.
func docsToolsAccepting(t *testing.T, param string) []string {
	t.Helper()

	body := readDocsPage(t, docsMessagesPage)

	sentence := regexp.MustCompile(
		"((?:`tg_[a-z_]+`(?:, | and )?)+) accept an optional `" + param + "`",
	).FindStringSubmatch(body)
	if sentence == nil {
		t.Fatalf("%s no longer names the tools that accept %s", docsMessagesPage, param)
	}

	matches := regexp.MustCompile("`(tg_[a-z_]+)`").FindAllStringSubmatch(sentence[1], -1)

	names := make([]string, 0, len(matches))
	for _, match := range matches {
		names = append(names, match[1])
	}

	return names
}

// toolsOffering returns the registered tools whose input schema has param.
func toolsOffering(t *testing.T, param string) map[string]bool {
	t.Helper()

	offering := make(map[string]bool)

	for _, tool := range listRegisteredTools(t) {
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("%s: marshal InputSchema: %v", tool.Name, err)
		}

		var schema wireSchema
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("%s: unmarshal InputSchema: %v", tool.Name, err)
		}

		if _, ok := schema.Properties[param]; ok {
			offering[tool.Name] = true
		}
	}

	return offering
}

// TestDocsOptionalParams_MatchTheOfferingTools pins the documented lists
// against the registered input schemas. The parameters are optional, so
// nothing else fails when a tool gains or loses one — the page would just
// start lying, either sending a caller to pass a parameter that is rejected,
// or hiding one that works.
func TestDocsOptionalParams_MatchTheOfferingTools(t *testing.T) {
	for _, param := range []string{resolveRepliesParam, "replyToTask", "includeMarkdown"} {
		documented := docsToolsAccepting(t, param)
		slices.Sort(documented)

		if offering := slices.Sorted(maps.Keys(toolsOffering(t, param))); !slices.Equal(documented, offering) {
			t.Errorf("%s says %v accept %s, the input schemas say %v", docsMessagesPage, documented, param, offering)
		}
	}

	// The exclusion is load-bearing, and it is the half a list check
	// cannot see: a page listing the four correct tools stays green even
	// as the sentence explaining why the fifth is absent goes stale.
	if toolsOffering(t, resolveRepliesParam)["tg_messages_search_global"] {
		t.Errorf("tg_messages_search_global now accepts %s — %s documents it as deliberately absent",
			resolveRepliesParam, docsMessagesPage)
	}
}

// docsFieldTable returns the field names documented in the first column
// of the table inside the named section. Reading the table rather than
// the whole page body is what makes the pin two-way: a substring search
// over the page can only ask whether a real field is mentioned somewhere,
// and would wave through an invented one — which is precisely how a tool
// that never existed lived in the peer guide until the prose was pinned.
func docsFieldTable(t *testing.T, body, heading string) []string {
	t.Helper()

	start := strings.Index(body, heading+"\n")
	if start < 0 {
		t.Fatalf("%s no longer has a %q section — this pin now watches nothing",
			docsMessagesPage, heading)
	}

	section := body[start+len(heading):]
	if end := strings.Index(section, "\n#"); end >= 0 {
		section = section[:end]
	}

	var fields []string

	// The first cell only: the Meaning column names other fields in
	// passing, and those are prose, not a claim about this shape. The
	// identifier pattern spans the whole json-tag character set, not
	// just letters — a tag carrying a digit would otherwise be invisible
	// from the docs side and fail as "the table never names it", which
	// points at the wrong half of the mismatch.
	for _, row := range regexp.MustCompile(`(?m)^\|([^|]+)\|`).FindAllStringSubmatch(section, -1) {
		for _, ident := range regexp.MustCompile("`([a-zA-Z0-9_]+)`").FindAllStringSubmatch(row[1], -1) {
			fields = append(fields, ident[1])
		}
	}

	if len(fields) == 0 {
		t.Fatalf("%s: the %q section documents no fields in a table", docsMessagesPage, heading)
	}

	return fields
}

// TestDocsReplyFields_MatchTheStructTags pins the documented reply fields
// against the JSON tags that actually ship, in both directions. A field
// renamed in Go otherwise stays documented under its old name, and both
// structs serialize through omitempty — so a consumer reading the retired
// name sees an absent field and cannot tell a rename from a message that
// simply is not a reply. A documented field that ships under no name at
// all fails the same way and is never observable.
func TestDocsReplyFields_MatchTheStructTags(t *testing.T) {
	checkDocumentedShape(t, "replyTo", "## Reply Metadata", reflect.TypeFor[telegram.ReplyToInfo]())
	checkDocumentedShape(t, "replyToMessage", "### Resolving Parent Messages", reflect.TypeFor[tools.ReplyToMessage]())
}

// TestDocsChecklistFields_MatchTheStructTags does the same for a checklist
// and its tasks.
func TestDocsChecklistFields_MatchTheStructTags(t *testing.T) {
	checkDocumentedShape(t, "checklist", "## Checklists", reflect.TypeFor[telegram.Checklist]())
	checkDocumentedShape(t, "tasks", "### Checklist Tasks", reflect.TypeFor[telegram.ChecklistTask]())
}

// TestDocsTextMarkdown_MatchesTheCode pins the example against the renderer and
// the numbers against its limits.
func TestDocsTextMarkdown_MatchesTheCode(t *testing.T) {
	_, section, found := strings.Cut(readDocsPage(t, docsMessagesPage), "\n## Messages as Markdown\n")
	if !found {
		t.Fatalf("%s no longer has the section on textMarkdown", docsMessagesPage)
	}

	section, _, _ = strings.Cut(section, "\n## ")

	example := regexp.MustCompile("(?s)```json\n(.*?)\n```").FindStringSubmatch(section)
	if example == nil {
		t.Fatal("the section has no JSON example")
	}

	var item tools.MessageItem

	err := json.Unmarshal([]byte(example[1]), &item)
	if err != nil {
		t.Fatalf("parse the example: %v", err)
	}

	if got, _ := telegram.RenderMarkdown(item.Text, item.Entities); got == "" || got != item.TextMarkdown {
		t.Errorf("the example shows textMarkdown %q, the code renders %q", item.TextMarkdown, got)
	}

	source, err := os.ReadFile("../../internal/telegram/render_markdown.go")
	if err != nil {
		t.Fatal(err)
	}

	for constant, claim := range map[string]string{
		"maxRenderedEntities": "more than %s formatting entities",
		"maxRenderedDepth":    "more than %s inside each other",
	} {
		value := regexp.MustCompile(constant + `\s+= (\d+)`).FindSubmatch(source)
		if value == nil {
			t.Fatalf("%s is no longer declared in render_markdown.go", constant)
		}

		if want := fmt.Sprintf(claim, value[1]); !strings.Contains(section, want) {
			t.Errorf("%s does not state %q", docsMessagesPage, want)
		}
	}
}

func checkDocumentedShape(t *testing.T, name, heading string, typ reflect.Type) {
	t.Helper()

	body := readDocsPage(t, docsMessagesPage)
	if !strings.Contains(body, "`"+name+"`") {
		t.Errorf("%s no longer documents the %s object", docsMessagesPage, name)
	}

	var tags []string

	for field := range typ.Fields() {
		tag, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if tag != "" && tag != "-" {
			tags = append(tags, tag)
		}
	}

	documented := docsFieldTable(t, body, heading)

	for _, tag := range tags {
		if !slices.Contains(documented, tag) {
			t.Errorf("%s.%s serializes as %q, which the %q table never names",
				name, fieldNameForTag(typ, tag), tag, heading)
		}
	}

	for _, field := range documented {
		if !slices.Contains(tags, field) {
			t.Errorf("the %q table documents %s.%s, which no field serializes as", heading, name, field)
		}
	}
}

// fieldNameForTag names the Go field carrying a json tag, so a failure points at the
// declaration to fix rather than at the tag the reader already knows.
func fieldNameForTag(typ reflect.Type, tag string) string {
	for f := range typ.Fields() {
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name == tag {
			return f.Name
		}
	}

	return tag
}

const replyChainSource = "../../internal/tools/reply_chain.go"

// TestDocsReplyNumbers_MatchTheCode pins each number the reply section
// publishes against the constant that enforces it.
//
// The truncation length is lossy and its only signal is an ellipsis that
// looks the same at any cap, so a caller sizing its own layout around a
// stale number is cut short silently. The batch size is Telegram's own
// per-call id ceiling — the docs quote it to explain the round-trip cost,
// and it is the number that decides whether the enrichment promise holds
// at all, so a drift between the two is a promise the code stops keeping.
func TestDocsReplyNumbers_MatchTheCode(t *testing.T) {
	body := readDocsPage(t, docsMessagesPage)

	for _, pin := range []struct {
		constant string
		source   string
		decl     *regexp.Regexp
		claim    func(value string) string
	}{
		{
			constant: "replyParentTextLimit",
			source:   resolveRepliesSource,
			decl:     replyParentLimitDecl,
			claim:    func(v string) string { return "truncated to " + v + " runes" },
		},
		{
			constant: "getMessagesMaxIDs",
			source:   resolveRepliesSource,
			decl:     getMessagesCapDecl,
			claim:    func(v string) string { return "one request per " + v + " missing parents" },
		},
		{
			// The round-trip explanation turns on which tool can collect
			// more than getMessagesMaxIDs parents, so the cap that rules
			// tg_messages_get out is load-bearing for the claim above it.
			constant: "maxIDsPerRequest",
			source:   toolHelpersSource,
			decl:     maxIDsPerRequestDecl,
			claim:    func(v string) string { return "at most " + v + " `ids` per call" },
		},
		{
			// The one number the whole section rests on: it is why the
			// cap is reachable, and therefore why the chunking exists.
			// Lower maxMessagesListLimit to 200 and the rationale becomes
			// quietly false with nothing red.
			constant: "maxMessagesListLimit",
			source:   messagesListSource,
			decl:     messagesListLimitDecl,
			claim:    func(v string) string { return "its ceiling being " + v },
		},
		{
			constant: "defaultReplyChainDepth",
			source:   replyChainSource,
			decl:     regexp.MustCompile(`defaultReplyChainDepth\s+= (\d+)`),
			claim:    func(v string) string { return "a chain is " + v + " messages deep by default" },
		},
		{
			constant: "maxReplyChainDepth",
			source:   replyChainSource,
			decl:     regexp.MustCompile(`maxReplyChainDepth\s+= (\d+)`),
			claim:    func(v string) string { return "and " + v + " at most" },
		},
		{
			constant: "maxFilterScan",
			source:   messagesListSource,
			decl:     regexp.MustCompile(`const maxFilterScan = (\d+)`),
			claim:    func(v string) string { return "One call scans about " + v + " messages" },
		},
	} {
		source, err := os.ReadFile(pin.source)
		if err != nil {
			t.Errorf("read %s: %v", pin.source, err)

			continue
		}

		match := pin.decl.FindSubmatch(source)
		if match == nil {
			t.Errorf("%s is no longer declared in %s — this pin now watches nothing",
				pin.constant, pin.source)

			continue
		}

		claim := pin.claim(string(match[1]))
		if !strings.Contains(body, claim) {
			t.Errorf("%s does not state %q, which is what %s enforces via %s",
				docsMessagesPage, claim, pin.source, pin.constant)
		}
	}

	// The page's round-trip argument turns on the other tools NOT reaching
	// getMessagesMaxIDs. Read straight from the exported symbol rather than
	// a declaration regex, since maxHistoryPage is defined as DefaultLimit
	// and both live in a package this test already imports.
	//
	// Scoped to tg_messages_context deliberately. DefaultLimit owns ONLY
	// that tool's ceiling: tg_messages_search stops at 100 because Telegram
	// stops it, which nothing here enforces and which merely coincides with
	// this number. Pinning the search half here would be a claim checked
	// against the wrong owner — move DefaultLimit to 50 and this test would
	// demand the page say 50 for a tool that still returns 100.
	perPage := "at most " + strconv.Itoa(telegram.DefaultLimit) +
		" messages however wide a window it is asked for"
	if !strings.Contains(body, perPage) {
		t.Errorf("%s does not state %q, the server page size tg_messages_context is bounded by",
			docsMessagesPage, perPage)
	}
}

// docsToolParamPair matches the page's "`tg_x` (`param`)" construct,
// which names a tool and one of its parameters together.
//
// The construct means PARAMETER, and only that. A parenthetical holding a
// VALUE — "`tg_messages_send` (`plain`)" — is the same shape and would
// fail this pin, correctly-shaped prose reported as a missing property.
// No page writes that today; if one needs to, name the parameter too
// ("`tg_messages_send` (`parseMode`: `plain`)") rather than loosening the
// pattern, since the pairing is exactly what has to stay checkable.
//
// The identifier class spans the whole json-tag set for the same reason
// docsFieldTable's does: a parameter carrying a digit would otherwise go
// silently unpinned instead of being checked.
var docsToolParamPair = regexp.MustCompile("`(tg_[a-z0-9_]+)` \\(`([a-zA-Z0-9_]+)`\\)")

// TestDocsToolParams_NameRealProperties pins every parameter the docs
// attribute to a named tool against that tool's registered input schema.
//
// Naming a real tool and a real-sounding parameter that belongs to a
// DIFFERENT tool passes every other pin: the tool-mention test only asks
// whether the name exists, and the resolveReplies test inspects one
// property. So the page claimed tg_messages_context took a `limit` — it
// takes `radius` — and nothing noticed. The reader loses either way: the
// parameter is rejected if they try it, and the sentence explaining what
// bounds the tool describes a knob that does not exist.
func TestDocsToolParams_NameRealProperties(t *testing.T) {
	schemas := make(map[string]map[string]wireProperty)

	for _, tool := range listRegisteredTools(t) {
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("%s: marshal InputSchema: %v", tool.Name, err)
		}

		var schema wireSchema
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("%s: unmarshal InputSchema: %v", tool.Name, err)
		}

		schemas[tool.Name] = schema.Properties
	}

	for _, page := range docsPages(t) {
		pairs := docsToolParamPair.FindAllStringSubmatch(readDocsPage(t, page), -1)
		for _, pair := range pairs {
			tool, param := pair[1], pair[2]

			props, ok := schemas[tool]
			if !ok {
				t.Errorf("%s pairs %s with %q, but no such tool is registered", page, tool, param)

				continue
			}

			if _, ok := props[param]; !ok {
				t.Errorf("%s says %s takes %q, but its input schema has no such property",
					page, tool, param)
			}
		}
	}
}

// TestResolveRepliesDescription_StatesItsCost pins the one account of
// resolveReplies' cost an MCP client ever sees: the parameter description
// in the tool's own schema. Nothing else reaches the caller — the guide is
// a website, and a caller budgeting round-trips reads the schema.
//
// tg_messages_list and tg_messages_search both take a thread of a channel, and
// replies in the discussion group's messages are looked up there, so both
// describe that lookup. The others keep "extra API call".
func TestResolveRepliesDescription_StatesItsCost(t *testing.T) {
	source, err := os.ReadFile(resolveRepliesSource)
	if err != nil {
		t.Fatalf("read %s: %v", resolveRepliesSource, err)
	}

	decl := getMessagesCapDecl.FindSubmatch(source)
	if decl == nil {
		t.Fatalf("getMessagesMaxIDs is no longer declared in %s — this pin now watches nothing",
			resolveRepliesSource)
	}

	// Terminated deliberately: a bare "per 200" is a prefix of "per 2000",
	// so a description that overstated the chunk tenfold would satisfy the
	// pin meant to catch exactly that.
	perChunk := "per " + string(decl[1]) + " unseen"

	pinned := 0

	for _, tool := range listRegisteredTools(t) {
		if tool.Name != "tg_messages_list" && tool.Name != "tg_messages_search" {
			continue
		}

		pinned++

		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("%s: marshal InputSchema: %v", tool.Name, err)
		}

		var schema wireSchema
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("%s: unmarshal InputSchema: %v", tool.Name, err)
		}

		got := schema.Properties[resolveRepliesParam].Description
		if got == "" {
			t.Fatalf("%s: %s has no description — the caller is told nothing about its cost",
				tool.Name, resolveRepliesParam)
		}

		if !strings.Contains(got, perChunk) {
			t.Errorf("%s: %s is described as %q, which never mentions %q — this tool's "+
				"enrichment costs one request per chunk, and the schema is the only place "+
				"the caller learns it", tool.Name, resolveRepliesParam, got, perChunk)
		}

		if !strings.Contains(got, "discussion group") {
			t.Errorf("%s: %s is described as %q, which leaves out the lookup of a channel's discussion group",
				tool.Name, resolveRepliesParam, got)
		}

		if strings.Contains(got, "extra API call)") {
			t.Errorf("%s: %s still promises a single %q — true before the lookup was chunked, "+
				"and more than that now", tool.Name, resolveRepliesParam, "extra API call")
		}
	}

	if pinned != 2 {
		t.Fatalf("%d of tg_messages_list and tg_messages_search registered — this pin now watches less", pinned)
	}
}

// An operator deletes leftovers by the pattern the page gives.
func TestDocsDownloadTempName_MatchesTheCode(t *testing.T) {
	source, err := os.ReadFile("../../internal/telegram/wrapper.go")
	if err != nil {
		t.Fatalf("reading the wrapper: %v", err)
	}

	match := regexp.MustCompile(`"([^"]+)"\+rand\.Text\(\)\+"([^"]+)"`).FindSubmatch(source)
	if match == nil {
		t.Fatal("the temporary download name is no longer built in wrapper.go")
	}

	pattern := "`" + string(match[1]) + "*" + string(match[2]) + "`"
	if !strings.Contains(readDocsPage(t, docsMessagesPage), pattern) {
		t.Errorf("%s does not name the temporary file as %s", docsMessagesPage, pattern)
	}
}
