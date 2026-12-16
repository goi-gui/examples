package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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

func TestPlaceTabReusesCleanActiveAndKeepsDirtyTabs(t *testing.T) {
	s := &editorState{active: -1}
	open := func(path string) int {
		idx := s.placeTab(editorTab{Path: path, Editable: true})
		s.active = idx
		return idx
	}
	if got := open("/a.go"); got != 0 || len(s.tabs) != 1 {
		t.Fatalf("first tab: idx=%d tabs=%d", got, len(s.tabs))
	}
	// A clean active tab is replaced in place by the next file.
	if got := open("/b.go"); got != 0 || len(s.tabs) != 1 || s.tabs[0].Path != "/b.go" {
		t.Fatalf("clean replace: idx=%d tabs=%+v", got, s.tabs)
	}
	// A dirty active tab stays and the next file opens a new tab.
	s.tabs[0].Dirty = true
	s.tabs[0].Content = "changed"
	if got := open("/c.go"); got != 1 || len(s.tabs) != 2 || s.tabs[1].Path != "/c.go" {
		t.Fatalf("dirty append: idx=%d tabs=%+v", got, s.tabs)
	}
	// Reopening an open file finds its tab; the edited content is still there.
	if idx := s.findTab("/b.go"); idx != 0 || s.tabs[idx].Content != "changed" {
		t.Fatalf("findTab(/b.go) = %d tabs=%+v", idx, s.tabs)
	}
	entries := s.tabEntries()
	if len(entries) != 2 || entries[0].Name != "b.go" || !entries[0].Dirty || entries[1].Name != "c.go" || entries[1].Dirty {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestPathHelpers(t *testing.T) {
	if !pathWithin("/root/dir", "/root/dir") || !pathWithin("/root/dir", "/root/dir/a.go") {
		t.Fatal("pathWithin missed a matching path")
	}
	if pathWithin("/root/dir", "/root/dir2/a.go") || pathWithin("/root/dir", "/root/other") {
		t.Fatal("pathWithin matched a sibling prefix")
	}
	if got := renamedPath("/root/dir/a.go", "/root/dir", "/root/renamed"); got != "/root/renamed/a.go" {
		t.Fatalf("renamedPath child = %q", got)
	}
	if got := renamedPath("/root/dir2/a.go", "/root/dir", "/root/renamed"); got != "/root/dir2/a.go" {
		t.Fatalf("renamedPath sibling = %q", got)
	}
}

func TestCopyPathDuplicatesFilesAndFolders(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "note.txt")
	if err := os.WriteFile(file, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := duplicateTarget(file)
	if got := filepath.Base(dst); got != "note copy.txt" {
		t.Fatalf("duplicateTarget file = %q", got)
	}
	if err := copyPath(file, dst); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dst)
	if err != nil || string(data) != "hello" {
		t.Fatalf("copied file = %q, err %v", data, err)
	}
	if got := filepath.Base(duplicateTarget(file)); got != "note copy 2.txt" {
		t.Fatalf("second duplicateTarget file = %q", got)
	}

	dir := filepath.Join(root, "pkg")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "inner.go"), []byte("package sub"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirDst := duplicateTarget(dir)
	if got := filepath.Base(dirDst); got != "pkg copy" {
		t.Fatalf("duplicateTarget dir = %q", got)
	}
	if err := copyPath(dir, dirDst); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dirDst, "sub", "inner.go")); err != nil || string(data) != "package sub" {
		t.Fatalf("copied dir file = %q, err %v", data, err)
	}
}

func TestRenameOpenTabsUpdatesMatchingPaths(t *testing.T) {
	s := &editorState{tabs: []editorTab{
		{Path: "/root/dir/a.go"},
		{Path: "/root/dir2/b.go"},
		{Path: "/root/other.go"},
	}}
	s.renameOpenTabs("/root/dir", "/root/renamed")
	want := []string{"/root/renamed/a.go", "/root/dir2/b.go", "/root/other.go"}
	for i, p := range want {
		if s.tabs[i].Path != p {
			t.Fatalf("tab %d path = %q, want %q", i, s.tabs[i].Path, p)
		}
	}
}

func TestValidEntryName(t *testing.T) {
	for _, name := range []string{"main.go", "notes", "a b.txt"} {
		if !validEntryName(name) {
			t.Errorf("validEntryName(%q) = false", name)
		}
	}
	for _, name := range []string{"", ".", "..", "dir/file", "dir\\file"} {
		if validEntryName(name) {
			t.Errorf("validEntryName(%q) = true", name)
		}
	}
}

func TestUndoRedoHistory(t *testing.T) {
	tab := &editorTab{Editable: true, Content: "abc", SavedContent: "abc"}
	tab.recordEdit("abc", "abcdef")
	tab.Content = "abcdef"
	tab.recordEdit(tab.Content, "abef") // selection replacement
	tab.Content = "abef"
	if len(tab.Undo) != 2 || tab.Undo[0].Caret != 3 || tab.Undo[1].Caret != 2 {
		t.Fatalf("undo stack = %+v", tab.Undo)
	}
	snap, ok := tab.popUndo(tab.Content, 2)
	if !ok || snap.Content != "abcdef" || snap.Caret != 2 {
		t.Fatalf("undo 1 = %+v, %v", snap, ok)
	}
	tab.Content = snap.Content
	snap, ok = tab.popUndo(tab.Content, snap.Caret)
	if !ok || snap.Content != "abc" || snap.Caret != 3 {
		t.Fatalf("undo 2 = %+v, %v", snap, ok)
	}
	if _, ok := tab.popUndo("abc", 0); ok {
		t.Fatal("undo stack should be empty")
	}
	// A new edit after undo clears the redo branch.
	tab.Content = "abc"
	tab.recordEdit("abc", "abcd")
	if len(tab.Redo) != 0 {
		t.Fatalf("redo after new edit = %+v", tab.Redo)
	}
	tab.Content = "abcd"
	snap, ok = tab.popUndo(tab.Content, 4)
	if !ok || snap.Content != "abc" {
		t.Fatalf("popUndo after new edit = %+v, %v", snap, ok)
	}
	redone, ok := tab.popRedo("abc", 0)
	if !ok || redone.Content != "abcd" || redone.Caret != 4 {
		t.Fatalf("redo = %+v, %v", redone, ok)
	}
}

func TestCaretLineCol(t *testing.T) {
	text := "one\ntwo\nthree"
	line, col := caretLineCol(text, 0)
	if line != 1 || col != 1 {
		t.Fatalf("start = %d:%d", line, col)
	}
	line, col = caretLineCol(text, len("one\ntw"))
	if line != 2 || col != 3 {
		t.Fatalf("line 2 col 3 = %d:%d", line, col)
	}
}

func TestFindReplaceHelpers(t *testing.T) {
	text := "Foo foo food foo"
	ranges, _, err := findRanges(text, "foo", false, false, false)
	if err != nil || len(ranges) != 4 {
		t.Fatalf("case-insensitive ranges = %+v, %v", ranges, err)
	}
	ranges, _, err = findRanges(text, "foo", true, true, false)
	if err != nil || len(ranges) != 2 || ranges[0].Start != 4 || ranges[1].Start != 13 {
		t.Fatalf("case-sensitive whole-word ranges = %+v, %v", ranges, err)
	}
	out, n, err := replaceAllText("a1b22c", `\d+`, "X", true, false, true)
	if err != nil || n != 2 || out != "aXbXc" {
		t.Fatalf("regex replace = %q n=%d err=%v", out, n, err)
	}
	out, n, err = replaceAllText("foo food", "foo", "bar", true, true, false)
	if err != nil || n != 1 || out != "bar food" {
		t.Fatalf("plain whole-word replace = %q n=%d err=%v", out, n, err)
	}
	if _, _, err := findRanges("x", "(", true, false, true); err == nil {
		t.Fatal("invalid regex accepted")
	}
}

func TestWorkspaceSearchAndReplace(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello world\nhello again\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "b.txt"), []byte("say hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".hidden"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	hits, err := searchWorkspaceFiles(root, "hello", true, false, false)
	if err != nil || len(hits) != 3 {
		t.Fatalf("workspace hits = %+v, %v", hits, err)
	}
	if hits[0].Name != "a.txt" || hits[0].Line != 1 || hits[1].Line != 2 || hits[2].Name != "b.txt" {
		t.Fatalf("workspace hit fields = %+v", hits)
	}
	total, files, err := replaceWorkspaceFiles(root, "hello", "bye", true, false, false)
	if err != nil || total != 3 || files != 2 {
		t.Fatalf("replace workspace total=%d files=%d err=%v", total, files, err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "sub", "b.txt"))
	if string(data) != "say bye\n" {
		t.Fatalf("replaced b.txt = %q", data)
	}
	hidden, _ := os.ReadFile(filepath.Join(root, ".hidden"))
	if string(hidden) != "hello" {
		t.Fatalf("hidden file changed = %q", hidden)
	}
}

func TestConvertIndentation(t *testing.T) {
	in := "if x {\n\tfoo()\n\t\tbar()\n}"
	spaces := convertIndentation(in, true, 4)
	if spaces != "if x {\n    foo()\n        bar()\n}" {
		t.Fatalf("to spaces = %q", spaces)
	}
	tabs := convertIndentation(spaces, false, 4)
	if tabs != in {
		t.Fatalf("to tabs = %q, want %q", tabs, in)
	}
	if got := convertIndentation("\tfoo\n  bar", true, 2); got != "  foo\n  bar" {
		t.Fatalf("tabSize 2 = %q", got)
	}
}

func TestMoveDuplicateAndComment(t *testing.T) {
	text := "one\ntwo\nthree"
	out, caret, ok := moveLine(text, len("one\ntw"), -1)
	if !ok || out != "two\none\nthree" || caret != len("twn")-1 {
		t.Fatalf("move up = %q caret %d ok %v", out, caret, ok)
	}
	out, caret, ok = moveLine(text, 0, -1)
	if ok || out != text {
		t.Fatalf("move top line should fail: %q %v", out, ok)
	}
	out, caret, ok = duplicateLine(text, len("one\n"))
	if !ok || out != "one\ntwo\ntwo\nthree" || caret != len("one\ntwo\n") {
		t.Fatalf("duplicate second line = %q caret %d", out, caret)
	}
	out, caret, ok = duplicateLine("one\ntwo", len("one"))
	if !ok || out != "one\none\ntwo" || caret != len("one\none") {
		t.Fatalf("duplicate first line = %q caret %d", out, caret)
	}
	out, _, ok = toggleLineComment("if x {\n  foo()\n}", 0, 0, "go")
	if !ok || out != "// if x {\n  foo()\n}" {
		t.Fatalf("comment line = %q", out)
	}
	out, _, ok = toggleLineComment("// if x {\n  foo()\n}", 0, 0, "go")
	if !ok || out != "if x {\n  foo()\n}" {
		t.Fatalf("uncomment line = %q", out)
	}
	out, _, ok = toggleLineComment("a\nb", 0, len("a\nb"), "python")
	if !ok || out != "# a\n# b" {
		t.Fatalf("comment selection python = %q", out)
	}
}

func TestQuickOpenFilter(t *testing.T) {
	q := &quickOpener{}
	q.all = []quickFileEntry{
		{Name: "main.go", Rel: "cmd/main.go", Path: "/r/cmd/main.go"},
		{Name: "README.md", Rel: "README.md", Path: "/r/README.md"},
	}
	if got := q.filter("MAIN"); len(got) != 1 || got[0].Path != "/r/cmd/main.go" {
		t.Fatalf("filter MAIN = %+v", got)
	}
	if got := q.filter(""); len(got) != 2 {
		t.Fatalf("empty filter = %+v", got)
	}
}

func TestExtractSymbolsAndLineStart(t *testing.T) {
	content := "package main\n\nfunc Alpha() {}\nfunc (t *T) Method() {}\ntype Beta struct{}\nvar Gamma = 1\n"
	syms := extractSymbols(content, "go", "/a.go")
	names := map[string]bool{}
	for _, s := range syms {
		names[s.Name] = true
	}
	for _, want := range []string{"Alpha", "Method", "Beta", "Gamma"} {
		if !names[want] {
			t.Fatalf("missing symbol %s in %+v", want, syms)
		}
	}
	if off, ok := lineStartOffset(content, 3); !ok || !strings.HasPrefix(content[off:], "func Alpha") {
		t.Fatalf("line 3 offset = %d %v", off, ok)
	}
	md := extractSymbols("# Title\n## Section\n", "markdown", "/r.md")
	if len(md) != 2 || md[0].Name != "Title" || md[1].Name != "Section" {
		t.Fatalf("markdown symbols = %+v", md)
	}
}

func TestOutlineBreadcrumbSymbolContext(t *testing.T) {
	syms := extractSymbols("package main\nfunc A() {}\nfunc B() {}\n", "go", "/x.go")
	if len(syms) != 2 || syms[0].Name != "A" || syms[1].Name != "B" {
		t.Fatalf("symbols = %+v", syms)
	}
	// enclosing symbol is the last one at or before the caret line
	line := 3
	crumb := "x.go"
	for _, sym := range syms {
		if sym.Line <= line {
			crumb = "x.go › " + sym.Name
		}
	}
	if crumb != "x.go › B" {
		t.Fatalf("breadcrumb = %q", crumb)
	}
}

func TestSessionFileAndRecent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "session.json")
	want := sessionData{
		Root: "/r", Tabs: []string{"/r/a.go", "/r/b.go"}, Active: "/r/b.go",
		RecentFolders: []string{"/r"}, RecentFiles: []string{"/r/a.go"},
	}
	saveSessionFile(path, want)
	got := loadSessionFile(path)
	if got.Root != want.Root || len(got.Tabs) != 2 || got.Active != "/r/b.go" || len(got.RecentFolders) != 1 || len(got.RecentFiles) != 1 {
		t.Fatalf("session round-trip = %+v", got)
	}
	rec := pushRecent([]string{"a", "b", "c"}, "b", 3)
	if len(rec) != 3 || rec[0] != "b" || rec[1] != "a" || rec[2] != "c" {
		t.Fatalf("pushRecent = %+v", rec)
	}
	rec = pushRecent(rec, "d", 2)
	if len(rec) != 2 || rec[0] != "d" || rec[1] != "b" {
		t.Fatalf("pushRecent capped = %+v", rec)
	}
}

func TestBackupFiles(t *testing.T) {
	dir := t.TempDir()
	writeBackup(dir, "/r/a.go", "changed")
	if entries := loadBackups(dir); len(entries) != 1 || entries[0].Path != "/r/a.go" || entries[0].Content != "changed" {
		t.Fatalf("backups = %+v", entries)
	}
	writeBackup(dir, "/r/b.go", "other")
	if entries := loadBackups(dir); len(entries) != 2 {
		t.Fatalf("backups after second = %+v", entries)
	}
	removeBackup(dir, "/r/a.go")
	if entries := loadBackups(dir); len(entries) != 1 || entries[0].Path != "/r/b.go" {
		t.Fatalf("backups after remove = %+v", entries)
	}
}

func TestSettingsFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "settings.json")
	if got := loadSettingsFile(path); got.FontSize != 13 || got.Theme != "system" || got.TabSize != 4 || !got.InsertSpaces || got.KeyBindings == nil {
		t.Fatalf("defaults = %+v", got)
	}
	want := appSettings{FontSize: 18, Theme: "dark", TabSize: 2, InsertSpaces: false, WordWrap: true, HighContrast: true, KeyBindings: map[string]string{"save": "Mod+Shift+S"}}
	saveSettingsFile(path, want)
	got := loadSettingsFile(path)
	if got.FontSize != 18 || got.Theme != "dark" || got.TabSize != 2 || got.InsertSpaces || !got.WordWrap || !got.HighContrast || got.KeyBindings["save"] != "Mod+Shift+S" {
		t.Fatalf("round-trip = %+v", got)
	}
}

func TestParseProblemsAndDetectTask(t *testing.T) {
	out := "# testing/cmd\n./cmd/main.go:12:5: undefined: foo\ncmd/main.go:20: warning: unused thing\nplain line\n"
	probs := parseProblems(out, "/proj")
	if len(probs) != 2 {
		t.Fatalf("problems = %+v", probs)
	}
	if probs[0].File != "/proj/cmd/main.go" || probs[0].Line != 12 || probs[0].Col != 5 || probs[0].Severity != "error" {
		t.Fatalf("first problem = %+v", probs[0])
	}
	if probs[1].Line != 20 || probs[1].Severity != "warning" {
		t.Fatalf("second problem = %+v", probs[1])
	}
	dir := t.TempDir()
	if _, _, _, ok := detectTask(dir, "build"); ok {
		t.Fatal("empty dir should not detect a task")
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	label, name, args, ok := detectTask(dir, "test")
	if !ok || label != "go test ./..." || name != "go" || len(args) != 2 || args[0] != "test" {
		t.Fatalf("go test task = %q %q %v %v", label, name, args, ok)
	}
	dir2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir2, "package.json"), []byte("{\"scripts\":{\"build\":\"tsc\"}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	label, _, _, ok = detectTask(dir2, "build")
	if !ok || label != "npm run build" {
		t.Fatalf("npm build task = %q %v", label, ok)
	}
}

func TestParseGitStatus(t *testing.T) {
	status := "## main...origin/main [ahead 1]" + "\n" + " M cmd/main.go" + "\n" + "M  staged.go" + "\n" + "?? new.txt" + "\n" + "R  old.txt -> new.txt" + "\n"
	branch, files := parseGitStatus(status)
	if branch != "main" {
		t.Fatalf("branch = %q", branch)
	}
	if len(files) != 4 {
		t.Fatalf("files = %+v", files)
	}
	if files[0].Path != "cmd/main.go" || files[0].Staged || !files[0].Changed || files[0].Status != "M" {
		t.Fatalf("modified = %+v", files[0])
	}
	if files[1].Path != "staged.go" || !files[1].Staged || files[1].Changed {
		t.Fatalf("staged = %+v", files[1])
	}
	if files[2].Path != "new.txt" || files[2].Staged || !files[2].Changed || files[2].Status != "U" {
		t.Fatalf("untracked = %+v", files[2])
	}
	if files[3].Path != "new.txt" || !files[3].Staged {
		t.Fatalf("renamed = %+v", files[3])
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := gitFileDiff(dir, "a.txt")
	if !strings.Contains(diff, "+++ b/a.txt") || !strings.Contains(diff, "+hello") {
		t.Fatalf("untracked diff = %q", diff)
	}
}

func TestShortcutSpecsAndValidation(t *testing.T) {
	if !validShortcutSpec("Mod+S") || !validShortcutSpec("Alt+Up") || !validShortcutSpec("Ctrl+Shift+Right") {
		t.Fatal("valid shortcuts rejected")
	}
	for _, bad := range []string{"S", "Mod+", "Mod+Unknown", "Mod+S+T", "+S", "Shift+A"} {
		if validShortcutSpec(bad) {
			t.Fatalf("invalid shortcut %q accepted", bad)
		}
	}
	a := shortcutAction{ID: "save", Defaults: []string{"Mod+S"}}
	if specs := shortcutSpecs(a, map[string]string{}); len(specs) != 1 || specs[0] != "Mod+S" {
		t.Fatalf("default specs = %v", specs)
	}
	if specs := shortcutSpecs(a, map[string]string{"save": "Mod+Shift+S"}); len(specs) != 1 || specs[0] != "Mod+Shift+S" {
		t.Fatalf("override specs = %v", specs)
	}
}

func TestLSPHelpers(t *testing.T) {
	text := "ab\ncd😀ef"
	pos := byteOffsetToLSPPosition(text, len("ab\ncd😀"))
	if pos.Line != 1 || pos.Character != 4 {
		t.Fatalf("position = %+v, want line 1 char 4", pos)
	}
	if off := lspPositionToByteOffset(text, pos); off != len("ab\ncd😀") {
		t.Fatalf("offset = %d, want %d", off, len("ab\ncd😀"))
	}
	if off := lspPositionToByteOffset(text, lspPosition{Line: 1, Character: 2}); off != len("ab\ncd") {
		t.Fatalf("ascii offset = %d", off)
	}

	content := "one two one"
	edits := []lspTextEdit{
		{Range: lspRange{Start: lspPosition{Line: 0, Character: 8}, End: lspPosition{Line: 0, Character: 11}}, NewText: "three"},
		{Range: lspRange{Start: lspPosition{Line: 0, Character: 0}, End: lspPosition{Line: 0, Character: 3}}, NewText: "ONE"},
	}
	out, changed := lspEditsToText(content, edits)
	if !changed || out != "ONE two three" {
		t.Fatalf("edited = %q changed=%v", out, changed)
	}

	hover := parseHoverText(json.RawMessage(`{"contents":{"kind":"markdown","value":"func f()"}}`))
	if hover != "func f()" {
		t.Fatalf("hover markdown = %q", hover)
	}
	hover = parseHoverText(json.RawMessage(`{"contents":["a","b"]}`))
	if hover != "a\n\nb" {
		t.Fatalf("hover array = %q", hover)
	}

	items := parseCompletionResult(json.RawMessage(`[{"label":"fmt","detail":"package","insertText":"fmt"}]`))
	if len(items) != 1 || items[0].Label != "fmt" || items[0].InsertText != "fmt" {
		t.Fatalf("completion items = %+v", items)
	}
	list := parseCompletionResult(json.RawMessage(`{"items":[{"label":"x"}]}`))
	if len(list) != 1 || list[0].Label != "x" {
		t.Fatalf("completion list = %+v", list)
	}

	locs := parseDefinitionResult(json.RawMessage(`[{"uri":"file:///a.go","range":{"start":{"line":2,"character":1},"end":{"line":2,"character":4}}}]`))
	if len(locs) != 1 || locs[0].URI != "file:///a.go" || locs[0].Range.Start.Line != 2 {
		t.Fatalf("definition locs = %+v", locs)
	}
	we := parseWorkspaceEdit(json.RawMessage(`{"changes":{"file:///a.go":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"newText":"y"}]}}`))
	if len(we["/a.go"]) != 1 || we["/a.go"][0].NewText != "y" {
		t.Fatalf("workspace edit = %+v", we)
	}

	probs := lspDiagnosticsToProblems("/a.go", []lspDiagnostic{
		{Range: lspRange{Start: lspPosition{Line: 0, Character: 0}}, Severity: 1, Message: "bad"},
		{Range: lspRange{Start: lspPosition{Line: 4, Character: 2}}, Severity: 2, Message: "careful"},
	})
	if len(probs) != 2 || probs[0].Line != 1 || probs[0].Severity != "error" || probs[1].Line != 5 || probs[1].Severity != "warning" {
		t.Fatalf("lsp problems = %+v", probs)
	}
	merged := mergeProblems([]problemEntry{{File: "/b.go", Line: 2, Message: "task"}}, map[string][]problemEntry{"/a.go": probs})
	if len(merged) != 3 || merged[0].File != "/a.go" || merged[2].File != "/b.go" {
		t.Fatalf("merged problems = %+v", merged)
	}
	if got := wordAtOffset("fmt.Println(x)", 6); got != "Println" {
		t.Fatalf("wordAtOffset = %q", got)
	}
}

func TestExtensionsLoadInstallAndToggle(t *testing.T) {
	userDir := t.TempDir()
	workDir := t.TempDir()
	write := func(dir, name, body string) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(userDir, "sample.json", `{"name":"sample","version":"1.2.0","description":"Sample ext","commands":[{"id":"hi","title":"Sample: Hi","shell":"echo hi"}],"hooks":{"onSave":"true"}}`)
	write(workDir, "sample.json", `{"name":"sample","version":"2.0.0","description":"Workspace override","commands":[{"id":"hi","title":"Sample: Hi","shell":"echo hi"}],"hooks":{"onSave":"true"}}`)
	exts := loadExtensionDirs(userDir, workDir, nil)
	if len(exts) != 1 || exts[0].Manifest.Version != "2.0.0" || !exts[0].Enabled {
		t.Fatalf("loaded extensions = %+v", exts)
	}
	if exts[0].Manifest.Commands[0].Title != "Sample: Hi" {
		t.Fatalf("commands = %+v", exts[0].Manifest)
	}
	exts = loadExtensionDirs(userDir, workDir, []string{"sample"})
	if len(exts) != 1 || exts[0].Enabled {
		t.Fatalf("disabled extension = %+v", exts)
	}
	folder := t.TempDir()
	write(folder, "extension.json", `{"name":"sample","version":"1.2.0","description":"Sample ext","commands":[{"id":"hi","title":"Sample: Hi","shell":"echo hi"}],"hooks":{"onSave":"true"}}`)
	m, ok := parseExtensionPath(folder)
	if !ok || m.Name != "sample" || len(m.Commands) != 1 || m.Hooks["onSave"] != "true" {
		t.Fatalf("folder manifest = %+v ok=%v", m, ok)
	}
	badDir := t.TempDir()
	write(badDir, "bad.json", "{not json")
	if _, ok := parseExtensionPath(badDir); ok {
		t.Fatal("invalid manifest accepted")
	}
	destRoot := t.TempDir()
	dest, err := installExtension(folder, destRoot)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := parseExtensionPath(dest); !ok {
		t.Fatalf("installed extension unreadable at %q", dest)
	}
}

func TestEncodingAndLineEndings(t *testing.T) {
	cases := []struct{ enc, eol string }{
		{"UTF-8", "LF"}, {"UTF-8", "CRLF"}, {"UTF-8 BOM", "CRLF"},
		{"UTF-16LE", "LF"}, {"UTF-16BE", "CRLF"},
	}
	text := "line1\nline2 😀\n"
	for _, tc := range cases {
		raw := encodeTextFile(text, tc.enc, tc.eol)
		got, enc, eol, binary := decodeTextFile(raw)
		if binary {
			t.Fatalf("%s/%s decoded as binary", tc.enc, tc.eol)
		}
		if got != text || enc != tc.enc || eol != tc.eol {
			t.Fatalf("%s/%s -> text=%q enc=%q eol=%q raw=%x", tc.enc, tc.eol, got, enc, eol, raw)
		}
	}
	if enc := detectEncoding([]byte{0xEF, 0xBB, 0xBF, 'a'}); enc != "UTF-8 BOM" {
		t.Fatalf("detect BOM = %q", enc)
	}
	if _, _, _, binary := decodeTextFile([]byte{0, 1, 2}); !binary {
		t.Fatal("nul bytes not treated as binary")
	}
	norm, eol := normalizeLineEndings("a\r\nb\rc\n")
	if norm != "a\nb\nc\n" || eol != "CRLF" {
		t.Fatalf("normalize = %q %q", norm, eol)
	}
	if out := applyLineEnding("a\nb\n", "CRLF"); out != "a\r\nb\r\n" {
		t.Fatalf("apply CRLF = %q", out)
	}
}

func TestLanguageLabels(t *testing.T) {
	cases := map[string]string{"go": "Go", "GOI": "Goi", "javascript": "JavaScript", "md": "Markdown", "text": "Plain Text", "unknownlang": "Unknownlang"}
	for in, want := range cases {
		if got := languageLabel(in); got != want {
			t.Fatalf("languageLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildEditorTabFilePolicy(t *testing.T) {
	dir := t.TempDir()
	textPath := filepath.Join(dir, "text.go")
	raw := encodeTextFile("package main"+"\n"+"func main() {}"+"\n", "UTF-16LE", "CRLF")
	if err := os.WriteFile(textPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	tab, err := buildEditorTab(textPath)
	if err != nil {
		t.Fatal(err)
	}
	if !tab.Editable || tab.Encoding != "UTF-16LE" || tab.LineEnding != "CRLF" || tab.Content != "package main"+"\n"+"func main() {}"+"\n" {
		t.Fatalf("text tab = %+v", tab)
	}
	binPath := filepath.Join(dir, "bin.dat")
	if err := os.WriteFile(binPath, []byte{0, 1, 2, 3}, 0o644); err != nil {
		t.Fatal(err)
	}
	btab, err := buildEditorTab(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if btab.Editable || btab.Language != "text" || !strings.Contains(btab.Content, "Binary file") || btab.Dirty {
		t.Fatalf("binary tab = %+v", btab)
	}
	largePath := filepath.Join(dir, "large.txt")
	f, err := os.Create(largePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxPreviewSize + 10); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	ltab, err := buildEditorTab(largePath)
	if err != nil {
		t.Fatal(err)
	}
	if ltab.Editable || ltab.Language != "text" || !strings.Contains(ltab.Content, "too large") {
		t.Fatalf("large tab = %+v", ltab)
	}
}

func TestWorkspaceSearchReplaceRespectsEncodingAndPreviewLimits(t *testing.T) {
	dir := t.TempDir()
	utf16Path := filepath.Join(dir, "u16.txt")
	// UTF-16LE CRLF text; search and replace must preserve encoding and line endings.
	raw := encodeTextFile("alpha foo"+"\n"+"beta foo"+"\n", "UTF-16LE", "CRLF")
	if err := os.WriteFile(utf16Path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(dir, "bin.dat")
	if err := os.WriteFile(binPath, []byte("foo\x00bar"), 0o644); err != nil {
		t.Fatal(err)
	}
	largePath := filepath.Join(dir, "large.txt")
	f, _ := os.Create(largePath)
	_ = f.Truncate(maxPreviewSize + 1)
	_ = f.Close()
	hits, err := searchWorkspaceFiles(dir, "foo", true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("hits = %+v", hits)
	}
	total, files, err := replaceWorkspaceFiles(dir, "foo", "bar", true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || files != 1 {
		t.Fatalf("replaced total=%d files=%d", total, files)
	}
	data, err := os.ReadFile(utf16Path)
	if err != nil {
		t.Fatal(err)
	}
	content, enc, eol, binary := decodeTextFile(data)
	if binary || enc != "UTF-16LE" || eol != "CRLF" || content != "alpha bar"+"\n"+"beta bar"+"\n" {
		t.Fatalf("utf16 after replace: content=%q enc=%q eol=%q binary=%v", content, enc, eol, binary)
	}
}

func TestEditOpsCompletionPrefixAndLines(t *testing.T) {
	if got := completionPrefixAt("fmt.Pri(x)", 7); got != "Pri" {
		t.Fatalf("completionPrefixAt = %q", got)
	}
	if got := completionPrefixAt("fmt.", 4); got != "" {
		t.Fatalf("completionPrefixAt dot = %q", got)
	}
	text := "aaa\n  bbb\nccc"
	if out, caret, ok := deleteLineAt(text, len("aaa\n  b")); !ok || out != "aaa\nccc" || caret != 4 {
		t.Fatalf("deleteLineAt = %q caret=%d ok=%v", out, caret, ok)
	}
	if out, caret, ok := insertNewLine(text, len("aaa\n  b"), false); !ok || out != "aaa\n  bbb\n  \nccc" || caret != len("aaa\n  bbb\n  ") {
		t.Fatalf("insertNewLine below = %q caret=%d ok=%v", out, caret, ok)
	}
	if out, caret, ok := insertNewLine(text, len("aaa\n  b"), true); !ok || out != "aaa\n  \n  bbb\nccc" || caret != len("aaa\n  ") {
		t.Fatalf("insertNewLine above = %q caret=%d ok=%v", out, caret, ok)
	}
	if a, b := selectLineAt(text, len("aaa\n  b")); a != 4 || b != 10 {
		t.Fatalf("selectLineAt = %d..%d", a, b)
	}
	bt := string(rune(96))
	fence := bt + bt + bt
	got := cleanHoverMarkdown(fence + "go\nfunc F()\n" + fence + "\n\nDocs " + bt + "x" + bt + ".")
	if got != "func F()\n\nDocs x." {
		t.Fatalf("cleanHoverMarkdown = %q", got)
	}
}

func TestCompletionPopupHeight(t *testing.T) {
	if got := completionPopupHeight(2); got != 166 {
		t.Fatalf("height(2) = %v, want 166", got)
	}
	if got := completionPopupHeight(20); got != 258 {
		t.Fatalf("height(20) = %v, want 258 (capped)", got)
	}
	if got := completionPopupHeight(-1); got != 74 {
		t.Fatalf("height(-1) = %v, want 74", got)
	}
}
