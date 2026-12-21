package main

import (
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const toolVersionsFile = "../../.tool-versions"

// lintWorkflows run golangci-lint, and each must read its version from
// .tool-versions, the one file Renovate bumps.
var lintWorkflows = []string{"../../.github/workflows/ci.yml", "../../.github/workflows/pr.yml"}

var (
	toolVersionsLintLine = regexp.MustCompile(`(?m)^golangci-lint\s+(\S+)\s*$`)
	bareLintVersion      = regexp.MustCompile(`^2\.\d+\.\d+$`)
)

// TestToolVersions_PinsGolangciLint pins the shape of the golangci-lint line.
// golangci-lint-action reads it with /^golangci-lint\s+([^\n#]+)/m. A file
// where no line matches makes it install the latest release without failing,
// so CI would go on linting with whatever came out last; a matching value it
// cannot parse fails the step. The version is bare because Renovate's asdf
// manager strips the tag's "v" and compares against what is in the file.
func TestToolVersions_PinsGolangciLint(t *testing.T) {
	lines := toolVersionsLintLine.FindAllStringSubmatch(readDocsPage(t, toolVersionsFile), -1)
	if len(lines) != 1 {
		t.Fatalf("%s has %d golangci-lint lines, want exactly 1", toolVersionsFile, len(lines))
	}

	if version := lines[0][1]; !bareLintVersion.MatchString(version) {
		t.Errorf("%s pins golangci-lint %q, want a bare 2.x.y version", toolVersionsFile, version)
	}
}

type workflowSteps struct {
	Jobs map[string]struct {
		Steps []struct {
			Uses string         `yaml:"uses"`
			With map[string]any `yaml:"with"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// TestLintWorkflows_ReadTheVersionFile makes every golangci-lint-action step
// read .tool-versions. The action prefers a `version` input, and without one a
// golangci-lint requirement in go.mod, over the file, so either would quietly
// become a second home of the version.
func TestLintWorkflows_ReadTheVersionFile(t *testing.T) {
	if strings.Contains(readDocsPage(t, "../../go.mod"), "github.com/golangci/golangci-lint") {
		t.Error("go.mod requires golangci-lint, which golangci-lint-action reads before .tool-versions")
	}

	for _, workflow := range lintWorkflows {
		var parsed workflowSteps

		if err := yaml.Unmarshal([]byte(readDocsPage(t, workflow)), &parsed); err != nil {
			t.Fatalf("parse %s: %v", workflow, err)
		}

		found := 0

		for name, job := range parsed.Jobs {
			for _, step := range job.Steps {
				if !strings.HasPrefix(step.Uses, "golangci/golangci-lint-action@") {
					continue
				}

				found++

				if _, set := step.With["version"]; set {
					t.Errorf("%s job %s sets `version`, which overrides version-file", workflow, name)
				}

				if got := step.With["version-file"]; got != ".tool-versions" {
					t.Errorf("%s job %s reads version-file %v, want .tool-versions", workflow, name, got)
				}
			}
		}

		if found == 0 {
			t.Errorf("%s runs no golangci-lint-action step — this test has stopped checking it", workflow)
		}
	}
}
