"""Plain-text structural tests for the CI workflows and the Taskfile."""
import pathlib
import re
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent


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


def taskfile_tasks(text):
    """Map task name to its list item lines, parsed as plain text."""
    tasks = {}
    current = None
    for line in text.splitlines():
        m = re.match(r"^  ([\w:.-]+):", line)
        if m:
            current = m.group(1)
            tasks.setdefault(current, [])
            continue
        if current is not None and line.startswith("      - "):
            tasks[current].append(line.strip())
    return tasks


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
        self.taskfile = (ROOT / "Taskfile.yml").read_text()

    def test_release_verify_checkout_fetches_tags(self):
        steps = workflow_jobs(self.ci)["release-verify"]
        checkouts = [s for s in steps if s.startswith("uses: actions/checkout")]
        self.assertTrue(checkouts)
        self.assertTrue(any("fetch-depth: 0" in s for s in checkouts), checkouts)

    def test_performance_gating_steps_have_timeouts(self):
        for name, text in (("ci.yml", self.ci), ("performance.yml", self.perf)):
            for job, steps in workflow_jobs(text).items():
                for step in steps:
                    gates = any(k in step for k in ("performance_gate", "loadgate", "bench:gate"))
                    if not gates:
                        continue
                    self.assertRegex(step, r"(?m)^timeout-minutes: \d+$",
                                     f"{name} job {job} gating step lacks timeout: {step}")

    def test_ci_bench_keeps_benchmark_and_regression_gate(self):
        steps = workflow_jobs(self.ci)["bench"]
        text = "\n".join(steps)
        self.assertIn("run: task bench", text)
        self.assertIn("task bench:gate BASE=", text)
        self.assertIn("HEAD=", text)

    def test_performance_gate_keeps_mergebase_latency_and_load(self):
        self.assertIn("git merge-base", self.perf)
        self.assertIn("--latency", self.perf)
        self.assertIn("performance_gate.go", self.perf)
        self.assertIn("loadgate --latency", self.perf)
        self.assertIn("github.event.pull_request.base.sha", self.perf)

    def test_race_module_legs_match_test_and_include_redis(self):
        tasks = taskfile_tasks(self.taskfile)
        test_legs = module_legs(tasks["test"])
        race_legs = module_legs(tasks["test:race"])
        self.assertTrue(race_legs)
        self.assertIn("adapter/redis", race_legs)
        self.assertEqual(test_legs, race_legs)

    def test_spec_task_orders_types_ledger_gate(self):
        refs = [c.split("task: ", 1)[1] for c in taskfile_tasks(self.taskfile)["spec"] if c.startswith("- task:")]
        self.assertEqual(refs, ["spec:types", "spec:ledger", "spec:gate"])

    def test_spec_ledger_task_checks_provenance_and_overview(self):
        cmds = "\n".join(taskfile_tasks(self.taskfile)["spec:ledger"])
        self.assertIn("tools/spec_coverage.py", cmds)
        self.assertIn("--check-provenance", cmds)
        self.assertIn("--check-overview", cmds)
        self.assertIn("--overview docs/overview.md", cmds)


if __name__ == "__main__":
    unittest.main()
