#!/usr/bin/env python3
"""Generate docs/design/types.md from openspec/specs/*/spec.md code blocks."""
import re, sys, json, pathlib, collections, subprocess
root = pathlib.Path(__file__).resolve().parent.parent
dump_args = sys.argv[1:]
dump_path = None
if dump_args:
    if len(dump_args) == 2 and dump_args[0] == '--port-dump':
        dump_path = pathlib.Path(dump_args[1])
    else:
        print('usage: gen_types_index.py [--port-dump <file>]')
        sys.exit(1)


def parse_port_dump(text):
    dumped = {}
    for line in text.splitlines():
        if not line:
            continue
        ipath, name, methods, sigs = line.split('\t')
        signatures = {}
        for entry in sigs.split(';'):
            sm = re.match(r'^(\w+)\(', entry)
            if sm:
                signatures[sm.group(1)] = entry
        dumped.setdefault(name, []).append(
            (ipath, [m for m in methods.split(',') if m], signatures))
    return dumped


def load_port_dump(root, dump_path):
    if dump_path is not None:
        text = dump_path.read_text()
        bad = [ln for ln in text.splitlines() if ln and len(ln.split('\t')) != 4]
        if bad:
            print(f'port dump failed: {dump_path} emitted malformed lines:')
            for ln in bad:
                print(repr(ln))
            sys.exit(1)
        return text
    cmd = ['go', 'run', './tools/apicheck', '-dump-ports']
    r = subprocess.run(cmd, cwd=root, capture_output=True, text=True)
    if r.returncode != 0:
        print('port dump failed: ' + ' '.join(cmd))
        print(r.stderr[-2000:])
        sys.exit(1)
    bad = [ln for ln in r.stdout.splitlines() if ln and len(ln.split('\t')) != 4]
    if bad:
        print('port dump failed: ' + ' '.join(cmd) + ' emitted malformed lines:')
        for ln in bad:
            print(repr(ln))
        sys.exit(1)
    return r.stdout


def declared_ports(root):
    ports = {}
    parse_errors = []
    owner_re = re.compile(r'MUST be owned by `([^`]+)`')
    heading_re = re.compile(r'^#{2,3} [^\n]*$', re.M)
    for p in sorted((root / 'openspec/specs').glob('*/spec.md')):
        cap = p.parent.name
        rel = f'openspec/specs/{cap}/spec.md'
        text = p.read_text()
        for bm in re.finditer(r'```go\n(.*?)```', text, re.S):
            block = bm.group(1)
            if '(illustrative)' in block:
                continue
            owner = ''
            heads = list(heading_re.finditer(text[:bm.start()]))
            if heads:
                om = owner_re.search(text[heads[-1].end():bm.start()])
                if om:
                    owner = om.group(1)
            lines = block.splitlines()
            i = 0
            while i < len(lines):
                m = re.match(r'^type (\w+)(?:\[[^\]]*\])? interface \{', lines[i])
                if not m:
                    i += 1
                    continue
                name = m.group(1)
                i += 1
                methods = []
                sigs = {}
                depth = 1
                while i < len(lines) and depth > 0:
                    line = lines[i].strip()
                    i += 1
                    if line == '}':
                        depth -= 1
                        continue
                    # Skip signature-internal lines; a wrapped struct/interface
                    # literal would otherwise read as unclassifiable.
                    if depth > 1 or name in HANDLES or name in VOCABULARY:
                        depth += line.count('{') - line.count('}')
                        continue
                    mm = re.match(r'^(\w+)\(', line)
                    if not line or line.startswith('//'):
                        pass
                    elif mm:
                        first_clean = re.sub(r'\s*//.*$', '', line).strip()
                        sig_lines = [first_clean]
                        paren_bal = first_clean.count('(') - first_clean.count(')')
                        brace_bal = first_clean.count('{') - first_clean.count('}')
                        while i < len(lines) and (paren_bal > 0 or brace_bal > 0):
                            cont = re.sub(r'\s*//.*$', '', lines[i]).strip()
                            i += 1
                            if cont:
                                sig_lines.append(cont)
                            paren_bal += cont.count('(') - cont.count(')')
                            brace_bal += cont.count('{') - cont.count('}')
                        methods.append(mm.group(1))
                        sigs[mm.group(1)] = ' '.join(sig_lines)
                        depth += brace_bal
                        continue
                    elif re.match(r'^\w+(\.\w+)?$', line):
                        pass
                    else:
                        parse_errors.append(f'port parse: {rel}: {line}')
                    depth += line.count('{') - line.count('}')
                if depth > 0 and name not in HANDLES and name not in VOCABULARY:
                    parse_errors.append(f'port parse: {rel}: unbalanced interface body: {name}')
                if name not in HANDLES and name not in VOCABULARY:
                    ports[name] = {'capability': cap, 'file': rel, 'methods': methods,
                                   'sigs': sigs, 'owner': owner}
    return ports, parse_errors


def pick_candidate(cands, pkg_name):
    if len(cands) == 1:
        return cands[0]
    same = [c for c in cands if pkg_name and c[0].rsplit('/', 1)[-1] == pkg_name]
    if same:
        cands = same
        if len(cands) == 1:
            return cands[0]
    fewest = min(c[0].count('/') for c in cands)
    cands = [c for c in cands if c[0].count('/') == fewest]
    return min(cands, key=lambda c: c[0])


def split_params(params):
    parts, depth, start = [], 0, 0
    for i, ch in enumerate(params):
        if ch in '([{':
            depth += 1
        elif ch in ')]}':
            depth -= 1
        elif ch == ',' and depth == 0:
            parts.append(params[start:i])
            start = i + 1
    parts.append(params[start:])
    return parts


def strip_param_names(param_str):
    raw = [p.strip() for p in split_params(param_str) if p.strip()]
    if not raw:
        return []

    def split_name_type(item):
        m = re.match(r'^(?!(?:chan|func|map|interface|struct)\b)([A-Za-z_]\w*)\s+(.+)$', item)
        if m:
            return m.group(1), m.group(2).strip()
        return None, item

    parsed = [split_name_type(p) for p in raw]
    if not any(n is not None for n, _ in parsed):
        return [t for _, t in parsed]
    types_out = [None] * len(parsed)
    cur_type = None
    for idx in range(len(parsed) - 1, -1, -1):
        n, t = parsed[idx]
        if n is not None:
            cur_type = t
            types_out[idx] = t
        elif re.match(r'^[A-Za-z_]\w*$', t) and cur_type is not None:
            types_out[idx] = cur_type
        else:
            types_out[idx] = t
            cur_type = None
    return types_out


def normalize_type(typ):
    typ = re.sub(r'\s+', ' ', typ.strip())
    typ = re.sub(r'struct \{\s*', 'struct{', typ)
    typ = re.sub(r';\s*', ';', typ)
    typ = re.sub(r'\s*\}', '}', typ)
    typ = re.sub(r'\bfunc\(([^)]*)\)', lambda m: 'func(' + ', '.join(normalize_type(p) for p in strip_param_names(m.group(1))) + ')', typ)
    typ = typ.replace('encoding/json.', 'json.')
    typ = re.sub(r'github\.com/victorzhuk/gohan/(?:[\w/-]+/)?[\w]+\.', '', typ)
    typ = re.sub(r'\b(?:types|stores|chains|runtime|permission|flowdef|guards|gohan|redact|evals|skills)\.', '', typ)
    return typ


def declared_signature(line):
    """Normalise a declared or shipped method line to "Name(params) (results)"."""
    line = line.strip()
    open_paren = line.find('(')
    if open_paren < 0:
        return line
    name = line[:open_paren]
    depth = 0
    params, results = '', ''
    for i, ch in enumerate(line[open_paren:], start=open_paren):
        if ch in '([{':
            depth += 1
        elif ch in ')]}':
            depth -= 1
            if depth == 0:
                params = line[open_paren + 1:i]
                results = line[i + 1:].strip()
                break
    else:
        return line
    parts = [normalize_type(t) for t in strip_param_names(params)]
    if not results or results == '()':
        results = '()'
    elif results.startswith('(') and results.endswith(')'):
        res_parts = [normalize_type(t) for t in strip_param_names(results[1:-1])]
        results = f'({", ".join(res_parts)})'
    else:
        results = f'({normalize_type(results)})'
    rendered = f'{name}({", ".join(parts)})'
    if results == '()':
        return rendered + '()'
    return f'{rendered} {results}'


rows = collections.defaultdict(list)
dups = collections.defaultdict(list)
decls = []
iface_methods = set()
exported_vars = set()
for p in sorted((root / 'openspec/specs').glob('*/spec.md')):
    cap = p.parent.name
    s = p.read_text()
    for block in re.findall(r'```go\n(.*?)```', s, re.S):
        illustrative = '(illustrative)' in block
        tier = 'illustrative' if illustrative else 'normative'
        for m in re.finditer(r'^type (\w+)(?:\[[^\]]*\])?( interface \{| struct \{|)', block, re.M):
            shape = 'interface' if 'interface' in m.group(2) else 'struct' if 'struct' in m.group(2) else 'decl'
            rows['type'].append((m.group(1), cap, tier)); dups[m.group(1)].append(cap)
            decls.append((m.group(1), cap, 'type', shape))
        for m in re.finditer(r'^func \([^)]*?(\w+)\) ([A-Z]\w*)\b', block, re.M):
            rows['func'].append((m.group(2), cap, tier)); decls.append((m.group(2), cap, 'method', m.group(1)))
        for m in re.finditer(r'^func ([A-Z]\w*)(?:\[[^\]]*\])?\(', block, re.M):
            rows['func'].append((m.group(1), cap, tier)); decls.append((m.group(1), cap, 'func', 'func'))
        for m in re.finditer(r'^(?:\t|var )(Err\w+)\s*=', block, re.M):
            rows['error'].append((m.group(1), cap, tier)); decls.append((m.group(1), cap, 'var', 'var'))
        for m in re.finditer(r'^var ([A-Z]\w*)\s*=', block, re.M):
            if not m.group(1).startswith('Err'):
                exported_vars.add(m.group(1)); decls.append((m.group(1), cap, 'var', 'var'))
        for m in re.finditer(r'^\t(\w+)\s+\w+ = (?:iota|"\w+")', block, re.M):
            rows['const'].append((m.group(1), cap, tier)); decls.append((m.group(1), cap, 'const', 'const'))
        for m in re.finditer(r'^const (\w+) ', block, re.M):
            rows['const'].append((m.group(1), cap, tier)); decls.append((m.group(1), cap, 'const', 'const'))
        for cb in re.findall(r'^const \(\n(.*?)^\)', block, re.S | re.M):
            for m in re.finditer(r'^\t(\w+)', cb, re.M):
                rows['const'].append((m.group(1), cap, tier)); decls.append((m.group(1), cap, 'const', 'const'))
        for ib in re.findall(r'interface \{(.*?)\}', block, re.S):
            for m in re.finditer(r'^\t*(?!func\b)(\w+)\(', ib, re.M):
                iface_methods.add(m.group(1))
HANDLES = {'Conversation', 'Flow'}
# Sealed interfaces only gohan's own value types implement: users match on
# them and never implement them, so they carry no port method set.
VOCABULARY = {'Block': 'messages', 'Event': 'streams'}
ifaces = []
for p_ in sorted((root / 'openspec/specs').glob('*/spec.md')):
    for m in re.finditer(r'^type (\w+)(?:\[[^\]]*\])? interface \{', p_.read_text(), re.M):
        ifaces.append((m.group(1), p_.parent.name, 'handle' if m.group(1) in HANDLES else 'port'))
ifaces = [(n, c, 'vocabulary' if n in VOCABULARY else k) for n, c, k in ifaces]
listed = {n for n, _, _ in ifaces}
for vname, vcap in VOCABULARY.items():
    if vname not in listed:
        ifaces.append((vname, vcap, 'vocabulary'))
out = ['# Types index', '', 'Generated by `tools/gen_types_index.py` from the capability specs. Every exported identifier the specs declare, with its defining capability and contract tier. Regenerate after editing any `openspec/specs/*/spec.md`; M0 task 1 diffs this against the `gohan` package.', '']
for kind, title in [('type','Types'),('func','Functions'),('const','Constants'),('error','Sentinel errors')]:
    out += [f'## {title}', '', '| Name | Capability | Tier |', '|---|---|---|']
    for name, cap, tier in sorted(set(rows[kind])):
        out.append(f'| `{name}` | `{cap}` | {tier} |')
    out.append('')
out += ['## Interfaces', '', 'Kind per `docs/design/compatibility.md`: a *port* is implemented by users or adapters and is frozen at v1 (new capability comes as an optional interface); a *handle* is implemented by gohan only and may gain methods. *vocabulary* is a sealed interface only gohan\'s own value types implement (`Block`, `Event`): users match on it and never implement it, so it has no port method set.', '', '| Name | Capability | Kind |', '|---|---|---|']
for name, cap, kind in sorted(set(ifaces)):
    out.append(f'| `{name}` | `{cap}` | {kind} |')
out.append('')
# The dump tie-break resolves duplicate entries via package_map, so the map
# must load before the port table is built.
pkg_map_path = root / 'tools/package_map.json'
if not pkg_map_path.exists():
    print(f'missing package map: {pkg_map_path.relative_to(root)}')
    sys.exit(1)
pkg_of = json.loads(pkg_map_path.read_text())
ports_declared, port_parse = declared_ports(root)
dumped = parse_port_dump(load_port_dump(root, dump_path))
# Shipped exported interfaces no normative spec block declares still belong
# in the table: compatibility.md records them as optional ports. Handles and
# internal-only interfaces stay out, as on the declared side.
shipped_only = {}
for name, cands in dumped.items():
    if name in HANDLES or name in VOCABULARY or name in ports_declared:
        continue
    ipath, methods, _ = pick_candidate(cands, '')
    if '/internal/' in ipath + '/':
        continue
    shipped_only[name] = (ipath, methods)
drift_rows = []
owner_drift = []
sig_drift = []
out += ['## Port method sets', '',
        'Method sets compare each port interface block in the capability specs with the exported interface types `tools/apicheck -dump-ports` dumps from the shipped tree. The table covers the union of the declared ports and the shipped interfaces. `match` means the declared and shipped method sets agree, `not shipped` means nothing implements the port yet, and `drift` means a shipped method set differs from the spec; only `drift` fails the run. A shipped interface that no normative spec block declares gets a row with capability `-` and status `not declared`; like `not shipped`, that is informational and does not fail the run, because `docs/design/compatibility.md` records these optional interfaces. Illustrative-tier blocks and the handles `Conversation` and `Flow` are excluded, as are interfaces in `internal/` packages, so a port declared only in an illustrative block has no row. The vocabulary interfaces `Block` and `Event` are excluded.', '',
        '| Port | Capability | Spec methods | Shipped methods | Status |', '|---|---|---|---|---|']
for name in sorted(ports_declared.keys() | shipped_only.keys()):
    if name in ports_declared:
        info = ports_declared[name]
        spec_methods = info['methods']
        spec_set = set(spec_methods)
        cands = dumped.get(name)
        if not cands:
            ipath, shipped, sigs, status = '', [], {}, 'not shipped'
        else:
            owner = info.get('owner', '')
            kept, owner_ok = cands, True
            if owner:
                kept = [c for c in cands if c[0] == owner]
                if not kept:
                    owner_ok = False
                    owner_drift.append(
                        f'port owner drift: {name} (capability {info["capability"]}): '
                        f'declared owner {owner}, shipped '
                        + ', '.join(sorted({c[0] for c in cands})))
                    kept = cands
            ipath, shipped, sigs = pick_candidate(kept, pkg_of.get(info['capability'], ''))
            status = 'match' if set(shipped) == spec_set else 'drift'
            if owner_ok:
                for method in sorted(info.get('sigs', {})):
                    if method not in sigs:
                        continue
                    want = declared_signature(info['sigs'][method])
                    got = declared_signature(sigs[method])
                    if got != want:
                        status = 'drift'
                        sig_drift.append(
                            f'port signature drift: {name}.{method} '
                            f'(capability {info["capability"]})\n'
                            f'  spec    {want}\n'
                            f'  shipped {got}')
        spec_cell = ', '.join(f'`{m}`' for m in spec_methods) or '-'
        capability = info['capability']
    else:
        ipath, shipped = shipped_only[name]
        spec_methods = []
        spec_cell = '-'
        capability = '-'
        status = 'not declared'
    shipped_cell = ', '.join(f'`{m}`' for m in shipped) or '-'
    out.append(f'| `{name}` | `{capability}` | {spec_cell} | {shipped_cell} | {status} |')
    if status == 'drift':
        drift_rows.append((name, info, ipath, spec_methods, shipped))
out.append('')
catalog_path = root / 'openspec/specs/messages/spec.md'
catalog_src = catalog_path.read_text()
BEGIN, END = '### Requirement: Error catalog', '### Requirement: Blobs'
missing_headings = [h for h in (BEGIN, END) if h not in catalog_src]
if missing_headings:
    print(f'{catalog_path.relative_to(root)}: missing heading: ' + ', '.join(repr(h) for h in missing_headings))
    sys.exit(1)
catalog_body = catalog_src[catalog_src.index(BEGIN):catalog_src.index(END)]
catalog_refs = set(re.findall(r'`\*?(Err\w+|\w+Error)\b', catalog_body))
ERR_NAME = re.compile(r'^(Err(?!or)[A-Z]\w*|[A-Z]\w{2,}Error)$')
# Every sentinel and typed error a spec declares needs a catalog row, except
# the waivers that never become a client-facing Problem: they surface as the
# model-visible Failed/Permanent tool result instead.
typed_errors = {n for n, _, _ in rows['type'] if ERR_NAME.match(n)}
# Telemetry delivery-path errors stay waived too: the export pipeline is opt-in
# infrastructure and these surface via diagnostics/slog, never a client-facing Problem.
waivers = {'SuspendError', 'ToolError', 'ToolArgsError',
           'ExportError', 'ErrExportUnsupportedSignal', 'ErrIncompatibleReplay',
           'ErrUnknownDestination', 'ErrExportQueueFull', 'ErrInstrumentLimit',
           'ErrInstrumentConflict', 'ErrDimensionLimit', 'ErrSeriesLimit',
           'ErrExportShutdown'}
missing_rows = sorted((typed_errors | {n for n, _, _ in rows['error']}) - catalog_refs - waivers)
uncatalogued = sorted(n for n, _, _ in rows['error'] if n not in catalog_refs)
# Each table row's Source column must name something, and every Err/Error
# identifier it names must be declared by some spec.
catalog_rows = []
for line in catalog_body.splitlines():
    if not line.startswith('| `gohan.'):
        continue
    cells = [c.strip() for c in line.strip().strip('|').split('|')]
    catalog_rows.append(cells)
empty_source = sorted(cells[0] for cells in catalog_rows if len(cells) < 4 or not cells[-1])
undeclared_source = []
d = {k: v for k, v in dups.items() if len(set(v)) > 1}
defined = {n for n, _, _ in rows['type']} | {n for n, _, _ in rows['func']} | {n for n, _, _ in rows['const']} | {n for n, _, _ in rows['error']} | exported_vars | iface_methods
for cells in catalog_rows:
    if len(cells) < 4:
        continue
    for name in re.findall(r'`\*?(\w+)`', cells[-1]):
        if ERR_NAME.match(name) and name not in defined:
            undeclared_source.append((cells[0], name))
builtin = set('Second Minute Millisecond string int int64 float64 bool byte error any context time json iter io Context Seq2 RawMessage Duration Time Reader ReadCloser Writer map chan func struct interface In Out S D M'.split())
undefined = collections.defaultdict(set)
for p in sorted((root / 'openspec/specs').glob('*/spec.md')):
    cap = p.parent.name
    for block in re.findall(r'```go\n(.*?)```', p.read_text(), re.S):
        for line in block.splitlines():
            if line.lstrip().startswith('//'): continue
            body = re.sub(r'^\t\w+\s+', '\t', line) if re.match(r'^\t\w+\s+\S', line) else line
            body = re.sub(r'^\t[\w, ]+\s+(\S+)$', r'\t\1', line) if re.match(r'^\t\w+, ', line) else body
            body = re.sub(r'\b[A-Z]\w*:', '', body)
            if 'struct{' in body:
                inner = body[body.index('struct{')+7:body.rfind('}')]
                body = ' '.join(f.strip().split()[-1] for f in inner.split(';') if f.strip())
            body = re.sub(r'"(?:\\.|[^"\\])*"|`[^`]*`', '""', body)
            for w in re.findall(r'\b([A-Z][A-Za-z0-9]+)\b', body):
                if w not in builtin and w not in defined and not re.match(r'^(Err|Kind|Stop|Finish|Slot|Stage|Origin|Awaiting|Entity|Verdict|Affinity|Granularity|Content|Compaction|Share|Fail|Collect|Per|Reject|Escalate|ToolChoice)', w):
                    undefined[w].add(cap)
undefined = {k: v for k, v in undefined.items() if not re.match(r'^(New|Read|Write|Put|Get|List|Load|Open|Close|Exec|Snapshot|Call|Spec|Decide|Generate|Profile|Compile|Eval|Cost|Export|Project|Compact|Schedule|Redact|Rehydrate|Detect|Bool|String|Int|Assemble|Provide|Reserve|Complete|Append|Consume|Start|Step|Heartbeat|Suspend|Resuming|Finish|ByOperation|Stale|Reclaim|Purge|PendingInput|ConsumeIf|UpdatePending|Peek|ResumeReady|ByFingerprint|Emit|Invoke|Resume|Send|Name|Granularity|Version|ID|Verify|Explain|EraseSubject|Parse|Resource|Credentials|Expire|Key|Cmd|Option|Gate|Cancel|Delete|Entries|Forget|AllowUntrustedMemory|Count|Estimate|Upload|PutFeedback|Feedback|ProviderKey|Validate|Signal|Drain|Steer|Retention|Maintain|Notify|Notices|AckNotice|StartSpan|Record|Health|NewHandler|Request|Handler|ActiveRun|AppendCompaction|AppendCompactionAudit|AppendCompactionEvent|Find|RunForSession|ValidateCompactionFallback|Acquire|Publish|Release|Report|Sweep|SetWorkspaceMeta|WithWorkspaceOwner)$', k)}
out_undef = ['## Undefined identifiers', '', ('none' if not undefined else '\n'.join(f'- `{k}`: used in {", ".join(sorted(v))}' for k, v in sorted(undefined.items()))), '']
out += ['## Duplicate definitions', '', ('none' if not d else '\n'.join(f'- `{k}`: {", ".join(sorted(set(v)))}' for k, v in sorted(d.items()))), '']
out += out_undef
# quickstart and example listings: every gohan.X must be defined
qs_missing = set()
for doc in [root / 'docs/design/scenarios.md']:
    for block in re.findall(r'```go\n(.*?)```', doc.read_text(), re.S):
        for w in re.findall(r'\bgohan\.([A-Z]\w*)', block):
            if w not in defined: qs_missing.add(w)
out += ['## Example listings', '', ('all `gohan.*` identifiers in docs/design/scenarios.md are defined' if not qs_missing else 'undefined in examples: ' + ', '.join(sorted(qs_missing))), '']
# Same name, different kind or shape, in one Go package: the collision class
# ADR-0139 removed by splitting the single core package. Package per capability
# comes from tools/package_map.json (the machine-readable form of the package
# plan in openspec/changes/archive/2026-10-05-m0-core/design.md).
# Names the driver package `gohan` declares directly (ADR-0139): what users
# call. A declaration whose name and kind match here routes to `gohan` even
# when its capability maps to a leaf package, so it cannot collide with a
# same-spelling leaf declaration. Add new driver names here by name, not by
# regex; give each the kinds the driver actually declares.
driver_declared = {
    'Build': {'func'},
    'Option': {'type'},
    'Stack': {'type'},
    'Flow': {'type'},
    'FlowFunc': {'type'},
    'Conversation': {'type'},
    'Drive': {'func'},
    'DriveResume': {'func'},
    'Recover': {'func'},
    'Inspect': {'func'},
    'Explain': {'func'},
    'NewTool': {'func'},
    'Runnable': {'type', 'func'},
    'Retryable': {'func'},
}
unmapped = sorted({cap for _, cap, _, _ in decls if cap not in pkg_of})
by_pkg = collections.defaultdict(list)
for name, cap, kind, shape in decls:
    # Method names live in the receiver's namespace, not the package's.
    if cap in pkg_of and kind != 'method':
        pkg = 'gohan' if kind in driver_declared.get(name, ()) else pkg_of[cap]
        by_pkg[(pkg, name)].append((kind, shape, cap))
collisions = []
for (pkg, name), ds in sorted(by_pkg.items()):
    variants = sorted({(k, s) for k, s, _ in ds})
    if len(variants) > 1:
        caps = ', '.join(sorted({c for _, _, c in ds}))
        detail = ' vs '.join(f'{k}/{s}' for k, s in variants)
        collisions.append(f'`{name}` in package `{pkg}` ({caps}): {detail}')
undefined.update({k: {'docs/design/scenarios.md'} for k in qs_missing})
# A parse failure leaves port rows untrustworthy; keep the previous doc.
if not port_parse:
    (root / 'docs/design/types.md').write_text('\n'.join(out))
for name, info, ipath, spec_methods, shipped in drift_rows:
    spec_set, shipped_set = set(spec_methods), set(shipped)
    print(f'port method-set drift: {name} (capability {info["capability"]})')
    print(f'  spec    {info["file"]}: ' + ', '.join(spec_methods))
    print(f'  shipped {ipath}: ' + (', '.join(shipped) if shipped else '(none)'))
    for m in sorted(shipped_set - spec_set):
        print(f'  shipped but not declared: {m}')
    for m in sorted(spec_set - shipped_set):
        print(f'  declared but not shipped: {m}')
for line in owner_drift:
    print(line)
for line in sig_drift:
    print(line)
for e in port_parse:
    print(e)
print({**{k: len(set(v)) for k, v in rows.items()}, 'port-drift': [n for n, *_ in drift_rows]}, 'dups:', d, 'undefined:', sorted(undefined), 'uncatalogued:', uncatalogued, 'missing-rows:', missing_rows, 'empty-source:', empty_source, 'undeclared-source:', undeclared_source, 'collisions:', collisions, 'unmapped-capabilities:', unmapped)
sys.exit(1 if d or undefined or uncatalogued or missing_rows or empty_source or undeclared_source or collisions or unmapped or drift_rows or owner_drift or sig_drift or port_parse else 0)
