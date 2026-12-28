// Command examplelint enforces the examples module import boundary.
// Examples may import their own subpackages and the shared
// examples/testinfra helpers, but never a sibling example or the root
// module's internal packages.
package main

import (
	"flag"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	modulePrefix = "github.com/victorzhuk/gohan"
	internalPath = modulePrefix + "/internal"
	examplesPath = modulePrefix + "/examples/"
	sharedPath   = "testinfra"
)

type violation struct {
	file       string
	importPath string
	reason     string
}

func main() {
	root := flag.String("root", "examples", "examples directory to check")
	flag.Parse()
	if err := checkImports(*root, os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "examplelint:", err)
		os.Exit(1)
	}
}

func checkImports(root string, out io.Writer) error {
	names, violations, err := collect(root)
	for _, v := range violations {
		_, _ = fmt.Fprintf(out, "%s: import %q: %s\n", v.file, v.importPath, v.reason)
	}
	inventory := strings.Join(names, ", ")
	if inventory == "" {
		inventory = "none"
	}
	_, _ = fmt.Fprintf(out, "examples: %s\n", inventory)
	if err == nil && len(violations) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	noun := "violations"
	if len(violations) == 1 {
		noun = "violation"
	}
	return fmt.Errorf("%d import boundary %s", len(violations), noun)
}

func collect(root string) (names []string, violations []violation, err error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, nil, fmt.Errorf("read root %q: %w", root, err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		isShared := entry.Name() == sharedPath
		dir := filepath.Join(root, entry.Name())
		found := false
		walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || filepath.Ext(path) != ".go" {
				return nil
			}
			found = true
			parsed, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if parseErr != nil {
				return fmt.Errorf("parse %q: %w", path, parseErr)
			}
			for _, spec := range parsed.Imports {
				importPath, unquoteErr := strconv.Unquote(spec.Path.Value)
				if unquoteErr != nil {
					return fmt.Errorf("decode import in %q: %w", path, unquoteErr)
				}
				if reason, bad := checkImport(entry.Name(), importPath); bad {
					violations = append(violations, violation{
						file:       path,
						importPath: importPath,
						reason:     reason,
					})
				}
			}
			return nil
		})
		if walkErr != nil {
			return names, violations, fmt.Errorf("walk %q: %w", dir, walkErr)
		}
		if found && !isShared {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return names, violations, fmt.Errorf("no examples with Go files found under %q", root)
	}
	return names, violations, nil
}

func checkImport(example, importPath string) (reason string, bad bool) {
	if importPath == internalPath || strings.HasPrefix(importPath, internalPath+"/") {
		return "root internal package", true
	}
	rest, ok := strings.CutPrefix(importPath, examplesPath)
	if !ok {
		return "", false
	}
	first, _, _ := strings.Cut(rest, "/")
	if first == example || first == sharedPath {
		return "", false
	}
	return "sibling example package", true
}
