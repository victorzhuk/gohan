"""Plain-text structural tests for the CI workflows, the justfile, and the
live engine provisioning tool."""
import json
import os
import pathlib
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

TOOLS = pathlib.Path(__file__).resolve().parent
if str(TOOLS) not in sys.path:
    sys.path.insert(0, str(TOOLS))

import live_engines

ROOT = pathlib.Path(__file__).resolve().parent.parent
PRODUCER = ROOT / "tools" / "spec_legs.py"
CONSUMER = ROOT / "tools" / "spec_coverage.py"

FIXTURE_COVERED = "fixture.spec-leg-covered"
FIXTURE_M4 = "fixture.spec-leg-m4-row"

COVERAGE_LEGS = [
    "go test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/otel test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/mcp test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/openfeature test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/openai test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/anthropic test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/eino test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/httpapi test -json -short -p 2 -timeout 10m ./...",
    "go -C adapter/adkgo test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/docker test -json -short -p 2 -timeout 10m ./...",
    "go -C adapter/e2b test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/jev test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/cel test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/lispico test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/langfuse test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/agui test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/postgres test -json -short -p 2 -timeout 2m ./...",
    "go -C adapter/redis test -json -short -p 2 -timeout 2m ./...",
    "go -C examples test -json -short -p 2 -timeout 2m ./...",
]

GATE_LEGS = [
    line if not line.startswith("go -C adapter/postgres ") and not line.startswith("go -C adapter/redis ")
    else line.replace("-timeout 2m ./...", "-timeout 10m -tags full ./...")
    for line in COVERAGE_LEGS
]

FAKE_GO = """\
#!/bin/sh
printf '%s\\n' "go $*" >> "$SPEC_LEGS_ARGV"
dir=.
[ "$1" = "-C" ] && { dir=$2; shift 2; }
case "$dir" in .) leg=root ;; *) leg=$dir ;; esac
[ "$leg" = "${SPEC_LEGS_FAIL:-}" ] && exit 1
if [ "$leg" = "${SPEC_LEGS_MISSING:-}" ]; then
  echo "go: cannot change dir to $dir: no such file or directory" >&2
  exit 2
fi
[ "$leg" = root ] && printf '{"Action":"run","Package":"example.com/legs","Test":"TestLegs/fixture.spec-leg-covered"}\\n{"Action":"pass","Package":"example.com/legs","Test":"TestLegs/fixture.spec-leg-covered"}\\n'
exit 0
"""

INTERRUPT_GO = """\
#!/bin/sh
printf '%s\\n' "go $*" >> "$SPEC_LEGS_ARGV"
echo $$ > "$SPEC_LEGS_GO_PID"
grep '^SigBlk:' /proc/self/status >> "$SPEC_LEGS_SIGBLK"
[ "$1" = "-C" ] && exit 0
sh -c 'echo $$ > "$SPEC_LEGS_DESCENDANT"; grep "^SigBlk:" /proc/self/status >> "$SPEC_LEGS_SIGBLK"; : > "$SPEC_LEGS_READY"; sleep 30' &
wait
"""

API_CHECK_GO = """\
#!/bin/sh
printf '%s\\n' "go $*" >> "$API_CHECK_ARGV"
case " $* " in
  *" ./tools/apigencheck "*|*" ./tools/apigencheck") exit 0 ;;
esac
case " $* " in
  *" api-baseline "*)
    dir= tag= prev=
    for a in "$@"; do
      case "$prev" in
        --dir) dir=$a ;;
        --tag) tag=$a ;;
      esac
      prev=$a
    done
    for pair in $API_CHECK_BASELINES; do
      case "$pair" in
        "$dir"=*) printf '%s\\n' "${pair#*=}" ;;
      esac
    done
    exit 0 ;;
  *" ./tools/apicheck "*)
    exit 0 ;;
esac
exit 0
"""


def workflow_jobs(text):
    """Map job name to a list of step texts (first line plus indented body)."""
    jobs = {}
    current = None
    for line in text.splitlines():
        m = re.match(r"^  ([A-Za-z][\w-]*):$", line)
        if m:
            current = m.group(1)
            jobs.setdefault(current, [])
            continue
        if current is None:
            continue
        if line.startswith("      - "):
            jobs[current].append(line[8:])
        elif line.startswith("        ") and jobs[current]:
            jobs[current][-1] += "\n" + line[8:]
    return jobs


def raw_block(text, name):
    """Raw lines of one top-level workflow job, indented bodies included."""
    lines = text.splitlines()
    start = None
    for i, line in enumerate(lines):
        if line == f"  {name}:":
            start = i
            break
    if start is None:
        raise AssertionError(f"block {name} not found")
    for j in range(start + 1, len(lines)):
        if re.match(r"^  \S", lines[j]):
            return "\n".join(lines[start:j])
    return "\n".join(lines[start:])


def justfile_recipe(text, name):
    """Raw lines of one justfile recipe, from header through indented body."""
    lines = text.splitlines()
    start = None
    for i, line in enumerate(lines):
        if ":=" not in line and re.match(rf"^{re.escape(name)}(?:\s[^:]*)?:", line):
            start = i
            break
    if start is None:
        raise AssertionError(f"recipe {name} not found")
    end = start + 1
    while end < len(lines) and (not lines[end] or lines[end].startswith((" ", "\t"))):
        end += 1
    return "\n".join(lines[start:end]).rstrip("\n")


def justfile_recipes(text):
    """Map recipe name to its body lines, parsed as plain text."""
    recipes = {}
    current = None
    for line in text.splitlines():
        if not line.startswith((" ", "\t", "#")) and ":=" not in line:
            m = re.match(r"^([A-Za-z_][\w-]*)(?:\s[^:]*)?:", line)
            if m:
                current = m.group(1)
                recipes.setdefault(current, [])
                continue
        if current is not None and line.startswith((" ", "\t")) and line.strip():
            recipes[current].append(line.strip())
    return recipes


def module_legs(cmds):
    """Module directories of `go [-C dir] test` legs; the root module is '.'."""
    legs = set()
    for line in cmds:
        m = re.search(r"\bgo(?: -C (\S+))? test\b", line)
        if m:
            legs.add(m.group(1) or ".")
    return legs


class WorkflowsTest(unittest.TestCase):
    def setUp(self):
        self.ci = (ROOT / ".github" / "workflows" / "ci.yml").read_text()
        self.perf = (ROOT / ".github" / "workflows" / "performance.yml").read_text()
        self.live = (ROOT / ".github" / "workflows" / "live.yml").read_text()
        self.justfile = (ROOT / "justfile").read_text()

    def test_release_verify_checkout_fetches_tags(self):
        steps = workflow_jobs(self.ci)["release-verify"]
        checkouts = [s for s in steps if s.startswith("uses: actions/checkout")]
        self.assertTrue(checkouts)
        self.assertTrue(any("fetch-depth: 0" in s for s in checkouts), checkouts)

    def test_performance_gating_steps_have_timeouts(self):
        for name, text in (("ci.yml", self.ci), ("performance.yml", self.perf)):
            for job, steps in workflow_jobs(text).items():
                for step in steps:
                    gates = any(k in step for k in ("performance_gate", "loadgate", "bench-gate"))
                    if not gates:
                        continue
                    self.assertRegex(step, r"(?m)^timeout-minutes: \d+$",
                                     f"{name} job {job} gating step lacks timeout: {step}")

    def test_ci_bench_job_identity_inputs_and_strictness(self):
        self.assertTrue(self.ci.startswith("name: ci"), self.ci[:80])
        block = raw_block(self.ci, "bench")
        self.assertIn("if: github.event_name == 'pull_request'", block)
        stripped = [line.strip() for line in block.splitlines()]
        self.assertIn("- run: just bench", stripped)
        mergebase = stripped.index("- id: mergebase")
        self.assertEqual(
            stripped[mergebase:mergebase + 5],
            [
                "- id: mergebase",
                "run: |",
                'base=$(git merge-base "origin/$GITHUB_BASE_REF" HEAD)',
                'test -n "$base"',
                'echo "base=$base" >> "$GITHUB_OUTPUT"',
            ],
            stripped,
        )
        self.assertIn(
            'run: just bench-gate "${{ steps.mergebase.outputs.base }}"'
            ' "${{ github.sha }}"',
            stripped,
        )
        self.assertNotIn("--latency", block)
        gate_recipe = justfile_recipe(self.justfile, "bench-gate")
        commands = justfile_recipes(self.justfile)["bench-gate"]
        self.assertEqual(
            commands,
            [
                'go run ./tools/performance_gate.go --base "${1:-HEAD~1}" --head "${2:-HEAD}"'
                " --baselines core/performance_baselines.json",
                "go run ./tools/loadgate",
            ],
            commands,
        )
        self.assertNotIn("--latency", gate_recipe)

    def test_performance_gate_job_identity_inputs_and_strictness(self):
        self.assertTrue(self.perf.startswith("name: performance"), self.perf[:80])
        block = raw_block(self.perf, "gate")
        self.assertIn("runs-on: ubuntu-latest", block)
        steps = workflow_jobs(self.perf)["gate"]
        mergebase = [s for s in steps if s.startswith("id: mergebase")]
        self.assertEqual(len(mergebase), 1, steps)
        self.assertIn(
            'run: echo "base=$(git merge-base "origin/${{ github.base_ref }}" HEAD)" >> "$GITHUB_OUTPUT"',
            mergebase[0],
        )
        gate_steps = [s for s in steps if "performance_gate.go" in s]
        self.assertEqual(len(gate_steps), 1, steps)
        self.assertIn("--baselines core/performance_baselines.json", gate_steps[0])
        self.assertIn('--base "${{ steps.mergebase.outputs.base }}"', gate_steps[0])
        self.assertIn('--head "${{ github.sha }}"', gate_steps[0])
        self.assertIn("--latency", gate_steps[0])
        self.assertEqual(
            [s for s in steps if "loadgate" in s],
            ["name: load gate\ntimeout-minutes: 10\nrun: go run ./tools/loadgate --latency"],
            steps,
        )

    def test_spec_job_installs_python_before_use(self):
        stripped = [line.strip() for line in raw_block(self.ci, "spec").splitlines()]
        self.assertIn("- uses: actions/setup-python@v7.1.0", stripped)
        setup = stripped.index("- uses: actions/setup-python@v7.1.0")
        self.assertEqual(stripped[setup + 1], "with:", stripped[setup:setup + 3])
        self.assertEqual(stripped[setup + 2], "python-version: '3.12'")
        first_spec = None
        for i, line in enumerate(stripped):
            if line == "- run: just spec":
                first_spec = i
                break
        self.assertIsNotNone(first_spec, stripped)
        self.assertLess(setup, first_spec, stripped)

    def test_ci_lint_job_installs_just_and_runs_just_lint(self):
        steps = workflow_jobs(self.ci)["lint"]
        installs = [s for s in steps if s.startswith("uses: golangci/golangci-lint-action@v9.3.0")]
        self.assertEqual(len(installs), 1, steps)
        self.assertIn("version: v2.14.0", installs[0])
        self.assertIn("install-only: true", installs[0])
        setup = [i for i, s in enumerate(steps) if s.startswith("uses: extractions/setup-just@v4")]
        self.assertEqual(len(setup), 1, steps)
        self.assertIn("just-version: '1.60.0'", steps[setup[0]])
        lint = [i for i, s in enumerate(steps) if s == "run: just lint"]
        self.assertEqual(len(lint), 1, steps)
        self.assertLess(setup[0], lint[0], steps)
        self.assertFalse(any(s.startswith("run: golangci-lint run") for s in steps), steps)

    def test_ci_test_job_builds_before_tests(self):
        steps = workflow_jobs(self.ci)["test"]
        build = [i for i, s in enumerate(steps) if s.startswith("run: just build")]
        self.assertEqual(len(build), 1, steps)
        self.assertRegex(steps[build[0]], r"(?m)^timeout-minutes: \d+$", steps)
        tests = [i for i, s in enumerate(steps) if "just test-race" in s]
        self.assertEqual(len(tests), 1, steps)
        self.assertLess(build[0], tests[0], steps)

    def test_justfile_build_recipe_targets_every_workspace_module(self):
        block = justfile_recipe(self.justfile, "build")
        self.assertIn('modfmt := "{{.Dir}}"', self.justfile)
        self.assertIn("go list -m -f '{{modfmt}}'", block)
        self.assertIn("empty module inventory", block)
        self.assertEqual(block.count('go -C "$dir" build -p 2 ./...'), 1, block)
        self.assertNotIn("go test", block)
        self.assertNotIn("tag", block)

    def test_race_module_legs_match_test_and_include_redis(self):
        recipes = justfile_recipes(self.justfile)
        test_legs = module_legs(recipes["test"])
        race_legs = module_legs(recipes["test-race"])
        self.assertTrue(race_legs)
        self.assertIn("adapter/redis", race_legs)
        self.assertEqual(test_legs, race_legs)
        race_lines = [c for c in recipes["test-race"] if re.search(r"\bgo(?: -C \S+)? test\b", c)]
        self.assertEqual(len(race_lines), len(race_legs), recipes["test-race"])
        for line in race_lines:
            self.assertIn("-p 2 -parallel 2", line)
        self.assertIn("export GOMAXPROCS=2", justfile_recipe(self.justfile, "test-race"))

    def test_api_check_recipe(self):
        if shutil.which("just") is None:
            self.fail("just must be on PATH to run the justfile caller test")
        with tempfile.TemporaryDirectory() as tmp:
            work = pathlib.Path(tmp)
            shutil.copy(ROOT / "justfile", work / "justfile")
            (work / "go.mod").write_text("module example.com/root\n\ngo 1.27\n")
            adapter = work / "adapter" / "x"
            adapter.mkdir(parents=True)
            (adapter / "go.mod").write_text("module example.com/root/adapter/x\n\ngo 1.27\n")
            bin_dir = work / "bin"
            bin_dir.mkdir()
            fake = bin_dir / "go"
            fake.write_text(API_CHECK_GO)
            fake.chmod(0o755)
            argv_log = work / "argv.log"
            env = dict(os.environ)
            env["PATH"] = f"{bin_dir}{os.pathsep}{env.get('PATH', '')}"
            env["API_CHECK_ARGV"] = str(argv_log)
            env["API_CHECK_BASELINES"] = ".=v0.4.2 adapter/x=adapter/x/v0.1.0"

            def run_api_check(**overrides):
                argv_log.unlink(missing_ok=True)
                return subprocess.run(
                    ["just", "api-check"],
                    env=dict(env, **overrides), cwd=work,
                    capture_output=True, text=True, timeout=120,
                )

            out = run_api_check()
            self.assertEqual(out.returncode, 0, out.stderr)
            log = argv_log.read_text()
            self.assertIn("apicheck -dir adapter/x -tag adapter/x/v0.1.0", log)
            self.assertIn("apicheck -dir . -tag v0.4.2", log)

            out = run_api_check(API_CHECK_BASELINES="")
            self.assertNotEqual(out.returncode, 0, out.stderr)
            self.assertIn("no module was compared against a baseline", out.stderr)

            out = run_api_check(RELEASE_TAG="v0.4.3")
            self.assertEqual(out.returncode, 0, out.stderr)
            self.assertIn("api-baseline --dir . --tag v0.4.3", argv_log.read_text())

    def test_ci_keeps_every_push_run_and_cancels_superseded_pull_requests(self):
        block = self.ci.split("concurrency:", 1)[1].split("jobs:", 1)[0]
        groups = [line for line in block.splitlines() if line.strip().startswith("group:")]
        self.assertEqual(len(groups), 1, block)
        self.assertIn("github.event_name == 'push' && github.sha", groups[0])
        self.assertIn("cancel-in-progress: ${{ github.event_name == 'pull_request' }}", block)

    def test_performance_cancels_superseded_pull_requests(self):
        head = self.perf.split("jobs:", 1)[0]
        self.assertIn("group: ${{ github.workflow }}-${{ github.ref }}", head)
        self.assertIn("cancel-in-progress: true", head)

    def test_ci_jobs_have_deadlines(self):
        jobs = workflow_jobs(self.ci)
        for job in ("spec", "lint", "test", "security", "api-check", "release-verify", "bench"):
            self.assertIn(job, jobs, self.ci)
            self.assertRegex(
                raw_block(self.ci, job),
                r"(?m)^    timeout-minutes: \d+$",
                f"ci.yml job {job} lacks a job deadline",
            )

    def test_live_jobs_have_deadlines(self):
        jobs_section = self.live.split("\njobs:\n", 1)[1]
        jobs = workflow_jobs(jobs_section)
        self.assertTrue(jobs)
        for job in jobs:
            self.assertRegex(
                raw_block(jobs_section, job),
                r"(?m)^    timeout-minutes: \d+$",
                f"live.yml job {job} lacks a job deadline",
            )

    def test_justfile_full_and_lint_flags(self):
        recipes = justfile_recipes(self.justfile)
        full = recipes["test-full"]
        self.assertIn("go -C examples test -timeout 10m -tags full -p 2 ./...", full)
        self.assertNotIn("go test -timeout 10m -tags full -p 2 ./...", full)
        lint_redis = recipes["lint-redis"]
        self.assertIn('golangci-lint run -c ../../.golangci.yml ./... "$@"', lint_redis)
        lint = recipes["lint"]
        self.assertIn('(cd examples && golangci-lint run -c .golangci.yml --build-tags full ./... "$@")', lint)

    def test_performance_is_read_only_and_bounded(self):
        head = self.perf.split("jobs:", 1)[0]
        self.assertIn("permissions:", head)
        self.assertIn("contents: read", head)
        self.assertRegex(raw_block(self.perf, "gate"), r"(?m)^    timeout-minutes: 35$")

    def test_spec_recipe_orders_types_ledger_gate(self):
        header = justfile_recipe(self.justfile, "spec").splitlines()[0]
        refs = header.split(":", 1)[1].split()
        self.assertEqual(refs, ["spec-types", "spec-ledger", "spec-gate"])

    def test_spec_ledger_recipe_checks_provenance_and_overview(self):
        cmds = "\n".join(justfile_recipes(self.justfile)["spec-ledger"])
        self.assertIn("tools/spec_coverage.py", cmds)
        self.assertIn("--check-provenance", cmds)
        self.assertIn("--check-overview", cmds)
        self.assertIn("--overview docs/overview.md", cmds)

    def test_spec_gate_recipe_defaults_to_m4(self):
        self.assertIn('spec-gate gate="M4":', self.justfile)
        self.assertIn("spec-coverage *args:", self.justfile)
        self.assertNotIn("M0.5", self.justfile)
        coverage = justfile_recipe(self.justfile, "spec-coverage")
        gate = justfile_recipe(self.justfile, "spec-gate")
        self.assertNotIn("go test", coverage)
        self.assertNotIn("go test", gate)
        self.assertIn('"$@"', coverage)
        self.assertNotIn("*args", gate)
        self.assertIn('--gate "${1:-M4}"', gate)

    def only_step(self, steps, marker, workflow, job):
        found = [i for i, s in enumerate(steps) if marker in s]
        self.assertEqual(len(found), 1, f"{workflow} job {job}: {steps}")
        return found[0]

    def test_engine_legs_run_between_provisioning_and_teardown(self):
        def runs_engine_leg(step):
            return any(
                line.split()[:4] == ["go", "-C", "examples", "test"]
                for line in step.splitlines()
            )

        cases = (
            ("ci.yml", self.ci, "spec", lambda step: step == "run: just spec"),
            ("live.yml", self.live, "live-engine", runs_engine_leg),
        )
        for workflow, text, job, is_leg in cases:
            with self.subTest(workflow=workflow):
                steps = workflow_jobs(text)[job]
                up = self.only_step(steps, "live_engines.py up", workflow, job)
                down = self.only_step(steps, "live_engines.py down", workflow, job)
                self.assertIn('--env "$GITHUB_ENV"', steps[up], steps)
                self.assertRegex(steps[up], r"(?m)^timeout-minutes: \d+$", steps)
                self.assertIn("if: always()", steps[down], steps)
                legs = [i for i, s in enumerate(steps) if is_leg(s)]
                self.assertTrue(legs, steps)
                for leg in legs:
                    self.assertLess(up, leg, steps)
                    self.assertLess(leg, down, steps)


class ReleaseWorkflowTest(unittest.TestCase):
    def setUp(self):
        self.text = (ROOT / ".github" / "workflows" / "release.yml").read_text()
        self.ci = (ROOT / ".github" / "workflows" / "ci.yml").read_text()

    def test_release_triggers_only_on_version_tags(self):
        self.assertTrue(self.text.startswith("name: release"), self.text[:80])
        head = self.text.split("jobs:", 1)[0]
        self.assertNotIn("pull_request", head)
        self.assertNotIn("workflow_dispatch", head)
        self.assertIn("tags:", head)
        self.assertIn("- 'v*'", head)
        self.assertIn("- 'adapter/*/v*'", head)

    def test_concurrency_serializes_one_tag_without_cancellation(self):
        block = self.text.split("concurrency:", 1)[1].split("jobs:", 1)[0]
        self.assertIn("group: release-${{ github.ref }}", block)
        self.assertIn("cancel-in-progress: false", block)

    def test_verify_job_is_read_only_and_checks_ci(self):
        block = raw_block(self.text, "verify")
        self.assertIn("contents: read", block)
        self.assertIn("actions: read", block)
        self.assertNotIn("contents: write", block)
        self.assertRegex(block, r"(?m)^    timeout-minutes: \d+$")
        self.assertIn("outputs:", block)
        self.assertIn("git rev-parse HEAD", block)
        self.assertIn("on-master --sha", block)
        self.assertIn("GOWORK=off go build -p 2 ./...", block)
        self.assertIn("just api-check", block)
        self.assertIn("witness --tag", block)
        self.assertIn("ci-gate --sha", block)
        self.assertIn("notes --tag", block)
        self.assertIn("notes_digest:", block)
        self.assertNotIn("release create", block)

    def test_publisher_needs_verify_and_holds_write(self):
        publish = raw_block(self.text, "publish")
        self.assertIn("needs: verify", publish)
        self.assertIn("contents: write", publish)
        self.assertIn("actions: read", publish)
        self.assertRegex(publish, r"(?m)^    timeout-minutes: \d+$")
        self.assertIn("needs.verify.outputs.sha", publish)
        self.assertIn("git rev-parse HEAD", publish)
        self.assertIn("remote-sha --tag", publish)
        self.assertIn("sha256sum notes.txt", publish)
        self.assertIn("needs.verify.outputs.notes_digest", publish)
        self.assertIn("ci-gate --sha", publish)
        self.assertIn("accept --tag", publish)

    def test_publisher_creates_release_only_after_decision(self):
        publish = raw_block(self.text, "publish")
        self.assertIn("if: steps.decision.outputs.action == 'create'", publish)
        self.assertIn(
            'gh release create "$TAG" --verify-tag --target "${{ steps.identity.outputs.sha }}" --latest --notes-file notes.txt',
            publish,
        )
        self.assertIn(
            'gh release create "$TAG" --verify-tag --target "${{ steps.identity.outputs.sha }}" --latest=false --notes-file notes.txt',
            publish,
        )
        self.assertIn('if [ "$action" != noop ]', publish)
        self.assertIn("GH_TOKEN: ${{ github.token }}", publish)

    def test_publication_never_moves_a_tag(self):
        self.assertNotIn("git push", self.text)
        self.assertNotRegex(self.text, r"git tag (-f|--delete|-d )")
        self.assertNotIn("--force", self.text)

    def test_release_steps_bound_one_budget_each(self):
        steps = workflow_jobs(self.text)["verify"]

        docker_steps = [s for s in steps if "fetch-apk-cache.sh" in s]
        self.assertEqual(len(docker_steps), 1, steps)
        self.assertIn(
            "if: steps.kind.outputs.kind == 'root' || startsWith(env.TAG, 'adapter/docker/')",
            docker_steps[0],
        )

        def budget(marker):
            found = [s for s in steps if marker in s]
            self.assertEqual(len(found), 1, steps)
            match = re.search(r"(?m)^timeout-minutes: (\d+)$", found[0])
            self.assertIsNotNone(match, found[0])
            return int(match.group(1)), found[0]

        build_budget, build = budget("GOWORK=off go build -p 2 ./...")
        self.assertGreaterEqual(build_budget, 10)
        self.assertNotIn("just api-check", build)
        self.assertNotIn("witness", build)
        witness_budget, witness = budget("witness --tag")
        self.assertGreaterEqual(witness_budget, 25)
        self.assertNotIn("just api-check", witness)
        api_budget, api = budget("just api-check")
        self.assertGreaterEqual(api_budget, 70)
        self.assertNotIn("go build", api)
        self.assertNotIn("witness", api)


def docker_result(returncode, stdout="", stderr=""):
    return subprocess.CompletedProcess(["docker"], returncode, stdout, stderr)


def compact_labels(labels):
    return json.dumps(labels, separators=(",", ":"))


class LiveEnginesTest(unittest.TestCase):
    def test_timed_out_start_discards_its_own_container(self):
        calls = []

        def fake_docker(*argv, timeout=None):
            calls.append((argv, timeout))
            if argv[0] == "run":
                raise live_engines.EngineError("docker run timed out")
            if argv[0] == "inspect":
                return docker_result(0, compact_labels({live_engines.INVOCATION_LABEL: "inv1"}))
            return docker_result(0, "id\n")

        started = []
        with mock.patch.object(live_engines, "docker", fake_docker):
            with self.assertRaises(live_engines.EngineError):
                live_engines.start_engines(started, "inv1")
        self.assertEqual(started, [])
        self.assertEqual([argv[0] for argv, _ in calls], ["run", "inspect", "rm"])
        self.assertEqual(calls[0][1], live_engines.START_TIMEOUT_SECONDS)
        self.assertEqual(calls[1][0][-1], live_engines.PINS["kafka"]["container"])
        self.assertEqual(calls[1][1], live_engines.INSPECT_TIMEOUT_SECONDS)
        self.assertEqual(calls[2][0], ("rm", "-f", live_engines.PINS["kafka"]["container"]))

    def test_timed_out_start_leaves_another_invocations_container(self):
        kinds = []

        def fake_docker(*argv, timeout=None):
            kinds.append(argv[0])
            if argv[0] == "run":
                raise live_engines.EngineError("docker run timed out")
            return docker_result(0, compact_labels({live_engines.INVOCATION_LABEL: "someone-else"}))

        with mock.patch.object(live_engines, "docker", fake_docker):
            with self.assertRaises(live_engines.EngineError):
                live_engines.start_engines([], "inv1")
        self.assertEqual(kinds, ["run", "inspect"])

    def test_timed_out_start_waits_out_a_late_container(self):
        kinds = []

        def fake_docker(*argv, timeout=None):
            kinds.append(argv[0])
            if argv[0] == "inspect":
                if kinds.count("inspect") < 3:
                    return docker_result(1, "", f"Error: No such object: {argv[-1]}")
                return docker_result(0, compact_labels({live_engines.INVOCATION_LABEL: "inv1"}))
            return docker_result(0, "id\n")

        with mock.patch.object(live_engines, "docker", fake_docker), \
                mock.patch.object(live_engines.time, "sleep", lambda _seconds: None):
            live_engines.discard_timed_out_start(live_engines.PINS["kafka"]["container"], "inv1")
        self.assertEqual(kinds, ["inspect", "inspect", "inspect", "rm"])

    def test_timed_out_start_without_a_container_ends_without_removal(self):
        kinds = []

        def fake_docker(*argv, timeout=None):
            kinds.append(argv[0])
            if argv[0] == "inspect":
                return docker_result(1, "", f"Error: No such object: {argv[-1]}")
            return docker_result(0, "id\n")

        with mock.patch.object(live_engines, "docker", fake_docker), \
                mock.patch.object(live_engines.time, "sleep", lambda _seconds: None):
            live_engines.discard_timed_out_start("gohan-live-kafka", "inv1")
        self.assertEqual(kinds, ["inspect"] * live_engines.START_SETTLE_ATTEMPTS)

    def test_down_reports_daemon_failures_and_confirmed_absence(self):
        absent = docker_result(1, "", "Error: No such object: gohan-live-kafka")
        with mock.patch.object(live_engines, "docker", lambda *argv, **kwargs: absent):
            self.assertEqual(live_engines.remove_stack(), 0)
        broken = docker_result(1, "", "Cannot connect to the Docker daemon at unix:///var/run/docker.sock")
        with mock.patch.object(live_engines, "docker", lambda *argv, **kwargs: broken):
            self.assertEqual(live_engines.remove_stack(), len(live_engines.PINS))

    def test_down_removes_only_ownership_labelled_containers(self):
        removals = []

        def fake_docker(*argv, timeout=None):
            container = argv[-1]
            if argv[0] == "inspect":
                self.assertEqual(timeout, live_engines.INSPECT_TIMEOUT_SECONDS)
                if container == live_engines.PINS["kafka"]["container"]:
                    return docker_result(0, compact_labels({live_engines.OWNERSHIP_LABEL_KEY: "true"}))
                if container == live_engines.PINS["temporal"]["container"]:
                    return docker_result(0, compact_labels({"unrelated": "label"}))
                return docker_result(1, "", f"Error: No such object: {container}")
            self.assertEqual(argv[:2], ("rm", "-f"))
            self.assertEqual(timeout, live_engines.REMOVE_TIMEOUT_SECONDS)
            removals.append(container)
            return docker_result(0, container + "\n")

        with mock.patch.object(live_engines, "docker", fake_docker):
            self.assertEqual(live_engines.remove_stack(), 0)
        self.assertEqual(removals, [live_engines.PINS["kafka"]["container"]])

    def test_wait_ready_keeps_the_deadline_during_probes_and_sleep(self):
        clock = {"now": 100.0}
        probes = []
        sleeps = []

        def fake_ready(name, timeout):
            probes.append(timeout)
            return False

        def fake_sleep(seconds):
            sleeps.append(seconds)
            clock["now"] += seconds

        with mock.patch.object(live_engines.time, "monotonic", lambda: clock["now"]), \
                mock.patch.object(live_engines.time, "sleep", fake_sleep), \
                mock.patch.object(live_engines, "ready", fake_ready):
            with self.assertRaises(live_engines.EngineError) as raised:
                live_engines.wait_ready(["kafka"], deadline=10)
        self.assertIn("kafka", str(raised.exception))
        self.assertEqual(probes, [10, 8, 6, 4, 2])
        self.assertEqual(sleeps, [2, 2, 2, 2, 2])

    def test_wait_ready_recomputes_the_budget_before_each_probe(self):
        clock = {"now": 0.0}
        probes = []
        sleeps = []

        def fake_ready(name, timeout):
            probes.append((name, timeout))
            clock["now"] += 6
            return False

        def fake_sleep(seconds):
            sleeps.append(seconds)
            clock["now"] += seconds

        with mock.patch.object(live_engines.time, "monotonic", lambda: clock["now"]), \
                mock.patch.object(live_engines.time, "sleep", fake_sleep), \
                mock.patch.object(live_engines, "ready", fake_ready):
            with self.assertRaises(live_engines.EngineError) as raised:
                live_engines.wait_ready(["kafka", "temporal", "zeebe"], deadline=10)
        self.assertIn("zeebe", str(raised.exception))
        self.assertEqual(probes, [("kafka", 10), ("temporal", 4)])
        self.assertEqual(sleeps, [0])

    def test_ready_socket_step_gets_the_budget_left_after_the_http_step(self):
        clock = {"now": 0.0}
        steps = []

        class ok_response:
            status = 200

            def __enter__(self):
                return self

            def __exit__(self, *exc):
                return False

        def fake_urlopen(url, timeout):
            steps.append(("http", timeout))
            clock["now"] += 8
            return ok_response()

        def fake_create_connection(address, timeout):
            steps.append(("socket", address, timeout))
            return ok_response()

        with mock.patch.object(live_engines.time, "monotonic", lambda: clock["now"]), \
                mock.patch("urllib.request.urlopen", fake_urlopen), \
                mock.patch("socket.create_connection", fake_create_connection):
            self.assertTrue(live_engines.ready("zeebe", 9))
        self.assertEqual(steps, [("http", 5), ("socket", ("127.0.0.1", 26500), 1)])

    def test_wait_ready_returns_once_every_engine_is_ready(self):
        clock = {"now": 0.0}
        sleeps = []
        polled = {"temporal": False}

        def fake_ready(name, timeout):
            if name == "temporal" and sleeps:
                polled[name] = True
            return name == "kafka" or polled[name]

        def fake_sleep(seconds):
            sleeps.append(seconds)
            clock["now"] += seconds

        with mock.patch.object(live_engines.time, "monotonic", lambda: clock["now"]), \
                mock.patch.object(live_engines.time, "sleep", fake_sleep), \
                mock.patch.object(live_engines, "ready", fake_ready):
            live_engines.wait_ready(["kafka", "temporal"], deadline=30)
        self.assertEqual(sleeps, [2])

    def test_all_engine_images_pinned_by_digest(self):
        for name, pin in live_engines.PINS.items():
            self.assertRegex(pin["image"], r"@sha256:[0-9a-f]{64}$", f"{name} image not pinned by digest")

    def test_write_env_appends_and_separates_lines(self):
        with tempfile.TemporaryDirectory() as tmp:
            env_file = pathlib.Path(tmp) / "github_env"
            env_file.write_text("PRIOR_KEY=value", encoding="utf-8")
            live_engines.write_env(str(env_file))
            content = env_file.read_text(encoding="utf-8")
            self.assertTrue(content.startswith("PRIOR_KEY=value\nLIVE_KAFKA_BROKER="), content)


class SpecLegsTest(unittest.TestCase):
    def setUp(self):
        bindings = json.loads((ROOT / "openspec" / "scenario_bindings.json").read_text())
        for sid in (FIXTURE_COVERED, FIXTURE_M4):
            self.assertNotIn(sid, bindings, f"{sid} must not be an approved binding key")
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        bin_dir = pathlib.Path(self.dir.name) / "bin"
        bin_dir.mkdir()
        fake = bin_dir / "go"
        fake.write_text(FAKE_GO)
        fake.chmod(0o755)
        self.argv_log = bin_dir / "argv.log"
        self.coverage_registry = bin_dir.parent / "coverage-scenarios.json"
        self.coverage_registry_data = {
            FIXTURE_COVERED: {"capability": "fixture", "origin": "R1", "title": "spec leg covered"},
        }
        self.gate_registry_data = {
            FIXTURE_COVERED: {"capability": "fixture", "origin": "R1", "title": "spec leg covered"},
            FIXTURE_M4: {"capability": "fixture", "origin": "R1", "title": "m4 outstanding row", "deferred_to": "M4"},
        }
        self.coverage_registry.write_text(json.dumps(self.coverage_registry_data))
        self.env = dict(os.environ)
        self.env["PATH"] = f"{bin_dir}{os.pathsep}{self.env.get('PATH', '')}"
        self.env["SPEC_LEGS_ARGV"] = str(self.argv_log)

    def run_producer(self, mode, **env_overrides):
        self.argv_log.unlink(missing_ok=True)
        env = dict(self.env, **env_overrides)
        return subprocess.run(
            [sys.executable, str(PRODUCER), mode],
            env=env, cwd=ROOT, capture_output=True, text=True, timeout=60,
        )

    def run_just(self, args, cwd=ROOT, **env_overrides):
        if shutil.which("just") is None:
            self.fail("just must be on PATH to run the justfile caller tests")
        env = dict(self.env, **env_overrides)
        return subprocess.run(
            ["just"] + args,
            env=env, cwd=cwd, capture_output=True, text=True, timeout=120,
        )

    def pipeline(self, mode, registry, **env_overrides):
        self.argv_log.unlink(missing_ok=True)
        script = (
            f"'{sys.executable}' '{PRODUCER}' {mode}"
            f" | '{sys.executable}' '{CONSUMER}' --registry '{registry}'; "
            'echo "consumer=${PIPESTATUS[1]} pipeline=$?"'
        )
        env = dict(self.env, **env_overrides)
        return subprocess.run(
            ["bash", "-o", "pipefail", "-c", script],
            env=env, cwd=ROOT, capture_output=True, text=True, timeout=60,
        )

    def test_spec_legs_matrix_is_frozen_in_both_modes(self):
        out = self.run_producer("coverage")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(out.stderr, "")
        self.assertEqual(self.argv_log.read_text().splitlines(), COVERAGE_LEGS)
        out = self.run_producer("gate")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(out.stderr, "")
        self.assertEqual(self.argv_log.read_text().splitlines(), GATE_LEGS)

    def test_spec_legs_stdout_is_test_json_only(self):
        for mode in ("coverage", "gate"):
            out = self.run_producer(mode)
            self.assertEqual(out.returncode, 0, out.stderr)
            self.assertEqual(out.stderr, "")
            self.assertTrue(out.stdout.strip(), out.stderr)
            for line in out.stdout.splitlines():
                json.loads(line)

    def test_spec_legs_failed_leg_fails_pipeline_though_consumer_passes(self):
        out = self.pipeline("coverage", self.coverage_registry, SPEC_LEGS_FAIL="adapter/jev")
        self.assertIn("consumer=0 pipeline=1", out.stdout, out.stderr)
        self.assertIn("failed_legs=0", out.stdout)
        self.assertIn("leg failed: adapter/jev", out.stderr)
        stop = COVERAGE_LEGS.index("go -C adapter/jev test -json -short -p 2 -timeout 2m ./...") + 1
        self.assertEqual(self.argv_log.read_text().splitlines(), COVERAGE_LEGS[:stop])

    def test_spec_legs_missing_leg_is_named(self):
        out = self.pipeline("coverage", self.coverage_registry, SPEC_LEGS_MISSING="adapter/mcp")
        self.assertIn("consumer=0 pipeline=1", out.stdout, out.stderr)
        self.assertIn("leg failed: adapter/mcp", out.stderr)
        self.assertIn("go: cannot change dir to adapter/mcp: no such file or directory", out.stderr)

    def test_spec_coverage_recipe_passes_arguments_after_separator(self):
        out = self.run_just(["spec-coverage", "--", "--registry", str(self.coverage_registry)])
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertIn("registered=1", out.stdout)
        self.assertIn("covered=1", out.stdout)

    def gate_fixture_project(self):
        """Temporary project with the unchanged justfile, the current scripts,
        and the fixture registry and bindings at their default paths."""
        project = pathlib.Path(self.dir.name) / "gate-project"
        (project / "tools").mkdir(parents=True)
        shutil.copy(ROOT / "justfile", project / "justfile")
        shutil.copy(ROOT / "tools" / "spec_legs.py", project / "tools" / "spec_legs.py")
        shutil.copy(ROOT / "tools" / "spec_coverage.py", project / "tools" / "spec_coverage.py")
        openspec = project / "openspec"
        openspec.mkdir()
        (openspec / "scenarios.json").write_text(json.dumps(self.gate_registry_data))
        (openspec / "scenario_bindings.json").write_text("{}\n")
        return project

    def test_spec_gate_recipe_defaults_to_m4_and_honours_override(self):
        project = self.gate_fixture_project()
        out = self.run_just(["spec-gate"], cwd=project)
        self.assertNotEqual(out.returncode, 0)
        self.assertIn("registered=2", out.stdout)
        self.assertIn("missing  fixture.spec-leg-m4-row", out.stdout)
        self.assertIn("missing_in_scope=1", out.stdout)
        out = self.run_just(["spec-gate", "M1"], cwd=project)
        self.assertEqual(out.returncode, 0, out.stdout + out.stderr)
        self.assertNotIn("leg failed", out.stderr)
        self.assertIn("registered=2", out.stdout)
        self.assertIn("missing_in_scope=0", out.stdout)

    def test_spec_coverage_recipe_propagates_failed_leg(self):
        out = self.run_just(
            ["spec-coverage", "--", "--registry", str(self.coverage_registry)],
            SPEC_LEGS_FAIL="adapter/jev",
        )
        self.assertNotEqual(out.returncode, 0)
        self.assertIn("leg failed: adapter/jev", out.stderr)

    @staticmethod
    def pid_running(pid):
        try:
            with open(f"/proc/{pid}/stat", encoding="utf-8") as fh:
                state = fh.read().rsplit(")", 1)[1].split()[0]
        except OSError:
            return False
        return state != "Z"

    def wait_for_leg_ready(self, proc, marks):
        deadline = time.monotonic() + 10
        wanted = [p for p in marks.values() if p.name != "argv.log"]
        while not all(p.exists() for p in wanted):
            if time.monotonic() > deadline:
                self.fail("fake leg never became ready")
            if proc.poll() is not None:
                self.fail(f"producer exited before the fake leg was ready: rc={proc.returncode}")
            time.sleep(0.01)

    def test_interrupt_stops_producer_and_leg_group(self):
        for sig, exit_code in ((signal.SIGINT, 130), (signal.SIGTERM, 143)):
            with self.subTest(signal=sig.name):
                work = tempfile.mkdtemp()
                self.addCleanup(shutil.rmtree, work, ignore_errors=True)
                bin_dir = pathlib.Path(work) / "bin"
                bin_dir.mkdir()
                fake = bin_dir / "go"
                fake.write_text(INTERRUPT_GO)
                fake.chmod(0o755)
                marks = {
                    name: bin_dir / name
                    for name in ("ready", "go.pid", "descendant.pid", "argv.log", "sigblk")
                }
                env = dict(os.environ)
                env["PATH"] = f"{bin_dir}{os.pathsep}{env.get('PATH', '')}"
                env.update(
                    SPEC_LEGS_ARGV=str(marks["argv.log"]),
                    SPEC_LEGS_READY=str(marks["ready"]),
                    SPEC_LEGS_GO_PID=str(marks["go.pid"]),
                    SPEC_LEGS_DESCENDANT=str(marks["descendant.pid"]),
                    SPEC_LEGS_SIGBLK=str(marks["sigblk"]),
                )
                proc = subprocess.Popen(
                    [sys.executable, str(PRODUCER), "coverage"],
                    env=env, cwd=ROOT,
                    stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True,
                )
                self.addCleanup(proc.kill)
                self.wait_for_leg_ready(proc, marks)
                pids = [int(marks["go.pid"].read_text()), int(marks["descendant.pid"].read_text())]
                for pid in pids:
                    self.assertTrue(self.pid_running(pid), f"pid {pid} was not running before the signal")
                proc.send_signal(sig)
                stderr = proc.communicate(timeout=15)[1]
                self.assertEqual(proc.returncode, exit_code, stderr)
                self.assertEqual(stderr, "")
                recorded = marks["sigblk"].read_text().splitlines()
                self.assertEqual(len(recorded), 2, recorded)
                for line in recorded:
                    mask = int(line.split()[1], 16)
                    self.assertEqual(
                        mask & ((1 << (signal.SIGINT - 1)) | (1 << (signal.SIGTERM - 1))),
                        0,
                        f"leg inherited a blocked interrupt mask: {line}",
                    )
                deadline = time.monotonic() + 10
                while any(self.pid_running(pid) for pid in pids):
                    if time.monotonic() > deadline:
                        self.fail(f"leg group outlived {sig.name}: pids={pids}")
                    time.sleep(0.01)
                for pid in pids:
                    self.assertFalse(self.pid_running(pid), f"pid {pid} outlived {sig.name}")


if __name__ == "__main__":
    unittest.main()
