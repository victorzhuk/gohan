#!/usr/bin/env python3
"""Tests for spec_coverage.py."""

import io
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "spec_coverage.py"

REGISTRY = {
    "flow.plain-invoke": {"capability": "flow", "origin": "R1", "title": "plain invoke"},
    "flow.backend-swap": {"capability": "flow", "origin": "R1", "title": "backend swap", "deferred_to": "M1"},
    "flow.extra": {"capability": "flow", "origin": "R1", "title": "extra", "deferred_to": "M2"},
}


FLOW_SPEC = """# Flow and Conversation

### Requirement: Invocation

#### Scenario: plain invoke
ID: `flow.plain-invoke`
- WHEN a flow is invoked
- THEN the run completes

#### Scenario: backend swap
ID: `flow.backend-swap`
- WHEN the backend is swapped
- THEN the run completes
"""

OVERVIEW = """# overview

## Capabilities

<!-- scenario-counts:begin -->
<!-- scenario-counts:end -->

<!-- scenario-exceptions:begin -->
<!-- scenario-exceptions:end -->

<!-- scenario-deferred:begin -->
<!-- scenario-deferred:end -->

## More

Body text.
"""


def ev(action, test=None):
    e = {"Action": action}
    if test:
        e["Test"] = test
    return e


def ran(test):
    """A subtest that ran and completed successfully."""
    return [ev("run", test), ev("pass", test)]


def ndjson(events):
    return "".join(json.dumps(e) + "\n" for e in events)


def run_script(registry_path, args, stdin_data=""):
    proc = subprocess.run(
        [sys.executable, str(SCRIPT), "--registry", str(registry_path),
         "--bindings", str(Path(registry_path).parent / "bindings.json")] + args,
        input=stdin_data, capture_output=True, text=True, timeout=60,
    )
    return proc


class CoverageTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.registry = Path(self.dir.name) / "scenarios.json"
        self.registry.write_text(json.dumps(REGISTRY))
        (Path(self.dir.name) / "bindings.json").write_text("{}")

    def stream(self, events, args):
        return run_script(self.registry, args, ndjson(events))

    def test_nested_subtest_resolves_scenario(self):
        out = self.stream(ran("TestFlow/flow.plain-invoke"), [])
        self.assertEqual(out.returncode, 0)
        self.assertIn("covered=1", out.stdout)

    def test_multiple_module_streams_aggregate(self):
        b = Path(self.dir.name) / "bindings.json"
        b.write_text(json.dumps({"flow.plain-invoke": {"bindings": [
            {"package": "", "test": "TestFlow/flow.plain-invoke", "reason": "core leg"},
            {"package": "", "test": "TestExample/flow.plain-invoke", "reason": "example leg"},
        ]}}))
        out = self.stream(
            ran("TestFlow/flow.plain-invoke")
            + ran("TestAdapter/flow.backend-swap")
            + ran("TestExample/flow.plain-invoke"),
            ["--gate", "M0.5", "--bindings", str(b)],
        )
        self.assertEqual(out.returncode, 0)
        self.assertIn("subtests=2", out.stdout)
        self.assertIn("covered=2", out.stdout)

    def test_gate_m0_5_blocks_uncovered_in_scope(self):
        out = self.stream([], ["--gate", "M0.5"])
        self.assertEqual(out.returncode, 1)
        self.assertIn("missing_in_scope=1", out.stdout)

    def test_failing_producer_fails_pipeline(self):
        proc = subprocess.run(
            [
                "bash",
                "-o",
                "pipefail",
                "-c",
                "set -e; { printf ''; exit 7; } | "
                f"{sys.executable} {SCRIPT} --registry {self.registry}",
            ],
            text=True,
            capture_output=True,
        )
        self.assertEqual(proc.returncode, 7)

    def test_unregistered_id_shaped_name_fails(self):
        out = self.stream(ran("TestFlow/flow.bogus-id"), [])
        self.assertEqual(out.returncode, 1)
        self.assertIn("unregistered", out.stdout)

    def test_non_id_shaped_subtest_ignored(self):
        out = self.stream(ran("TestFlow/subtest_case"), [])
        self.assertEqual(out.returncode, 0)
        self.assertIn("subtests=1", out.stdout)
        self.assertNotIn("unregistered  ", out.stdout)

    def test_skipped_subtest_does_not_cover(self):
        out = self.stream(
            [ev("run", "TestFlow/flow.plain-invoke"), ev("skip", "TestFlow/flow.plain-invoke")], []
        )
        self.assertEqual(out.returncode, 0)
        self.assertIn("covered=0", out.stdout)
        self.assertIn("missing=3", out.stdout)

    def test_failed_subtest_does_not_cover(self):
        out = self.stream(
            [ev("run", "TestFlow/flow.plain-invoke"), ev("fail", "TestFlow/flow.plain-invoke")], []
        )
        self.assertEqual(out.returncode, 0)
        self.assertIn("covered=0", out.stdout)

    def test_run_without_terminal_event_does_not_cover(self):
        out = self.stream([ev("run", "TestFlow/flow.plain-invoke")], [])
        self.assertEqual(out.returncode, 0)
        self.assertIn("covered=0", out.stdout)

    def test_failed_subtest_not_reported_unregistered(self):
        out = self.stream([ev("run", "TestFlow/flow.bogus-id"), ev("fail", "TestFlow/flow.bogus-id")], [])
        self.assertEqual(out.returncode, 0)
        self.assertNotIn("unregistered  ", out.stdout)

    def test_gate_m0_fails_when_uncovered_then_passes(self):
        out = self.stream([], ["--gate", "M0"])
        self.assertEqual(out.returncode, 1)
        out = self.stream(ran("TestFlow/flow.plain-invoke"), ["--gate", "M0"])
        self.assertEqual(out.returncode, 0)

    def test_deferred_scenario_does_not_block_earlier_gate(self):
        out = self.stream([], ["--gate", "M0"])
        self.assertEqual(out.returncode, 1)
        self.assertIn("missing_in_scope=1", out.stdout)
        self.assertNotIn("unregistered  ", out.stdout)

    def test_empty_stdin_report_mode_ok(self):
        out = run_script(self.registry, [], "")
        self.assertEqual(out.returncode, 0)
        self.assertIn("registered=3", out.stdout)
        self.assertIn("missing=3", out.stdout)

    def test_unknown_deferred_to_exits_2(self):
        bad = dict(REGISTRY)
        bad["flow.bad"] = {"capability": "flow", "origin": "R1", "title": "bad", "deferred_to": "M9"}
        reg = Path(self.dir.name) / "bad-def.json"
        reg.write_text(json.dumps(bad))
        out = run_script(reg, ["--gate", "M0"])
        self.assertEqual(out.returncode, 2)
        self.assertIn("flow.bad", out.stderr)
        self.assertIn("M9", out.stderr)

    def test_malformed_registry_exits_2(self):
        bad = Path(self.dir.name) / "bad.json"
        bad.write_text("{not json")
        out = run_script(bad, [], "")
        self.assertEqual(out.returncode, 2)

    def test_unknown_milestone_exits_2(self):
        out = self.stream([], ["--gate", "M9"])
        self.assertEqual(out.returncode, 2)

    def test_test_json_file_read(self):
        tf = Path(self.dir.name) / "test.json"
        tf.write_text(ndjson(ran("TestFlow/flow.plain-invoke")))
        out = run_script(self.registry, ["--test-json", str(tf)], "should not read stdin")
        self.assertEqual(out.returncode, 0)
        self.assertIn("covered=1", out.stdout)

    def test_package_level_fail_is_failed_leg(self):
        events = [
            {"Action": "fail", "Package": "github.com/victorzhuk/gohan/adapter/otel", "Elapsed": 0}
        ]
        out = self.stream(events, [])
        self.assertEqual(out.returncode, 1)
        self.assertIn("failed_leg  github.com/victorzhuk/gohan/adapter/otel", out.stdout)
        self.assertIn("failed_legs=1", out.stdout)

    def test_setup_failed_output_is_failed_leg(self):
        events = [
            {
                "Action": "output",
                "Package": "github.com/victorzhuk/gohan/examples",
                "Output": "FAIL\tgithub.com/victorzhuk/gohan/examples [setup failed]\n",
            }
        ]
        out = self.stream(events, [])
        self.assertEqual(out.returncode, 1)
        self.assertIn("failed_leg  github.com/victorzhuk/gohan/examples", out.stdout)
        self.assertIn("failed_legs=1", out.stdout)

    def test_healthy_stream_reports_zero_failed_legs(self):
        out = self.stream(ran("TestFlow/flow.plain-invoke"), [])
        self.assertEqual(out.returncode, 0)
        self.assertIn("failed_legs=0", out.stdout)

    def test_failing_test_is_not_a_failed_leg(self):
        events = [ev("run", "TestFlow/flow.plain-invoke"), ev("fail", "TestFlow/flow.plain-invoke")]
        out = self.stream(events, [])
        self.assertEqual(out.returncode, 0)
        self.assertNotIn("failed_leg  ", out.stdout)
        self.assertIn("failed_legs=0", out.stdout)

    # --- provenance ---

    def write_specs(self, files):
        specs = Path(self.dir.name) / "specs"
        for cap, text in files.items():
            d = specs / cap
            d.mkdir(parents=True, exist_ok=True)
            (d / "spec.md").write_text(text)
        return specs

    def exceptions_file(self, data):
        path = Path(self.dir.name) / "exceptions.json"
        path.write_text(json.dumps(data))
        return path

    def provenance(self, files, exceptions):
        args = [
            "--check-provenance",
            "--specs", str(self.write_specs(files)),
            "--exceptions", str(self.exceptions_file(exceptions)),
        ]
        return run_script(self.registry, args)

    def test_provenance_blocks_present_passes(self):
        out = self.provenance({"flow": FLOW_SPEC}, {"flow.extra": "deferred requirement not specified yet"})
        self.assertEqual(out.returncode, 0, out.stdout + out.stderr)

    def test_provenance_unregistered_block_fails(self):
        spec = FLOW_SPEC + "\n#### Scenario: new behavior\nID: `flow.unregistered`\n"
        out = self.provenance({"flow": spec}, {"flow.extra": "deferred requirement not specified yet"})
        self.assertEqual(out.returncode, 1, out.stdout + out.stderr)
        self.assertIn("provenance_unregistered flow.unregistered (flow)", out.stdout)

    def test_require_test_needs_exact_pass(self):
        required = "TestFlow/flow.plain-invoke"
        lines = [{"Action": "output", "Test": required, "Output": "live dependency unavailable\n"}]
        for other in ([], [ev("skip", required)], ran("TestOther/flow.plain-invoke")):
            with self.subTest(other=other):
                out = self.stream(lines + other, ["--require-test", required])
                self.assertEqual(out.returncode, 1, out.stdout + out.stderr)
                self.assertIn(f"blocked: {required} did not pass", out.stderr)
                self.assertEqual(out.stdout, "live dependency unavailable\n")
        out = self.stream(ran(required), ["--require-test", required])
        self.assertEqual(out.returncode, 0, out.stdout + out.stderr)

    def test_provenance_wrong_capability_fails(self):
        out = self.provenance({"stores": FLOW_SPEC}, {})
        self.assertEqual(out.returncode, 1)
        self.assertIn("provenance_wrong_capability flow.plain-invoke (stores)", out.stdout)

    def test_provenance_missing_block_needs_exception(self):
        out = self.provenance({"flow": "# Flow\n\nProse only, no scenario blocks.\n"}, {})
        self.assertEqual(out.returncode, 1)
        self.assertIn("provenance_missing flow.plain-invoke", out.stdout)

    def test_provenance_duplicate_blocks_fail(self):
        dup = FLOW_SPEC + """

#### Scenario: plain invoke again
ID: `flow.plain-invoke`
- WHEN the same ID is declared twice
- THEN the provenance check fails
"""
        out = self.provenance({"flow": dup}, {})
        self.assertEqual(out.returncode, 1)
        self.assertIn("provenance_duplicate flow.plain-invoke", out.stdout)

    def test_provenance_stale_exception_when_block_lands(self):
        out = self.provenance({"flow": FLOW_SPEC}, {"flow.plain-invoke": "old reviewed reason"})
        self.assertEqual(out.returncode, 1)
        self.assertIn("provenance_stale flow.plain-invoke", out.stdout)

    def test_provenance_exception_absent_from_registry_is_stale(self):
        out = self.provenance({"flow": FLOW_SPEC}, {"flow.ghost": "removed scenario"})
        self.assertEqual(out.returncode, 1)
        self.assertIn("provenance_stale flow.ghost", out.stdout)

    def test_provenance_exception_without_reason_fails_cleanly(self):
        specs = self.write_specs({"flow": FLOW_SPEC})
        exc = self.exceptions_file({"flow.extra": "  "})
        out = run_script(self.registry, ["--check-provenance", "--specs", str(specs), "--exceptions", str(exc)])
        self.assertEqual(out.returncode, 2)
        self.assertIn("flow.extra", out.stderr)

    # --- bindings ---

    def pev(self, pkg, action, test):
        return {"Action": action, "Package": pkg, "Test": test}

    def bindings_file(self, data):
        path = Path(self.dir.name) / "bindings.json"
        path.write_text(json.dumps(data))
        return path

    def test_two_distinct_passing_bindings_need_approval(self):
        b = self.bindings_file({})
        events = ran("TestFlow/flow.plain-invoke") + ran("TestOther/flow.plain-invoke")
        out = self.stream(events, ["--check-bindings", "--bindings", str(b)])
        self.assertEqual(out.returncode, 1)
        self.assertIn("binding_missing_approval flow.plain-invoke", out.stdout)

    def test_unapproved_owners_are_listed_with_count(self):
        b = self.bindings_file({})
        events = (
            [self.pev("example.com/a", "run", "TestFlow/flow.plain-invoke"),
             self.pev("example.com/a", "pass", "TestFlow/flow.plain-invoke")]
            + [self.pev("example.com/b", "run", "TestOther/flow.plain-invoke"),
               self.pev("example.com/b", "pass", "TestOther/flow.plain-invoke")]
        )
        out = self.stream(events, ["--check-bindings", "--bindings", str(b)])
        self.assertEqual(out.returncode, 1)
        self.assertIn("binding_owner flow.plain-invoke (example.com/a TestFlow/flow.plain-invoke)", out.stdout)
        self.assertIn("binding_owner flow.plain-invoke (example.com/b TestOther/flow.plain-invoke)", out.stdout)
        self.assertIn("binding_count flow.plain-invoke 2", out.stdout)
        self.assertIn("binding_missing_approval flow.plain-invoke", out.stdout)

    def test_binding_candidates_dump_lists_owners_without_approving(self):
        b = self.bindings_file({})
        cand = Path(self.dir.name) / "candidates.json"
        events = (
            [self.pev("example.com/a", "run", "TestFlow/flow.plain-invoke"),
             self.pev("example.com/a", "pass", "TestFlow/flow.plain-invoke")]
            + [self.pev("example.com/b", "run", "TestOther/flow.plain-invoke"),
               self.pev("example.com/b", "pass", "TestOther/flow.plain-invoke")]
        )
        out = self.stream(events, ["--check-bindings", "--bindings", str(b), "--binding-candidates", str(cand)])
        self.assertEqual(out.returncode, 1)
        self.assertEqual(json.loads(cand.read_text()), {"flow.plain-invoke": {"bindings": [
            {"package": "example.com/a", "test": "TestFlow/flow.plain-invoke", "reason": ""},
            {"package": "example.com/b", "test": "TestOther/flow.plain-invoke", "reason": ""},
        ]}})
        out = self.stream(events, ["--check-bindings", "--bindings", str(b)])
        self.assertEqual(out.returncode, 1)
        self.assertIn("binding_missing_approval flow.plain-invoke", out.stdout)

    def test_approved_absent_owner_also_lists_contested_owners(self):
        b = self.bindings_file({"flow.plain-invoke": {"bindings": [
            {"package": "example.com/a", "test": "TestFlow/flow.plain-invoke", "reason": "core boundary witness"},
            {"package": "example.com/b", "test": "TestOther/flow.plain-invoke", "reason": "adapter witness"},
        ]}})
        events = [self.pev("example.com/a", "run", "TestFlow/flow.plain-invoke"),
                  self.pev("example.com/a", "pass", "TestFlow/flow.plain-invoke")]
        out = self.stream(events, ["--check-bindings", "--bindings", str(b)])
        self.assertEqual(out.returncode, 1)
        self.assertIn("binding_approved_absent flow.plain-invoke (example.com/b TestOther/flow.plain-invoke)", out.stdout)
        self.assertNotIn("binding_owner flow.plain-invoke", out.stdout)

    def test_approved_exact_bindings_pass(self):
        b = self.bindings_file({"flow.plain-invoke": {"bindings": [
            {"package": "example.com/a", "test": "TestFlow/flow.plain-invoke", "reason": "core boundary witness"},
            {"package": "example.com/b", "test": "TestOther/flow.plain-invoke", "reason": "adapter witness"},
        ]}})
        events = (
            [self.pev("example.com/a", "run", "TestFlow/flow.plain-invoke"),
             self.pev("example.com/a", "pass", "TestFlow/flow.plain-invoke")]
            + [self.pev("example.com/b", "run", "TestOther/flow.plain-invoke"),
               self.pev("example.com/b", "pass", "TestOther/flow.plain-invoke")]
        )
        out = self.stream(events, ["--check-bindings", "--bindings", str(b)])
        self.assertEqual(out.returncode, 0, out.stdout + out.stderr)

    def test_approved_single_owner_blank_reason_fails(self):
        b = self.bindings_file({"flow.plain-invoke": {"bindings": [
            {"package": "example.com/a", "test": "TestFlow/flow.plain-invoke", "reason": "  "},
        ]}})
        events = [self.pev("example.com/a", "run", "TestFlow/flow.plain-invoke"),
                  self.pev("example.com/a", "pass", "TestFlow/flow.plain-invoke")]
        out = self.stream(events, ["--check-bindings", "--bindings", str(b)])
        self.assertEqual(out.returncode, 1)
        self.assertIn("binding_missing_approval flow.plain-invoke", out.stdout)

    def test_approved_owner_absent_fails(self):
        b = self.bindings_file({"flow.plain-invoke": {"bindings": [
            {"package": "example.com/a", "test": "TestFlow/flow.plain-invoke", "reason": "core boundary witness"},
            {"package": "example.com/b", "test": "TestOther/flow.plain-invoke", "reason": "adapter witness"},
        ]}})
        events = [self.pev("example.com/a", "run", "TestFlow/flow.plain-invoke"),
                  self.pev("example.com/a", "pass", "TestFlow/flow.plain-invoke")]
        out = self.stream(events, ["--check-bindings", "--bindings", str(b)])
        self.assertEqual(out.returncode, 1)
        self.assertIn("binding_approved_absent flow.plain-invoke (example.com/b TestOther/flow.plain-invoke)", out.stdout)

    def test_malformed_binding_entry_fails_gate(self):
        b = self.bindings_file({"flow.plain-invoke": {"bindings": [
            "core boundary witness",
        ]}})
        events = [self.pev("example.com/a", "run", "TestFlow/flow.plain-invoke"),
                  self.pev("example.com/a", "pass", "TestFlow/flow.plain-invoke")]
        out = self.stream(events, ["--check-bindings", "--bindings", str(b)])
        self.assertEqual(out.returncode, 2)
        self.assertIn("bindings bindings entry is not an object: flow.plain-invoke", out.stderr)

    def test_malformed_binding_entry_multi_owner_fails_gate(self):
        b = self.bindings_file({"flow.plain-invoke": {"bindings": [
            "core boundary witness",
            {"package": "example.com/a", "test": "TestFlow/flow.plain-invoke", "reason": "core witness"},
        ]}})
        events = (
            [self.pev("example.com/a", "run", "TestFlow/flow.plain-invoke"),
             self.pev("example.com/a", "pass", "TestFlow/flow.plain-invoke")]
            + [self.pev("example.com/b", "run", "TestOther/flow.plain-invoke"),
               self.pev("example.com/b", "pass", "TestOther/flow.plain-invoke")]
        )
        out = self.stream(events, ["--check-bindings", "--bindings", str(b)])
        self.assertEqual(out.returncode, 2)
        self.assertIn("bindings bindings entry is not an object: flow.plain-invoke", out.stderr)

    def test_malformed_full_lane_entry_fails_gate(self):
        b = self.bindings_file({"flow.plain-invoke": {"full_lane": [
            "postgres full lane",
        ]}})
        events = [self.pev("example.com/a", "run", "TestFlow/flow.plain-invoke"),
                  self.pev("example.com/a", "pass", "TestFlow/flow.plain-invoke")]
        out = self.stream(events, ["--check-bindings", "--bindings", str(b)])
        self.assertEqual(out.returncode, 2)
        self.assertIn("bindings full_lane entry is not an object: flow.plain-invoke", out.stderr)

    def test_repeated_pass_events_count_once(self):
        b = self.bindings_file({})
        events = ran("TestFlow/flow.plain-invoke") + ran("TestFlow/flow.plain-invoke")
        out = self.stream(events, ["--check-bindings", "--bindings", str(b)])
        self.assertEqual(out.returncode, 0, out.stdout + out.stderr)
        self.assertNotIn("binding_", out.stdout)

    def test_same_package_distinct_paths_need_exact_approval(self):
        b = self.bindings_file({})
        events = (
            [self.pev("example.com/a", "run", "TestFlow/flow.plain-invoke"),
             self.pev("example.com/a", "pass", "TestFlow/flow.plain-invoke")]
            + [self.pev("example.com/a", "run", "TestFlow/backend/flow.plain-invoke"),
               self.pev("example.com/a", "pass", "TestFlow/backend/flow.plain-invoke")]
        )
        out = self.stream(events, ["--check-bindings", "--bindings", str(b)])
        self.assertEqual(out.returncode, 1)
        self.assertIn("binding_missing_approval flow.plain-invoke", out.stdout)
        approved = self.bindings_file({"flow.plain-invoke": {"bindings": [
            {"package": "example.com/a", "test": "TestFlow/flow.plain-invoke", "reason": "root flow witness"},
            {"package": "example.com/a", "test": "TestFlow/backend/flow.plain-invoke", "reason": "backend swap witness"},
        ]}})
        out = self.stream(events, ["--check-bindings", "--bindings", str(approved)])
        self.assertEqual(out.returncode, 0, out.stdout + out.stderr)

    def test_skip_only_full_lane_candidate_is_unexecuted_and_gate_fails(self):
        b = self.bindings_file({"flow.plain-invoke": {"full_lane": [
            {"package": "example.com/pg", "test": "TestStore/flow.plain-invoke", "reason": "postgres full lane"},
        ]}})
        events = [self.pev("example.com/pg", "run", "TestStore/flow.plain-invoke"),
                  self.pev("example.com/pg", "skip", "TestStore/flow.plain-invoke")]
        out = self.stream(events, ["--gate", "M0", "--bindings", str(b)])
        self.assertEqual(out.returncode, 1)
        self.assertIn("unexecuted_full flow.plain-invoke (example.com/pg TestStore/flow.plain-invoke)", out.stdout)
        self.assertIn("missing_in_scope=1", out.stdout)

    def test_full_lane_pass_counts_as_evidence(self):
        b = self.bindings_file({"flow.plain-invoke": {"full_lane": [
            {"package": "example.com/pg", "test": "TestStore/flow.plain-invoke", "reason": "postgres full lane"},
        ]}})
        events = [self.pev("example.com/pg", "run", "TestStore/flow.plain-invoke"),
                  self.pev("example.com/pg", "pass", "TestStore/flow.plain-invoke")]
        out = self.stream(events, ["--gate", "M0", "--bindings", str(b)])
        self.assertEqual(out.returncode, 0, out.stdout + out.stderr)
        self.assertNotIn("unexecuted_full", out.stdout)
        self.assertIn("covered=1", out.stdout)

    # --- overview ledger ---

    def overview_setup(self):
        specs = self.write_specs({"flow": FLOW_SPEC})
        exc = self.exceptions_file({"flow.extra": "deferred requirement not specified yet"})
        ov = Path(self.dir.name) / "overview.md"
        ov.write_text(OVERVIEW)
        return ["--overview", str(ov), "--specs", str(specs), "--exceptions", str(exc)], ov

    def test_overview_write_then_check_clean(self):
        args, ov = self.overview_setup()
        out = run_script(self.registry, ["--write-overview"] + args)
        self.assertEqual(out.returncode, 0, out.stdout + out.stderr)
        text = ov.read_text()
        self.assertIn("| `flow` | Flow and Conversation | 3 |", text)
        self.assertIn("- `flow.extra`: deferred requirement not specified yet", text)
        self.assertIn("- `flow.backend-swap` deferred to `M1`\n- `flow.extra` deferred to `M2`", text)
        out = run_script(self.registry, ["--check-overview"] + args)
        self.assertEqual(out.returncode, 0, out.stdout + out.stderr)
        self.assertNotIn("overview_drift", out.stdout)

    def test_overview_drift_fails(self):
        args, ov = self.overview_setup()
        run_script(self.registry, ["--write-overview"] + args)
        text = ov.read_text()
        ov.write_text(text.replace("| `flow` | Flow and Conversation | 3 |", "| `flow` | Flow and Conversation | 4 |"))
        out = run_script(self.registry, ["--check-overview"] + args)
        self.assertEqual(out.returncode, 1)
        self.assertIn("overview_drift scenario-counts", out.stdout)
        ov.write_text(text.replace("- `flow.extra`: deferred requirement not specified yet", "- `flow.extra`: drifted reason"))
        out = run_script(self.registry, ["--check-overview"] + args)
        self.assertEqual(out.returncode, 1)
        self.assertIn("overview_drift scenario-exceptions", out.stdout)
        ov.write_text(text.replace("- `flow.backend-swap` deferred to `M1`", "- `flow.backend-swap` deferred to `M4`"))
        out = run_script(self.registry, ["--check-overview"] + args)
        self.assertEqual(out.returncode, 1)
        self.assertIn("overview_drift scenario-deferred", out.stdout)

    def test_overview_table_covers_registry_only_capability_and_sums(self):
        reg = dict(REGISTRY)
        reg["smoke.send-through-each-constructor"] = {
            "capability": "smoke", "origin": "R1", "title": "send through each constructor",
        }
        regpath = Path(self.dir.name) / "with-smoke.json"
        regpath.write_text(json.dumps(reg))
        specs = self.write_specs({"flow": FLOW_SPEC})
        exc = self.exceptions_file({})
        ov = Path(self.dir.name) / "overview.md"
        ov.write_text(OVERVIEW)
        args = ["--write-overview", "--registry", str(regpath), "--overview", str(ov),
                "--specs", str(specs), "--exceptions", str(exc)]
        out = run_script(regpath, args)
        self.assertEqual(out.returncode, 0, out.stdout + out.stderr)
        text = ov.read_text()
        self.assertIn("| `smoke` | No spec dir: send through each constructor | 1 |", text)
        start = text.index("<!-- scenario-counts:begin -->")
        end = text.index("<!-- scenario-counts:end -->")
        rows = [l for l in text[start:end].splitlines() if l.startswith("| `")]
        self.assertEqual(sum(int(r.rsplit("|", 2)[-2].strip()) for r in rows), len(reg))

    def test_idless_scenario_fails_provenance(self):
        spec = FLOW_SPEC + "\n#### Scenario: missing identifier\n- WHEN run\n- THEN fail\n"
        out = self.provenance({"flow": spec}, {"flow.extra": "deferred"})
        self.assertEqual(out.returncode, 1)
        self.assertIn("provenance_missing_id flow (missing identifier)", out.stdout)

    def test_cross_spec_duplicate_id_fails_provenance(self):
        other = "#### Scenario: dup\nID: `flow.plain-invoke`\n- WHEN dup\n- THEN fail\n"
        out = self.provenance({"flow": FLOW_SPEC, "stores": other}, {"flow.extra": "deferred"})
        self.assertEqual(out.returncode, 1)
        self.assertIn("provenance_duplicate flow.plain-invoke", out.stdout)

    def test_binding_hygiene_rejects_unknown_and_single_owner_keys(self):
        b = self.bindings_file({
            "flow.ghost": {"bindings": [
                {"package": "a", "test": "T/flow.ghost", "reason": "x"},
                {"package": "b", "test": "T/flow.ghost", "reason": "y"},
            ]},
            "flow.plain-invoke": {"bindings": [
                {"package": "a", "test": "T/flow.plain-invoke", "reason": "only one"},
            ]},
        })
        specs = self.write_specs({"flow": FLOW_SPEC})
        exc = self.exceptions_file({"flow.extra": "deferred"})
        out = run_script(self.registry, ["--check-provenance", "--specs", str(specs), "--exceptions", str(exc), "--bindings", str(b)])
        self.assertEqual(out.returncode, 1)
        self.assertIn("binding_unknown flow.ghost", out.stdout)
        self.assertIn("binding_single_owner flow.plain-invoke", out.stdout)

    def test_stale_deferred_passing_under_gate_fails(self):
        out = self.stream(ran("TestFlow/flow.plain-invoke") + ran("TestFlow/flow.backend-swap"), ["--gate", "M1"])
        self.assertEqual(out.returncode, 1)
        self.assertIn("stale_deferred flow.backend-swap (deferred_to M1, passed under gate M1)", out.stdout)


if __name__ == "__main__":
    unittest.main()
