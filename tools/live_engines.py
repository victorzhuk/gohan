#!/usr/bin/env python3
"""Start and stop the disposable pinned live engines for the live witnesses.

`live_engines.py up` runs three single-node containers (Kafka, Temporal,
Zeebe) with their host ports bound to loopback only and waits until each
engine reports ready within the deadline. On success it prints the LIVE_*
variables the live witnesses consume, on stdout or into the file given
with --env. Any failure, including an interruption, removes every
container this invocation started before it exits; containers started by
another invocation are never touched. A start command that times out
discards the container it may have created, fenced by the invocation
label, and every Docker call carries a finite timeout.
`live_engines.py down` removes the
containers carrying this tool's ownership label; a same-name container
without the label is reported and left in place. The tool keeps no state
beyond the containers: no credentials, no hosted settings, no persistent
host configuration.
"""

import argparse
import signal
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request
import uuid

PINS = {
    "kafka": {
        "container": "gohan-live-kafka",
        # apache/kafka:4.4.0, multi-arch digest verified 2026-11-26.
        "image": "apache/kafka@sha256:833b867a9585a141da455dc2b57431c65cbccb27f11c91f694444cca9f777e0f",
        "version": "4.4.0",
        "ports": (9092,),
        "env": (
            "KAFKA_NODE_ID=1",
            "KAFKA_PROCESS_ROLES=broker,controller",
            "KAFKA_LISTENERS=PLAINTEXT://:9092,CONTROLLER://:9093",
            "KAFKA_LISTENER_SECURITY_PROTOCOL_MAP=CONTROLLER:PLAINTEXT,PLAINTEXT:PLAINTEXT",
            "KAFKA_ADVERTISED_LISTENERS=PLAINTEXT://localhost:9092",
            "KAFKA_CONTROLLER_QUORUM_VOTERS=1@localhost:9093",
            "KAFKA_CONTROLLER_LISTENER_NAMES=CONTROLLER",
            "KAFKA_INTER_BROKER_LISTENER_NAME=PLAINTEXT",
            "KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR=1",
            "KAFKA_TRANSACTION_STATE_LOG_REPLICATION_FACTOR=1",
            "KAFKA_TRANSACTION_STATE_LOG_MIN_ISR=1",
            "KAFKA_GROUP_INITIAL_REBALANCE_DELAY_MS=0",
        ),
        "endpoint_var": "LIVE_KAFKA_BROKER",
        "endpoint": "127.0.0.1:9092",
        "version_var": "LIVE_KAFKA_VERSION",
    },
    "temporal": {
        "container": "gohan-live-temporal",
        # temporalio/temporal:1.10.1, multi-arch digest verified 2026-12-29.
        "image": "temporalio/temporal@sha256:b228dadf9cdb6c7c02a1394b89dd76f827aac9760e458fce42f0899a10141225",
        "version": "1.10.1",
        "ports": (7233,),
        "command": ("server", "start-dev", "--ip", "0.0.0.0", "--db-filename", "/home/temporal/temporal.db"),
        "endpoint_var": "LIVE_TEMPORAL_ENDPOINT",
        "endpoint": "127.0.0.1:7233",
        "version_var": "LIVE_TEMPORAL_VERSION",
    },
    "zeebe": {
        "container": "gohan-live-zeebe",
        # camunda/zeebe:8.8.48, multi-arch digest verified 2026-11-26.
        "image": "camunda/zeebe@sha256:3f0f2fc2010d834fc3c06c4ba6cfbe7b9fa0a86b4a4f36760f01fd8e2669833e",
        "version": "8.8.48",
        "ports": (26500, 9600),  # 9600 is the readiness probe port.
        # The 8.8 image defaults secondary storage to Elasticsearch and blocks
        # broker startup on the Camunda exporter retrying against it; none
        # disables both, so a disposable single broker starts standalone. The
        # embedded gateway binds 0.0.0.0:26500 by default (the unified knob is
        # camunda.api.grpc.port, replacing zeebe.broker.gateway.network.port),
        # so the pinned 26500 mapping needs no gateway setting. The image also
        # defaults to a basic-auth-protected API (method: basic,
        # unprotectedApi: false), which makes Topology reject requests without
        # an Authorization header; CAMUNDA_SECURITY_AUTHENTICATION_UNPROTECTEDAPI=true
        # is the documented development-only unauthenticated mode, applied here
        # because this container is disposable and bound to the loopback only.
        # Authorization checks stay enabled by default in that mode and reject
        # BPMN deploy with PermissionDenied (CREATE on RESOURCE) for the
        # unauthenticated identity, so the documented development pairing adds
        # CAMUNDA_SECURITY_AUTHORIZATIONS_ENABLED=false.
        "env": (
            "CAMUNDA_DATA_SECONDARYSTORAGE_TYPE=none",
            "CAMUNDA_SECURITY_AUTHENTICATION_UNPROTECTEDAPI=true",
            "CAMUNDA_SECURITY_AUTHORIZATIONS_ENABLED=false",
        ),
        "endpoint_var": "LIVE_CAMUNDA_ENDPOINT",
        "endpoint": "127.0.0.1:26500",
        "version_var": "LIVE_CAMUNDA_VERSION",
    },
}

READY_PROBES = {
    "kafka": ("exec", "/opt/kafka/bin/kafka-broker-api-versions.sh", "--bootstrap-server", "localhost:9092"),
    "temporal": ("exec", "temporal", "operator", "namespace", "describe", "default"),
    # 8.8 redirects /ready to the actuator; readiness is actuator health plus
    # the gateway port accepting connections.
    "zeebe": ("zeebe", "http://127.0.0.1:9600/actuator/health", 26500),
}

POLL_SECONDS = 2
PROBE_TIMEOUT_SECONDS = 30

# Finite bounds so a hung Docker daemon cannot stall the tool past its own
# deadline: a start stays generous enough for a cold pinned-image pull, and
# the settle window covers a daemon that creates the container after its
# start command was killed.
START_TIMEOUT_SECONDS = 300
REMOVE_TIMEOUT_SECONDS = 30
INSPECT_TIMEOUT_SECONDS = 10
START_SETTLE_ATTEMPTS = 5
START_SETTLE_SECONDS = 1

OWNERSHIP_LABEL_KEY = "gohan.live-engines"
INVOCATION_LABEL = "gohan.live-invocation"

_stopping = False


class EngineError(Exception):
    pass


def _stop(_signum, _frame):
    global _stopping
    _stopping = True


def docker(*argv, timeout=None):
    try:
        return subprocess.run(
            ["docker", *argv], capture_output=True, text=True, timeout=timeout, check=False
        )
    except FileNotFoundError as err:
        raise EngineError(f"docker not found: {err}") from err
    except subprocess.TimeoutExpired as err:
        raise EngineError(f"docker {' '.join(argv[:2])} timed out") from err


def ready(name, timeout):
    spec = READY_PROBES[name]
    if spec[0] == "exec":
        run = docker("exec", PINS[name]["container"], *spec[1:], timeout=timeout)
        return run.returncode == 0
    start = time.monotonic()
    try:
        with urllib.request.urlopen(spec[1], timeout=min(5, timeout)) as response:
            if response.status != 200:
                return False
    except (urllib.error.URLError, OSError):
        return False
    left = timeout - (time.monotonic() - start)
    try:
        with socket.create_connection(("127.0.0.1", spec[2]), timeout=min(3, max(0.0, left))):
            return True
    except OSError:
        return False


def start_engines(started, invocation):
    """Start each engine in order, appending to `started` as containers come up."""
    for name, pin in PINS.items():
        argv = [
            "run",
            "-d",
            "--rm",
            "--name",
            pin["container"],
            "--label",
            f"{OWNERSHIP_LABEL_KEY}=true",
            "--label",
            f"{INVOCATION_LABEL}={invocation}",
        ]
        for port in pin["ports"]:
            argv += ["-p", f"127.0.0.1:{port}:{port}"]
        for item in pin.get("env", ()):
            argv += ["-e", item]
        argv.append(pin["image"])
        argv += list(pin.get("command", ()))
        try:
            run = docker(*argv, timeout=START_TIMEOUT_SECONDS)
        except EngineError:
            discard_timed_out_start(pin["container"], invocation)
            raise
        if run.returncode != 0:
            detail = run.stderr.strip()
            if "already in use" in detail:
                detail += " (a stack is already running; remove it with the down command)"
            raise EngineError(f"{name} failed to start: {detail}")
        started.append(name)


def wait_ready(names, deadline):
    pending = list(names)
    limit = time.monotonic() + deadline
    while pending:
        if _stopping:
            raise EngineError("interrupted")
        remaining = limit - time.monotonic()
        if remaining <= 0:
            break
        for name in list(pending):
            remaining = limit - time.monotonic()
            if remaining <= 0:
                break
            if ready(name, min(PROBE_TIMEOUT_SECONDS, remaining)):
                print(f"live_engines: {name} ready", file=sys.stderr)
                pending.remove(name)
        if pending:
            time.sleep(min(POLL_SECONDS, max(0.0, limit - time.monotonic())))
    if pending:
        raise EngineError(f"not ready within {deadline}s: {', '.join(pending)}")


def write_env(path):
    lines = []
    for pin in PINS.values():
        lines.append(f"{pin['endpoint_var']}={pin['endpoint']}")
        lines.append(f"{pin['version_var']}={pin['version']}")
    text = "\n".join(lines) + "\n"
    if path is None:
        sys.stdout.write(text)
    else:
        prefix = ""
        try:
            with open(path, "rb") as existing:
                data = existing.read()
                if data and not data.endswith(b"\n"):
                    prefix = "\n"
        except FileNotFoundError:
            pass
        with open(path, "a", encoding="utf-8") as handle:
            handle.write(prefix + text)


def discard_timed_out_start(container, invocation):
    """Remove the container a killed start command may still have created.

    The settle window covers a daemon that finishes creating the container
    after the command timed out. Only a container carrying this invocation's
    label is removed; cleanup problems are reported without masking the
    start failure that caused them.
    """
    inspect = None
    for attempt in range(START_SETTLE_ATTEMPTS):
        try:
            inspect = docker(
                "inspect", "--format", "{{json .Config.Labels}}", container, timeout=INSPECT_TIMEOUT_SECONDS
            )
        except EngineError as err:
            print(f"live_engines: inspecting {container} after its timed-out start failed: {err}", file=sys.stderr)
            return
        if inspect.returncode == 0:
            break
        if "No such object" not in inspect.stderr:
            print(f"live_engines: inspecting {container} after its timed-out start failed: {inspect.stderr.strip()}", file=sys.stderr)
            return
        if attempt == START_SETTLE_ATTEMPTS - 1:
            return
        time.sleep(START_SETTLE_SECONDS)
    if f'"{INVOCATION_LABEL}":"{invocation}"' not in inspect.stdout:
        return
    if remove_container(container):
        print(
            f"live_engines: {container} outlived its timed-out start and waits for the next down",
            file=sys.stderr,
        )


def remove_container(container):
    try:
        run = docker("rm", "-f", container, timeout=REMOVE_TIMEOUT_SECONDS)
    except EngineError as err:
        print(f"live_engines: failed to remove {container}: {err}", file=sys.stderr)
        return 1
    if run.returncode == 0 or "No such container" in run.stderr:
        print(f"live_engines: removed {container}", file=sys.stderr)
        return 0
    print(f"live_engines: failed to remove {container}: {run.stderr.strip()}", file=sys.stderr)
    return 1


def teardown(names):
    return sum(remove_container(PINS[name]["container"]) for name in names)


def remove_stack():
    failures = 0
    for pin in PINS.values():
        try:
            run = docker(
                "inspect", "--format", "{{json .Config.Labels}}", pin["container"], timeout=INSPECT_TIMEOUT_SECONDS
            )
        except EngineError as err:
            print(f"live_engines: failed to inspect {pin['container']}: {err}", file=sys.stderr)
            failures += 1
            continue
        if run.returncode != 0:
            if "No such object" in run.stderr:
                continue
            print(f"live_engines: failed to inspect {pin['container']}: {run.stderr.strip()}", file=sys.stderr)
            failures += 1
            continue
        if f'"{OWNERSHIP_LABEL_KEY}":"true"' not in run.stdout:
            print(
                f"live_engines: skipped {pin['container']}: not started by this tool",
                file=sys.stderr,
            )
            continue
        failures += remove_container(pin["container"])
    return failures


def parse_args(argv):
    parser = argparse.ArgumentParser(description="Start or stop the disposable pinned live engines")
    sub = parser.add_subparsers(dest="command", required=True)
    up = sub.add_parser("up", help="start the engines and print the LIVE_* variables")
    up.add_argument("--env", help="write the LIVE_* variables to this file instead of stdout")
    up.add_argument("--deadline", type=int, default=240, help="readiness deadline in seconds (default 240)")
    sub.add_parser("down", help="stop and remove the engines started by this tool")
    return parser.parse_args(argv)


def main(argv):
    args = parse_args(argv)
    if args.command == "down":
        return 1 if remove_stack() else 0
    started = []
    invocation = uuid.uuid4().hex[:12]
    try:
        start_engines(started, invocation)
        wait_ready(started, args.deadline)
        write_env(args.env)
    except EngineError as err:
        print(f"live_engines: {err}", file=sys.stderr)
        teardown(started)
        return 1
    except KeyboardInterrupt:
        teardown(started)
        return 130
    except OSError as err:
        print(f"live_engines: writing the LIVE_* variables failed: {err}", file=sys.stderr)
        teardown(started)
        return 1
    return 0


if __name__ == "__main__":
    signal.signal(signal.SIGINT, _stop)
    signal.signal(signal.SIGTERM, _stop)
    sys.exit(main(sys.argv[1:]))
