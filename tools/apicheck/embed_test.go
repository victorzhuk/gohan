package main

import "testing"

// The compatibility surface of an interface is its completed method set:
// explicit methods plus everything promoted from embedded interfaces,
// resolved recursively. Widening a frozen interface through an embed must
// therefore report exactly like a direct method addition, while a change
// that keeps the completed method set identical stays compatible.
func TestEmbedWidening(t *testing.T) {
	const mod = "module example.com/m\n\ngo 1.27\n"

	t.Run("embed added in head is breaking", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nimport \"context\"\n\ntype Runtime interface {\n\tRun(ctx context.Context) error\n}\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nimport \"context\"\n\ntype Stepper interface {\n\tDo(ctx context.Context) error\n}\n\ntype Runtime interface {\n\tStepper\n\tRun(ctx context.Context) error\n}\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("embed widening through a new Stepper member reported %d break(s); want exactly one for type Runtime: %v", len(got), got)
		}
		if !mentionsBreak(got, "type Runtime") {
			t.Fatalf("break for widened Runtime not reported; got %v", got)
		}
		if !mentionsBreak(got, "Do func(context.Context)(error)") {
			t.Fatalf("break does not show the promoted Do member in the completed set; got %v", got)
		}
	})

	t.Run("method added to existing embed is breaking", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nimport \"context\"\n\ntype Stepper interface {\n\tDo(ctx context.Context) error\n}\n\ntype Runtime interface {\n\tStepper\n\tRun(ctx context.Context) error\n}\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nimport \"context\"\n\ntype Stepper interface {\n\tDo(ctx context.Context) error\n\tPause(ctx context.Context) error\n}\n\ntype Runtime interface {\n\tStepper\n\tRun(ctx context.Context) error\n}\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 {
			t.Fatalf("method added to embedded interface reported %d break(s); want exactly two, for type Stepper and type Runtime: %v", len(got), got)
		}
		if !mentionsBreak(got, "type Stepper") || !mentionsBreak(got, "type Runtime") {
			t.Fatalf("breaks for widened Stepper and Runtime not reported; got %v", got)
		}
	})

	t.Run("unchanged embed chain is compatible", func(t *testing.T) {
		files := map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nimport \"context\"\n\ntype Stepper interface {\n\tDo(ctx context.Context) error\n}\n\ntype Runtime interface {\n\tStepper\n\tRun(ctx context.Context) error\n}\n",
		}
		base := writeTree(t, files)
		head := writeTree(t, files)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("unchanged embed chain reported breaks: %v", got)
		}
	})

	t.Run("method moved between interface and embed is compatible", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nimport \"context\"\n\ntype Runtime interface {\n\tDo(ctx context.Context) error\n}\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nimport \"context\"\n\ntype Stepper interface {\n\tDo(ctx context.Context) error\n}\n\ntype Runtime interface {\n\tStepper\n}\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("method move between interface and embed reported breaks: %v", got)
		}
	})

	t.Run("same-shaped embed methods from different packages are breaking", func(t *testing.T) {
		config := func(pkg string) string {
			return "package " + pkg + "\n\ntype Stepper interface {\n\tDo(c Config) error\n}\n\ntype Config struct {\n\tSrc string\n}\n"
		}
		base := writeTree(t, map[string]string{
			"go.mod":         mod,
			"api.go":         "package m\n\nimport \"example.com/m/alpha\"\n\ntype Runtime interface {\n\talpha.Stepper\n}\n",
			"alpha/alpha.go": config("alpha"),
			"beta/beta.go":   config("beta"),
		})
		head := writeTree(t, map[string]string{
			"go.mod":         mod,
			"api.go":         "package m\n\nimport \"example.com/m/beta\"\n\ntype Runtime interface {\n\tbeta.Stepper\n}\n",
			"alpha/alpha.go": config("alpha"),
			"beta/beta.go":   config("beta"),
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("embed retarget from alpha.Stepper to beta.Stepper reported %d break(s); want exactly one for type Runtime: %v", len(got), got)
		}
		if !mentionsBreak(got, "type Runtime") || !mentionsBreak(got, "alpha.Config") || !mentionsBreak(got, "beta.Config") {
			t.Fatalf("break for same-shaped methods from different packages not reported with package-qualified types; got %v", got)
		}
	})

	t.Run("widening an unexported embed is breaking", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nimport \"context\"\n\ntype hidden interface {\n\tDo(ctx context.Context) error\n}\n\ntype Runtime interface {\n\thidden\n}\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nimport \"context\"\n\ntype hidden interface {\n\tDo(ctx context.Context) error\n\tPause(ctx context.Context) error\n}\n\ntype Runtime interface {\n\thidden\n}\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("widening an unexported embedded interface reported %d break(s); want exactly one for type Runtime: %v", len(got), got)
		}
		if !mentionsBreak(got, "type Runtime") {
			t.Fatalf("break for widened Runtime not reported; got %v", got)
		}
	})
}
