#!/usr/bin/env python3
"""M0 coverage gate: check go test -json subtests against the scenario registry.

`--binding-candidates FILE` dumps the observed duplicate owners per scenario ID
in the approval-file shape with empty reasons, without approving anything.
"""

import argparse
import json
import re
import sys
from pathlib import Path

RANKS = {"M0": 0, "M0.5": 1, "M1": 2, "M2": 3, "M3": 4, "M4": 5, "post-v1": 6}
REPO = Path(__file__).resolve().parent.parent
DEFAULT_REGISTRY = REPO / "openspec" / "scenarios.json"
DEFAULT_SPECS = REPO / "openspec" / "specs"
DEFAULT_EXCEPTIONS = REPO / "openspec" / "scenario_exceptions.json"
DEFAULT_BINDINGS = REPO / "openspec" / "scenario_bindings.json"
HEADING = re.compile(r"^#{1,4} ")
ID_DECL = re.compile(r"ID: `([^`]+)`")


class UsageError(Exception):
    pass


def load_registry(path):
    return load_json_object(path, "registry")


def load_json_object(path, what):
    try:
        with open(path, "r", encoding="utf-8") as f:
            data = json.load(f)
    except (OSError, json.JSONDecodeError) as e:
        raise UsageError(f"cannot read {what} {path}: {e}")
    if not isinstance(data, dict):
        raise UsageError(f"{what} {path} is not a JSON object")
    return data


def load_exceptions(path):
    data = load_json_object(path, "exceptions")
    for sid, reason in data.items():
        if not isinstance(reason, str) or not reason.strip():
            raise UsageError(f"exceptions {path}: {sid} has no reviewed reason")
    return data


def load_bindings(path):
    return load_json_object(path, "bindings")


def parse_test_events(stream, *, show_output=False):
    # A test counts only when its terminal event arrived: a "run" whose
    # stream ends in "skip" or "fail", or that never terminates, must not
    # register the scenario it is named after. A pass is a (package, full
    # test path) binding; repeated pass events for one binding count once.
    # Package-level failures (build or setup) have no Test field; a test
    # with its own fail event is not a failed leg.
    bindings = {}
    failed = set()
    for line in stream:
        line = line.strip()
        if not line:
            continue
        try:
            event = json.loads(line)
        except json.JSONDecodeError as e:
            raise UsageError(f"malformed JSON in test stream: {e}")
        if not isinstance(event, dict):
            continue
        if show_output and isinstance(event.get("Output"), str):
            print(event["Output"], end="", flush=True)
        if "Test" in event:
            if event.get("Action") == "pass":
                bindings[(event.get("Package", ""), event["Test"])] = None
            continue
        action = event.get("Action")
        package = event.get("Package")
        if not isinstance(package, str):
            continue
        if action == "fail" or (action == "output" and "[setup failed]" in str(event.get("Output", ""))):
            failed.add(package)
    return list(bindings), failed


def discovered_subtests(tests):
    """Return {test function: [last segments]} and the set of segments seen."""
    funcs = {}
    segments = set()
    for full in tests:
        func, _, _ = full.partition("/")
        funcs.setdefault(func, [])
        last = full.rsplit("/", 1)[-1]
        funcs[func].append(last)
        segments.add(last)
    return funcs, segments


def id_shaped(name):
    parts = name.split(".")
    return len(parts) == 2 and all(p and "." not in p for p in parts)


def gate_rank(gate):
    if gate not in RANKS:
        raise UsageError(f"unknown milestone {gate!r}")
    return RANKS[gate]


def scenario_rank(sid, entry):
    dt = entry.get("deferred_to")
    if dt is None:
        return 0
    if dt not in RANKS:
        raise UsageError(f"scenario {sid} has unknown deferred_to {dt!r}")
    return RANKS[dt]


def scenario_blocks(text):
    """Return each `#### Scenario:` block: its heading line plus the body up
    to the next heading line (any level) or EOF."""
    blocks = []
    current = None
    for line in text.splitlines():
        if line.startswith("#### Scenario:"):
            current = [line]
            blocks.append(current)
        elif current is not None:
            if HEADING.match(line):
                current = None
            else:
                current.append(line)
    return ["\n".join(b) for b in blocks]


def scan_specs(specs_dir):
    """Return ({scenario id: {capability: block count}}, [(capability, heading)]) across the specs."""
    owners = {}
    idless = []
    for path in sorted(Path(specs_dir).glob("*/spec.md")):
        cap = path.parent.name
        try:
            text = path.read_text(encoding="utf-8")
        except OSError as e:
            raise UsageError(f"cannot read spec {path}: {e}")
        for block in scenario_blocks(text):
            ids = set(ID_DECL.findall(block))
            if not ids:
                heading = block.splitlines()[0].removeprefix("#### Scenario:").strip()
                idless.append((cap, heading))
                continue
            for sid in ids:
                owners.setdefault(sid, {})
                owners[sid][cap] = owners[sid].get(cap, 0) + 1
    return owners, idless


def check_binding_hygiene(registry, bindings):
    """Return failure lines for unknown keys or single-owner binding entries."""
    failures = []
    for sid in sorted(bindings):
        entry = bindings[sid]
        if not isinstance(entry, dict):
            raise UsageError(f"bindings entry is not an object: {sid}")
        require_binding_objects(entry, "bindings", sid)
        require_binding_objects(entry, "full_lane", sid)
        if sid not in registry:
            failures.append(f"binding_unknown {sid}")
            continue
        if "bindings" in entry and len(entry.get("bindings") or []) < 2:
            failures.append(f"binding_single_owner {sid}")
    return failures


def check_provenance(registry, specs_dir, exceptions, bindings=None):
    """Return the provenance failure lines, sorted."""
    owners, idless = scan_specs(specs_dir)
    failures = [f"provenance_missing_id {cap} ({heading})" for cap, heading in idless]
    for sid, blocks in owners.items():
        if sid not in registry:
            capabilities = ", ".join(sorted(blocks))
            failures.append(f"provenance_unregistered {sid} ({capabilities})")
    for sid, entry in registry.items():
        cap = entry.get("capability", "")
        blocks = owners.get(sid, {})
        own = blocks.get(cap, 0)
        excepted = sid in exceptions
        if own and excepted:
            failures.append(f"provenance_stale {sid}")
        if own > 1 or len(blocks) > 1:
            failures.append(f"provenance_duplicate {sid}")
        if not own and not excepted:
            if blocks:
                others = ", ".join(sorted(blocks))
                failures.append(f"provenance_wrong_capability {sid} ({others})")
            else:
                failures.append(f"provenance_missing {sid}")
    for sid in sorted(exceptions):
        if sid not in registry:
            failures.append(f"provenance_stale {sid}")
    if bindings is not None:
        failures.extend(check_binding_hygiene(registry, bindings))
    return sorted(failures)


def require_binding_objects(entry, key, sid):
    for item in entry.get(key) or []:
        if not isinstance(item, dict):
            raise UsageError(f"bindings {key} entry is not an object: {sid}")


def binding_list(entry, key):
    out = []
    for item in entry.get(key) or []:
        if not isinstance(item, dict):
            continue
        out.append(
            (str(item.get("package", "")), str(item.get("test", "")), str(item.get("reason", "") or ""))
        )
    return out


def check_bindings(registry, observed, bindings):
    """Return (failure lines, review lines, unexecuted full-lane candidates).
    A contested ID (more than one owner) additionally lists each owner and the
    binding count so the gate report names both paths."""
    failures = check_binding_hygiene(registry, bindings)
    review = []
    unexecuted = []
    by_segment = {}
    for pkg, test in observed:
        by_segment.setdefault(test.rsplit("/", 1)[-1], set()).add((pkg, test))

    for sid in sorted(registry):
        entry = bindings.get(sid) or {}
        require_binding_objects(entry, "bindings", sid)
        approved = binding_list(entry, "bindings")
        owners = sorted(by_segment.get(sid, ()))
        sid_failures = []
        if len(owners) > 1:
            if not approved:
                sid_failures.append(f"binding_missing_approval {sid}")
            else:
                approved_set = {(p, t) for p, t, _ in approved}
                for pkg, test in owners:
                    if (pkg, test) not in approved_set:
                        sid_failures.append(f"binding_unexpected {sid} ({pkg} {test})")
                for pkg, test, reason in approved:
                    if (pkg, test) not in owners:
                        sid_failures.append(f"binding_approved_absent {sid} ({pkg} {test})")
                    elif not reason.strip():
                        sid_failures.append(f"binding_missing_approval {sid}")
        else:
            for pkg, test, reason in approved:
                if (pkg, test) not in owners:
                    sid_failures.append(f"binding_approved_absent {sid} ({pkg} {test})")
                elif not reason.strip():
                    sid_failures.append(f"binding_missing_approval {sid}")
        require_binding_objects(entry, "full_lane", sid)
        for pkg, test, _ in binding_list(entry, "full_lane"):
            if (pkg, test) not in observed:
                unexecuted.append((sid, pkg, test))
        if sid_failures and len(owners) > 1:
            for pkg, test in owners:
                review.append(f"binding_owner {sid} ({pkg} {test})")
            review.append(f"binding_count {sid} {len(owners)}")
        failures.extend(sid_failures)
    return failures, review, unexecuted


def binding_candidates(registry, observed):
    """Return the observed duplicate owners per ID in the approval-file shape
    with empty reasons; the dump approves nothing."""
    by_segment = {}
    for pkg, test in observed:
        by_segment.setdefault(test.rsplit("/", 1)[-1], set()).add((pkg, test))
    candidates = {}
    for sid in sorted(registry):
        owners = sorted(by_segment.get(sid, ()))
        if len(owners) > 1:
            candidates[sid] = {
                "bindings": [{"package": pkg, "test": test, "reason": ""} for pkg, test in owners]
            }
    return candidates


def spec_title(path):
    try:
        text = path.read_text(encoding="utf-8")
    except OSError:
        return ""
    for line in text.splitlines():
        if line.startswith("# "):
            title = line[2:].strip()
            if title.endswith(" Specification"):
                title = title[: -len(" Specification")]
            return title
    return ""


def render_counts_block(registry, specs_dir):
    counts = {}
    first_title = {}
    for sid, entry in sorted(registry.items()):
        cap = entry.get("capability", "")
        counts[cap] = counts.get(cap, 0) + 1
        first_title.setdefault(cap, entry.get("title", sid))
    lines = ["| Capability | Title | Scenarios |", "|---|---|---|"]
    spec_caps = {p.parent.name for p in Path(specs_dir).glob("*/spec.md")}
    for cap in sorted(spec_caps | set(counts)):
        if cap in spec_caps:
            title = spec_title(Path(specs_dir) / cap / "spec.md")
        else:
            title = f"No spec dir: {first_title[cap]}"
        lines.append(f"| `{cap}` | {title} | {counts[cap]} |")
    return "\n".join(lines)


def display_path(path):
    p = Path(path)
    try:
        return p.resolve().relative_to(REPO).as_posix()
    except ValueError:
        return str(p)


def render_exceptions_block(registry, exceptions_display, exceptions):
    lines = [f"Total: {len(registry)} scenarios in `openspec/scenarios.json`."]
    if exceptions:
        lines += [
            "",
            f"{len(exceptions)} registered IDs have no scenario block in their owning "
            f"capability spec; each carries a reviewed exception in `{exceptions_display}`:",
            "",
        ]
        lines += [f"- `{sid}`: {exceptions[sid]}" for sid in sorted(exceptions)]
    else:
        lines += ["", "Every registered ID has a scenario block in its owning capability spec."]
    return "\n".join(lines)


def render_deferred_block(registry):
    return "\n".join(
        f"- `{sid}` deferred to `{registry[sid]['deferred_to']}`"
        for sid in sorted(registry)
        if "deferred_to" in registry[sid]
    )


def marker_bounds(text, name):
    begin = f"<!-- {name}:begin -->"
    end = f"<!-- {name}:end -->"
    b = text.find(begin)
    e = text.find(end)
    if b == -1 or e == -1 or e < b:
        raise UsageError(f"overview markers not found for {name}")
    return begin, b, e


def replace_marker_block(text, name, content):
    begin, b, e = marker_bounds(text, name)
    return text[: b + len(begin)] + "\n" + content.strip("\n") + "\n" + text[e:]


def main(argv=None):
    try:
        return run(argv)
    except UsageError as e:
        print(f"error: {e}", file=sys.stderr)
        return 2


def run(argv):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--registry", default=str(DEFAULT_REGISTRY))
    parser.add_argument("--gate", default=None)
    parser.add_argument("--test-json", default=None)
    parser.add_argument("--require-test", metavar="TEST", help="Require a pass for this full test path")
    parser.add_argument("--specs", default=str(DEFAULT_SPECS))
    parser.add_argument("--exceptions", default=str(DEFAULT_EXCEPTIONS))
    parser.add_argument("--bindings", default=str(DEFAULT_BINDINGS))
    parser.add_argument("--check-provenance", action="store_true")
    parser.add_argument("--check-bindings", action="store_true")
    parser.add_argument("--binding-candidates", default=None, metavar="FILE")
    parser.add_argument("--overview", default=None)
    parser.add_argument("--write-overview", action="store_true")
    parser.add_argument("--check-overview", action="store_true")
    args = parser.parse_args(argv)

    rank = gate_rank(args.gate) if args.gate is not None else None  # validate before opening files
    if args.overview and not (args.write_overview or args.check_overview):
        raise UsageError("--overview requires --write-overview or --check-overview")
    if (args.write_overview or args.check_overview) and not args.overview:
        raise UsageError("--write-overview/--check-overview require --overview FILE")

    registry = load_registry(args.registry) if args.require_test is None else None

    # Provenance and ledger checks read no test stream, so a bare
    # `--check-provenance/--check-overview` run must not block on stdin.
    offline_only = (
        (args.check_provenance or args.write_overview or args.check_overview)
        and args.test_json is None
        and not args.check_bindings
        and rank is None
        and not args.binding_candidates
        and args.require_test is None
    )
    if offline_only:
        observed, failed = [], set()
    elif args.test_json is not None:
        try:
            stream = open(args.test_json, "r", encoding="utf-8")
        except OSError as e:
            raise UsageError(f"cannot read test json {args.test_json}: {e}")
        with stream:
            observed, failed = parse_test_events(stream, show_output=args.require_test is not None)
    else:
        observed, failed = parse_test_events(sys.stdin, show_output=args.require_test is not None)

    if args.require_test is not None:
        if not any(test == args.require_test for _, test in observed):
            print(f"blocked: {args.require_test} did not pass", file=sys.stderr)
            return 1
        return int(bool(failed))

    funcs, segments = discovered_subtests([test for _, test in observed])

    unregistered = []
    for func in sorted(funcs):
        for seg in funcs[func]:
            if id_shaped(seg) and seg not in registry:
                unregistered.append((seg, func))

    registered = set(registry)
    covered = registered & segments
    missing = sorted(registered - segments)

    missing_in_scope = []
    if rank is not None:
        for sid in missing:
            if scenario_rank(sid, registry[sid]) <= rank:
                missing_in_scope.append(sid)

    exceptions = None
    if args.check_provenance or args.write_overview or args.check_overview:
        exceptions = load_exceptions(args.exceptions)
    bindings_path = Path(args.bindings)
    loaded_bindings = None
    if args.check_bindings or rank is not None or (args.check_provenance and bindings_path.exists()):
        if args.check_bindings or bindings_path.exists():
            loaded_bindings = load_bindings(args.bindings)
        else:
            loaded_bindings = {}
    provenance_failures = []
    if args.check_provenance:
        provenance_failures = check_provenance(registry, Path(args.specs), exceptions, bindings=loaded_bindings)

    binding_failures = []
    owner_lines = []
    unexecuted = []
    if args.check_bindings or rank is not None:
        binding_failures, owner_lines, unexecuted = check_bindings(registry, set(observed), loaded_bindings)

    stale_deferred = []
    if rank is not None:
        for sid in sorted(covered):
            if "deferred_to" in registry[sid] and scenario_rank(sid, registry[sid]) <= rank:
                dt = registry[sid]["deferred_to"]
                stale_deferred.append(f"stale_deferred {sid} (deferred_to {dt}, passed under gate {args.gate})")

    if args.binding_candidates:
        try:
            Path(args.binding_candidates).write_text(
                json.dumps(binding_candidates(registry, observed), indent=2) + "\n", encoding="utf-8"
            )
        except OSError as e:
            raise UsageError(f"cannot write binding candidates {args.binding_candidates}: {e}")

    unexecuted_in_scope = [
        (sid, pkg, test)
        for sid, pkg, test in unexecuted
        if rank is not None and scenario_rank(sid, registry[sid]) <= rank
    ]

    drift_regions = []
    if args.write_overview or args.check_overview:
        overview_path = Path(args.overview)
        try:
            text = overview_path.read_text(encoding="utf-8")
        except OSError as e:
            raise UsageError(f"cannot read overview {args.overview}: {e}")
        counts_block = render_counts_block(registry, Path(args.specs))
        exceptions_block = render_exceptions_block(registry, display_path(args.exceptions), exceptions)
        deferred_block = render_deferred_block(registry)
        if args.write_overview:
            text = replace_marker_block(text, "scenario-counts", counts_block)
            text = replace_marker_block(text, "scenario-exceptions", exceptions_block)
            text = replace_marker_block(text, "scenario-deferred", deferred_block)
            overview_path.write_text(text, encoding="utf-8")
        else:
            for name, content in (
                ("scenario-counts", counts_block),
                ("scenario-exceptions", exceptions_block),
                ("scenario-deferred", deferred_block),
            ):
                begin, b, e = marker_bounds(text, name)
                if text[b + len(begin) : e].strip("\n") != content.strip("\n"):
                    drift_regions.append(name)
                    print(f"overview_drift {name}")

    for sid in missing:
        entry = registry[sid]
        print(f"missing  {sid}  ({entry.get('capability', '')}, deferred_to {entry.get('deferred_to', 'M0')})")
    for sid, func in sorted(unregistered):
        print(f"unregistered  {sid}  ({func})")
    for line in provenance_failures:
        print(line)
    for line in binding_failures:
        print(line)
    for line in owner_lines:
        print(line)
    for line in stale_deferred:
        print(line)
    for sid, pkg, test in unexecuted:
        print(f"unexecuted_full {sid} ({pkg} {test})")
    for pkg in sorted(failed):
        print(f"failed_leg  {pkg}")

    summary = (
        f"summary registered={len(registered)} subtests={len(segments)} "
        f"covered={len(covered)} missing={len(missing)} "
        f"missing_in_scope={len(missing_in_scope)} unregistered={len(unregistered)} "
        f"failed_legs={len(failed)}"
    )
    print(summary)

    if unregistered:
        return 1
    if provenance_failures:
        return 1
    if binding_failures:
        return 1
    if stale_deferred:
        return 1
    if drift_regions:
        return 1
    if rank is not None and (missing_in_scope or unexecuted_in_scope):
        return 1
    if failed:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
