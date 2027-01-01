#!/usr/bin/env python3
"""Run the workspace go test -json legs for the spec coverage pipeline.

`spec_legs.py coverage` and `spec_legs.py gate` execute the nineteen
workspace legs in order and emit each leg's `go test -json` stream on
stdout, so the consumer reads one concatenated stream. The gate mode runs
the store legs with `-tags full`. A failed or missing leg is named on
stderr and stops the run before any later leg starts. An interruption
kills the active leg's detached process group before the producer exits.
"""

import os
import signal
import subprocess
import sys
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent

LEGS = (
    ".",
    "adapter/otel",
    "adapter/mcp",
    "adapter/openfeature",
    "adapter/openai",
    "adapter/anthropic",
    "adapter/eino",
    "adapter/httpapi",
    "adapter/adkgo",
    "adapter/docker",
    "adapter/e2b",
    "adapter/jev",
    "adapter/cel",
    "adapter/lispico",
    "adapter/langfuse",
    "adapter/agui",
    "adapter/postgres",
    "adapter/redis",
    "examples",
)

FULL_LANE_LEGS = frozenset({"adapter/postgres", "adapter/redis"})
LONG_LEGS = frozenset({"adapter/httpapi", "adapter/docker"})

_running = None
_interrupted = None


def leg_argv(leg, gate):
    argv = ["go"]
    if leg != ".":
        argv += ["-C", leg]
    argv += ["test", "-json", "-short", "-p", "2"]
    full = gate and leg in FULL_LANE_LEGS
    argv += ["-timeout", "10m" if (full or leg in LONG_LEGS) else "2m"]
    if full:
        argv += ["-tags", "full"]
    argv += ["./..."]
    return argv


def qualification_argv(leg):
    # Release qualification runs the storage full lanes non-short so the
    # PostgreSQL bloat soak executes; the fast gate stays -short.
    return ["go", "-C", leg, "test", "-json", "-p", "2", "-timeout", "30m", "-tags", "full", "./..."]


def leg_name(leg):
    return "root" if leg == "." else leg


def kill_group(child, sig):
    try:
        os.killpg(child.pid, sig)
    except OSError:
        pass


def stop_running(signum, _frame):
    # Latch the first interrupt and kill the registered group once. The
    # handler calls no Popen method and reaps nothing, because Popen.wait
    # holds a lock it must not re-enter; the loop's proc.wait reaps the
    # killed child instead.
    global _interrupted
    if _interrupted is not None:
        return
    _interrupted = signum
    child = _running
    if child is not None:
        kill_group(child, signal.SIGKILL)


def main(argv):
    if len(argv) != 1 or argv[0] not in ("coverage", "gate", "qualification"):
        print(f"usage: {Path(sys.argv[0]).name} {{coverage,gate,qualification}}", file=sys.stderr)
        return 2
    mode = argv[0]
    gate = mode == "gate"
    legs = sorted(FULL_LANE_LEGS) if mode == "qualification" else LEGS
    signal.signal(signal.SIGINT, stop_running)
    signal.signal(signal.SIGTERM, stop_running)
    global _running
    for leg in legs:
        argv_leg = qualification_argv(leg) if mode == "qualification" else leg_argv(leg, gate)
        proc = subprocess.Popen(
            argv_leg, cwd=REPO, start_new_session=(os.name == "posix")
        )
        _running = proc
        if _interrupted is not None:
            # The interrupt landed before registration, so the handler found
            # no registered group to kill; the group is registered here.
            kill_group(proc, signal.SIGKILL)
        status = proc.wait()
        _running = None
        if _interrupted is not None:
            raise SystemExit(128 + _interrupted)
        if status != 0:
            print(f"leg failed: {leg_name(leg)}", file=sys.stderr)
            return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
