package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
)

// hackRun is one run of a hack/ script against stubbed commands.
type hackRun struct {
	exitCode int
	output   string
	ghOutput string
	calls    int
}

// runHackScript runs hack/<script> under bash with each stub as an executable
// first on PATH. A stub appends a line to $STUB_CALLS when it runs, so calls
// counts every stub invocation.
func runHackScript(t *testing.T, script string, stubs map[string]string, env []string, args ...string) hackRun {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("the hack/ scripts run on Linux runners")
	}

	for _, tool := range []string{"bash", "timeout", "seq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}

	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	calls := filepath.Join(dir, "calls")
	ghOutput := filepath.Join(dir, "github-output")

	if err := os.Mkdir(bin, 0o750); err != nil {
		t.Fatal(err)
	}

	for name, body := range stubs {
		stub := "#!/usr/bin/env bash\necho \"$0 $*\" >> \"${STUB_CALLS}\"\n" + body + "\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(stub), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "bash", append([]string{"../../hack/" + script}, args...)...)
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"STUB_CALLS="+calls,
		"GITHUB_OUTPUT="+ghOutput,
		"GITHUB_STEP_SUMMARY=",
		"PUBLISH_STATUS_DIR="+filepath.Join(dir, "status"),
	)
	cmd.Env = append(cmd.Env, env...)

	out, err := cmd.CombinedOutput()

	run := hackRun{output: string(out)}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		run.exitCode = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("run %s: %v", script, err)
	}

	recorded, _ := os.ReadFile(ghOutput)
	run.ghOutput = string(recorded)

	stubCalls, _ := os.ReadFile(calls)
	run.calls = strings.Count(string(stubCalls), "\n")

	return run
}

// cutAtTimeout stands in for timeout(1) cutting a command off: it runs the
// command and answers 124. A real limit would race the command's own start on
// a loaded machine. Any other options answer 125, which reads as a refusal.
const cutAtTimeout = `[[ "$1 $2" == "--kill-after=10 7" ]] || exit 125; shift 2; "$@"; exit 124`

// failOnce fails the first time it runs and succeeds after that.
const failOnce = `[[ -e "${STUB_CALLS}.once" ]] && exit 0; touch "${STUB_CALLS}.once"; exit 3`

// answerOnSecondTry gets no answer the first time and a 202 after that.
const answerOnSecondTry = `[[ -e "${STUB_CALLS}.once" ]] && { printf 202; exit 0; }; touch "${STUB_CALLS}.once"; printf 000`

// The retry knobs are zeroed so a retry does not sleep.
var publishFastRetry = []string{
	"PUBLISH_ATTEMPTS=2",
	"PUBLISH_RETRY_DELAY=0",
	"PUBLISH_RETRY_JITTER=0",
	"PUBLISH_PROBE_DELAY=0",
}

// TestPublishScript_ReportsOutcomesInsteadOfFailing pins publish.sh's
// contract: whatever the registry does, the script exits 0 and names the
// outcome, so a slow or refusing ttl.sh never turns a check red.
func TestPublishScript_ReportsOutcomesInsteadOfFailing(t *testing.T) {
	cases := []struct {
		name, push, curl, status string
		timeout                  string
		env                      []string
		calls                    int
	}{
		{name: "published", push: "exit 0", status: "published", calls: 1},
		{
			name: "slow", push: "exit 0", timeout: cutAtTimeout, status: "failed:slow",
			env: []string{"PUBLISH_ATTEMPTS=1", "PUBLISH_ATTEMPT_TIMEOUT=7"}, calls: 2,
		},
		// Two pushes and the upload probe between them.
		{name: "refused twice", push: "exit 3", curl: "printf 202", status: "failed:refused", calls: 3},
		{name: "retry recovers", push: failOnce, curl: "printf 202", status: "published", calls: 3},
		// The probe twice, then no second push: ttl.sh stopped taking uploads.
		{name: "registry stopped taking uploads", push: "exit 3", curl: "printf 503", status: "failed:refused", calls: 3},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubs := map[string]string{"pushcmd": tc.push, "curl": tc.curl}
			if tc.timeout != "" {
				stubs["timeout"] = tc.timeout
			}

			run := runHackScript(t, "publish.sh", stubs, append(publishFastRetry, tc.env...), "ttl.sh/mcp-tg", "pushcmd")

			if run.exitCode != 0 {
				t.Errorf("exit %d, want 0:\n%s", run.exitCode, run.output)
			}

			if want := "status=" + tc.status + "\n"; run.ghOutput != want {
				t.Errorf("GITHUB_OUTPUT = %q, want %q", run.ghOutput, want)
			}

			if run.calls != tc.calls {
				t.Errorf("stubs ran %d times, want %d:\n%s", run.calls, tc.calls, run.output)
			}
		})
	}
}

// TestPublishScript_MissingCommandIsNotAnOutcome pins the one failure that
// does fail the step: nothing could be attempted, so no status is written
// and the caller records failed:error.
func TestPublishScript_MissingCommandIsNotAnOutcome(t *testing.T) {
	run := runHackScript(t, "publish.sh", nil, nil, "ttl.sh/mcp-tg", "no-such-command")

	if run.exitCode != 127 || run.ghOutput != "" || !strings.Contains(run.output, "no-such-command is not installed") {
		t.Errorf("exit %d with GITHUB_OUTPUT %q and output %q, want 127, no status and the not-installed error",
			run.exitCode, run.ghOutput, run.output)
	}
}

// TestProbeScript_DecidesWhetherToPublish pins probe-ttlsh.sh: only a 202 to
// starting an upload means publish, and a failed probe is retried once.
func TestProbeScript_DecidesWhetherToPublish(t *testing.T) {
	cases := []struct {
		curl, want string
		calls      int
	}{
		{curl: "printf 202", want: "publish=true\n", calls: 1},
		{curl: "printf 000; exit 28", want: "publish=false\n", calls: 2},
		{curl: answerOnSecondTry, want: "publish=true\n", calls: 2},
	}

	for _, tc := range cases {
		run := runHackScript(t, "probe-ttlsh.sh", map[string]string{"curl": tc.curl}, []string{"PROBE_RETRY_DELAY=0"})

		if run.exitCode != 0 || run.ghOutput != tc.want || run.calls != tc.calls {
			t.Errorf("curl %q: exit %d, GITHUB_OUTPUT %q, %d calls; want exit 0, %q, %d calls",
				tc.curl, run.exitCode, run.ghOutput, run.calls, tc.want, tc.calls)
		}
	}
}

// TestPublishStatusScript_SettlesOneWord pins how publish-status.sh folds the
// probe's answer, the push step's status and the read-back into one word.
func TestPublishStatusScript_SettlesOneWord(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{args: []string{"amd64", "false", ""}, want: "skipped:probe"},
		{args: []string{"amd64", "true", ""}, want: "failed:error"},
		{args: []string{"amd64", "true", "skipped:probe"}, want: "failed:error"},
		{args: []string{"amd64", "true", "published"}, want: "published"},
		{args: []string{"amd64", "true", "failed:slow"}, want: "failed:slow"},
		{args: []string{"amd64", "true", "failed:refused"}, want: "failed:refused"},
		{args: []string{"manifest", "true", "published", "failure"}, want: "failed:unverified"},
		{args: []string{"manifest", "true", "published", "success"}, want: "published"},
	}

	for _, tc := range cases {
		run := runHackScript(t, "publish-status.sh", nil, nil, append([]string{"record"}, tc.args...)...)

		if want := "status=" + tc.want + "\n"; run.exitCode != 0 || run.ghOutput != want {
			t.Errorf("record %q: exit %d, GITHUB_OUTPUT %q; want exit 0, %q", tc.args, run.exitCode, run.ghOutput, want)
		}
	}

	run := runHackScript(t, "publish-status.sh", nil, nil, "describe", "$(touch pwned)")
	if !strings.HasPrefix(run.output, "not recorded") {
		t.Errorf("describe of a word outside the vocabulary printed %q, want the not-recorded sentence", run.output)
	}
}

// TestPushManifestListScript_AssemblesEveryDigest pins push-manifest-list.sh:
// one imagetools call naming every per-arch digest under the tag, and a clear
// failure when the digests were never downloaded.
func TestPushManifestListScript_AssemblesEveryDigest(t *testing.T) {
	empty := t.TempDir()

	run := runHackScript(t, "push-manifest-list.sh", map[string]string{"docker": "exit 0"}, nil,
		"ttl.sh/mcp-tg", empty, "pr-1-1d")
	if run.exitCode == 0 || run.calls != 0 || !strings.Contains(run.output, "re-run the whole workflow") {
		t.Errorf("no digests: exit %d, %d docker calls, output %q; want a failure before docker", run.exitCode, run.calls, run.output)
	}

	digests := t.TempDir()
	for _, digest := range []string{"aa", "bb"} {
		if err := os.WriteFile(filepath.Join(digests, digest), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	run = runHackScript(t, "push-manifest-list.sh", map[string]string{"docker": `echo "docker $*"`}, nil,
		"ttl.sh/mcp-tg", digests, "pr-1-1d")

	const want = "docker buildx imagetools create --tag ttl.sh/mcp-tg:pr-1-1d ttl.sh/mcp-tg@sha256:aa ttl.sh/mcp-tg@sha256:bb"
	if run.ghOutput != "status=published\n" || !strings.Contains(run.output, want) {
		t.Errorf("GITHUB_OUTPUT %q, output %q; want status=published and %q", run.ghOutput, run.output, want)
	}
}
