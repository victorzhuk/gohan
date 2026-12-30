"""Tests for the error-catalog checks in gen_types_index.py."""
import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest

SCRIPT = pathlib.Path(__file__).resolve().parent / 'gen_types_index.py'

CATALOG = """### Requirement: Error catalog

| Code | Kind | HTTP | Source |
|---|---|---|---|
| `gohan.foo` | Permanent | 401 | `ErrFoo` |

#### Scenario: every sentinel has a code
ID: `errors.every-sentinel-has-code`
- WHEN `just spec-types` runs
- THEN every sentinel and typed error declared in a spec appears in the catalog

### Requirement: Blobs

#### Scenario: blob stored by reference
ID: `messages.blob-stored-by-ref`
- WHEN `Send` carries a 3 MB `Image`
- THEN `SessionLog` holds the block with `Blob{Ref, SHA256, Bytes}`
"""

STORES = """```go
var ErrFoo = errors.New("gohan: foo")
```
"""

PORT_SPEC = """```go
type Port interface {
	Read(ctx context.Context) (string, error)
}
```
"""

REDACTION = """### Requirement: Tenant redaction key source

The redaction key source MUST be owned by `github.com/victorzhuk/gohan/std/redact` and MUST provide this interface:

```go
type KeySource interface {
	Key(ctx context.Context, tenant string) ([]byte, error)
}
```
"""


MESSAGES = ""


TOOLS = ""


def make_tree(tmp, stores=STORES, messages=MESSAGES, tools=TOOLS, catalog=CATALOG,
              redaction='', dump=''):
    for rel in ('openspec/specs/messages', 'openspec/specs/stores',
                'openspec/specs/redaction', 'tools', 'docs/design'):
        (tmp / rel).mkdir(parents=True, exist_ok=True)
    (tmp / 'openspec/specs/stores/spec.md').write_text(stores)
    (tmp / 'openspec/specs/redaction/spec.md').write_text(redaction)
    (tmp / 'openspec/specs/messages/spec.md').write_text(messages + catalog)
    if tools:
        (tmp / 'openspec/specs/tools').mkdir(parents=True, exist_ok=True)
        (tmp / 'openspec/specs/tools/spec.md').write_text(tools)
    (tmp / 'docs/design/scenarios.md').write_text('')
    shutil.copy(SCRIPT, tmp / 'tools/gen_types_index.py')
    shutil.copy(SCRIPT.parent / 'package_map.json', tmp / 'tools/package_map.json')
    (tmp / 'tools/portdump.txt').write_text(dump)


def run_tree(tmp):
    return subprocess.run(
        [sys.executable, str(tmp / 'tools/gen_types_index.py'),
         '--port-dump', str(tmp / 'tools' / 'portdump.txt')],
        capture_output=True, text=True, timeout=60,
    )


class GenTypesIndexTest(unittest.TestCase):
    def setUp(self):
        self.tmp = pathlib.Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)

    def test_healthy_fixture_passes(self):
        make_tree(self.tmp)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)

    def test_typed_error_without_row_fails(self):
        make_tree(self.tmp, stores=STORES + "```go\ntype LeakError struct{}\n```\n")
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('missing-rows:', r.stdout)
        self.assertIn('LeakError', r.stdout)

    def test_row_without_source_fails(self):
        catalog = CATALOG.replace(
            '| `gohan.foo` | Permanent | 401 | `ErrFoo` |',
            '| `gohan.foo` | Permanent | 401 |  |',
        )
        make_tree(self.tmp, catalog=catalog)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('empty-source:', r.stdout)
        self.assertIn('gohan.foo', r.stdout)

    def test_source_naming_undeclared_error_fails(self):
        catalog = CATALOG.replace('`ErrFoo`', '`ErrGhost`')
        make_tree(self.tmp, catalog=catalog)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('undeclared-source:', r.stdout)
        self.assertIn('ErrGhost', r.stdout)

    def test_same_name_different_kind_in_one_package_fails(self):
        # messages and model both map to package `types` in package_map.json.
        make_tree(self.tmp, stores=STORES)
        (self.tmp / 'openspec/specs/stores/spec.md').unlink()
        (self.tmp / 'openspec/specs/model').mkdir()
        (self.tmp / 'openspec/specs/model/spec.md').write_text(
            "```go\nvar ErrFoo = errors.New(\"gohan: foo\")\ntype Ghost struct{}\n```\n"
        )
        (self.tmp / 'openspec/specs/messages/spec.md').write_text(
            "```go\nconst Ghost int = 1\n```\n" + CATALOG
        )
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('collisions:', r.stdout)
        self.assertIn('Ghost', r.stdout)
        self.assertIn('types', r.stdout)

    def test_driver_declared_name_does_not_collide_with_leaf_const(self):
        # `Retryable` is a messages const (package `types`) and the driver
        # function `gohan.Retryable` declared by the tools spec; the driver
        # routes to package `gohan` per ADR-0139, so this is not a collision.
        make_tree(
            self.tmp,
            messages="```go\nconst Retryable int = 1\n```\n",
            tools="```go\nfunc Retryable(err error) bool\n```\n",
        )
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn('collisions: []', r.stdout)

    def test_genuine_leaf_collision_still_fails(self):
        # Same spelling, two leaf declarations, different kinds: a real
        # same-package collision that the driver routing must not mask.
        make_tree(self.tmp, messages="```go\nconst Retryable int = 1\n```\n")
        (self.tmp / 'openspec/specs/model').mkdir()
        (self.tmp / 'openspec/specs/model/spec.md').write_text(
            "```go\ntype Retryable struct{}\n```\n"
        )
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('collisions:', r.stdout)
        self.assertIn('Retryable', r.stdout)
        self.assertIn('types', r.stdout)

    def test_toolargs_error_is_waived_from_catalog(self):
        # `ToolArgsError` never becomes a client-facing Problem; like
        # `*SuspendError` and `ToolError` it needs no catalog row.
        make_tree(self.tmp, stores=STORES + "```go\ntype ToolArgsError struct{}\n```\n")
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertNotIn('ToolArgsError', r.stdout)

    def test_unmapped_capability_fails(self):
        make_tree(self.tmp)
        d = self.tmp / 'openspec/specs/zzunmapped'
        d.mkdir()
        (d / 'spec.md').write_text("```go\ntype Thing struct{}\n```\n")
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('unmapped-capabilities:', r.stdout)
        self.assertIn('zzunmapped', r.stdout)

    def test_missing_catalog_heading_fails_cleanly(self):
        catalog = CATALOG.replace('### Requirement: Blobs', '### Requirement: Removed')
        make_tree(self.tmp, catalog=catalog)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('openspec/specs/messages/spec.md', r.stdout)
        self.assertIn('### Requirement: Blobs', r.stdout)
        self.assertNotIn('Traceback', r.stderr)

    def test_port_method_sets_all_match(self):
        make_tree(self.tmp, stores=STORES + PORT_SPEC,
                  dump='github.com/victorzhuk/gohan/stores\tPort\tRead\tRead(context.Context) (string, error)\n')
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        doc = (self.tmp / 'docs/design/types.md').read_text()
        start = doc.index('## Port method sets')
        section = doc[start:doc.index('\n## ', start)]
        self.assertIn(
            '| Port | Capability | Spec methods | Shipped methods | Status |\n'
            '|---|---|---|---|---|', section)
        self.assertIn('| `Port` | `stores` | `Read` | `Read` | match |', doc)

    def test_shipped_extra_method_drifts(self):
        make_tree(self.tmp, stores=STORES + PORT_SPEC,
                  dump='github.com/victorzhuk/gohan/stores\tPort\tRead,Extra\tRead(context.Context) (string, error);Extra()()\n')
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('port method-set drift: Port (capability stores)', r.stdout)
        self.assertIn('  spec    openspec/specs/stores/spec.md: Read', r.stdout)
        self.assertIn('  shipped github.com/victorzhuk/gohan/stores: Read, Extra', r.stdout)
        self.assertIn('shipped but not declared: Extra', r.stdout)
        self.assertIn("'port-drift': ['Port']", r.stdout)

    def test_shipped_missing_declared_method_drifts(self):
        spec = """```go
type Port interface {
	Read(ctx context.Context) (string, error)
	Other(ctx context.Context) error
}
```
"""
        make_tree(self.tmp, stores=STORES + spec,
                  dump='github.com/victorzhuk/gohan/stores\tPort\tRead\tRead(context.Context) (string, error)\n')
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('declared but not shipped: Other', r.stdout)

    def test_declared_port_without_dump_is_not_shipped(self):
        make_tree(self.tmp, stores=STORES + PORT_SPEC)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        doc = (self.tmp / 'docs/design/types.md').read_text()
        self.assertIn('| `Port` | `stores` | `Read` | - | not shipped |', doc)

    def test_handle_interface_stays_out_of_port_table(self):
        spec = """```go
type Conversation interface {
	Send(ctx context.Context) error
}
```
"""
        make_tree(self.tmp, stores=STORES + spec,
                  dump='github.com/victorzhuk/gohan/stores\tConversation\tSend\tSend(context.Context) error\n')
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        doc = (self.tmp / 'docs/design/types.md').read_text()
        start = doc.index('## Port method sets')
        section = doc[start:doc.index('\n## ', start)]
        # The exclusion paragraph names the handles, so assert on the
        # backticked cell a leaked row would render.
        self.assertNotIn('| `Conversation` |', section)

    def test_unclassifiable_port_body_line_fails(self):
        spec = """```go
type Port interface {
	Read(ctx context.Context) (string, error)
	x (ctx context.Context) error
}
```
"""
        make_tree(self.tmp, stores=STORES + spec,
                  dump='github.com/victorzhuk/gohan/stores\tPort\tRead\tRead(context.Context) (string, error)\n')
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('port parse:', r.stdout)

    def test_duplicate_dump_prefers_package_map_basename(self):
        dump = ('github.com/victorzhuk/gohan/elsewhere\tPort\tWrite\tWrite(context.Context) error\n'
                'github.com/victorzhuk/gohan/stores\tPort\tRead\tRead(context.Context) (string, error)\n')
        make_tree(self.tmp, stores=STORES + PORT_SPEC, dump=dump)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        doc = (self.tmp / 'docs/design/types.md').read_text()
        self.assertIn('| `Port` | `stores` | `Read` | `Read` | match |', doc)

    def test_shipped_only_port_row_and_illustrative_block_excluded(self):
        # A shipped interface no normative spec block declares gets an
        # informational `not declared` row and the run passes. Declaring the
        # same interface only in an illustrative block must not create a
        # declared row or a drift.
        dump = 'github.com/victorzhuk/gohan/stores\tPort\tWrite\tWrite(context.Context) error\n'
        make_tree(self.tmp, stores=STORES, dump=dump)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        doc = (self.tmp / 'docs/design/types.md').read_text()
        start = doc.index('## Port method sets')
        section = doc[start:doc.index('\n## ', start)]
        self.assertIn('| `Port` | `-` | - | `Write` | not declared |', section)
        illustrative = """```go
// (illustrative)
type Port interface {
	Write(ctx context.Context) error
}
```
"""
        make_tree(self.tmp, stores=STORES + illustrative, dump=dump)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        doc = (self.tmp / 'docs/design/types.md').read_text()
        start = doc.index('## Port method sets')
        section = doc[start:doc.index('\n## ', start)]
        self.assertIn('| `Port` | `-` | - | `Write` | not declared |', section)
        self.assertNotIn('| `Port` | `stores` |', section)
        self.assertNotIn('port method-set drift', r.stdout)

    def test_malformed_dump_line_fails_loudly(self):
        make_tree(self.tmp, stores=STORES + PORT_SPEC, dump='github.com/x/y\tPort\n')
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('port dump failed', r.stdout)
        self.assertNotIn('Traceback', r.stderr)

    def test_port_body_noise_lines_are_skipped(self):
        spec = """```go
type Port interface {
	// Read is the only real method.
	io.Reader

	Read(ctx context.Context) (string, error)
}
```
"""
        make_tree(self.tmp, stores=STORES + spec,
                  dump='github.com/victorzhuk/gohan/stores\tPort\tRead\tRead(context.Context) (string, error)\n')
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertNotIn('port parse:', r.stdout)
        doc = (self.tmp / 'docs/design/types.md').read_text()
        self.assertIn('| `Port` | `stores` | `Read` | `Read` | match |', doc)

    def test_two_drifting_ports_report_two_blocks(self):
        spec = """```go
type Port interface {
	Read(ctx context.Context) (string, error)
}
```

```go
type Mirror interface {
	Send(ctx context.Context) error
}
```
"""
        dump = ('github.com/victorzhuk/gohan/stores\tPort\tRead,Extra\tRead(context.Context) (string, error);Extra()()\n'
                'github.com/victorzhuk/gohan/stores\tMirror\tSend,Lost\tSend(context.Context) error;Lost()()\n')
        make_tree(self.tmp, stores=STORES + spec, dump=dump)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertEqual(r.stdout.count('port method-set drift: '), 2)
        self.assertIn('port method-set drift: Port (capability stores)', r.stdout)
        self.assertIn('port method-set drift: Mirror (capability stores)', r.stdout)

    def test_duplicate_dump_falls_back_to_fewest_segments(self):
        # Neither basename matches package_map['stores'], so the fewest-segment
        # candidate must win; lexicographic order would pick the deep one and
        # wrongly render match.
        dump = ('github.com/victorzhuk/gohan/aaa/deep/x\tPort\tRead\tRead(context.Context) (string, error)\n'
                'github.com/victorzhuk/gohan/zzz\tPort\tWrite\tWrite(context.Context) error\n')
        make_tree(self.tmp, stores=STORES + PORT_SPEC, dump=dump)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('  shipped github.com/victorzhuk/gohan/zzz: Write', r.stdout)
        self.assertIn('shipped but not declared: Write', r.stdout)

    def test_nested_struct_signature_keeps_later_methods(self):
        spec = """```go
type Port interface {
	Read(ctx context.Context, opts struct {
		N int
	}) (string, error)
	Write(ctx context.Context) error
}
```
"""
        make_tree(self.tmp, stores=STORES + spec,
                  dump='github.com/victorzhuk/gohan/stores\tPort\tRead,Write\tRead(context.Context, struct{N int}) (string, error);Write(context.Context) error\n')
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertNotIn('port parse:', r.stdout)
        doc = (self.tmp / 'docs/design/types.md').read_text()
        self.assertIn('| `Port` | `stores` | `Read`, `Write` | `Read`, `Write` | match |', doc)

    def test_parse_failure_leaves_doc_untouched(self):
        make_tree(self.tmp)
        doc_path = self.tmp / 'docs/design/types.md'
        run_tree(self.tmp)
        before = doc_path.read_bytes()
        spec = """```go
type Port interface {
	Read(ctx context.Context) (string, error)
	x (ctx context.Context) error
}
```
"""
        make_tree(self.tmp, stores=STORES + spec)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('port parse:', r.stdout)
        self.assertEqual(doc_path.read_bytes(), before)

    def test_qualified_port_accepts_owner_and_signature(self):
        make_tree(self.tmp, redaction=REDACTION,
                  dump='github.com/victorzhuk/gohan/std/redact\tKeySource\tKey\t'
                       'Key(context.Context, string) ([]byte, error)\n')
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        doc = (self.tmp / 'docs/design/types.md').read_text()
        self.assertIn('| `KeySource` | `redaction` | `Key` | `Key` | match |', doc)

    def test_qualified_port_rejects_wrong_owner(self):
        make_tree(self.tmp, redaction=REDACTION,
                  dump='github.com/victorzhuk/gohan/core/types\tKeySource\tKey\t'
                       'Key(context.Context, string) ([]byte, error)\n')
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('port owner drift: KeySource (capability redaction)', r.stdout)

    def test_qualified_port_rejects_wrong_signature(self):
        make_tree(self.tmp, redaction=REDACTION,
                  dump='github.com/victorzhuk/gohan/std/redact\tKeySource\tKey\t'
                       'Key(context.Context) ([]byte, error)\n')
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('port signature drift: KeySource.Key (capability redaction)', r.stdout)

    def test_vocabulary_interfaces_are_not_ports(self):
        spec = """```go
type Block interface {
	isBlock()
}
```
"""
        dump = ('github.com/victorzhuk/gohan/core/types\tBlock\tisBlock\tisBlock()()\n'
                'github.com/victorzhuk/gohan/core/types\tEvent\tisEvent\tisEvent()()\n')
        make_tree(self.tmp, messages=spec, dump=dump)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        doc = (self.tmp / 'docs/design/types.md').read_text()
        start = doc.index('## Interfaces')
        section = doc[start:doc.index('\n## ', start)]
        self.assertIn('| `Block` | `messages` | vocabulary |', section)
        self.assertIn('| `Event` | `streams` | vocabulary |', section)
        start = doc.index('## Port method sets')
        section = doc[start:doc.index('\n## ', start)]
        self.assertNotIn('| `Block` |', section)
        self.assertNotIn('| `Event` |', section)

    def test_exported_non_err_var_and_string_literal_not_undefined(self):
        spec = """```go
var ErrFoo = errors.New("gohan: exceeds MaxToolCalls")
var ShadowSuppressed = &ToolError{Message: "shadow run: call suppressed"}
type ToolError struct {
	Message string
}
```
"""
        make_tree(self.tmp, stores=spec)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertIn('undefined: []', r.stdout)

    def test_unexported_and_pseudo_funcs_excluded(self):
        spec = """```go
type Done struct{}
type Event interface{ isEvent() }
func (Done) isEvent()
func exec.Read()
func RealFunc(a string) error
```
"""
        make_tree(self.tmp, stores=STORES + spec)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        doc = (self.tmp / 'docs/design/types.md').read_text()
        funcs = doc[doc.index('## Functions'):doc.index('## Constants')]
        self.assertIn('| `RealFunc` |', funcs)
        self.assertNotIn('| `isEvent` |', funcs)
        self.assertNotIn('| `exec` |', funcs)

    def test_grouped_params_named_returns_and_unqualified_sig_drift(self):
        spec = """```go
type Port interface {
	Put(sessionID, tool string) (ok bool, err error)
}
```
"""
        ok_dump = 'github.com/victorzhuk/gohan/stores\tPort\tPut\tPut(string, string) (bool, error)\n'
        make_tree(self.tmp, stores=STORES + spec, dump=ok_dump)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        bad_dump = 'github.com/victorzhuk/gohan/stores\tPort\tPut\tPut(string, int) (bool, error)\n'
        make_tree(self.tmp, stores=STORES + spec, dump=bad_dump)
        r = run_tree(self.tmp)
        self.assertEqual(r.returncode, 1)
        self.assertIn('port signature drift: Port.Put (capability stores)', r.stdout)


if __name__ == '__main__':
    unittest.main()
