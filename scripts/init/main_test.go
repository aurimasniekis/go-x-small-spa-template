package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRename(t *testing.T) {
	o := options{name: "my-app", module: "example.com/me/my-app-server", title: "My App", description: "Keeps things."}
	for in, want := range map[string]string{
		`import "` + oldModule + `/internal/app"`:         `import "example.com/me/my-app-server/internal/app"`,
		"clone go-x-small-spa-template":                   "clone my-app-server",
		"STARTER_HTTP_LISTEN ./cmd/starter starter.yaml":  "MY_APP_HTTP_LISTEN ./cmd/my-app my-app.yaml",
		"starter_session tl_starter_settings starter-web": "myapp_session tl_myapp_settings my-app-web",
		"Welcome to Starter. StarterConfig starterTheme":  "Welcome to My App. MyAppConfig myappTheme",
		oldDescription: "Keeps things.",
	} {
		if got := o.rename(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

func TestStrip(t *testing.T) {
	const in = "a\n\n  // example:begin\nb\n\t{/* example:end */}\n\n# template:begin\nc\n# template:end\nin prose: example:begin and example:end\n"
	for example, want := range map[bool]string{
		true:  "a\n\n  // example:begin\nb\n\t{/* example:end */}\n\nin prose: example:begin and example:end\n",
		false: "a\n\nin prose: example:begin and example:end\n",
	} {
		got, keep, err := strip(in, example)
		if err != nil || !keep || got != want {
			t.Errorf("example %v: %q %v %v, want %q", example, got, keep, err, want)
		}
	}
	if _, keep, err := strip("<!-- example:file -->\nx\n", false); keep || err != nil {
		t.Error("a file of the example stays")
	}
	for _, bad := range []string{"// template:begin\n", "// template:end\n", "// template:begin\n// example:end\n// template:end\n"} {
		if _, _, err := strip(bad, false); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestValidate(t *testing.T) {
	for _, o := range []options{
		{name: "", module: "example.com/x"}, {name: "My", module: "example.com/x"}, {name: "x-", module: "example.com/x"},
		{name: "x", module: ""}, {name: "x", module: "https://example.com/x"}, {name: "x", module: "example.com/x", title: `a"b`},
	} {
		if o.validate() == nil {
			t.Errorf("%+v was accepted", o)
		}
	}
}

// copyRepo copies the working tree without what the tool skips.
func copyRepo(t *testing.T) string {
	t.Helper()
	const src = "../.."
	dst := t.TempDir()
	dist := filepath.Join("internal", "webui", "dist")
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipped(rel) && rel != dist {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if !d.Type().IsRegular() || strings.HasPrefix(rel, dist) && d.Name() != ".gitkeep" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func command(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return string(out)
}

// A renamed copy has none of the template's names, builds and passes its own
// tests, with the example and without it.
func TestInit(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and tests two copies")
	}
	// The copies are tested while the machine is busy with this and other
	// packages, so their tests get a wider limit for write transactions.
	if os.Getenv("SQLITETEST_TX_MAX") == "" {
		t.Setenv("SQLITETEST_TX_MAX", "500ms")
	}
	leftover := regexp.MustCompile(`(?i)starter|go-x-small-spa-template`)
	for name, o := range map[string]options{
		"with example":    {name: "my-app", module: "example.com/me/my-app", example: true},
		"without example": {name: "inventory", module: "github.com/someone/inventory", title: "Home Inventory", description: "Knows where things are."},
	} {
		t.Run(name, func(t *testing.T) {
			dir := copyRepo(t)
			if err := run(dir, o); err != nil {
				t.Fatal(err)
			}
			err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				rel, _ := filepath.Rel(dir, path)
				b, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				if base := d.Name(); base != "pnpm-lock.yaml" && base != "go.sum" && base != "LICENSE" {
					if m := leftover.Find(b); m != nil || leftover.MatchString(rel) {
						t.Errorf("%s still has %q", rel, m)
					}
				}
				for line := range strings.Lines(string(b)) {
					if m := marker.FindStringSubmatch(strings.TrimSpace(line)); m != nil && (m[1] == "template" || !o.example) {
						t.Errorf("%s still has %q", rel, m[0])
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, dirExample)); (err == nil) != o.example {
				t.Errorf("the example module: %v", err)
			}
			if out := command(t, dir, "gofmt", "-l", "cmd", "internal", "migrations"); out != "" {
				t.Errorf("gofmt needed: %s", out)
			}
			command(t, dir, "go", "vet", "./...")
			command(t, dir, "go", "test", "./...")
			if out := command(t, dir, "go", "run", "./cmd/"+o.name, "version"); !strings.Contains(out, o.name) {
				t.Errorf("version prints %q", out)
			}
			if run(dir, o) == nil {
				t.Error("a second init ran")
			}
		})
	}
}
