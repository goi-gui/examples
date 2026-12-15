package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVisibleFilesExpandsOneDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "cmd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# editor"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cmd", "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	s := &editorState{root: root, expanded: map[string]bool{}}
	files := s.visibleFiles()
	if len(files) != 2 {
		t.Fatalf("collapsed tree = %+v, want root directory and README", files)
	}
	if !files[0].Dir || files[0].Name != "cmd" || files[0].Expanded {
		t.Fatalf("first row = %+v, want collapsed cmd directory", files[0])
	}
	if files[1].Name != "README.md" || files[1].Path != filepath.Join(root, "README.md") {
		t.Fatalf("second row = %+v, want README.md", files[1])
	}

	s.expanded[filepath.Join(root, "cmd")] = true
	files = s.visibleFiles()
	if len(files) != 3 || files[1].Name != "main.go" || files[1].Depth != 1 {
		t.Fatalf("expanded tree = %+v, want cmd/main.go one level in", files)
	}
}

func TestLanguageFor(t *testing.T) {
	cases := map[string]string{
		"main.go":     "go",
		"Main.goi":    "goi",
		"README.md":   "markdown",
		"config.yaml": "yaml",
		"script.sh":   "bash",
		"data.bin":    "text",
	}
	for path, want := range cases {
		if got := languageFor(path); got != want {
			t.Errorf("languageFor(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestShellQuote(t *testing.T) {
	if got := shellQuote("/tmp/plain"); got != "'/tmp/plain'" {
		t.Fatalf("shellQuote plain = %q", got)
	}
	if got := shellQuote("/tmp/it's here"); got != `'/tmp/it'\''s here'` {
		t.Fatalf("shellQuote quoted = %q", got)
	}
}
