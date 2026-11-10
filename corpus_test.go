package sipmaid

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/46labs/sipmaid/pkg/parser"
	"github.com/46labs/sipmaid/pkg/validate"
)

// TestCorpus parses and validates every scenario under $SIPMAID_CORPUS, so
// parser, validate and types changes are checked against a real scenario set.
// Files with no sequenceDiagram (generated reports, prose) and README.md files
// are logged as skipped, as Run skips prose markdown. Scenarios name audio and
// body files relative to the corpus root, so the test runs from there.
//
//nolint:paralleltest // t.Chdir: corpus scenarios name files relative to the corpus root
func TestCorpus(t *testing.T) {
	root := os.Getenv("SIPMAID_CORPUS")
	if root == "" {
		t.Skip("SIPMAID_CORPUS not set")
	}

	root, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	var files []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && (strings.HasSuffix(path, ".md") || strings.HasSuffix(path, ".md.pending")) {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("no scenarios under %s", root)
	}
	t.Logf("%d scenario files under %s", len(files), root)

	parsed := 0
	for _, f := range files {
		rel, _ := filepath.Rel(root, f)
		t.Run(rel, func(t *testing.T) {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if filepath.Base(f) == "README.md" || isProseMarkdown(data) {
				t.Skipf("%s: documentation, not a scenario", rel)
			}
			td, err := parser.Parse(string(data))
			if err != nil {
				t.Fatalf("parse %s: %v", rel, err)
			}
			parsed++
			for _, e := range validate.Validate(td) {
				t.Errorf("validate %s: %s", rel, e)
			}
			for _, w := range td.Warnings {
				t.Logf("warning %s: %s", rel, w)
			}
		})
	}
	if parsed == 0 {
		t.Fatalf("no scenario parsed under %s: all %d files were skipped", root, len(files))
	}
}
