// Command init turns a copy of the template into a product: it renames
// everything named after the template and, on request, removes the example
// module. Run it once, through "make init"; it removes itself.
//
// Files say what to remove with comments that stand alone on a line, in any
// comment style:
//
//	example:begin ... example:end    lines that belong to the example module
//	template:begin ... template:end  lines only the template needs
//	example:file, template:file      in the first five lines: the whole file
package main

import (
	"bytes"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// The template's own names.
const (
	oldModule      = "github.com/aurimasniekis/go-x-small-spa-template"
	oldRepository  = "go-x-small-spa-template"
	oldDescription = "A small self-hosted application."
)

type options struct {
	name, module, title, description string
	example                          bool
}

func main() {
	var o options
	flag.StringVar(&o.name, "name", "", "binary name, such as inventory or my-app")
	flag.StringVar(&o.module, "module", "", "Go module path, such as github.com/you/inventory")
	flag.StringVar(&o.title, "title", "", "name people see (default: made from the name)")
	flag.StringVar(&o.description, "description", "", "one sentence about the product")
	flag.BoolVar(&o.example, "example", true, "keep the example module")
	flag.Parse()
	if err := run(".", o); err != nil {
		fmt.Fprintln(os.Stderr, "init:", err)
		os.Exit(1)
	}
	fmt.Printf("This is %s now. Next: run \"make gen\" to update the interface's API types, then \"make check\".\n", o.module)
}

var (
	nameRE   = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	moduleRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*(/[A-Za-z0-9_~-][A-Za-z0-9._~-]*)*$`)
	// textRE excludes what would need escaping in Go, JSON, YAML, HTML or
	// shell.
	textRE = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} .,;()/!?+-]*$`)
)

func ident(name string) string { return strings.ReplaceAll(name, "-", "") }

func (o *options) validate() error {
	var errs []error
	if !nameRE.MatchString(o.name) || len(ident(o.name)) > 16 {
		errs = append(errs, fmt.Errorf("NAME=%q must be lower-case letters, digits and single dashes, at most 16 without the dashes", o.name))
	}
	if !moduleRE.MatchString(o.module) {
		errs = append(errs, fmt.Errorf("MODULE=%q is not a Go module path", o.module))
	}
	if o.title == "" {
		words := strings.Split(o.name, "-")
		for i, w := range words {
			if w != "" {
				words[i] = strings.ToUpper(w[:1]) + w[1:]
			}
		}
		o.title = strings.Join(words, " ")
	}
	for what, s := range map[string]string{"TITLE": o.title, "DESCRIPTION": o.description} {
		if s != "" && !textRE.MatchString(s) {
			errs = append(errs, fmt.Errorf("%s=%q must be letters, digits, spaces and . , ; ( ) / ! ? + - only", what, s))
		}
	}
	return errors.Join(errs...)
}

// skipped are directories with nothing of the template's in them.
func skipped(rel string) bool {
	switch filepath.Base(rel) {
	case ".git", "node_modules", "test-results", "playwright-report", ".data", ".e2e":
		return true
	}
	return rel == "bin" || rel == "dist" || rel == "data" || rel == filepath.Join("docs", ".vitepress", "dist") || rel == filepath.Join("docs", ".vitepress", "cache") || rel == filepath.Join("internal", "webui", "dist")
}

func run(root string, o options) error {
	if err := o.validate(); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, "cmd", "starter")); err != nil {
		return fmt.Errorf("this is not an unused copy of the template: %w", err)
	}
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.IsDir() && (skipped(rel) || o.dropped(rel)) {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// What a mistake in one file would leave half done is found before
	// anything is written.
	changed := map[string][]byte{}
	var remove []string
	for _, rel := range files {
		if base := filepath.Base(rel); base == "LICENSE" || base == "go.sum" || base == "pnpm-lock.yaml" {
			continue
		}
		old, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			return err
		}
		if bytes.IndexByte(old, 0) >= 0 {
			continue // not text
		}
		text, keep, err := strip(string(old), o.example)
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		if !keep {
			remove = append(remove, rel)
			continue
		}
		out := []byte(o.rename(text))
		if filepath.Ext(rel) == ".go" {
			if out, err = format.Source(out); err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
		}
		if !bytes.Equal(out, old) {
			changed[rel] = out
		}
	}
	for rel, b := range changed {
		if err := os.WriteFile(filepath.Join(root, rel), b, 0o600); err != nil { // keeps the mode of the file
			return err
		}
	}
	for _, rel := range append(remove, dirInit, dirExample) {
		if rel == dirExample && o.example {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, rel)); err != nil {
			return err
		}
	}
	if err := o.renameFiles(root, files); err != nil {
		return err
	}
	// The generated files depend on the names, and on the example.
	gen := exec.Command("make", "gen-server")
	gen.Dir, gen.Stdout, gen.Stderr = root, os.Stdout, os.Stderr
	if err := gen.Run(); err != nil {
		return fmt.Errorf("make gen-server: %w", err)
	}
	return nil
}

var dirInit, dirExample = filepath.Join("scripts", "init"), filepath.Join("internal", "example")

// dropped are directories that go as a whole.
func (o options) dropped(rel string) bool {
	return rel == dirInit || rel == dirExample && !o.example
}

func (o options) renameFiles(root string, files []string) error {
	for _, rel := range files {
		to := o.rename(rel)
		if to == rel {
			continue
		}
		from := filepath.Join(root, rel)
		if _, err := os.Stat(from); errors.Is(err, fs.ErrNotExist) {
			continue // removed above
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, to)), 0o755); err != nil { //nolint:gosec // a source tree
			return err
		}
		if err := os.Rename(from, filepath.Join(root, to)); err != nil {
			return err
		}
		// Directories that are empty now; the others refuse.
		for dir := filepath.Dir(rel); dir != "."; dir = filepath.Dir(dir) {
			if os.Remove(filepath.Join(root, dir)) != nil {
				break
			}
		}
	}
	return nil
}

var oldNames = regexp.MustCompile(regexp.QuoteMeta(oldModule) + `|` + oldRepository + `|` + regexp.QuoteMeta(oldDescription) + `|STARTER|[Ss]tarter`)

func isWord(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// rename replaces the template's names. A name that is part of an identifier,
// such as starter_session, is written without dashes and spaces.
func (o options) rename(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range oldNames.FindAllStringIndex(s, -1) {
		b.WriteString(s[last:m[0]])
		last = m[1]
		part := m[0] > 0 && isWord(s[m[0]-1]) || m[1] < len(s) && isWord(s[m[1]])
		switch old := s[m[0]:m[1]]; old {
		case oldModule:
			b.WriteString(o.module)
		case oldRepository:
			b.WriteString(o.module[strings.LastIndex(o.module, "/")+1:])
		case oldDescription:
			b.WriteString(cmp.Or(o.description, oldDescription))
		case "STARTER":
			b.WriteString(strings.ToUpper(strings.ReplaceAll(o.name, "-", "_")))
		case "starter":
			if part {
				b.WriteString(ident(o.name))
			} else {
				b.WriteString(o.name)
			}
		default:
			if part {
				b.WriteString(strings.Map(func(r rune) rune {
					if unicode.IsLetter(r) || unicode.IsDigit(r) {
						return r
					}
					return -1
				}, o.title))
			} else {
				b.WriteString(o.title)
			}
		}
	}
	b.WriteString(s[last:])
	return b.String()
}

var marker = regexp.MustCompile(`^\s*(?://|#|<!--|\{?/\*|--)\s*(example|template):(begin|end|file)\s*(?:-->|\*/\}?)?\s*$`)

// strip removes the marked parts; keep is false for a file that goes as a
// whole. The example's parts stay, with their markers, when example is set.
func strip(s string, example bool) (out string, keep bool, err error) {
	lines := strings.SplitAfter(s, "\n")
	kept := make([]string, 0, len(lines))
	inside := ""
	for i, line := range lines {
		m := marker.FindStringSubmatch(strings.TrimRight(line, "\r\n"))
		if m == nil || m[1] == "example" && example {
			if inside == "" {
				kept = append(kept, line)
			}
			continue
		}
		switch what := m[1]; {
		case m[2] == "file":
			if i < 5 {
				return "", false, nil
			}
			return "", false, fmt.Errorf("line %d: %s:file is not in the first five lines", i+1, what)
		case m[2] == "begin" && inside == "":
			inside = what
		case m[2] == "end" && inside == what:
			inside = ""
			// Leave one blank line where there were two.
			if n := len(kept); n > 0 && strings.TrimSpace(kept[n-1]) == "" && i+1 < len(lines) && strings.TrimSpace(lines[i+1]) == "" {
				kept = slices.Delete(kept, n-1, n)
			}
		default:
			return "", false, fmt.Errorf("line %d: %s:%s does not match an earlier marker", i+1, what, m[2])
		}
	}
	if inside != "" {
		return "", false, fmt.Errorf("%s:begin without %s:end", inside, inside)
	}
	return strings.Join(kept, ""), true, nil
}
