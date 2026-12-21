package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const prWorkflowFile = "../../.github/workflows/pr.yml"

type prWorkflow struct {
	Jobs map[string]prJob `yaml:"jobs"`
}

type prJob struct {
	Name     string `yaml:"name"`
	If       string `yaml:"if"`
	Timeout  int    `yaml:"timeout-minutes"` //nolint:tagliatelle // GitHub Actions keys are kebab-case
	Strategy struct {
		Matrix struct {
			Include []map[string]string `yaml:"include"`
		} `yaml:"matrix"`
	} `yaml:"strategy"`
	Steps []prStep `yaml:"steps"`
}

type prStep struct {
	Name            string         `yaml:"name"`
	Uses            string         `yaml:"uses"`
	Run             string         `yaml:"run"`
	With            map[string]any `yaml:"with"`
	ContinueOnError bool           `yaml:"continue-on-error"` //nolint:tagliatelle // GitHub Actions keys are kebab-case
	Timeout         int            `yaml:"timeout-minutes"`   //nolint:tagliatelle // GitHub Actions keys are kebab-case
}

var (
	publishingCommand = regexp.MustCompile(`imagetools|crane|probe-ttlsh\.sh|push-manifest-list\.sh|publish\.sh|blobs/uploads|curl `)
	pushingOutput     = regexp.MustCompile(`push=true|type=image|type=registry`)
)

// publishes reports whether a step pushes from a build or runs one of the
// publishing commands publishingCommand lists. A publishing command missing
// from that list passes unchecked.
func (s prStep) publishes() bool {
	outputs, _ := s.With["outputs"].(string)
	push, _ := s.With["push"].(bool)

	return strings.Contains(outputs, "push=true") || push || publishingCommand.MatchString(s.Run)
}

func readPRWorkflow(t *testing.T) prWorkflow {
	t.Helper()

	var parsed prWorkflow

	if err := yaml.Unmarshal([]byte(readRepoFile(t, prWorkflowFile)), &parsed); err != nil {
		t.Fatalf("parse %s: %v", prWorkflowFile, err)
	}

	return parsed
}

// TestPRWorkflow_BuildChecksKeepTheirRequiredNames pins the two check names
// master's branch protection requires. A renamed job reports under the new
// name while the required one stays pending forever, and a matrix job skipped
// by its own `if` reports one check under the unexpanded `${{ matrix.arch }}`
// name, which blocks the merge the same way.
func TestPRWorkflow_BuildChecksKeepTheirRequiredNames(t *testing.T) {
	workflow := readPRWorkflow(t)

	build, found := workflow.Jobs["build-and-push"]
	if !found {
		t.Fatalf("%s has no build-and-push job", prWorkflowFile)
	}

	if build.Name != "Build (${{ matrix.arch }})" {
		t.Errorf("build-and-push is named %q, so it no longer reports Build (amd64) and Build (arm64)", build.Name)
	}

	arches := make([]string, 0, len(build.Strategy.Matrix.Include))
	for _, leg := range build.Strategy.Matrix.Include {
		arches = append(arches, leg["arch"])
	}

	slices.Sort(arches)

	if !slices.Equal(arches, []string{"amd64", "arm64"}) {
		t.Errorf("build-and-push matrix arches are %v, want [amd64 arm64]", arches)
	}

	for name, job := range workflow.Jobs {
		if len(job.Strategy.Matrix.Include) > 0 && job.If != "" {
			t.Errorf("matrix job %s has a job-level if; a skip reports the unexpanded check name", name)
		}
	}
}

// TestPRWorkflow_PublishingCannotFailABuild pins that publishing to ttl.sh
// cannot turn the required Build checks red. ttl.sh is an anonymous registry
// that goes slow for hours, so every publishing step is bounded by its own
// timeout and carries continue-on-error, and no other step carries it. The
// build itself writes a local layout and pushes nothing, so the push cannot
// rebuild and continue-on-error can only ever hide a failure to publish.
func TestPRWorkflow_PublishingCannotFailABuild(t *testing.T) {
	workflow := readPRWorkflow(t)
	publishingSteps := 0

	for jobName, job := range workflow.Jobs {
		jobPublishes := false

		for _, step := range job.Steps {
			where := jobName + " step " + step.Name

			if strings.HasPrefix(step.Uses, "docker/build-push-action@") {
				outputs, _ := step.With["outputs"].(string)
				if push, _ := step.With["push"].(bool); push || pushingOutput.MatchString(outputs) {
					t.Errorf("%s pushes from the build, so a push failure fails the build", where)
				}
			}

			if !step.publishes() {
				if step.ContinueOnError {
					t.Errorf("%s carries continue-on-error but does not publish", where)
				}

				continue
			}

			publishingSteps++
			jobPublishes = true

			if !step.ContinueOnError {
				t.Errorf("%s publishes without continue-on-error", where)
			}

			if step.Timeout == 0 {
				t.Errorf("%s publishes without its own timeout-minutes", where)
			}
		}

		if jobPublishes && job.Timeout == 0 {
			t.Errorf("job %s publishes without timeout-minutes", jobName)
		}
	}

	if publishingSteps == 0 {
		t.Fatal("no step publishes — this test has stopped checking anything")
	}

	assertMandatoryBuild(t, workflow.Jobs["build-and-push"])
}

func assertMandatoryBuild(t *testing.T, build prJob) {
	t.Helper()

	idx := slices.IndexFunc(build.Steps, func(step prStep) bool { return step.Name == "Build" })
	if idx < 0 {
		t.Fatal("build-and-push has no step named Build")
	}

	step := build.Steps[idx]

	if !strings.HasPrefix(step.Uses, "docker/build-push-action@") || step.ContinueOnError {
		t.Error("the Build step must run docker/build-push-action and fail its job when the build fails")
	}
}
