// Command editor is a small VS Code-like workspace: a project tree on the
// left, an editable syntax-highlighted file in the middle, a shell at the
// bottom, and a command palette over the whole window.
//
// Run with: goi run
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/creack/pty"
	"github.com/fsnotify/fsnotify"
	"github.com/goi-gui/goi/ui"
)

const maxTreeEntries = 5000

type fileEntry struct {
	Name     string
	Path     string
	Icon     string
	Depth    int
	Dir      bool
	Expanded bool
}

type tabEntry struct {
	Name  string
	Path  string
	Dirty bool
}

type editSnapshot struct {
	Content string
	Caret   int
}

type editorTab struct {
	Path            string
	Content         string
	SavedContent    string
	Encoding        string
	LineEnding      string
	SavedEncoding   string
	SavedLineEnding string
	Language        string
	Editable        bool
	Dirty           bool
	Undo            []editSnapshot
	Redo            []editSnapshot
}

type termTabEntry struct {
	ID    string
	Title string
}

type sessionData struct {
	Root          string   `json:"root"`
	Tabs          []string `json:"tabs"`
	Active        string   `json:"active"`
	RecentFolders []string `json:"recentFolders"`
	RecentFiles   []string `json:"recentFiles"`
}

func sessionFilePath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "goi-studio", "session.json")
}

func loadSessionFile(path string) sessionData {
	var s sessionData
	data, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	_ = json.Unmarshal(data, &s)
	return s
}

func saveSessionFile(path string, data sessionData) {
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(path, raw, 0o644)
}

func pushRecent(list []string, item string, max int) []string {
	if item == "" {
		return list
	}
	out := []string{item}
	for _, p := range list {
		if p != item {
			out = append(out, p)
		}
		if len(out) >= max {
			break
		}
	}
	return out
}

type backupEntry struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func backupDirPath() string {
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "goi-studio", "backups")
}

func backupFilePath(dir, path string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(path))
	return filepath.Join(dir, fmt.Sprintf("%x.bak", h.Sum64()))
}

func writeBackup(dir, path, content string) {
	if dir == "" || path == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	raw, err := json.Marshal(backupEntry{Path: path, Content: content})
	if err != nil {
		return
	}
	_ = os.WriteFile(backupFilePath(dir, path), raw, 0o600)
}

func removeBackup(dir, path string) {
	if dir == "" || path == "" {
		return
	}
	_ = os.Remove(backupFilePath(dir, path))
}

func loadBackups(dir string) []backupEntry {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []backupEntry
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".bak") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, de.Name()))
		if err != nil {
			continue
		}
		var b backupEntry
		if json.Unmarshal(raw, &b) == nil && b.Path != "" {
			out = append(out, b)
		}
	}
	return out
}

type appSettings struct {
	FontSize           float64           `json:"fontSize"`
	Theme              string            `json:"theme"`
	TabSize            int               `json:"tabSize"`
	InsertSpaces       bool              `json:"insertSpaces"`
	WordWrap           bool              `json:"wordWrap"`
	KeyBindings        map[string]string `json:"keyBindings,omitempty"`
	DisabledExtensions []string          `json:"disabledExtensions,omitempty"`
	HighContrast       bool              `json:"highContrast"`
}

func defaultSettings() appSettings {
	return appSettings{FontSize: 13, Theme: "system", TabSize: 4, InsertSpaces: true, KeyBindings: map[string]string{}}
}

func settingsFilePath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "goi-studio", "settings.json")
}

func loadSettingsFile(path string) appSettings {
	s := defaultSettings()
	raw, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	_ = json.Unmarshal(raw, &s)
	if s.FontSize <= 0 {
		s.FontSize = 13
	}
	if s.TabSize <= 0 {
		s.TabSize = 4
	}
	if s.Theme == "" {
		s.Theme = "system"
	}
	if s.KeyBindings == nil {
		s.KeyBindings = map[string]string{}
	}
	return s
}

func saveSettingsFile(path string, s appSettings) {
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	if s.KeyBindings == nil {
		s.KeyBindings = map[string]string{}
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(path, raw, 0o644)
}

type problemEntry struct {
	File     string
	Line     int
	Col      int
	Message  string
	Severity string
}

var problemLineRe = regexp.MustCompile(`(?m)^(?:\./)?([^:\n]+):(\d+)(?::(\d+))?:\s*(.+)$`)

func parseProblems(output, root string) []problemEntry {
	var out []problemEntry
	seen := map[string]bool{}
	for _, m := range problemLineRe.FindAllStringSubmatch(output, -1) {
		file := strings.TrimSpace(m[1])
		if file == "" || strings.HasPrefix(file, "#") {
			continue
		}
		if !filepath.IsAbs(file) && root != "" {
			file = filepath.Join(root, file)
		}
		line, _ := strconv.Atoi(m[2])
		col := 0
		if m[3] != "" {
			col, _ = strconv.Atoi(m[3])
		}
		msg := strings.TrimSpace(m[4])
		key := fmt.Sprintf("%s:%d:%d:%s", file, line, col, msg)
		if seen[key] {
			continue
		}
		seen[key] = true
		sev := "error"
		low := strings.ToLower(msg)
		if strings.Contains(low, "warning") || strings.HasPrefix(low, "note:") {
			sev = "warning"
		}
		out = append(out, problemEntry{File: file, Line: line, Col: col, Message: msg, Severity: sev})
		if len(out) >= 500 {
			break
		}
	}
	return out
}

func detectTask(root, kind string) (label, name string, args []string, ok bool) {
	if root == "" {
		return "", "", nil, false
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
		if kind == "test" {
			return "go test ./...", "go", []string{"test", "./..."}, true
		}
		if kind == "vet" {
			return "go vet ./...", "go", []string{"vet", "./..."}, true
		}
		return "go build ./...", "go", []string{"build", "./..."}, true
	}
	if data, err := os.ReadFile(filepath.Join(root, "package.json")); err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(data, &pkg) == nil {
			script := "build"
			if kind == "test" {
				script = "test"
			}
			if _, has := pkg.Scripts[script]; has {
				return "npm run " + script, "sh", []string{"-c", "npm run " + script}, true
			}
		}
	}
	return "", "", nil, false
}

func firstLine(text string, err error) string {
	for _, line := range strings.Split(text, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			return s
		}
	}
	if err != nil {
		return err.Error()
	}
	return "failed"
}

type gitFileEntry struct {
	Path    string
	Status  string
	Staged  bool
	Changed bool
}

func gitRun(root string, args ...string) (string, error) {
	if root == "" {
		return "", errors.New("no folder open")
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	text := strings.TrimRight(string(out), "\n")
	return text, err
}

func parseGitStatus(output string) (string, []gitFileEntry) {
	branch := ""
	var files []gitFileEntry
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "## ") {
			rest := line[3:]
			if strings.HasPrefix(rest, "No commits yet on ") {
				branch = strings.TrimPrefix(rest, "No commits yet on ")
			} else if fields := strings.Fields(rest); len(fields) > 0 {
				branch = strings.Split(fields[0], "...")[0]
				if branch == "HEAD" {
					branch = "detached"
				}
			}
			continue
		}
		if len(line) < 4 {
			continue
		}
		x, y := line[0], line[1]
		path := strings.TrimSpace(line[3:])
		if i := strings.Index(path, " -> "); i >= 0 {
			path = path[i+4:]
		}
		path = strings.Trim(path, "\"")
		if path == "" {
			continue
		}
		staged := x != ' ' && x != '?'
		changed := y != ' ' || x == '?'
		status := strings.TrimSpace(string([]byte{x, y}))
		if status == "" {
			status = "M"
		} else if status == "??" {
			status = "U"
		}
		files = append(files, gitFileEntry{Path: path, Status: status, Staged: staged, Changed: changed})
	}
	return branch, files
}

func readGitStatus(root string) (string, []gitFileEntry, bool) {
	if root == "" {
		return "", nil, false
	}
	out, err := gitRun(root, "status", "--porcelain=v1", "-b")
	if err != nil {
		return "", nil, false
	}
	branch, files := parseGitStatus(out)
	return branch, files, true
}

func gitFileDiff(root, path string) string {
	if root == "" || path == "" {
		return ""
	}
	diff, err := gitRun(root, "diff", "--no-color", "--", path)
	if err != nil {
		diff = ""
	}
	if diff == "" {
		diff, err = gitRun(root, "diff", "--cached", "--no-color", "--", path)
		if err != nil {
			diff = ""
		}
	}
	if diff == "" {
		if data, err := os.ReadFile(filepath.Join(root, path)); err == nil {
			lines := strings.Split(string(data), "\n")
			var b strings.Builder
			b.WriteString("+++ b/" + path + "\n")
			b.WriteString(fmt.Sprintf("@@ -0,0 +1,%d @@\n", len(lines)))
			for _, ln := range lines {
				b.WriteString("+" + ln + "\n")
			}
			diff = b.String()
		}
	}
	return diff
}

type shortcutAction struct {
	ID       string
	Label    string
	Defaults []string
	Run      func()
}

type shortcutEntry struct {
	ID       string
	Label    string
	Shortcut string
}

func shortcutSpecs(a shortcutAction, overrides map[string]string) []string {
	if custom := strings.TrimSpace(overrides[a.ID]); custom != "" {
		return []string{custom}
	}
	return append([]string(nil), a.Defaults...)
}

func validShortcutSpec(spec string) bool {
	parts := strings.Split(spec, "+")
	if len(parts) == 0 {
		return false
	}
	hasKey := false
	hasMod := false
	for _, raw := range parts {
		tok := strings.ToUpper(strings.TrimSpace(raw))
		if tok == "" {
			return false
		}
		switch tok {
		case "MOD", "PRIMARY", "CTRL", "CONTROL", "ALT", "OPTION", "SUPER", "META", "CMD", "COMMAND", "WIN":
			hasMod = true
			if tok == "MOD" || tok == "PRIMARY" || tok == "CTRL" || tok == "CONTROL" || tok == "ALT" || tok == "OPTION" || tok == "SUPER" || tok == "META" || tok == "CMD" || tok == "COMMAND" || tok == "WIN" {
				// valid modifier
			}
			continue
		case "SHIFT":
			continue
		}
		if hasKey {
			return false
		}
		if len(tok) == 1 && tok[0] >= 'A' && tok[0] <= 'Z' {
			hasKey = true
			continue
		}
		switch tok {
		case "ENTER", "RETURN", "ESC", "ESCAPE", "SPACE", "TAB", "BACKSPACE", "BACK", "DELETE", "DEL", "LEFT", "ARROWLEFT", "RIGHT", "ARROWRIGHT", "UP", "ARROWUP", "DOWN", "ARROWDOWN", "HOME", "END":
			hasKey = true
		default:
			return false
		}
	}
	return hasKey && hasMod
}

type completionEntry struct {
	Label    string
	Detail   string
	Insert   string
	Icon     string
	Selected bool
}

func completionIcon(kind int) string {
	switch kind {
	case 2, 3, 4:
		return "functions"
	case 5, 6, 8, 22, 23, 25:
		return "data_object"
	case 7:
		return "category"
	case 9, 19:
		return "folder"
	case 10:
		return "settings"
	case 11, 12, 20, 21:
		return "tag"
	case 13:
		return "list"
	case 14:
		return "keyboard"
	case 15:
		return "code"
	case 17:
		return "description"
	default:
		return "code"
	}
}

func cleanHoverMarkdown(text string) string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			continue
		}
		out = append(out, strings.ReplaceAll(line, "`", ""))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func wordAtOffset(text string, offset int) string {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	isWord := func(b byte) bool {
		return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
	}
	a := offset
	for a > 0 && isWord(text[a-1]) {
		a--
	}
	b := offset
	for b < len(text) && isWord(text[b]) {
		b++
	}
	return text[a:b]
}

type quickFileEntry struct {
	Name string
	Rel  string
	Path string
}

type quickOpener struct {
	all []quickFileEntry
}

func (q *quickOpener) scan(root string) {
	q.all = q.all[:0]
	if root == "" {
		return
	}
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if path != root && skipName(info.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if skipName(info.Name()) || len(q.all) >= maxTreeEntries {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			rel = path
		}
		q.all = append(q.all, quickFileEntry{Name: info.Name(), Rel: filepath.ToSlash(rel), Path: path})
		return nil
	})
	sort.Slice(q.all, func(i, j int) bool { return strings.ToLower(q.all[i].Rel) < strings.ToLower(q.all[j].Rel) })
}

func (q *quickOpener) filter(query string) []quickFileEntry {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return append([]quickFileEntry(nil), q.all...)
	}
	var out []quickFileEntry
	for _, f := range q.all {
		if strings.Contains(strings.ToLower(f.Rel), query) {
			out = append(out, f)
		}
	}
	return out
}

type symbolEntry struct {
	Name string
	Line int
	Col  int
	Path string
}

func extractSymbols(content, language, path string) []symbolEntry {
	var patterns []*regexp.Regexp
	switch strings.ToLower(language) {
	case "go":
		patterns = []*regexp.Regexp{
			regexp.MustCompile(`(?m)^\s*func\s+(?:\([^)]*\)\s*)?([A-Za-z_]\w*)`),
			regexp.MustCompile(`(?m)^\s*type\s+([A-Za-z_]\w*)`),
			regexp.MustCompile(`(?m)^\s*(?:var|const)\s+([A-Za-z_]\w*)`),
		}
	case "python":
		patterns = []*regexp.Regexp{
			regexp.MustCompile(`(?m)^\s*(?:def|class)\s+([A-Za-z_]\w*)`),
		}
	case "markdown":
		patterns = []*regexp.Regexp{
			regexp.MustCompile(`(?m)^#{1,6}\s+(.+)$`),
		}
	default:
		patterns = []*regexp.Regexp{
			regexp.MustCompile(`(?m)^\s*(?:func|func\s+\([^)]*\)|class|def|function|interface|struct|enum)\s+([A-Za-z_]\w*)`),
		}
	}
	var out []symbolEntry
	seen := map[string]bool{}
	for _, re := range patterns {
		for _, m := range re.FindAllStringSubmatchIndex(content, -1) {
			if len(m) < 4 || m[2] < 0 {
				continue
			}
			name := strings.TrimSpace(content[m[2]:m[3]])
			line, col := caretLineCol(content, m[2])
			key := fmt.Sprintf("%d:%d", line, col)
			if name == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, symbolEntry{Name: name, Line: line, Col: col, Path: path})
			if len(out) >= 400 {
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func lineStartOffset(text string, line int) (int, bool) {
	if line < 1 {
		return 0, false
	}
	off := 0
	for l := 1; l < line; l++ {
		n := strings.IndexByte(text[off:], '\n')
		if n < 0 {
			return 0, false
		}
		off += n + 1
	}
	return off, true
}

type searchHitEntry struct {
	Name    string
	Path    string
	Preview string
	Line    int
	Col     int
	Start   int
	End     int
}

type termSession struct {
	ID    string
	Title string
	Cmd   *exec.Cmd
	PTY   *os.File
	Node  *ui.Terminal
	Dir   string
}

type editorState struct {
	root              string
	expanded          map[string]bool
	tabs              []editorTab
	active            int
	pendingKind       string
	pendingPath       string
	pendingDir        bool
	termTabs          []*termSession
	activeTerm        string
	termSeq           int
	searchOpen        bool
	quick             quickOpener
	symbols           []symbolEntry
	outlineOpen       bool
	conflictPath      string
	watcher           *fsnotify.Watcher
	sessionPath       string
	recentFolders     []string
	recentFiles       []string
	autosave          bool
	backupDir         string
	splitEditor       bool
	splitTab          int
	settingsPath      string
	settings          appSettings
	taskCancel        context.CancelFunc
	gitOpen           bool
	gitFiles          []gitFileEntry
	lsp               *lspClient
	lspRoot           string
	lspDocs           map[string]int
	lspProblems       map[string][]problemEntry
	taskProblems      []problemEntry
	pendingOffset     int
	extensions        []loadedExtension
	completionEntries []completionEntry
	completionIndex   int
	completionsOpen   bool
	completionSeq     int
	completionPopupH  float64
	hoverSeq          int
}

type textRange struct {
	Start int
	End   int
}

func compileFind(query string, caseSensitive, wholeWord, regexMode bool) (*regexp.Regexp, error) {
	if query == "" {
		return nil, errors.New("empty query")
	}
	pat := query
	if !regexMode {
		pat = regexp.QuoteMeta(pat)
	}
	if wholeWord {
		pat = `\b(?:` + pat + `)\b`
	}
	if !caseSensitive {
		pat = `(?i)` + pat
	}
	return regexp.Compile(pat)
}

func findRanges(text, query string, caseSensitive, wholeWord, regexMode bool) ([]textRange, *regexp.Regexp, error) {
	re, err := compileFind(query, caseSensitive, wholeWord, regexMode)
	if err != nil {
		return nil, nil, err
	}
	raw := re.FindAllStringIndex(text, -1)
	out := make([]textRange, 0, len(raw))
	for _, r := range raw {
		if r[0] == r[1] {
			continue
		}
		out = append(out, textRange{Start: r[0], End: r[1]})
	}
	return out, re, nil
}

func replaceAllText(text, query, repl string, caseSensitive, wholeWord, regexMode bool) (string, int, error) {
	ranges, re, err := findRanges(text, query, caseSensitive, wholeWord, regexMode)
	if err != nil {
		return text, 0, err
	}
	if len(ranges) == 0 {
		return text, 0, nil
	}
	if regexMode {
		return re.ReplaceAllString(text, repl), len(ranges), nil
	}
	var b strings.Builder
	last := 0
	for _, r := range ranges {
		b.WriteString(text[last:r.Start])
		b.WriteString(repl)
		last = r.End
	}
	b.WriteString(text[last:])
	return b.String(), len(ranges), nil
}

const maxSearchResults = 500

func convertIndentation(content string, toSpaces bool, tabSize int) string {
	if tabSize < 1 {
		tabSize = 4
	}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		j, cols := 0, 0
		for j < len(line) {
			switch line[j] {
			case ' ':
				cols++
				j++
			case '\t':
				cols = ((cols / tabSize) + 1) * tabSize
				j++
			default:
				goto done
			}
		}
	done:
		if j == 0 {
			continue
		}
		if toSpaces {
			lines[i] = strings.Repeat(" ", cols) + line[j:]
		} else {
			lines[i] = strings.Repeat("\t", cols/tabSize) + strings.Repeat(" ", cols%tabSize) + line[j:]
		}
	}
	return strings.Join(lines, "\n")
}

func lineBoundsAt(text string, pos int) (line, start, end int) {
	if pos < 0 {
		pos = 0
	}
	if pos > len(text) {
		pos = len(text)
	}
	start = strings.LastIndexByte(text[:pos], '\n') + 1
	line = strings.Count(text[:start], "\n")
	end = len(text)
	if n := strings.IndexByte(text[start:], '\n'); n >= 0 {
		end = start + n
	}
	return line, start, end
}

func lineStarts(text string) []int {
	starts := []int{0}
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func moveLine(text string, caret, dir int) (string, int, bool) {
	if caret < 0 {
		caret = 0
	}
	if caret > len(text) {
		caret = len(text)
	}
	line, start, _ := lineBoundsAt(text, caret)
	lines := strings.Split(text, "\n")
	target := line + dir
	if target < 0 || target >= len(lines) || line >= len(lines) {
		return text, caret, false
	}
	col := caret - start
	lines[line], lines[target] = lines[target], lines[line]
	out := strings.Join(lines, "\n")
	starts := lineStarts(out)
	newCaret := starts[target] + col
	if newCaret > len(out) {
		newCaret = len(out)
	}
	return out, newCaret, true
}

func duplicateLine(text string, caret int) (string, int, bool) {
	if caret < 0 {
		caret = 0
	}
	if caret > len(text) {
		caret = len(text)
	}
	line, start, _ := lineBoundsAt(text, caret)
	lines := strings.Split(text, "\n")
	if line >= len(lines) {
		return text, caret, false
	}
	col := caret - start
	lines = append(lines[:line+1], append([]string{lines[line]}, lines[line+1:]...)...)
	out := strings.Join(lines, "\n")
	starts := lineStarts(out)
	newCaret := starts[line+1] + col
	if newCaret > len(out) {
		newCaret = len(out)
	}
	return out, newCaret, true
}

func commentPrefixFor(language string) string {
	switch strings.ToLower(language) {
	case "python", "yaml", "toml", "bash", "sh":
		return "#"
	case "sql":
		return "--"
	case "html", "xml":
		return "<!--"
	default:
		return "//"
	}
}

func toggleLineComment(text string, a, b int, language string) (string, int, bool) {
	if a > b {
		a, b = b, a
	}
	if a < 0 {
		a = 0
	}
	if b > len(text) {
		b = len(text)
	}
	if a == b {
		b = a
	}
	firstLine, _, _ := lineBoundsAt(text, a)
	lastLine, _, _ := lineBoundsAt(text, b)
	lines := strings.Split(text, "\n")
	if firstLine < 0 || lastLine >= len(lines) {
		return text, a, false
	}
	prefix := commentPrefixFor(language)
	if prefix == "<!--" {
		prefix = "<!--"
	}
	allCommented := true
	for i := firstLine; i <= lastLine; i++ {
		trim := strings.TrimSpace(lines[i])
		if trim == "" {
			continue
		}
		if !strings.HasPrefix(trim, prefix) {
			allCommented = false
			break
		}
	}
	for i := firstLine; i <= lastLine; i++ {
		line := lines[i]
		indentLen := len(line) - len(strings.TrimLeft(line, " \t"))
		indent := line[:indentLen]
		body := line[indentLen:]
		if allCommented {
			if strings.HasPrefix(body, prefix) {
				body = strings.TrimPrefix(body, prefix)
				if strings.HasPrefix(body, " ") {
					body = body[1:]
				}
				lines[i] = indent + body
			}
		} else if strings.TrimSpace(body) != "" {
			lines[i] = indent + prefix + " " + body
		}
	}
	out := strings.Join(lines, "\n")
	starts := lineStarts(out)
	newLine, _, _ := lineBoundsAt(out, a)
	if newLine >= len(starts) {
		newLine = len(starts) - 1
	}
	col := 0
	if a <= len(text) {
		_, oldStart, _ := lineBoundsAt(text, a)
		col = a - oldStart
	}
	caret := starts[newLine] + col
	if caret > len(out) {
		caret = len(out)
	}
	return out, caret, true
}

func linePreview(text string, start int) string {
	if start < 0 {
		start = 0
	}
	if start > len(text) {
		start = len(text)
	}
	lineStart := strings.LastIndexByte(text[:start], '\n') + 1
	lineEnd := len(text)
	if n := strings.IndexByte(text[start:], '\n'); n >= 0 {
		lineEnd = start + n
	}
	line := text[lineStart:lineEnd]
	line = strings.ReplaceAll(line, "\t", "  ")
	line = strings.TrimSpace(line)
	if len(line) > 120 {
		line = line[:120]
		for len(line) > 0 && line[len(line)-1]&0xC0 == 0x80 {
			line = line[:len(line)-1]
		}
		line += "…"
	}
	return line
}

func searchWorkspaceFiles(root, query string, caseSensitive, wholeWord, regexMode bool) ([]searchHitEntry, error) {
	var hits []searchHitEntry
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if path != root && skipName(info.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if skipName(info.Name()) || len(hits) >= maxSearchResults || info.Size() > maxPreviewSize {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		content, _, _, binary := decodeTextFile(data)
		if binary {
			return nil
		}
		ranges, _, err := findRanges(content, query, caseSensitive, wholeWord, regexMode)
		if err != nil {
			return err
		}
		for _, r := range ranges {
			if len(hits) >= maxSearchResults {
				break
			}
			line, col := caretLineCol(content, r.Start)
			hits = append(hits, searchHitEntry{
				Name: filepath.Base(path), Path: path, Preview: linePreview(content, r.Start),
				Line: line, Col: col, Start: r.Start, End: r.End,
			})
		}
		return nil
	})
	return hits, err
}

func replaceWorkspaceFiles(root, query, repl string, caseSensitive, wholeWord, regexMode bool) (int, int, error) {
	filesChanged, total := 0, 0
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if path != root && skipName(info.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if skipName(info.Name()) || info.Size() > maxPreviewSize {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		content, enc, eol, binary := decodeTextFile(data)
		if binary {
			return nil
		}
		out, n, err := replaceAllText(content, query, repl, caseSensitive, wholeWord, regexMode)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		if err := os.WriteFile(path, encodeTextFile(out, enc, eol), info.Mode().Perm()); err != nil {
			return err
		}
		filesChanged++
		total += n
		return nil
	})
	return total, filesChanged, err
}

const maxUndoSteps = 100

func commonPrefixCaret(a, b string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	for i > 0 && i < len(a) && a[i]&0xC0 == 0x80 {
		i--
	}
	return i
}

// recordEdit pushes the state before a user edit and drops the redo branch.
func (t *editorTab) recordEdit(old, newText string) {
	if !t.Editable || old == newText {
		return
	}
	t.Undo = append(t.Undo, editSnapshot{Content: old, Caret: commonPrefixCaret(old, newText)})
	if len(t.Undo) > maxUndoSteps {
		t.Undo = t.Undo[len(t.Undo)-maxUndoSteps:]
	}
	t.Redo = nil
}

func (t *editorTab) popUndo(current string, caret int) (editSnapshot, bool) {
	if len(t.Undo) == 0 {
		return editSnapshot{}, false
	}
	snap := t.Undo[len(t.Undo)-1]
	t.Undo = t.Undo[:len(t.Undo)-1]
	t.Redo = append(t.Redo, editSnapshot{Content: current, Caret: caret})
	return snap, true
}

func (t *editorTab) popRedo(current string, caret int) (editSnapshot, bool) {
	if len(t.Redo) == 0 {
		return editSnapshot{}, false
	}
	snap := t.Redo[len(t.Redo)-1]
	t.Redo = t.Redo[:len(t.Redo)-1]
	t.Undo = append(t.Undo, editSnapshot{Content: current, Caret: caret})
	if len(t.Undo) > maxUndoSteps {
		t.Undo = t.Undo[len(t.Undo)-maxUndoSteps:]
	}
	return snap, true
}

func caretLineCol(text string, caret int) (line, col int) {
	if caret < 0 {
		caret = 0
	}
	if caret > len(text) {
		caret = len(text)
	}
	for caret > 0 && caret < len(text) && text[caret]&0xC0 == 0x80 {
		caret--
	}
	line, col = 1, 1
	lineStart := 0
	for i := 0; i < caret; i++ {
		if text[i] == '\n' {
			line++
			lineStart = i + 1
		}
	}
	for _, r := range text[lineStart:caret] {
		_ = r
		col++
	}
	return line, col
}

func revealEditorCaret(editor *ui.Code, text string, caret int) {
	line, _ := caretLineCol(text, caret)
	size := editor.FontSize.Get()
	if size <= 0 {
		size = 13
	}
	lh := size * 1.55
	h := editor.Base().Bounds().H
	visible := int(h / lh)
	if visible < 1 {
		visible = 1
	}
	line0 := line - 1
	if float64(line0)*lh < editor.TextScroll {
		editor.TextScroll = float64(line0) * lh
	} else if float64(line0)*lh >= editor.TextScroll+h {
		top := line0 - visible + 1
		if top < 0 {
			top = 0
		}
		editor.TextScroll = float64(top) * lh
	}
}

func (s *editorState) activeTab() *editorTab {
	if s.active < 0 || s.active >= len(s.tabs) {
		return nil
	}
	return &s.tabs[s.active]
}

func (s *editorState) findTab(path string) int {
	for i, t := range s.tabs {
		if t.Path == path {
			return i
		}
	}
	return -1
}

// placeTab reuses the active tab while it is clean, and appends a new tab when
// the active one has unsaved changes.
func (s *editorState) placeTab(tab editorTab) int {
	if s.active >= 0 && s.active < len(s.tabs) && !s.tabs[s.active].Dirty {
		s.tabs[s.active] = tab
		return s.active
	}
	s.tabs = append(s.tabs, tab)
	return len(s.tabs) - 1
}

func (s *editorState) tabEntries() []tabEntry {
	out := make([]tabEntry, 0, len(s.tabs))
	for _, t := range s.tabs {
		out = append(out, tabEntry{Name: filepath.Base(t.Path), Path: t.Path, Dirty: t.Dirty})
	}
	return out
}

func (s *editorState) findTerminal(id string) *termSession {
	for _, t := range s.termTabs {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (s *editorState) activeTerminal() *termSession {
	return s.findTerminal(s.activeTerm)
}

func (s *editorState) terminalEntries() []termTabEntry {
	out := make([]termTabEntry, 0, len(s.termTabs))
	for _, t := range s.termTabs {
		out = append(out, termTabEntry{ID: t.ID, Title: t.Title})
	}
	return out
}

func (s *editorState) renameOpenTabs(oldPath, newPath string) {
	for i := range s.tabs {
		s.tabs[i].Path = renamedPath(s.tabs[i].Path, oldPath, newPath)
	}
}

func addWatchDirs(w *fsnotify.Watcher, root string) {
	if w == nil || root == "" {
		return
	}
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || !info.IsDir() {
			return nil
		}
		if path != root && skipName(info.Name()) {
			return filepath.SkipDir
		}
		_ = w.Add(path)
		return nil
	})
}

func (s *editorState) closeTerminals() {
	for _, t := range s.termTabs {
		if t.PTY != nil {
			_ = t.PTY.Close()
			t.PTY = nil
		}
		if t.Cmd != nil && t.Cmd.Process != nil {
			_ = t.Cmd.Process.Kill()
		}
	}
}

func main() {
	app, err := ui.NewApp()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer app.Close()

	win, err := app.LoadWindow("ui/Main.goi")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	var stopAuto chan struct{}
	sessPath := sessionFilePath()
	session := loadSessionFile(sessPath)
	settingsPath := settingsFilePath()
	state := &editorState{
		expanded: map[string]bool{}, active: -1, splitTab: -1, sessionPath: sessPath,
		recentFolders: session.RecentFolders, recentFiles: session.RecentFiles,
		backupDir: backupDirPath(), settingsPath: settingsPath, settings: loadSettingsFile(settingsPath),
	}
	err = win.Bind(func(w *ui.Window) error {
		editor := ui.MustByID[*ui.Code](w, "editor")
		editor2 := ui.MustByID[*ui.Code](w, "editor2")
		hoverTip := ui.MustByID[*ui.Positioned](w, "hoverTip")
		completionPos := ui.MustByID[*ui.Positioned](w, "completionPos")
		palette := ui.MustByID[*ui.CommandPalette](w, "palette")
		findInput := ui.MustByID[*ui.TextField](w, "findInput")
		replaceInput := ui.MustByID[*ui.TextField](w, "replaceInput")
		findCase := ui.MustByID[*ui.Checkbox](w, "findCase")
		findWord := ui.MustByID[*ui.Checkbox](w, "findWord")
		findRegex := ui.MustByID[*ui.Checkbox](w, "findRegex")
		wsSearchInput := ui.MustByID[*ui.TextField](w, "wsSearchInput")
		wsReplaceInput := ui.MustByID[*ui.TextField](w, "wsReplaceInput")
		wsCase := ui.MustByID[*ui.Checkbox](w, "wsCase")
		wsWord := ui.MustByID[*ui.Checkbox](w, "wsWord")
		wsRegex := ui.MustByID[*ui.Checkbox](w, "wsRegex")
		folderDialog := ui.MustByID[*ui.Stack](w, "folderDialog")
		folderPath := ui.MustByID[*ui.TextField](w, "folderPath")
		actionDialog := ui.MustByID[*ui.Stack](w, "actionDialog")
		actionInput := ui.MustByID[*ui.TextField](w, "actionInput")
		settingsTheme := ui.MustByID[*ui.Select](w, "settingsTheme")
		settingsFont := ui.MustByID[*ui.TextField](w, "settingsFont")
		settingsTab := ui.MustByID[*ui.TextField](w, "settingsTab")
		settingsSpaces := ui.MustByID[*ui.Switch](w, "settingsSpaces")
		gitCommitInput := ui.MustByID[*ui.TextField](w, "gitCommitInput")
		settingsHighContrast := ui.MustByID[*ui.Switch](w, "settingsHighContrast")
		store := w.Store("Editor")

		var refreshGit func()
		refresh := func() {
			store.SetData("files", state.visibleFiles())
			if refreshGit != nil {
				refreshGit()
			}
		}
		store.SetData("panel", "terminal")
		setStatus := func(msg string) {
			store.SetData("status", msg)
			ui.Announce(msg)
		}
		updateCursor := func() {
			line, col := caretLineCol(editor.Text.Get(), editor.Caret)
			store.SetData("cursorLine", line)
			store.SetData("cursorCol", col)
		}
		refreshProblems := func() {
			merged := mergeProblems(state.taskProblems, state.lspProblems)
			store.SetData("problems", merged)
			store.SetData("problemCount", len(merged))
		}
		var lspSyncOpen func(tab *editorTab)
		ensureLSP := func() *lspClient {
			if state.root == "" {
				return nil
			}
			if state.lsp != nil && state.lspRoot == state.root {
				return state.lsp
			}
			if state.lsp != nil {
				state.lsp.close()
				state.lsp = nil
			}
			cmd, args, ok := resolveGoLSPServer()
			if !ok {
				setStatus("Language server: gopls not found in PATH")
				return nil
			}
			client, err := startLSP(state.root, cmd, args, func(uri string, diags []lspDiagnostic) {
				path := uriToPath(uri)
				list := lspDiagnosticsToProblems(path, diags)
				app.Post(func() {
					if state.lspProblems == nil {
						state.lspProblems = map[string][]problemEntry{}
					}
					if len(list) == 0 {
						delete(state.lspProblems, path)
					} else {
						state.lspProblems[path] = list
					}
					refreshProblems()
				})
			})
			if err != nil {
				setStatus("Language server unavailable: " + err.Error())
				return nil
			}
			state.lsp = client
			state.lspRoot = state.root
			state.lspDocs = map[string]int{}
			setStatus("Language server ready (gopls)")
			return client
		}
		lspSyncOpen = func(tab *editorTab) {
			if tab == nil || !tab.Editable || !strings.EqualFold(tab.Language, "go") {
				return
			}
			client := ensureLSP()
			if client == nil {
				return
			}
			if state.lspDocs == nil {
				state.lspDocs = map[string]int{}
			}
			uri := pathToURI(tab.Path)
			if version, ok := state.lspDocs[tab.Path]; ok {
				version++
				state.lspDocs[tab.Path] = version
				_ = client.notify("textDocument/didChange", map[string]any{
					"textDocument": map[string]any{"uri": uri, "version": version},
					"contentChanges": []map[string]any{
						{"text": tab.Content},
					},
				})
				return
			}
			state.lspDocs[tab.Path] = 1
			_ = client.notify("textDocument/didOpen", map[string]any{
				"textDocument": map[string]any{
					"uri": uri, "languageId": "go", "version": 1, "text": tab.Content,
				},
			})
		}
		lspEnsureDoc := func(tab *editorTab) *lspClient {
			if tab == nil || !tab.Editable || !strings.EqualFold(tab.Language, "go") {
				return nil
			}
			client := ensureLSP()
			if client == nil {
				return nil
			}
			if state.lspDocs == nil {
				state.lspDocs = map[string]int{}
			}
			if _, ok := state.lspDocs[tab.Path]; ok {
				return client
			}
			state.lspDocs[tab.Path] = 1
			_ = client.notify("textDocument/didOpen", map[string]any{
				"textDocument": map[string]any{
					"uri": pathToURI(tab.Path), "languageId": "go", "version": 1, "text": tab.Content,
				},
			})
			return client
		}
		lspReset := func() {
			if state.lsp != nil {
				state.lsp.close()
				state.lsp = nil
			}
			state.lspRoot = ""
			state.lspDocs = map[string]int{}
			state.lspProblems = map[string][]problemEntry{}
			state.taskProblems = nil
			refreshProblems()
		}
		refreshGit = func() {
			if state.root == "" {
				state.gitFiles = nil
				store.SetData("gitBranch", "")
				store.SetData("gitFiles", []gitFileEntry{})
				return
			}
			branch, files, ok := readGitStatus(state.root)
			if !ok {
				state.gitFiles = nil
				store.SetData("gitBranch", "")
				store.SetData("gitFiles", []gitFileEntry{})
				return
			}
			state.gitFiles = files
			store.SetData("gitBranch", branch)
			store.SetData("gitFiles", files)
		}
		toggleGit := func() {
			state.gitOpen = !state.gitOpen
			if state.gitOpen {
				state.searchOpen = false
				state.outlineOpen = false
				store.SetData("showSearch", false)
				store.SetData("showOutline", false)
				refreshGit()
			}
			store.SetData("showGit", state.gitOpen)
		}
		gitStage := func(path string) {
			if out, err := gitRun(state.root, "add", "--", path); err != nil {
				setStatus("Git: " + firstLine(out, err))
				return
			}
			refreshGit()
			setStatus("Staged " + filepath.Base(path))
		}
		gitUnstage := func(path string) {
			out, err := gitRun(state.root, "reset", "-q", "HEAD", "--", path)
			if err != nil {
				out, err = gitRun(state.root, "rm", "--cached", "-q", "--", path)
			}
			if err != nil {
				setStatus("Git: " + firstLine(out, err))
				return
			}
			refreshGit()
			setStatus("Unstaged " + filepath.Base(path))
		}
		gitStageAll := func() {
			if out, err := gitRun(state.root, "add", "-A"); err != nil {
				setStatus("Git: " + firstLine(out, err))
				return
			}
			refreshGit()
			setStatus("Staged all changes")
		}
		gitUnstageAll := func() {
			out, err := gitRun(state.root, "reset", "-q")
			if err != nil {
				out, err = gitRun(state.root, "rm", "-r", "--cached", "-q", ".")
			}
			if err != nil {
				setStatus("Git: " + firstLine(out, err))
				return
			}
			refreshGit()
			setStatus("Unstaged all changes")
		}
		gitCommit := func(message string) {
			message = strings.TrimSpace(message)
			if message == "" {
				setStatus("Enter a commit message.")
				return
			}
			if out, err := gitRun(state.root, "commit", "-m", message); err != nil {
				setStatus("Git: " + firstLine(out, err))
				return
			}
			refreshGit()
			setStatus("Committed: " + message)
		}
		openGitDiff := func(path string) {
			if path == "" {
				return
			}
			diff := gitFileDiff(state.root, path)
			if strings.TrimSpace(diff) == "" {
				diff = "(no diff available)"
			}
			store.SetData("diffTitle", path)
			store.SetData("diffText", diff)
			store.SetData("showDiff", true)
		}
		closeDiff := func() {
			store.SetData("showDiff", false)
		}
		switchGitBranch := func(name string) {
			name = strings.TrimSpace(name)
			if name == "" {
				setStatus("Enter a branch name.")
				return
			}
			if out, err := gitRun(state.root, "checkout", name); err != nil {
				setStatus("Git: " + firstLine(out, err))
				return
			}
			refreshGit()
			setStatus("Switched to branch " + name)
		}
		createGitBranch := func(name string) {
			name = strings.TrimSpace(name)
			if name == "" {
				setStatus("Enter a branch name.")
				return
			}
			if out, err := gitRun(state.root, "checkout", "-b", name); err != nil {
				setStatus("Git: " + firstLine(out, err))
				return
			}
			refreshGit()
			setStatus("Created branch " + name)
		}
		openGitSwitchBranch := func() {
			state.pendingKind = "gitbranch"
			state.pendingPath = ""
			actionInput.Text.Set("")
			store.SetData("actionTitle", "Switch Branch")
			store.SetData("actionMessage", "Enter the branch name to check out.")
			store.SetData("actionConfirmLabel", "Switch")
			store.SetData("showActionInput", true)
			actionDialog.SetVisible(true)
		}
		openGitNewBranch := func() {
			state.pendingKind = "gitnewbranch"
			state.pendingPath = ""
			actionInput.Text.Set("")
			store.SetData("actionTitle", "New Branch")
			store.SetData("actionMessage", "Enter a name for the new branch.")
			store.SetData("actionConfirmLabel", "Create")
			store.SetData("showActionInput", true)
			actionDialog.SetVisible(true)
		}
		var refreshOutline func()
		var watchRoot func(string)
		var refreshPalette func()
		var toggleAutosave func()
		var applyShortcutChange func(string, string) bool
		var shortcutEntries func() []shortcutEntry
		var moveActiveLine func(int)
		var duplicateActiveLine func()
		var toggleActiveComment func()
		var deleteActiveLine func()
		var insertLineBelow func()
		var insertLineAbove func()
		var selectActiveLine func()
		var applyLSPRename func(string, string) bool
		var hideHoverTip func()
		var completionTimer *time.Timer
		var hoverTimer *time.Timer
		var reloadExtensions func()
		var runExtensionCommand func(loadedExtension, extensionCommand)
		var runExtensionHook func(string, string)
		historyApplying := false
		secondApplying := false
		persistSession := func() {
			paths := make([]string, 0, len(state.tabs))
			for _, t := range state.tabs {
				paths = append(paths, t.Path)
			}
			active := ""
			if t := state.activeTab(); t != nil {
				active = t.Path
			}
			saveSessionFile(state.sessionPath, sessionData{
				Root: state.root, Tabs: paths, Active: active,
				RecentFolders: state.recentFolders, RecentFiles: state.recentFiles,
			})
		}
		refreshTabs := func() {
			store.SetData("tabs", state.tabEntries())
			store.SetData("hasTabs", len(state.tabs) > 0)
		}
		refreshTermTabs := func() {
			store.SetData("termTabs", state.terminalEntries())
			store.SetData("activeTerm", state.activeTerm)
		}
		resetEditorView := func() {
			editor.TextScroll = 0
			editor.ScrollFree = false
			editor.MoveCaret(0, false)
		}
		showWelcome := func() {
			editor.Text.Set(welcomeText)
			editor.Language.Set("goi")
			editor.Editable.Set(false)
			resetEditorView()
			store.SetData("selected", "")
			store.SetData("language", "goi")
			store.SetData("encoding", "UTF-8")
			store.SetData("lineEnding", "LF")
			store.SetData("languageLabel", languageLabel("goi"))
			state.completionsOpen = false
			state.completionEntries = nil
			store.SetData("showCompletions", false)
			if hideHoverTip != nil {
				hideHoverTip()
			}
			updateCursor()
			if refreshOutline != nil {
				refreshOutline()
			}
		}
		loadTab := func(idx int) {
			if idx < 0 || idx >= len(state.tabs) {
				return
			}
			state.active = idx
			t := state.tabs[idx]
			editor.Text.Set(t.Content)
			editor.Language.Set(t.Language)
			editor.Editable.Set(t.Editable)
			resetEditorView()
			lspSyncOpen(&state.tabs[idx])
			store.SetData("selected", t.Path)
			store.SetData("language", t.Language)
			store.SetData("languageLabel", languageLabel(t.Language))
			store.SetData("encoding", effectiveEncoding(&t))
			store.SetData("lineEnding", effectiveLineEnding(&t))
			state.completionsOpen = false
			state.completionEntries = nil
			store.SetData("showCompletions", false)
			if hideHoverTip != nil {
				hideHoverTip()
			}
			updateCursor()
			refreshTabs()
			if refreshOutline != nil {
				refreshOutline()
			}
			persistSession()
		}
		loadSecond := func() {
			if !state.splitEditor || state.splitTab < 0 || state.splitTab >= len(state.tabs) {
				store.SetData("splitFile", "")
				return
			}
			t := state.tabs[state.splitTab]
			secondApplying = true
			editor2.Text.Set(t.Content)
			editor2.Language.Set(t.Language)
			editor2.Editable.Set(t.Editable)
			editor2.TextScroll = 0
			editor2.ScrollFree = false
			editor2.MoveCaret(0, false)
			secondApplying = false
			store.SetData("splitFile", filepath.Base(t.Path))
		}
		syncSecond := func() {
			if state.splitTab >= 0 && state.splitTab < len(state.tabs) {
				t := &state.tabs[state.splitTab]
				if t.Editable {
					t.Content = editor2.Text.Get()
				}
			}
		}
		toggleSplit := func() {
			if state.splitEditor {
				syncSecond()
				state.splitEditor = false
				state.splitTab = -1
				store.SetData("splitEditor", false)
				store.SetData("splitFile", "")
				setStatus("Split editor closed")
				return
			}
			state.splitEditor = true
			state.splitTab = -1
			for i := range state.tabs {
				if i != state.active {
					state.splitTab = i
					break
				}
			}
			store.SetData("splitEditor", true)
			loadSecond()
			if state.splitTab < 0 {
				setStatus("Split editor open — use Open to Side or a file's context menu")
			} else {
				setStatus("Split editor open: " + filepath.Base(state.tabs[state.splitTab].Path))
			}
		}
		openToSide := func(path string) {
			if path == "" || isDirPath(path) {
				setStatus("Select a file to open to the side.")
				return
			}
			idx := state.findTab(path)
			if idx < 0 {
				tab, err := buildEditorTab(path)
				if err != nil {
					setStatus("Could not open " + filepath.Base(path))
					return
				}
				state.tabs = append(state.tabs, tab)
				idx = len(state.tabs) - 1
			}
			if state.splitEditor && state.splitTab >= 0 && state.splitTab != idx {
				syncSecond()
			}
			if idx == state.active {
				setStatus("File is already open in the main pane.")
				return
			}
			state.splitEditor = true
			state.splitTab = idx
			store.SetData("splitEditor", true)
			loadSecond()
			refreshTabs()
			setStatus("Opened to side: " + filepath.Base(path))
		}
		syncActive := func() {
			if t := state.activeTab(); t != nil && t.Editable {
				t.Content = editor.Text.Get()
			}
		}
		updateDirty := func(tab *editorTab) {
			savedEnc := tab.SavedEncoding
			if savedEnc == "" {
				savedEnc = "UTF-8"
			}
			savedEol := tab.SavedLineEnding
			if savedEol == "" {
				savedEol = "LF"
			}
			dirty := tab.Editable && (tab.Content != tab.SavedContent || effectiveEncoding(tab) != savedEnc || effectiveLineEnding(tab) != savedEol)
			if dirty != tab.Dirty {
				tab.Dirty = dirty
				refreshTabs()
			}
		}
		closeTabNow := func(path string) {
			idx := state.findTab(path)
			if idx < 0 {
				return
			}
			defer persistSession()
			syncActive()
			wasActive := idx == state.active
			removeBackup(state.backupDir, path)
			state.tabs = append(state.tabs[:idx], state.tabs[idx+1:]...)
			if state.splitTab == idx {
				state.splitEditor = false
				state.splitTab = -1
				store.SetData("splitEditor", false)
			} else if state.splitTab > idx {
				state.splitTab--
			}
			if wasActive {
				if len(state.tabs) == 0 {
					state.active = -1
					showWelcome()
					refreshTabs()
					setStatus("Closed " + filepath.Base(path))
					return
				}
				if idx >= len(state.tabs) {
					idx = len(state.tabs) - 1
				}
				loadTab(idx)
				setStatus("Closed " + filepath.Base(path))
				return
			}
			if idx < state.active {
				state.active--
			}
			refreshTabs()
		}
		openFolder := func(path string) {
			path = strings.TrimSpace(path)
			info, err := os.Stat(path)
			if err != nil || !info.IsDir() {
				setStatus("Not a folder: " + path)
				return
			}
			abs, err := filepath.Abs(path)
			if err != nil {
				abs = path
			}
			state.root = abs
			lspReset()
			state.recentFolders = pushRecent(state.recentFolders, abs, 10)
			if refreshPalette != nil {
				refreshPalette()
			}
			if watchRoot != nil {
				watchRoot(abs)
			}
			state.expanded = map[string]bool{}
			state.tabs = nil
			state.active = -1
			state.splitEditor = false
			state.splitTab = -1
			store.SetData("splitEditor", false)
			store.SetData("splitFile", "")
			folderDialog.SetVisible(false)
			store.SetData("project", filepath.Base(abs))
			store.SetData("rootPath", abs)
			store.SetData("status", "Opened "+abs)
			showWelcome()
			refreshTabs()
			refresh()
			persistSession()
			cdTerminal(state, abs)
		}
		showFolderDialog := func(msg string) {
			folderPath.Text.Set(state.root)
			if msg != "" {
				setStatus(msg)
			}
			folderDialog.SetVisible(true)
		}
		chooseFolder := func() {
			if !ui.DialogsAvailable() {
				showFolderDialog("Type the project folder path.")
				return
			}
			go func() {
				path, err := ui.OpenFolder(ui.DialogTitle("Open Folder"))
				if err == nil {
					app.Post(func() { openFolder(path) })
					return
				}
				if errors.Is(err, ui.ErrDialogCanceled) {
					return
				}
				app.Post(func() { showFolderDialog("Native folder picker unavailable; type the path.") })
			}()
		}
		openFile := func(path string) {
			syncActive()
			if idx := state.findTab(path); idx >= 0 {
				if idx != state.active {
					loadTab(idx)
				}
				setStatus(path)
				return
			}
			tab, err := buildEditorTab(path)
			if err != nil {
				setStatus("Could not open " + filepath.Base(path))
				return
			}
			status := path
			if !tab.Editable {
				if strings.HasPrefix(tab.Content, "Binary file") {
					status = "Binary file: " + path
				} else {
					status = "Large file: " + path
				}
			}
			idx := state.placeTab(tab)
			loadTab(idx)
			state.recentFiles = pushRecent(state.recentFiles, path, 15)
			if refreshPalette != nil {
				refreshPalette()
			}
			persistSession()
			setStatus(status)
		}
		saveFile := func() {
			tab := state.activeTab()
			if tab == nil {
				setStatus("No file is open.")
				return
			}
			if !tab.Editable {
				setStatus("Nothing to save: " + filepath.Base(tab.Path))
				return
			}
			content := editor.Text.Get()
			tab.Content = content
			if err := os.WriteFile(tab.Path, encodeTextFile(content, effectiveEncoding(tab), effectiveLineEnding(tab)), 0o644); err != nil {
				setStatus("Could not save: " + err.Error())
				return
			}
			tab.SavedContent = content
			tab.SavedEncoding = effectiveEncoding(tab)
			tab.SavedLineEnding = effectiveLineEnding(tab)
			tab.Dirty = false
			removeBackup(state.backupDir, tab.Path)
			refreshTabs()
			if refreshGit != nil {
				refreshGit()
			}
			if runExtensionHook != nil {
				runExtensionHook("onSave", tab.Path)
			}
			setStatus("Saved " + filepath.Base(tab.Path))
		}
		saveAll := func() {
			saved := 0
			for i := range state.tabs {
				tab := &state.tabs[i]
				if !tab.Editable || !tab.Dirty {
					continue
				}
				if state.active == i {
					tab.Content = editor.Text.Get()
				}
				if err := os.WriteFile(tab.Path, encodeTextFile(tab.Content, effectiveEncoding(tab), effectiveLineEnding(tab)), 0o644); err != nil {
					setStatus("Could not save " + filepath.Base(tab.Path) + ": " + err.Error())
					refreshTabs()
					return
				}
				tab.SavedContent = tab.Content
				tab.SavedEncoding = effectiveEncoding(tab)
				tab.SavedLineEnding = effectiveLineEnding(tab)
				tab.Dirty = false
				removeBackup(state.backupDir, tab.Path)
				saved++
			}
			refreshTabs()
			if saved == 0 {
				setStatus("Nothing to save.")
			} else {
				setStatus(fmt.Sprintf("Saved %d files", saved))
			}
		}
		switchTab := func(path string) {
			if state.active >= 0 && state.active < len(state.tabs) && state.tabs[state.active].Path == path {
				return
			}
			syncActive()
			if idx := state.findTab(path); idx >= 0 {
				loadTab(idx)
				setStatus(path)
			}
		}
		replaceTabsAfterDelete := func(path string) {
			oldActive := state.active
			activeDeleted := false
			kept := state.tabs[:0]
			newActive := -1
			for i, t := range state.tabs {
				if pathWithin(path, t.Path) {
					if i == oldActive {
						activeDeleted = true
					}
					continue
				}
				if i == oldActive {
					newActive = len(kept)
				}
				kept = append(kept, t)
			}
			state.tabs = kept
			if activeDeleted {
				if len(state.tabs) == 0 {
					state.active = -1
					showWelcome()
					refreshTabs()
					return
				}
				idx := oldActive
				if idx >= len(state.tabs) {
					idx = len(state.tabs) - 1
				}
				loadTab(idx)
				return
			}
			if newActive >= 0 {
				state.active = newActive
			}
			refreshTabs()
			if t := state.activeTab(); t != nil {
				store.SetData("selected", t.Path)
			}
		}
		refreshOutline = func() {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				store.SetData("outline", []symbolEntry{})
				store.SetData("breadcrumbs", "")
				return
			}
			syms := extractSymbols(tab.Content, tab.Language, tab.Path)
			store.SetData("outline", syms)
			line, _ := caretLineCol(tab.Content, editor.Caret)
			crumb := filepath.Base(tab.Path)
			for _, sym := range syms {
				if sym.Line <= line {
					crumb = filepath.Base(tab.Path) + " › " + sym.Name
				} else {
					break
				}
			}
			store.SetData("breadcrumbs", crumb)
		}
		toggleOutline := func() {
			state.outlineOpen = !state.outlineOpen
			if state.outlineOpen {
				state.searchOpen = false
				store.SetData("showSearch", false)
				refreshOutline()
			}
			store.SetData("showOutline", state.outlineOpen)
		}
		jumpToLineCol := func(line, col int) {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			if col < 1 {
				col = 1
			}
			off, ok := lineStartOffset(tab.Content, line)
			if !ok {
				setStatus(fmt.Sprintf("No line %d", line))
				return
			}
			end := len(tab.Content)
			if n := strings.IndexByte(tab.Content[off:], '\n'); n >= 0 {
				end = off + n
			}
			pos := off + col - 1
			if pos > end {
				pos = end
			}
			editor.ScrollFree = false
			editor.SelAnchor = -1
			editor.MoveCaret(pos, false)
			revealEditorCaret(editor, tab.Content, editor.Caret)
			refreshOutline()
			setStatus(fmt.Sprintf("%s:%d:%d", filepath.Base(tab.Path), line, col))
		}
		openGotoLine := func() {
			line, _ := caretLineCol(editor.Text.Get(), editor.Caret)
			state.pendingKind = "gotoline"
			state.pendingPath = ""
			actionInput.Text.Set(strconv.Itoa(line))
			store.SetData("actionTitle", "Go to Line")
			store.SetData("actionMessage", "Enter a line number.")
			store.SetData("actionConfirmLabel", "Go")
			store.SetData("showActionInput", true)
			actionDialog.SetVisible(true)
		}
		showSymbols := func() {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				state.symbols = nil
			} else {
				state.symbols = extractSymbols(tab.Content, tab.Language, tab.Path)
			}
			store.SetData("symbols", state.symbols)
			store.SetData("showSymbols", true)
		}
		filterSymbols := func(value string) {
			q := strings.ToLower(strings.TrimSpace(value))
			var out []symbolEntry
			for _, sym := range state.symbols {
				if q == "" || strings.Contains(strings.ToLower(sym.Name), q) {
					out = append(out, sym)
				}
			}
			store.SetData("symbols", out)
		}
		closeSymbols := func() {
			store.SetData("showSymbols", false)
		}
		pickSymbol := func(line, col int) {
			closeSymbols()
			jumpToLineCol(line, col)
		}
		submitSymbol := func(value string) {
			q := strings.ToLower(strings.TrimSpace(value))
			for _, sym := range state.symbols {
				if q == "" || strings.Contains(strings.ToLower(sym.Name), q) {
					pickSymbol(sym.Line, sym.Col)
					return
				}
			}
			setStatus("No matching symbols.")
		}
		closeConflict := func() {
			store.SetData("showConflict", false)
			state.conflictPath = ""
		}
		reloadConflict := func() {
			path := state.conflictPath
			closeConflict()
			idx := state.findTab(path)
			if idx < 0 {
				return
			}
			built, err := buildEditorTab(path)
			if err != nil {
				setStatus("Could not reload: " + err.Error())
				return
			}
			tab := &state.tabs[idx]
			tab.Content = built.Content
			tab.SavedContent = built.Content
			tab.Language = built.Language
			tab.Editable = built.Editable
			tab.Encoding = built.Encoding
			tab.LineEnding = built.LineEnding
			tab.SavedEncoding = built.SavedEncoding
			tab.SavedLineEnding = built.SavedLineEnding
			tab.Dirty = false
			tab.Undo = nil
			tab.Redo = nil
			if state.active == idx {
				historyApplying = true
				editor.Text.Set(tab.Content)
				historyApplying = false
				resetEditorView()
			}
			refreshTabs()
			refreshOutline()
			setStatus("Reloaded from disk: " + filepath.Base(path))
		}
		keepConflict := func() {
			path := state.conflictPath
			closeConflict()
			idx := state.findTab(path)
			if idx < 0 {
				return
			}
			if built, err := buildEditorTab(path); err == nil {
				state.tabs[idx].SavedContent = built.Content
				state.tabs[idx].SavedEncoding = built.Encoding
				state.tabs[idx].SavedLineEnding = built.LineEnding
				updateDirty(&state.tabs[idx])
			}
			refreshTabs()
			refreshOutline()
			setStatus("Kept local changes for " + filepath.Base(path))
		}
		closeAction := func() {
			actionDialog.SetVisible(false)
			state.pendingKind = ""
			state.pendingPath = ""
			state.pendingDir = false
		}
		confirmAction := func(input string) {
			path := state.pendingPath
			switch state.pendingKind {
			case "rename":
				newName := strings.TrimSpace(input)
				if !validEntryName(newName) {
					setStatus("Invalid file name.")
					return
				}
				target := filepath.Join(filepath.Dir(path), newName)
				if target == path {
					closeAction()
					return
				}
				if _, err := os.Lstat(target); err == nil {
					setStatus("Already exists: " + newName)
					return
				}
				if err := os.Rename(path, target); err != nil {
					setStatus("Could not rename: " + err.Error())
					return
				}
				state.renameOpenTabs(path, target)
				refreshTabs()
				if t := state.activeTab(); t != nil {
					store.SetData("selected", t.Path)
					store.SetData("language", t.Language)
				}
				refresh()
				closeAction()
				setStatus("Renamed to " + newName)
			case "delete":
				if path == "" {
					closeAction()
					return
				}
				if err := os.RemoveAll(path); err != nil {
					setStatus("Could not delete: " + err.Error())
					return
				}
				replaceTabsAfterDelete(path)
				refresh()
				closeAction()
				setStatus("Deleted " + filepath.Base(path))
			case "closetab":
				closeAction()
				closeTabNow(path)
			case "gitcommit":
				closeAction()
				gitCommit(input)
			case "gitbranch":
				closeAction()
				switchGitBranch(input)
			case "gitnewbranch":
				closeAction()
				createGitBranch(input)
			case "installext":
				src := strings.TrimSpace(input)
				if src == "" {
					setStatus("Enter an extension path.")
					return
				}
				dest, err := installExtension(src, userExtensionsDir())
				if err != nil {
					setStatus("Install: " + err.Error())
					return
				}
				closeAction()
				if reloadExtensions != nil {
					reloadExtensions()
				}
				setStatus("Installed extension: " + filepath.Base(dest))
			case "lspsymbol":
				if applyLSPRename != nil && applyLSPRename(path, input) {
					closeAction()
				}
			case "setshortcut":
				if applyShortcutChange != nil && applyShortcutChange(path, input) {
					closeAction()
				}
			case "gotoline":
				line, err := strconv.Atoi(strings.TrimSpace(input))
				if err != nil || line < 1 {
					setStatus("Enter a valid line number.")
					return
				}
				closeAction()
				jumpToLineCol(line, 1)
			case "newfile", "newfolder":
				name := strings.TrimSpace(input)
				if !validEntryName(name) {
					setStatus("Invalid file name.")
					return
				}
				target := filepath.Join(path, name)
				if _, err := os.Lstat(target); err == nil {
					setStatus("Already exists: " + name)
					return
				}
				if state.pendingKind == "newfolder" {
					if err := os.Mkdir(target, 0o755); err != nil {
						setStatus("Could not create folder: " + err.Error())
						return
					}
					state.expanded[path] = true
					closeAction()
					refresh()
					setStatus("Created folder " + name)
					return
				}
				if err := os.WriteFile(target, nil, 0o644); err != nil {
					setStatus("Could not create file: " + err.Error())
					return
				}
				state.expanded[path] = true
				closeAction()
				refresh()
				openFile(target)
				setStatus("Created " + name)
			}
		}
		openCreate := func(kind, path string, dir bool) {
			parent := path
			if !dir {
				parent = filepath.Dir(path)
			}
			state.pendingKind, state.pendingPath, state.pendingDir = kind, parent, true
			actionInput.Text.Set("")
			title, msg := "New File", "Enter a name for the new file."
			if kind == "newfolder" {
				title, msg = "New Folder", "Enter a name for the new folder."
			}
			store.SetData("actionTitle", title)
			store.SetData("actionMessage", msg)
			store.SetData("actionConfirmLabel", "Create")
			store.SetData("showActionInput", true)
			actionDialog.SetVisible(true)
		}
		openRename := func(path string, dir bool) {
			state.pendingKind, state.pendingPath, state.pendingDir = "rename", path, dir
			actionInput.Text.Set(filepath.Base(path))
			store.SetData("actionTitle", "Rename")
			store.SetData("actionMessage", "Enter a new name for "+filepath.Base(path))
			store.SetData("actionConfirmLabel", "Rename")
			store.SetData("showActionInput", true)
			actionDialog.SetVisible(true)
		}
		openDelete := func(path string, dir bool) {
			state.pendingKind, state.pendingPath, state.pendingDir = "delete", path, dir
			msg := "Delete \"" + filepath.Base(path) + "\"?"
			if dir {
				msg = "Delete folder \"" + filepath.Base(path) + "\" and its contents?"
			}
			store.SetData("actionTitle", "Delete")
			store.SetData("actionMessage", msg)
			store.SetData("actionConfirmLabel", "Delete")
			store.SetData("showActionInput", false)
			actionDialog.SetVisible(true)
		}
		duplicateEntry := func(path string, dir bool) {
			target := duplicateTarget(path)
			if err := copyPath(path, target); err != nil {
				setStatus("Could not copy: " + err.Error())
				return
			}
			refresh()
			setStatus("Copied to " + filepath.Base(target))
		}
		newTerminal := func() {
			shell := os.Getenv("SHELL")
			if shell == "" {
				shell = "/bin/sh"
			}
			base := filepath.Base(shell)
			state.termSeq++
			id := fmt.Sprintf("term-%d", state.termSeq)
			title := base
			if state.termSeq > 1 {
				title = fmt.Sprintf("%s %d", base, state.termSeq)
			}
			sess := &termSession{ID: id, Title: title}
			state.termTabs = append(state.termTabs, sess)
			state.activeTerm = id
			refreshTermTabs()
		}
		switchTerminal := func(id string) {
			if state.findTerminal(id) == nil || state.activeTerm == id {
				return
			}
			state.activeTerm = id
			refreshTermTabs()
		}
		closeTerminal := func(id string) {
			idx := -1
			for i, t := range state.termTabs {
				if t.ID == id {
					idx = i
					break
				}
			}
			if idx < 0 {
				return
			}
			sess := state.termTabs[idx]
			state.termTabs = append(state.termTabs[:idx], state.termTabs[idx+1:]...)
			if sess.PTY != nil {
				_ = sess.PTY.Close()
				sess.PTY = nil
			}
			if sess.Cmd != nil && sess.Cmd.Process != nil {
				_ = sess.Cmd.Process.Kill()
			}
			if state.activeTerm == id {
				if len(state.termTabs) == 0 {
					state.activeTerm = ""
				} else if idx >= len(state.termTabs) {
					state.activeTerm = state.termTabs[len(state.termTabs)-1].ID
				} else {
					state.activeTerm = state.termTabs[idx].ID
				}
			}
			refreshTermTabs()
		}
		clearActiveTerminal := func() {
			if sess := state.activeTerminal(); sess != nil && sess.Node != nil {
				sess.Node.Clear()
			}
		}
		reloadTree := func() {
			refresh()
			setStatus("File tree reloaded.")
		}
		persistSettings := func() {
			saveSettingsFile(state.settingsPath, state.settings)
		}
		applyCodeSettings := func() {
			for _, ed := range []*ui.Code{editor, editor2} {
				ed.FontSize.Set(state.settings.FontSize)
				ed.TabSize.Set(float64(state.settings.TabSize))
				ed.InsertSpaces.Set(state.settings.InsertSpaces)
				ed.WordWrap.Set(state.settings.WordWrap)
			}
		}
		defineEditorThemes := func() {
			contrast := 0.0
			if state.settings.HighContrast {
				contrast = 1.0
			}
			light := ui.NewThemeFromSeedContrast(0x6750A4FF, false, contrast)
			light.Name = "light"
			w.DefineTheme(light)
			dark := ui.NewThemeFromSeedContrast(0x6750A4FF, true, contrast)
			dark.Name = "dark"
			w.DefineTheme(dark)
		}
		defineEditorThemes()
		applyThemeSetting := func() {
			switch state.settings.Theme {
			case "light":
				w.Root().Theme.Set("light")
			case "dark":
				w.Root().Theme.Set("dark")
			default:
				if w.SystemMode() == ui.ModeDark {
					w.Root().Theme.Set("dark")
				} else if w.SystemMode() == ui.ModeLight {
					w.Root().Theme.Set("light")
				}
			}
		}
		setTheme := func(name string) {
			if name != "light" && name != "dark" {
				name = "system"
			}
			state.settings.Theme = name
			persistSettings()
			applyThemeSetting()
			if name == "system" {
				setStatus("Theme: system")
			} else {
				setStatus("Theme: " + name)
			}
		}
		applyCodeSettings()
		applyThemeSetting()
		syncSettingsControls := func() {
			idx := 0
			switch state.settings.Theme {
			case "light":
				idx = 1
			case "dark":
				idx = 2
			}
			settingsTheme.SelectedIndex.Set(float64(idx))
			settingsFont.Text.Set(fmt.Sprintf("%.0f", state.settings.FontSize))
			settingsTab.Text.Set(strconv.Itoa(state.settings.TabSize))
			settingsSpaces.Checked.Set(state.settings.InsertSpaces)
			settingsHighContrast.Checked.Set(state.settings.HighContrast)
		}
		syncSettingsControls()
		openSettings := func() {
			syncSettingsControls()
			store.SetData("showSettings", true)
		}
		closeSettings := func() {
			store.SetData("showSettings", false)
		}
		settingsTheme.Select.On(func(index int) {
			names := []string{"system", "light", "dark"}
			if index >= 0 && index < len(names) {
				setTheme(names[index])
			}
		})
		settingsSpaces.OnToggle(func(on bool) {
			state.settings.InsertSpaces = on
			for _, ed := range []*ui.Code{editor, editor2} {
				ed.InsertSpaces.Set(on)
			}
			persistSettings()
		})
		settingsFont.OnEdit(func(value string) {
			n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil || n < 8 || n > 36 {
				return
			}
			state.settings.FontSize = n
			for _, ed := range []*ui.Code{editor, editor2} {
				ed.FontSize.Set(n)
			}
			persistSettings()
		})
		settingsTab.OnEdit(func(value string) {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < 1 || n > 16 {
				return
			}
			state.settings.TabSize = n
			for _, ed := range []*ui.Code{editor, editor2} {
				ed.TabSize.Set(float64(n))
			}
			persistSettings()
		})
		toggleHighContrast := func() {
			state.settings.HighContrast = !state.settings.HighContrast
			persistSettings()
			defineEditorThemes()
			settingsHighContrast.Checked.Set(state.settings.HighContrast)
			if state.settings.HighContrast {
				setStatus("High contrast: on")
			} else {
				setStatus("High contrast: off")
			}
		}
		settingsHighContrast.OnToggle(func(on bool) {
			state.settings.HighContrast = on
			persistSettings()
			defineEditorThemes()
			if on {
				setStatus("High contrast: on")
			} else {
				setStatus("High contrast: off")
			}
		})

		reloadExtensions = func() {
			exts := loadExtensions(state.root, state.settings.DisabledExtensions)
			state.extensions = exts
			infos := make([]extensionInfo, 0, len(exts))
			for _, ext := range exts {
				infos = append(infos, extensionInfo{
					Name: ext.Manifest.Name, Version: ext.Manifest.Version,
					Description: ext.Manifest.Description, Author: ext.Manifest.Author,
					Enabled: ext.Enabled, CommandCount: len(ext.Manifest.Commands), Path: ext.Path,
				})
			}
			store.SetData("extensions", infos)
			if refreshPalette != nil {
				refreshPalette()
			}
		}
		toggleExtension := func(name string) {
			disabled := state.settings.DisabledExtensions
			found := -1
			for i, d := range disabled {
				if d == name {
					found = i
					break
				}
			}
			if found >= 0 {
				disabled = append(disabled[:found], disabled[found+1:]...)
			} else {
				disabled = append(disabled, name)
			}
			state.settings.DisabledExtensions = disabled
			persistSettings()
			reloadExtensions()
			if extensionDisabled(disabled, name) {
				setStatus("Extension disabled: " + name)
			} else {
				setStatus("Extension enabled: " + name)
			}
		}
		openExtensions := func() {
			reloadExtensions()
			store.SetData("showExtensions", true)
		}
		closeExtensions := func() {
			store.SetData("showExtensions", false)
		}
		openInstallExtension := func() {
			state.pendingKind = "installext"
			state.pendingPath = ""
			actionInput.Text.Set("")
			store.SetData("actionTitle", "Install Extension")
			store.SetData("actionMessage", "Enter the path to an extension .json manifest or folder.")
			store.SetData("actionConfirmLabel", "Install")
			store.SetData("showActionInput", true)
			actionDialog.SetVisible(true)
		}
		applyHistory := func(tab *editorTab, content string, caret int) {
			historyApplying = true
			tab.Content = content
			lspSyncOpen(tab)
			editor.Text.Set(content)
			editor.ScrollFree = false
			editor.MoveCaret(caret, false)
			revealEditorCaret(editor, content, editor.Caret)
			updateDirty(tab)
			refreshTabs()
			historyApplying = false
			if refreshOutline != nil {
				refreshOutline()
			}
		}
		editTab := func(tab *editorTab, content string, caret int) {
			old := tab.Content
			if old == content {
				return
			}
			tab.recordEdit(old, content)
			historyApplying = true
			tab.Content = content
			lspSyncOpen(tab)
			editor.Text.Set(content)
			editor.ScrollFree = false
			editor.MoveCaret(caret, false)
			revealEditorCaret(editor, content, editor.Caret)
			updateDirty(tab)
			refreshTabs()
			historyApplying = false
			if refreshOutline != nil {
				refreshOutline()
			}
		}
		undo := func() {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			snap, ok := tab.popUndo(tab.Content, editor.Caret)
			if !ok {
				setStatus("Nothing to undo.")
				return
			}
			applyHistory(tab, snap.Content, snap.Caret)
			setStatus("Undo")
		}
		redo := func() {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			snap, ok := tab.popRedo(tab.Content, editor.Caret)
			if !ok {
				setStatus("Nothing to redo.")
				return
			}
			applyHistory(tab, snap.Content, snap.Caret)
			setStatus("Redo")
		}
		findOptions := func() (string, string, bool, bool, bool) {
			return findInput.Text.Get(), replaceInput.Text.Get(),
				findCase.Checked.Get(), findWord.Checked.Get(), findRegex.Checked.Get()
		}
		selectTextRange := func(start, end int) {
			editor.ScrollFree = false
			editor.SelAnchor = start
			editor.Caret = end
			editor.ResetCaretBlink()
			revealEditorCaret(editor, editor.Text.Get(), end)
		}
		findNext := func() {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			query, _, cs, ww, rx := findOptions()
			ranges, _, err := findRanges(tab.Content, query, cs, ww, rx)
			if err != nil {
				setStatus("Find: " + err.Error())
				return
			}
			if len(ranges) == 0 {
				setStatus("No matches.")
				return
			}
			from := editor.Caret
			if a, b, ok := editor.Selection(); ok && b > a {
				from = b
			}
			pick := 0
			idx := len(ranges) - 1
			for i, r := range ranges {
				if r.Start >= from {
					pick = i
					idx = i
					break
				}
			}
			selectTextRange(ranges[pick].Start, ranges[pick].End)
			setStatus(fmt.Sprintf("Match %d/%d", idx+1, len(ranges)))
		}
		replaceOne := func() {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			query, repl, cs, ww, rx := findOptions()
			ranges, _, err := findRanges(tab.Content, query, cs, ww, rx)
			if err != nil {
				setStatus("Find: " + err.Error())
				return
			}
			if len(ranges) == 0 {
				setStatus("No matches.")
				return
			}
			target := textRange{}
			found := false
			if a, b, ok := editor.Selection(); ok {
				for _, r := range ranges {
					if r.Start == a && r.End == b {
						target, found = r, true
						break
					}
				}
			}
			if !found {
				from := editor.Caret
				target = ranges[0]
				for _, r := range ranges {
					if r.Start >= from {
						target = r
						break
					}
				}
			}
			content := tab.Content[:target.Start] + repl + tab.Content[target.End:]
			editTab(tab, content, target.Start+len(repl))
			setStatus("Replaced 1")
		}
		replaceAll := func() {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			query, repl, cs, ww, rx := findOptions()
			content, n, err := replaceAllText(tab.Content, query, repl, cs, ww, rx)
			if err != nil {
				setStatus("Replace: " + err.Error())
				return
			}
			if n == 0 {
				setStatus("No matches.")
				return
			}
			caret := editor.Caret
			if caret > len(content) {
				caret = len(content)
			}
			editTab(tab, content, caret)
			setStatus(fmt.Sprintf("Replaced %d", n))
		}
		openFind := func() {
			store.SetData("showFind", true)
		}
		setTabSize := func(n int) {
			state.settings.TabSize = n
			for _, ed := range []*ui.Code{editor, editor2} {
				ed.TabSize.Set(float64(n))
			}
			persistSettings()
			setStatus(fmt.Sprintf("Tab size: %d", n))
		}
		setEncoding := func(enc string) {
			syncActive()
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				setStatus("No editable file is open.")
				return
			}
			tab.Encoding = enc
			updateDirty(tab)
			store.SetData("encoding", enc)
			setStatus("Encoding: " + enc)
		}
		setLineEnding := func(eol string) {
			syncActive()
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				setStatus("No editable file is open.")
				return
			}
			tab.LineEnding = eol
			updateDirty(tab)
			store.SetData("lineEnding", eol)
			setStatus("Line endings: " + eol)
		}
		convertActiveIndent := func(toSpaces bool) {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			tabs := int(editor.TabSize.Get())
			if tabs < 1 {
				tabs = 4
			}
			out := convertIndentation(tab.Content, toSpaces, tabs)
			if out == tab.Content {
				setStatus("Indentation already converted.")
				return
			}
			editTab(tab, out, editor.Caret)
			if toSpaces {
				setStatus("Converted indentation to spaces")
			} else {
				setStatus("Converted indentation to tabs")
			}
		}
		toggleWordWrap := func() {
			v := !editor.WordWrap.Get()
			state.settings.WordWrap = v
			for _, ed := range []*ui.Code{editor, editor2} {
				ed.WordWrap.Set(v)
				ed.ScrollFree = false
			}
			persistSettings()
			if v {
				setStatus("Word wrap: on")
			} else {
				setStatus("Word wrap: off")
			}
		}
		zoomEditor := func(delta float64) {
			size := editor.FontSize.Get()
			if size <= 0 {
				size = 13
			}
			size += delta
			if size < 8 {
				size = 8
			}
			if size > 36 {
				size = 36
			}
			state.settings.FontSize = size
			for _, ed := range []*ui.Code{editor, editor2} {
				ed.FontSize.Set(size)
				ed.ScrollFree = false
			}
			persistSettings()
			setStatus(fmt.Sprintf("Font size: %.0f", size))
		}
		resetZoom := func() {
			state.settings.FontSize = 13
			for _, ed := range []*ui.Code{editor, editor2} {
				ed.FontSize.Set(13)
				ed.ScrollFree = false
			}
			persistSettings()
			setStatus("Font size: 13")
		}
		toggleInsertSpaces := func() {
			v := !editor.InsertSpaces.Get()
			state.settings.InsertSpaces = v
			for _, ed := range []*ui.Code{editor, editor2} {
				ed.InsertSpaces.Set(v)
			}
			persistSettings()
			if v {
				setStatus("Tab inserts spaces")
			} else {
				setStatus("Tab inserts tab characters")
			}
		}
		closeFind := func() {
			store.SetData("showFind", false)
		}
		toggleSearch := func() {
			state.searchOpen = !state.searchOpen
			store.SetData("showSearch", state.searchOpen)
		}
		refreshSearch := func(results []searchHitEntry) {
			store.SetData("searchResults", results)
		}
		workspaceSearch := func() {
			if state.root == "" {
				setStatus("Open a folder first.")
				return
			}
			query := wsSearchInput.Text.Get()
			hits, err := searchWorkspaceFiles(state.root, query, wsCase.Checked.Get(), wsWord.Checked.Get(), wsRegex.Checked.Get())
			if err != nil {
				setStatus("Search: " + err.Error())
				return
			}
			refreshSearch(hits)
			if len(hits) >= maxSearchResults {
				setStatus(fmt.Sprintf("Showing first %d matches", maxSearchResults))
			} else {
				setStatus(fmt.Sprintf("%d matches", len(hits)))
			}
		}
		workspaceReplaceAll := func() {
			if state.root == "" {
				setStatus("Open a folder first.")
				return
			}
			query := wsSearchInput.Text.Get()
			repl := wsReplaceInput.Text.Get()
			total, files, err := replaceWorkspaceFiles(state.root, query, repl, wsCase.Checked.Get(), wsWord.Checked.Get(), wsRegex.Checked.Get())
			if err != nil {
				setStatus("Replace: " + err.Error())
				return
			}
			// Keep clean open tabs in sync with the files rewritten on disk.
			for i := range state.tabs {
				tab := &state.tabs[i]
				if !tab.Editable || tab.Dirty {
					continue
				}
				data, err := os.ReadFile(tab.Path)
				if err != nil {
					continue
				}
				text, enc, eol, binary := decodeTextFile(data)
				if binary {
					continue
				}
				if text != tab.Content {
					tab.Content = text
					tab.SavedContent = text
					tab.Encoding = enc
					tab.LineEnding = eol
					tab.SavedEncoding = enc
					tab.SavedLineEnding = eol
					if state.active == i {
						historyApplying = true
						editor.Text.Set(tab.Content)
						historyApplying = false
					}
				}
			}
			refreshTabs()
			if total == 0 {
				workspaceSearch()
				setStatus("No matches to replace.")
				return
			}
			workspaceSearch()
			setStatus(fmt.Sprintf("Replaced %d in %d files", total, files))
		}
		showQuickOpen := func() {
			state.quick.scan(state.root)
			store.SetData("quickFiles", state.quick.filter(""))
			store.SetData("showQuickOpen", true)
		}
		filterQuickOpen := func(value string) {
			store.SetData("quickFiles", state.quick.filter(value))
		}
		closeQuickOpen := func() {
			store.SetData("showQuickOpen", false)
		}
		pickQuickOpen := func(path string) {
			closeQuickOpen()
			openFile(path)
		}
		submitQuickOpen := func(value string) {
			matches := state.quick.filter(value)
			if len(matches) == 0 {
				setStatus("No matching files.")
				return
			}
			pickQuickOpen(matches[0].Path)
		}
		openSearchHit := func(path string, start, end int) {
			if state.findTab(path) < 0 {
				openFile(path)
			} else if idx := state.findTab(path); idx != state.active {
				switchTab(path)
			}
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			if start < 0 {
				start = 0
			}
			if end > len(tab.Content) {
				end = len(tab.Content)
			}
			if start > len(tab.Content) {
				start = len(tab.Content)
			}
			if end < start {
				end = start
			}
			editor.ScrollFree = false
			editor.SelAnchor = start
			editor.Caret = end
			editor.ResetCaretBlink()
			revealEditorCaret(editor, tab.Content, end)
			line, _ := caretLineCol(tab.Content, start)
			setStatus(fmt.Sprintf("%s:%d", filepath.Base(path), line))
		}
		showPanel := func(panel string) {
			if panel == "" {
				panel = "terminal"
			}
			store.SetData("panel", panel)
		}
		runExtensionCommand = func(ext loadedExtension, cmd extensionCommand) {
			if state.root == "" {
				setStatus("Open a folder first.")
				return
			}
			script := strings.TrimSpace(cmd.Shell)
			if script == "" {
				return
			}
			store.SetData("panel", "output")
			store.SetData("output", "> "+cmd.Title+"\n\n")
			setStatus(cmd.Title + " running…")
			root := state.root
			env := extensionEnvironment(root, ext.Manifest.Name, "")
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				c := exec.CommandContext(ctx, "sh", "-c", script)
				c.Dir = root
				c.Env = env
				out, err := c.CombinedOutput()
				text := string(out)
				if err != nil {
					if ctx.Err() != nil {
						text += "\n[timed out]"
					} else {
						text += "\n[exit] " + err.Error()
					}
				}
				app.Post(func() {
					store.SetData("output", "> "+cmd.Title+"\n\n"+text)
					if err != nil {
						setStatus(cmd.Title + " failed")
					} else {
						setStatus(cmd.Title + " finished")
					}
				})
			}()
		}
		runExtensionHook = func(event, file string) {
			root := state.root
			if root == "" {
				return
			}
			for _, ext := range state.extensions {
				if !ext.Enabled {
					continue
				}
				script := strings.TrimSpace(ext.Manifest.Hooks[event])
				if script == "" {
					continue
				}
				name := ext.Manifest.Name
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					c := exec.CommandContext(ctx, "sh", "-c", script)
					c.Dir = root
					c.Env = extensionEnvironment(root, name, file)
					out, err := c.CombinedOutput()
					if err != nil {
						msg := firstLine(string(out), err)
						app.Post(func() {
							setStatus("Extension " + name + ": " + msg)
						})
					}
				}()
			}
		}
		runTask := func(kind string) {
			if state.root == "" {
				setStatus("Open a folder first.")
				return
			}
			if state.taskCancel != nil {
				setStatus("A task is already running.")
				return
			}
			label, name, args, ok := detectTask(state.root, kind)
			if !ok {
				setStatus("No " + kind + " task found for this project.")
				return
			}
			ctx, cancel := context.WithCancel(context.Background())
			state.taskCancel = cancel
			store.SetData("panel", "output")
			store.SetData("output", "> "+label+"\n\n")
			setStatus(label + " running…")
			root := state.root
			go func() {
				cmd := exec.CommandContext(ctx, name, args...)
				cmd.Dir = root
				out, err := cmd.CombinedOutput()
				text := string(out)
				if err != nil {
					if ctx.Err() != nil {
						text += "\n[cancelled]"
					} else {
						text += "\n[exit] " + err.Error()
					}
				}
				problems := parseProblems(text, root)
				app.Post(func() {
					state.taskCancel = nil
					store.SetData("output", "> "+label+"\n\n"+text)
					state.taskProblems = problems
					refreshProblems()
					if len(problems) > 0 {
						store.SetData("panel", "problems")
					}
					if err != nil {
						setStatus(label + " failed")
					} else {
						setStatus(label + " succeeded")
					}
				})
			}()
		}
		stopTask := func() {
			if state.taskCancel == nil {
				setStatus("No task is running.")
				return
			}
			state.taskCancel()
			state.taskCancel = nil
			setStatus("Task cancelled")
		}
		openProblem := func(file string, line, col int) {
			if file == "" {
				return
			}
			if !filepath.IsAbs(file) && state.root != "" {
				file = filepath.Join(state.root, file)
			}
			openFile(file)
			jumpToLineCol(line, col)
		}

		lspReadyTab := func() (*lspClient, *editorTab) {
			syncActive()
			tab := state.activeTab()
			if tab == nil || !tab.Editable || !strings.EqualFold(tab.Language, "go") {
				setStatus("No language server for this file.")
				return nil, nil
			}
			client := ensureLSP()
			if client == nil {
				return nil, nil
			}
			lspSyncOpen(tab)
			return client, tab
		}
		applyCompletionSelection := func() {
			entries := state.completionEntries
			if len(entries) == 0 {
				return
			}
			if state.completionIndex < 0 {
				state.completionIndex = len(entries) - 1
			} else if state.completionIndex >= len(entries) {
				state.completionIndex = 0
			}
			for i := range entries {
				entries[i].Selected = i == state.completionIndex
			}
			state.completionEntries = entries
			store.SetData("completions", entries)
		}
		closeCompletions := func() {
			state.completionSeq++
			state.completionsOpen = false
			state.completionEntries = nil
			state.completionIndex = 0
			store.SetData("completionCount", 0)
			store.SetData("showCompletions", false)
		}
		positionCompletionPopup := func() {
			x, y, lh, ok := w.CodeCaretPoint(editor)
			if !ok {
				return
			}
			ww, wh := w.Size()
			const popupW = 480.0
			popupH := state.completionPopupH
			if popupH <= 0 {
				popupH = 150
			}
			px, py := x, y+lh+4
			if px+popupW > float64(ww)-8 {
				px = float64(ww) - popupW - 8
			}
			if px < 8 {
				px = 8
			}
			if py+popupH > float64(wh)-8 {
				py = y - popupH - 4
			}
			if py < 8 {
				py = 8
			}
			completionPos.Left.Set(px)
			completionPos.Top.Set(py)
		}
		lspCompletionsAt := func(tab *editorTab, offset int, silent bool) {
			seq := state.completionSeq
			client := lspEnsureDoc(tab)
			if client == nil {
				if !silent {
					setStatus("No language server for this file.")
				}
				return
			}
			if offset < 0 {
				offset = 0
			}
			if offset > len(tab.Content) {
				offset = len(tab.Content)
			}
			pos := byteOffsetToLSPPosition(tab.Content, offset)
			raw, err := client.request("textDocument/completion", map[string]any{
				"textDocument": map[string]any{"uri": pathToURI(tab.Path)},
				"position":     pos,
			})
			if seq != state.completionSeq {
				return
			}
			if err != nil {
				if !silent {
					setStatus("Completion: " + err.Error())
				}
				return
			}
			items := parseCompletionResult(raw)
			prefix := strings.ToLower(completionPrefixAt(tab.Content, offset))
			entries := make([]completionEntry, 0, len(items))
			for _, it := range items {
				if prefix != "" && !strings.HasPrefix(strings.ToLower(it.Label), prefix) {
					continue
				}
				insert := it.Label
				if it.InsertText != "" {
					insert = it.InsertText
				} else if it.TextEdit != nil && it.TextEdit.NewText != "" {
					insert = it.TextEdit.NewText
				}
				entries = append(entries, completionEntry{Label: it.Label, Detail: it.Detail, Insert: insert, Icon: completionIcon(it.Kind)})
				if len(entries) >= 200 {
					break
				}
			}
			if len(entries) == 0 {
				if state.completionsOpen {
					closeCompletions()
				}
				if !silent {
					setStatus("No completions.")
				}
				return
			}
			state.completionEntries = entries
			store.SetData("completionCount", len(entries))
			state.completionPopupH = completionPopupHeight(len(entries))
			store.SetData("completionHeight", state.completionPopupH)
			state.completionIndex = 0
			state.completionsOpen = true
			applyCompletionSelection()
			positionCompletionPopup()
			store.SetData("showCompletions", true)
			if !silent {
				setStatus(fmt.Sprintf("%d completions", len(entries)))
			}
		}
		lspCompletions := func() {
			syncActive()
			tab := state.activeTab()
			if tab == nil || !tab.Editable || !strings.EqualFold(tab.Language, "go") {
				setStatus("No language server for this file.")
				return
			}
			lspSyncOpen(tab)
			lspCompletionsAt(tab, editor.Caret, false)
		}
		pickCompletion := func(insert string) {
			closeCompletions()
			syncActive()
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			a, b := editor.Caret, editor.Caret
			selected := false
			if s, e, ok := editor.Selection(); ok {
				a, b = s, e
				if a > b {
					a, b = b, a
				}
				selected = true
			}
			if a < 0 {
				a = 0
			}
			if b > len(tab.Content) {
				b = len(tab.Content)
			}
			if a > b {
				a = b
			}
			if !selected {
				prefix := completionPrefixAt(tab.Content, a)
				a -= len(prefix)
				if a < 0 {
					a = 0
				}
			}
			content := tab.Content[:a] + insert + tab.Content[b:]
			editTab(tab, content, a+len(insert))
		}
		lspHover := func() {
			client, tab := lspReadyTab()
			if client == nil {
				return
			}
			pos := byteOffsetToLSPPosition(tab.Content, editor.Caret)
			raw, err := client.request("textDocument/hover", map[string]any{
				"textDocument": map[string]any{"uri": pathToURI(tab.Path)},
				"position":     pos,
			})
			if err != nil {
				setStatus("Hover: " + err.Error())
				return
			}
			text := cleanHoverMarkdown(parseHoverText(raw))
			if text == "" {
				setStatus("No hover information.")
				return
			}
			store.SetData("hoverTitle", filepath.Base(tab.Path)+" : hover")
			store.SetData("hoverText", text)
			store.SetData("showHover", true)
		}
		hideHoverTip = func() {
			state.hoverSeq++
			if hoverTimer != nil {
				hoverTimer.Stop()
				hoverTimer = nil
			}
			store.SetData("showHoverTip", false)
		}
		lspDefinition := func() {
			client, tab := lspReadyTab()
			if client == nil {
				return
			}
			pos := byteOffsetToLSPPosition(tab.Content, editor.Caret)
			raw, err := client.request("textDocument/definition", map[string]any{
				"textDocument": map[string]any{"uri": pathToURI(tab.Path)},
				"position":     pos,
			})
			if err != nil {
				setStatus("Definition: " + err.Error())
				return
			}
			locs := parseDefinitionResult(raw)
			if len(locs) == 0 {
				setStatus("No definition found.")
				return
			}
			path := uriToPath(locs[0].URI)
			if _, err := os.Stat(path); err != nil {
				setStatus("Definition file not found.")
				return
			}
			openFile(path)
			target := state.activeTab()
			if target == nil {
				return
			}
			off := lspPositionToByteOffset(target.Content, locs[0].Range.Start)
			line, col := caretLineCol(target.Content, off)
			jumpToLineCol(line, col)
			setStatus("Definition: " + filepath.Base(path))
		}
		lspFormat := func() {
			syncActive()
			tab := state.activeTab()
			if tab == nil || !tab.Editable || !strings.EqualFold(tab.Language, "go") {
				setStatus("No language server for this file.")
				return
			}
			if client := ensureLSP(); client != nil {
				lspSyncOpen(tab)
				raw, err := client.request("textDocument/formatting", map[string]any{
					"textDocument": map[string]any{"uri": pathToURI(tab.Path)},
					"options": map[string]any{
						"tabSize":      state.settings.TabSize,
						"insertSpaces": state.settings.InsertSpaces,
					},
				})
				if err != nil {
					setStatus("Format: " + err.Error())
					return
				}
				var edits []lspTextEdit
				if err := json.Unmarshal(raw, &edits); err != nil {
					setStatus("Format: " + err.Error())
					return
				}
				out, changed := lspEditsToText(tab.Content, edits)
				if !changed {
					setStatus("Already formatted.")
					return
				}
				caret := editor.Caret
				if caret > len(out) {
					caret = len(out)
				}
				editTab(tab, out, caret)
				setStatus("Formatted document")
				return
			}
			out, changed := formatGoFallback(tab.Content)
			if !changed {
				setStatus("Already formatted.")
				return
			}
			editTab(tab, out, editor.Caret)
			setStatus("Formatted document (built-in)")
		}
		lspOpenRename := func() {
			syncActive()
			tab := state.activeTab()
			if tab == nil || !tab.Editable || !strings.EqualFold(tab.Language, "go") {
				setStatus("No language server for this file.")
				return
			}
			if ensureLSP() == nil {
				return
			}
			state.pendingKind = "lspsymbol"
			state.pendingPath = tab.Path
			state.pendingOffset = editor.Caret
			actionInput.Text.Set(wordAtOffset(tab.Content, editor.Caret))
			store.SetData("actionTitle", "Rename Symbol")
			store.SetData("actionMessage", "Enter the new name for this symbol.")
			store.SetData("actionConfirmLabel", "Rename")
			store.SetData("showActionInput", true)
			actionDialog.SetVisible(true)
		}
		applyLSPRename = func(tabPath, newName string) bool {
			newName = strings.TrimSpace(newName)
			if newName == "" || strings.ContainsAny(newName, " "+string(rune(9))+string(rune(10))) {
				setStatus("Invalid symbol name.")
				return false
			}
			syncActive()
			tabIdx := state.findTab(tabPath)
			if tabIdx < 0 {
				setStatus("Symbol file is not open.")
				return false
			}
			tab := &state.tabs[tabIdx]
			client := ensureLSP()
			if client == nil {
				return false
			}
			lspSyncOpen(tab)
			pos := byteOffsetToLSPPosition(tab.Content, state.pendingOffset)
			raw, err := client.request("textDocument/rename", map[string]any{
				"textDocument": map[string]any{"uri": pathToURI(tab.Path)},
				"position":     pos,
				"newName":      newName,
			})
			if err != nil {
				setStatus("Rename: " + err.Error())
				return false
			}
			changes := parseWorkspaceEdit(raw)
			if len(changes) == 0 {
				setStatus("Rename returned no edits.")
				return false
			}
			for path, edits := range changes {
				idx := state.findTab(path)
				var content string
				var openTab *editorTab
				if idx >= 0 {
					openTab = &state.tabs[idx]
					if idx == state.active {
						syncActive()
					}
					content = openTab.Content
				} else {
					data, err := os.ReadFile(path)
					if err != nil {
						continue
					}
					content = string(data)
				}
				out, changed := lspEditsToText(content, edits)
				if !changed {
					continue
				}
				if openTab != nil {
					if idx == state.active {
						caret := editor.Caret
						if caret > len(out) {
							caret = len(out)
						}
						editTab(openTab, out, caret)
					} else {
						openTab.Content = out
						updateDirty(openTab)
					}
				} else {
					_ = os.WriteFile(path, []byte(out), 0o644)
				}
			}
			refreshTabs()
			if refreshOutline != nil {
				refreshOutline()
			}
			setStatus("Renamed symbol to " + newName)
			return true
		}
		openShortcuts := func() {
			store.SetData("shortcuts", shortcutEntries())
			store.SetData("showShortcuts", true)
		}
		closeShortcuts := func() {
			store.SetData("showShortcuts", false)
		}
		var shortcutActions []shortcutAction
		shortcutEntries = func() []shortcutEntry {
			entries := make([]shortcutEntry, 0, len(shortcutActions))
			for _, a := range shortcutActions {
				specs := shortcutSpecs(a, state.settings.KeyBindings)
				if len(specs) == 0 {
					specs = []string{"(unset)"}
				}
				entries = append(entries, shortcutEntry{ID: a.ID, Label: a.Label, Shortcut: strings.Join(specs, " / ")})
			}
			return entries
		}
		shortcutActions = []shortcutAction{
			{ID: "command-palette", Label: "Show Command Palette", Defaults: []string{"Mod+Shift+P"}, Run: palette.Toggle},
			{ID: "open-folder", Label: "Open Folder", Defaults: []string{"Mod+O"}, Run: chooseFolder},
			{ID: "save", Label: "Save File", Defaults: []string{"Mod+S"}, Run: saveFile},
			{ID: "save-all", Label: "Save All", Defaults: []string{"Mod+Alt+S"}, Run: saveAll},
			{ID: "undo", Label: "Undo", Defaults: []string{"Mod+Z"}, Run: undo},
			{ID: "redo", Label: "Redo", Defaults: []string{"Mod+Shift+Z", "Mod+Y"}, Run: redo},
			{ID: "find", Label: "Find in File", Defaults: []string{"Mod+F", "Mod+H"}, Run: openFind},
			{ID: "toggle-word-wrap", Label: "Toggle Word Wrap", Defaults: []string{"Alt+Z"}, Run: toggleWordWrap},
			{ID: "move-line-up", Label: "Move Line Up", Defaults: []string{"Alt+Up"}, Run: func() { moveActiveLine(-1) }},
			{ID: "move-line-down", Label: "Move Line Down", Defaults: []string{"Alt+Down"}, Run: func() { moveActiveLine(1) }},
			{ID: "duplicate-line", Label: "Duplicate Line", Defaults: []string{"Mod+Shift+D"}, Run: duplicateActiveLine},
			{ID: "delete-line", Label: "Delete Line", Defaults: []string{"Mod+Shift+K"}, Run: deleteActiveLine},
			{ID: "insert-line-below", Label: "Insert Line Below", Defaults: []string{"Mod+Enter"}, Run: insertLineBelow},
			{ID: "insert-line-above", Label: "Insert Line Above", Defaults: []string{"Mod+Shift+Enter"}, Run: insertLineAbove},
			{ID: "select-line", Label: "Select Line", Defaults: []string{"Mod+L"}, Run: selectActiveLine},
			{ID: "toggle-comment", Label: "Toggle Line Comment", Defaults: []string{"Mod+Shift+L"}, Run: toggleActiveComment},
			{ID: "quick-open", Label: "Quick Open File", Defaults: []string{"Mod+P"}, Run: showQuickOpen},
			{ID: "goto-line", Label: "Go to Line", Defaults: []string{"Mod+G"}, Run: openGotoLine},
			{ID: "goto-symbol", Label: "Go to Symbol", Defaults: []string{"Mod+Shift+O"}, Run: showSymbols},
			{ID: "workspace-search", Label: "Search Workspace", Defaults: []string{"Mod+Shift+F"}, Run: func() {
				state.searchOpen = true
				state.outlineOpen = false
				state.gitOpen = false
				store.SetData("showSearch", true)
				store.SetData("showOutline", false)
				store.SetData("showGit", false)
			}},
			{ID: "build-task", Label: "Run Build Task", Defaults: []string{"Mod+Shift+B"}, Run: func() { runTask("build") }},
			{ID: "toggle-git", Label: "Toggle Git Panel", Defaults: []string{"Mod+Shift+G"}, Run: toggleGit},
			{ID: "open-settings", Label: "Open Settings", Defaults: []string{"Mod+Alt+P"}, Run: openSettings},
			{ID: "open-shortcuts", Label: "Keyboard Shortcuts Editor", Defaults: []string{"Mod+Alt+K"}, Run: openShortcuts},
			{ID: "toggle-high-contrast", Label: "Toggle High Contrast", Defaults: []string{"Alt+Shift+C"}, Run: toggleHighContrast},
			{ID: "lsp-completion", Label: "LSP: Show Completions", Defaults: []string{"Mod+Space"}, Run: lspCompletions},
			{ID: "lsp-hover", Label: "LSP: Show Hover Info", Defaults: []string{"Alt+H"}, Run: lspHover},
			{ID: "lsp-definition", Label: "LSP: Go to Definition", Defaults: []string{"Alt+D"}, Run: lspDefinition},
			{ID: "lsp-format", Label: "LSP: Format Document", Defaults: []string{"Shift+Alt+F"}, Run: lspFormat},
			{ID: "lsp-rename", Label: "LSP: Rename Symbol…", Defaults: []string{"Alt+Shift+R"}, Run: lspOpenRename},
		}
		boundShortcuts := map[string][]string{}
		reapplyShortcuts := func() {
			for _, specs := range boundShortcuts {
				for _, spec := range specs {
					_ = w.BindShortcut(spec, nil)
				}
			}
			boundShortcuts = map[string][]string{}
			for _, a := range shortcutActions {
				var bound []string
				for _, spec := range shortcutSpecs(a, state.settings.KeyBindings) {
					if strings.TrimSpace(spec) == "" {
						continue
					}
					if err := w.BindShortcut(spec, a.Run); err != nil {
						setStatus("Shortcut error: " + err.Error())
						continue
					}
					bound = append(bound, spec)
				}
				boundShortcuts[a.ID] = bound
			}
		}
		applyShortcutChange = func(id, spec string) bool {
			spec = strings.TrimSpace(spec)
			if spec == "" || strings.EqualFold(spec, "default") || strings.EqualFold(spec, "reset") {
				delete(state.settings.KeyBindings, id)
			} else {
				if !validShortcutSpec(spec) {
					setStatus("Invalid shortcut: " + spec + " (try Mod+S or Alt+Up)")
					return false
				}
				state.settings.KeyBindings[id] = spec
			}
			persistSettings()
			reapplyShortcuts()
			store.SetData("shortcuts", shortcutEntries())
			setStatus("Shortcut updated")
			return true
		}
		resetShortcuts := func() {
			state.settings.KeyBindings = map[string]string{}
			persistSettings()
			reapplyShortcuts()
			store.SetData("shortcuts", shortcutEntries())
			setStatus("Key bindings reset to defaults")
		}
		openShortcutDialog := func(id string) {
			var label, current string
			for _, a := range shortcutActions {
				if a.ID == id {
					label = a.Label
					specs := shortcutSpecs(a, state.settings.KeyBindings)
					if len(specs) > 0 {
						current = specs[0]
					}
					break
				}
			}
			if label == "" {
				return
			}
			state.pendingKind = "setshortcut"
			state.pendingPath = id
			actionInput.Text.Set(current)
			store.SetData("actionTitle", "Change Key Binding")
			store.SetData("actionMessage", label+" — enter a shortcut like Mod+S, or 'default' to reset.")
			store.SetData("actionConfirmLabel", "Save")
			store.SetData("showActionInput", true)
			actionDialog.SetVisible(true)
		}
		reapplyShortcuts()
		store.SetHandler("onOpenFolder", chooseFolder)
		store.SetHandler("onShowPanel", showPanel)
		store.SetHandler("onProblemPick", openProblem)
		store.SetHandler("onFindNext", findNext)
		store.SetHandler("onFindSubmit", func(string) { findNext() })
		store.SetHandler("onReplaceOne", replaceOne)
		store.SetHandler("onReplaceSubmit", func(string) { replaceOne() })
		store.SetHandler("onReplaceAll", replaceAll)
		store.SetHandler("onFindClose", closeFind)
		store.SetHandler("onGotoSubmit", func(string) {})
		store.SetHandler("onSymbolFilter", filterSymbols)
		store.SetHandler("onSymbolSubmit", submitSymbol)
		store.SetHandler("onSymbolPick", pickSymbol)
		store.SetHandler("onSymbolClose", closeSymbols)
		store.SetHandler("onToggleOutline", func() {
			if state.gitOpen {
				state.gitOpen = false
				store.SetData("showGit", false)
			}
			toggleOutline()
		})
		store.SetHandler("onToggleSplit", toggleSplit)
		store.SetHandler("onOpenToSide", openToSide)
		store.SetHandler("onConflictReload", reloadConflict)
		store.SetHandler("onConflictKeep", keepConflict)
		store.SetHandler("onConflictClose", closeConflict)
		store.SetHandler("onOutlinePick", pickSymbol)
		store.SetHandler("onQuickFilter", filterQuickOpen)
		store.SetHandler("onQuickSubmit", submitQuickOpen)
		store.SetHandler("onQuickPick", pickQuickOpen)
		store.SetHandler("onQuickClose", closeQuickOpen)
		store.SetHandler("onToggleSearch", func() {
			state.outlineOpen = false
			store.SetData("showOutline", false)
			if state.gitOpen {
				state.gitOpen = false
				store.SetData("showGit", false)
			}
			toggleSearch()
		})
		store.SetHandler("onWorkspaceSearch", workspaceSearch)
		store.SetHandler("onWorkspaceSearchSubmit", func(string) { workspaceSearch() })
		store.SetHandler("onWorkspaceReplaceAll", workspaceReplaceAll)
		store.SetHandler("onWorkspaceReplaceSubmit", func(string) { workspaceReplaceAll() })
		store.SetHandler("onSearchHit", openSearchHit)
		store.SetHandler("onTab", switchTab)
		store.SetHandler("onCloseTab", func(path string) {
			if idx := state.findTab(path); idx >= 0 && state.tabs[idx].Dirty {
				state.pendingKind = "closetab"
				state.pendingPath = path
				store.SetData("actionTitle", "Close Tab")
				store.SetData("actionMessage", "Close \""+filepath.Base(path)+"\" without saving?")
				store.SetData("actionConfirmLabel", "Close")
				store.SetData("showActionInput", false)
				actionDialog.SetVisible(true)
				return
			}
			closeTabNow(path)
		})
		store.SetHandler("onSave", saveFile)
		store.SetHandler("onSaveAll", saveAll)
		store.SetHandler("onSettingsClose", closeSettings)
		store.SetHandler("onOpenShortcuts", openShortcuts)
		store.SetHandler("onShortcutsClose", closeShortcuts)
		store.SetHandler("onShortcutPick", openShortcutDialog)
		store.SetHandler("onResetShortcuts", resetShortcuts)
		store.SetHandler("onCompletionPick", pickCompletion)
		store.SetHandler("onCompletionClose", closeCompletions)
		store.SetHandler("onHoverClose", func() { store.SetData("showHover", false) })
		store.SetHandler("onExtensionsClose", closeExtensions)
		store.SetHandler("onExtensionToggle", toggleExtension)
		store.SetHandler("onReloadExtensions", reloadExtensions)
		store.SetHandler("onInstallExtension", openInstallExtension)
		store.SetHandler("onToggleGit", toggleGit)
		store.SetHandler("onGitRefresh", refreshGit)
		store.SetHandler("onGitStage", gitStage)
		store.SetHandler("onGitUnstage", gitUnstage)
		store.SetHandler("onGitStageAll", gitStageAll)
		store.SetHandler("onGitUnstageAll", gitUnstageAll)
		store.SetHandler("onGitDiff", openGitDiff)
		store.SetHandler("onDiffClose", closeDiff)
		store.SetHandler("onGitCommit", func() {
			gitCommit(gitCommitInput.Text.Get())
			gitCommitInput.Text.Set("")
		})
		store.SetHandler("onGitCommitSubmit", func(value string) {
			gitCommit(value)
			gitCommitInput.Text.Set("")
		})
		store.SetHandler("onGitSwitchBranch", openGitSwitchBranch)
		store.SetHandler("onGitNewBranch", openGitNewBranch)
		store.SetHandler("onPalette", palette.Toggle)
		store.SetHandler("onRow", func(path string, dir bool) {
			if !dir {
				openFile(path)
				return
			}
			state.expanded[path] = !state.expanded[path]
			refresh()
		})
		store.SetHandler("onDuplicate", duplicateEntry)
		store.SetHandler("onRename", openRename)
		store.SetHandler("onDelete", openDelete)
		store.SetHandler("onNewFile", func(path string, dir bool) {
			openCreate("newfile", path, dir)
		})
		store.SetHandler("onNewFolder", func(path string, dir bool) {
			openCreate("newfolder", path, dir)
		})
		store.SetHandler("onActionConfirm", func() {
			confirmAction(actionInput.Text.Get())
		})
		store.SetHandler("onActionSubmit", func(value string) {
			actionInput.Text.Set(value)
			confirmAction(value)
		})
		store.SetHandler("onActionCancel", closeAction)
		store.SetHandler("onNewTerm", newTerminal)
		store.SetHandler("onTermTab", switchTerminal)
		store.SetHandler("onCloseTerm", closeTerminal)
		store.SetHandler("onFolderSubmit", func() {
			openFolder(folderPath.Text.Get())
		})
		store.SetHandler("onFolderSubmitPath", func(path string) {
			openFolder(path)
		})
		store.SetHandler("onFolderCancel", func() {
			folderDialog.SetVisible(false)
		})

		moveActiveLine = func(dir int) {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			out, caret, ok := moveLine(tab.Content, editor.Caret, dir)
			if !ok {
				setStatus("Cannot move line further.")
				return
			}
			editTab(tab, out, caret)
			if dir < 0 {
				setStatus("Moved line up")
			} else {
				setStatus("Moved line down")
			}
		}
		duplicateActiveLine = func() {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			out, caret, ok := duplicateLine(tab.Content, editor.Caret)
			if !ok {
				return
			}
			editTab(tab, out, caret)
			setStatus("Duplicated line")
		}
		toggleActiveComment = func() {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			a, b := editor.Caret, editor.Caret
			if x, y, ok := editor.Selection(); ok {
				a, b = x, y
			}
			out, caret, ok := toggleLineComment(tab.Content, a, b, tab.Language)
			if !ok {
				return
			}
			editTab(tab, out, caret)
			setStatus("Toggled line comment")
		}
		deleteActiveLine = func() {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			out, caret, ok := deleteLineAt(tab.Content, editor.Caret)
			if !ok {
				return
			}
			editTab(tab, out, caret)
			setStatus("Deleted line")
		}
		insertLineBelow = func() {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			out, caret, ok := insertNewLine(tab.Content, editor.Caret, false)
			if !ok {
				return
			}
			editTab(tab, out, caret)
			setStatus("Inserted line below")
		}
		insertLineAbove = func() {
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			syncActive()
			out, caret, ok := insertNewLine(tab.Content, editor.Caret, true)
			if !ok {
				return
			}
			editTab(tab, out, caret)
			setStatus("Inserted line above")
		}
		selectActiveLine = func() {
			syncActive()
			tab := state.activeTab()
			if tab == nil || !tab.Editable {
				return
			}
			start, end := selectLineAt(tab.Content, editor.Caret)
			editor.SelAnchor = start
			editor.Caret = end
			editor.ResetCaretBlink()
			revealEditorCaret(editor, tab.Content, editor.Caret)
			setStatus("Selected line")
		}
		buildBaseCommands := func() []ui.Command {
			return []ui.Command{
				ui.Command{ID: "open-folder", Label: "Open Folder…", Detail: "Open a project directory", Icon: "folder_open", Shortcut: "Ctrl+O", Keywords: "project workspace open", Run: chooseFolder},
				ui.Command{ID: "save", Label: "Save File", Detail: "Write the open file", Icon: "save", Shortcut: "Ctrl+S", Run: saveFile},
				ui.Command{ID: "toggle-split", Label: "Split Editor Right", Detail: "Show two files side by side", Icon: "vertical_split", Keywords: "split editor side by side panes", Run: toggleSplit},
				ui.Command{ID: "toggle-autosave", Label: "Toggle Autosave", Detail: "Automatically save modified files", Icon: "save_as", Keywords: "autosave auto save backup", Run: toggleAutosave},
				ui.Command{ID: "save-all", Label: "Save All", Detail: "Write every modified file", Icon: "save", Shortcut: "Ctrl+Alt+S", Keywords: "save all files", Run: saveAll},
				ui.Command{ID: "undo", Label: "Undo", Detail: "Revert the last edit", Icon: "undo", Shortcut: "Ctrl+Z", Keywords: "history revert", Run: undo},
				ui.Command{ID: "redo", Label: "Redo", Detail: "Repeat the last undone edit", Icon: "redo", Shortcut: "Ctrl+Shift+Z", Keywords: "history repeat", Run: redo},
				ui.Command{ID: "move-line-up", Label: "Move Line Up", Detail: "Swap the line with the one above", Icon: "arrow_upward", Shortcut: "Alt+Up", Keywords: "line move up", Run: func() { moveActiveLine(-1) }},
				ui.Command{ID: "move-line-down", Label: "Move Line Down", Detail: "Swap the line with the one below", Icon: "arrow_downward", Shortcut: "Alt+Down", Keywords: "line move down", Run: func() { moveActiveLine(1) }},
				ui.Command{ID: "duplicate-line", Label: "Duplicate Line", Detail: "Copy the current line below", Icon: "content_copy", Shortcut: "Ctrl+Shift+D", Keywords: "line duplicate copy", Run: duplicateActiveLine},
				ui.Command{ID: "delete-line", Label: "Delete Line", Detail: "Remove the current line", Icon: "delete", Shortcut: "Ctrl+Shift+K", Keywords: "line delete remove cut", Run: deleteActiveLine},
				ui.Command{ID: "insert-line-below", Label: "Insert Line Below", Detail: "Add a blank line below the caret", Icon: "add", Shortcut: "Ctrl+Enter", Keywords: "line insert new below", Run: insertLineBelow},
				ui.Command{ID: "insert-line-above", Label: "Insert Line Above", Detail: "Add a blank line above the caret", Icon: "add", Shortcut: "Ctrl+Shift+Enter", Keywords: "line insert new above", Run: insertLineAbove},
				ui.Command{ID: "select-line", Label: "Select Line", Detail: "Select the entire current line", Icon: "select_all", Shortcut: "Ctrl+L", Keywords: "line select highlight", Run: selectActiveLine},
				ui.Command{ID: "toggle-comment", Label: "Toggle Line Comment", Detail: "Comment or uncomment the selected lines", Icon: "comment", Shortcut: "Ctrl+Shift+L", Keywords: "comment uncomment line", Run: toggleActiveComment},
				ui.Command{ID: "toggle-word-wrap", Label: "Toggle Word Wrap", Detail: "Wrap long lines to the editor width", Icon: "wrap_text", Shortcut: "Alt+Z", Keywords: "wrap lines soft wrap", Run: toggleWordWrap},
				ui.Command{ID: "zoom-in", Label: "Increase Editor Font Size", Detail: "Make the code editor text larger", Icon: "zoom_in", Keywords: "font size zoom increase larger bigger editor text", Run: func() { zoomEditor(1) }},
				ui.Command{ID: "zoom-out", Label: "Decrease Editor Font Size", Detail: "Make the code editor text smaller", Icon: "zoom_out", Keywords: "font size zoom decrease smaller reduce editor text", Run: func() { zoomEditor(-1) }},
				ui.Command{ID: "zoom-reset", Label: "Reset Editor Font Size", Detail: "Return the editor text to 13px", Icon: "restart_alt", Keywords: "font size zoom reset default editor text", Run: resetZoom},
				ui.Command{ID: "indent-spaces", Label: "Convert Indentation to Spaces", Detail: "Expand leading indentation", Icon: "space_bar", Keywords: "tabs spaces format indent", Run: func() { convertActiveIndent(true) }},
				ui.Command{ID: "indent-tabs", Label: "Convert Indentation to Tabs", Detail: "Convert leading indentation to tabs", Icon: "format_indent_increase", Keywords: "tabs spaces convert indent", Run: func() { convertActiveIndent(false) }},
				ui.Command{ID: "tab-size-2", Label: "Indent: 2 Spaces", Detail: "Set tab width to 2", Icon: "format_indent_decrease", Keywords: "tab size indent width", Run: func() { setTabSize(2) }},
				ui.Command{ID: "tab-size-4", Label: "Indent: 4 Spaces", Detail: "Set tab width to 4", Icon: "format_indent_increase", Keywords: "tab size indent width", Run: func() { setTabSize(4) }},
				ui.Command{ID: "tab-size-8", Label: "Indent: 8 Spaces", Detail: "Set tab width to 8", Icon: "format_indent_increase", Keywords: "tab size indent width", Run: func() { setTabSize(8) }},
				ui.Command{ID: "encoding-utf8", Label: "Encoding: UTF-8", Detail: "Save the file as UTF-8", Icon: "text_fields", Keywords: "encoding utf8 charset", Run: func() { setEncoding("UTF-8") }},
				ui.Command{ID: "encoding-utf8-bom", Label: "Encoding: UTF-8 with BOM", Detail: "Save the file as UTF-8 with a byte order mark", Icon: "text_fields", Keywords: "encoding utf8 bom charset", Run: func() { setEncoding("UTF-8 BOM") }},
				ui.Command{ID: "encoding-utf16le", Label: "Encoding: UTF-16 LE", Detail: "Save the file as UTF-16 little endian", Icon: "text_fields", Keywords: "encoding utf16 le charset", Run: func() { setEncoding("UTF-16LE") }},
				ui.Command{ID: "encoding-utf16be", Label: "Encoding: UTF-16 BE", Detail: "Save the file as UTF-16 big endian", Icon: "text_fields", Keywords: "encoding utf16 be charset", Run: func() { setEncoding("UTF-16BE") }},
				ui.Command{ID: "eol-lf", Label: "Line Endings: LF", Detail: "Save with Unix line endings", Icon: "notes", Keywords: "line ending eol lf unix", Run: func() { setLineEnding("LF") }},
				ui.Command{ID: "eol-crlf", Label: "Line Endings: CRLF", Detail: "Save with Windows line endings", Icon: "notes", Keywords: "line ending eol crlf windows", Run: func() { setLineEnding("CRLF") }},
				ui.Command{ID: "toggle-insert-spaces", Label: "Toggle Insert Spaces", Detail: "Switch Tab between spaces and a tab character", Icon: "keyboard_tab", Keywords: "tab spaces indent", Run: toggleInsertSpaces},
				ui.Command{ID: "find", Label: "Find in File", Detail: "Find and replace in the open file", Icon: "search", Shortcut: "Ctrl+F", Keywords: "replace regex search", Run: openFind},
				ui.Command{ID: "toggle-outline", Label: "Toggle Outline", Detail: "Show symbols of the active file", Icon: "list", Keywords: "outline symbols breadcrumbs", Run: toggleOutline},
				ui.Command{ID: "goto-line", Label: "Go to Line…", Detail: "Jump to a line in the active file", Icon: "numbers", Shortcut: "Ctrl+G", Keywords: "goto line number", Run: openGotoLine},
				ui.Command{ID: "goto-symbol", Label: "Go to Symbol…", Detail: "Jump to a symbol in the active file", Icon: "tag", Shortcut: "Ctrl+Shift+O", Keywords: "symbol outline function type", Run: showSymbols},
				ui.Command{ID: "quick-open", Label: "Quick Open File…", Detail: "Jump to a file by name", Icon: "search", Shortcut: "Ctrl+P", Keywords: "quick open file jump", Run: showQuickOpen},
				ui.Command{ID: "workspace-search", Label: "Search Workspace", Detail: "Find and replace across all files", Icon: "manage_search", Shortcut: "Ctrl+Shift+F", Keywords: "project global replace", Run: func() {
					state.searchOpen = true
					store.SetData("showSearch", true)
				}},
				ui.Command{ID: "reload", Label: "Reload File Tree", Detail: "Rescan the current project", Icon: "refresh", Keywords: "refresh scan", Run: reloadTree},
				ui.Command{ID: "new-terminal", Label: "New Terminal", Detail: "Start another shell session", Icon: "add_box", Keywords: "shell console session terminal", Run: newTerminal},
				ui.Command{ID: "clear-terminal", Label: "Clear Terminal", Detail: "Clear the active shell view", Icon: "delete_sweep", Keywords: "shell console", Run: clearActiveTerminal},
				ui.Command{ID: "toggle-git", Label: "Toggle Git Panel", Detail: "Show git status, staging and commit controls", Icon: "account_tree", Keywords: "git source control branch staging", Run: toggleGit},
				ui.Command{ID: "git-refresh", Label: "Git: Refresh Status", Detail: "Re-read git status", Icon: "refresh", Keywords: "git status refresh", Run: refreshGit},
				ui.Command{ID: "git-stage-all", Label: "Git: Stage All Changes", Detail: "Stage every changed file", Icon: "add", Keywords: "git stage add all", Run: gitStageAll},
				ui.Command{ID: "git-unstage-all", Label: "Git: Unstage All Changes", Detail: "Unstage every file", Icon: "remove", Keywords: "git unstage reset all", Run: gitUnstageAll},
				ui.Command{ID: "git-commit", Label: "Git: Commit…", Detail: "Commit staged changes with a message", Icon: "commit", Keywords: "git commit save", Run: func() {
					state.pendingKind = "gitcommit"
					state.pendingPath = ""
					actionInput.Text.Set(gitCommitInput.Text.Get())
					store.SetData("actionTitle", "Git Commit")
					store.SetData("actionMessage", "Enter a commit message.")
					store.SetData("actionConfirmLabel", "Commit")
					store.SetData("showActionInput", true)
					actionDialog.SetVisible(true)
				}},
				ui.Command{ID: "git-switch-branch", Label: "Git: Switch Branch…", Detail: "Check out an existing branch", Icon: "fork_right", Keywords: "git checkout branch", Run: openGitSwitchBranch},
				ui.Command{ID: "git-new-branch", Label: "Git: New Branch…", Detail: "Create and switch to a new branch", Icon: "add", Keywords: "git branch create checkout", Run: openGitNewBranch},
				ui.Command{ID: "extensions-manage", Label: "Extensions: Manage Extensions…", Detail: "Enable, disable, reload or install editor extensions", Icon: "extension", Keywords: "plugins extensions install manage", Run: openExtensions},
				ui.Command{ID: "extensions-reload", Label: "Extensions: Reload", Detail: "Rescan extension manifests", Icon: "refresh", Keywords: "plugins extensions reload", Run: reloadExtensions},
				ui.Command{ID: "extensions-install", Label: "Extensions: Install…", Detail: "Install an extension manifest or folder", Icon: "add", Keywords: "plugins extensions install add", Run: openInstallExtension},
				ui.Command{ID: "lsp-completion", Label: "LSP: Show Completions", Detail: "Suggest symbols at the caret", Icon: "auto_awesome", Shortcut: "Ctrl+Space", Keywords: "lsp completion autocomplete suggest", Run: lspCompletions},
				ui.Command{ID: "lsp-hover", Label: "LSP: Show Hover Info", Detail: "Show type and documentation at the caret", Icon: "help", Shortcut: "Alt+H", Keywords: "lsp hover documentation type", Run: lspHover},
				ui.Command{ID: "lsp-definition", Label: "LSP: Go to Definition", Detail: "Jump to the definition of the symbol at the caret", Icon: "my_location", Shortcut: "Alt+D", Keywords: "lsp definition jump symbol", Run: lspDefinition},
				ui.Command{ID: "lsp-format", Label: "LSP: Format Document", Detail: "Format the active file", Icon: "format_align_left", Shortcut: "Shift+Alt+F", Keywords: "lsp format gofmt", Run: lspFormat},
				ui.Command{ID: "lsp-rename", Label: "LSP: Rename Symbol…", Detail: "Rename the symbol under the caret across files", Icon: "drive_file_rename_outline", Shortcut: "Alt+Shift+R", Keywords: "lsp rename refactor symbol", Run: lspOpenRename},
				ui.Command{ID: "shortcuts-editor", Label: "Keyboard Shortcuts…", Detail: "View and change key bindings", Icon: "keyboard", Keywords: "keybindings shortcuts keys editor", Run: openShortcuts},
				ui.Command{ID: "build-task", Label: "Run Build Task", Detail: "Build the current workspace and show problems", Icon: "build", Shortcut: "Ctrl+Shift+B", Keywords: "build task compile run", Run: func() { runTask("build") }},
				ui.Command{ID: "test-task", Label: "Run Test Task", Detail: "Run the workspace test task", Icon: "science", Keywords: "test task run", Run: func() { runTask("test") }},
				ui.Command{ID: "vet-task", Label: "Run Vet Task", Detail: "Run go vet across the workspace", Icon: "fact_check", Keywords: "vet lint task", Run: func() { runTask("vet") }},
				ui.Command{ID: "stop-task", Label: "Stop Task", Detail: "Cancel the running build or test task", Icon: "stop", Keywords: "cancel stop task", Run: stopTask},
				ui.Command{ID: "open-settings", Label: "Open Settings…", Detail: "Font, theme, indentation and key bindings", Icon: "settings", Keywords: "preferences options settings font theme tab", Run: openSettings},
				ui.Command{ID: "toggle-high-contrast", Label: "Toggle High Contrast", Detail: "Switch to a high-contrast colour scheme", Icon: "contrast", Shortcut: "Alt+Shift+C", Keywords: "accessibility contrast theme color scheme", Run: toggleHighContrast},
				ui.Command{ID: "theme-system", Label: "System Theme", Detail: "Follow the desktop light/dark preference", Icon: "brightness_auto", Keywords: "theme appearance system auto", Run: func() { setTheme("system") }},
				ui.Command{ID: "theme-light", Label: "Light Theme", Detail: "Switch to the light colour scheme", Icon: "light_mode", Keywords: "theme appearance color scheme light", Run: func() { setTheme("light") }},
				ui.Command{ID: "theme-dark", Label: "Dark Theme", Detail: "Switch to the dark colour scheme", Icon: "dark_mode", Keywords: "theme appearance color scheme dark", Run: func() { setTheme("dark") }},
			}
		}
		refreshPalette = func() {
			cmds := buildBaseCommands()
			for i, tab := range state.tabs {
				idx := i
				cmds = append(cmds, ui.Command{
					ID: fmt.Sprintf("open-side-%d", idx), Label: "Open to Side: " + filepath.Base(tab.Path),
					Detail: "Show in the second editor pane", Icon: "vertical_split", Keywords: "split side " + filepath.Base(tab.Path),
					Run: func() { openToSide(state.tabs[idx].Path) },
				})
			}
			for _, ext := range state.extensions {
				if !ext.Enabled {
					continue
				}
				ext := ext
				for _, cmd := range ext.Manifest.Commands {
					cmd := cmd
					icon := cmd.Icon
					if icon == "" {
						icon = "extension"
					}
					cmds = append(cmds, ui.Command{
						ID: "ext-" + ext.Manifest.Name + "-" + cmd.ID, Label: cmd.Title,
						Detail: cmd.Detail, Icon: icon,
						Keywords: ext.Manifest.Name + " extension " + cmd.Title,
						Run:      func() { runExtensionCommand(ext, cmd) },
					})
				}
			}
			for _, p := range state.recentFolders {
				path := p
				cmds = append(cmds, ui.Command{
					ID: "recent-folder-" + path, Label: "Open Recent Folder: " + filepath.Base(path),
					Detail: path, Icon: "folder_open", Keywords: "recent folder " + path,
					Run: func() { openFolder(path) },
				})
			}
			for _, p := range state.recentFiles {
				path := p
				cmds = append(cmds, ui.Command{
					ID: "recent-file-" + path, Label: "Open Recent File: " + filepath.Base(path),
					Detail: path, Icon: "description", Keywords: "recent file " + path,
					Run: func() { openFile(path) },
				})
			}
			palette.SetCommands(cmds...)
		}
		refreshPalette()
		reloadExtensions()
		editor2.OnEdit(func(text string) {
			if secondApplying || !state.splitEditor || state.splitTab < 0 || state.splitTab >= len(state.tabs) {
				return
			}
			tab := &state.tabs[state.splitTab]
			if !tab.Editable || tab.Content == text {
				return
			}
			old := tab.Content
			tab.recordEdit(old, text)
			tab.Content = text
			lspSyncOpen(tab)
			wasDirty := tab.Dirty
			updateDirty(tab)
			if tab.Dirty && !wasDirty {
				refreshTabs()
				setStatus("Modified " + filepath.Base(tab.Path))
			}
		})

		editor.OnEdit(func(text string) {
			tab := state.activeTab()
			if tab == nil || !tab.Editable || historyApplying {
				return
			}
			old := tab.Content
			if old == text {
				return
			}
			tab.recordEdit(old, text)
			tab.Content = text
			lspSyncOpen(tab)
			wasDirty := tab.Dirty
			updateDirty(tab)
			refreshOutline()
			updateCursor()
			if hideHoverTip != nil {
				hideHoverTip()
			}
			if tab.Dirty && !wasDirty {
				setStatus("Modified " + filepath.Base(tab.Path))
			}
			if completionTimer != nil {
				completionTimer.Stop()
				completionTimer = nil
			}
			state.completionSeq++
			if !strings.EqualFold(tab.Language, "go") {
				if state.completionsOpen {
					closeCompletions()
				}
			} else {
				pos := editor.Caret
				trigger := false
				if pos > 0 && pos <= len(text) {
					c := text[pos-1]
					trigger = c == '.' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
				}
				if trigger {
					seq := state.completionSeq
					completionTimer = time.AfterFunc(160*time.Millisecond, func() {
						app.Post(func() {
							if seq != state.completionSeq {
								return
							}
							cur := state.activeTab()
							if cur == nil || !cur.Editable || !strings.EqualFold(cur.Language, "go") {
								return
							}
							off := editor.Caret
							if off < 0 || off > len(cur.Content) {
								return
							}
							lspCompletionsAt(cur, off, true)
						})
					})
				} else if state.completionsOpen {
					closeCompletions()
				}
			}
		})
		editor.OnCaretChange(func(pos int) {
			updateCursor()
			state.completionSeq++
			if hoverTimer != nil {
				hoverTimer.Stop()
				hoverTimer = nil
			}
		})
		editor.OnHover(func(ev ui.CodeHoverEvent) {
			if !ev.Inside || ev.Offset < 0 {
				if hideHoverTip != nil {
					hideHoverTip()
				}
				return
			}
			tab := state.activeTab()
			if tab == nil || !tab.Editable || !strings.EqualFold(tab.Language, "go") {
				if hideHoverTip != nil {
					hideHoverTip()
				}
				return
			}
			if wordAtOffset(tab.Content, ev.Offset) == "" {
				if hideHoverTip != nil {
					hideHoverTip()
				}
				return
			}
			client := lspEnsureDoc(tab)
			if client == nil {
				return
			}
			if hoverTimer != nil {
				hoverTimer.Stop()
				hoverTimer = nil
			}
			state.hoverSeq++
			seq := state.hoverSeq
			store.SetData("showHoverTip", false)
			path := tab.Path
			uri := pathToURI(path)
			pos := byteOffsetToLSPPosition(tab.Content, ev.Offset)
			x, y := ev.X, ev.Y
			hoverTimer = time.AfterFunc(320*time.Millisecond, func() {
				raw, err := client.request("textDocument/hover", map[string]any{
					"textDocument": map[string]any{"uri": uri},
					"position":     pos,
				})
				if err != nil {
					return
				}
				text := cleanHoverMarkdown(parseHoverText(raw))
				if text == "" {
					return
				}
				app.Post(func() {
					if seq != state.hoverSeq {
						return
					}
					cur := state.activeTab()
					if cur == nil || cur.Path != path {
						return
					}
					ww, wh := w.Size()
					px, py := x+14, y+16
					if px > float64(ww)-440 {
						px = x - 436
						if px < 8 {
							px = 8
						}
					}
					if py > float64(wh)-260 {
						py = y - 236
						if py < 8 {
							py = 8
						}
					}
					hoverTip.Left.Set(px)
					hoverTip.Top.Set(py)
					store.SetData("hoverTipText", text)
					store.SetData("showHoverTip", true)
				})
			})
		})
		_ = w.CaptureKey(func(e ui.KeyEvent) bool {
			if !state.completionsOpen {
				return false
			}
			switch e.Key {
			case ui.KeyDown:
				if len(state.completionEntries) > 0 {
					state.completionIndex++
					applyCompletionSelection()
				}
				return true
			case ui.KeyUp:
				if len(state.completionEntries) > 0 {
					state.completionIndex--
					applyCompletionSelection()
				}
				return true
			case ui.KeyEnter, ui.KeyTab:
				if len(state.completionEntries) > 0 && state.completionIndex >= 0 && state.completionIndex < len(state.completionEntries) {
					pickCompletion(state.completionEntries[state.completionIndex].Insert)
				}
				return true
			case ui.KeyEscape:
				closeCompletions()
				return true
			}
			return false
		})

		ui.OnEachStore[*ui.Terminal](store, "termTabs", func(term *ui.Terminal, tt termTabEntry) {
			sess := state.findTerminal(tt.ID)
			if sess == nil {
				return
			}
			startTerminal(w, state, term, sess, app)
		})

		autoTick := func() {
			if state.autosave {
				saved := 0
				for i := range state.tabs {
					tab := &state.tabs[i]
					if !tab.Editable || !tab.Dirty {
						continue
					}
					if state.active == i {
						tab.Content = editor.Text.Get()
					}
					if err := os.WriteFile(tab.Path, encodeTextFile(tab.Content, effectiveEncoding(tab), effectiveLineEnding(tab)), 0o644); err != nil {
						continue
					}
					tab.SavedContent = tab.Content
					tab.SavedEncoding = effectiveEncoding(tab)
					tab.SavedLineEnding = effectiveLineEnding(tab)
					tab.Dirty = false
					removeBackup(state.backupDir, tab.Path)
					saved++
				}
				if saved > 0 {
					refreshTabs()
					persistSession()
					setStatus(fmt.Sprintf("Auto-saved %d files", saved))
				}
			}
			for i := range state.tabs {
				tab := &state.tabs[i]
				if !tab.Editable {
					continue
				}
				content := tab.Content
				if state.active == i {
					content = editor.Text.Get()
				}
				if content != tab.SavedContent {
					writeBackup(state.backupDir, tab.Path, content)
				} else {
					removeBackup(state.backupDir, tab.Path)
				}
			}
		}
		toggleAutosave = func() {
			state.autosave = !state.autosave
			if state.autosave {
				setStatus("Autosave: on")
			} else {
				setStatus("Autosave: off")
			}
		}
		handleExternalChanges := func() {
			if state.root == "" {
				return
			}
			if state.watcher != nil {
				addWatchDirs(state.watcher, state.root)
			}
			refresh()
			for i := range state.tabs {
				tab := &state.tabs[i]
				if !tab.Editable {
					continue
				}
				data, err := os.ReadFile(tab.Path)
				if err != nil {
					continue
				}
				content, enc, eol, binary := decodeTextFile(data)
				if binary {
					continue
				}
				savedEnc := tab.SavedEncoding
				if savedEnc == "" {
					savedEnc = "UTF-8"
				}
				savedEol := tab.SavedLineEnding
				if savedEol == "" {
					savedEol = "LF"
				}
				if content == tab.SavedContent && enc == savedEnc && eol == savedEol {
					continue
				}
				if content == tab.Content && enc == effectiveEncoding(tab) && eol == effectiveLineEnding(tab) {
					tab.SavedContent = content
					tab.SavedEncoding = enc
					tab.SavedLineEnding = eol
					updateDirty(tab)
					refreshTabs()
					continue
				}
				if !tab.Dirty {
					tab.Content = content
					tab.SavedContent = content
					tab.Encoding = enc
					tab.LineEnding = eol
					tab.SavedEncoding = enc
					tab.SavedLineEnding = eol
					if state.active == i {
						historyApplying = true
						editor.Text.Set(content)
						historyApplying = false
					}
					refreshTabs()
					refreshOutline()
					setStatus("Reloaded external change: " + filepath.Base(tab.Path))
					continue
				}
				state.conflictPath = tab.Path
				store.SetData("conflictMessage", filepath.Base(tab.Path)+" changed on disk and has unsaved changes.")
				store.SetData("showConflict", true)
				break
			}
		}
		watchRoot = func(root string) {
			if state.watcher != nil {
				_ = state.watcher.Close()
				state.watcher = nil
			}
			if root == "" {
				return
			}
			watcher, err := fsnotify.NewWatcher()
			if err != nil {
				setStatus("File watcher unavailable: " + err.Error())
				return
			}
			addWatchDirs(watcher, root)
			state.watcher = watcher
			go func() {
				for {
					select {
					case ev, ok := <-watcher.Events:
						if !ok {
							return
						}
						if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
							app.Post(handleExternalChanges)
						}
					case _, ok := <-watcher.Errors:
						if !ok {
							return
						}
					}
				}
			}()
		}
		if cwd, err := os.Getwd(); err == nil {
			start := cwd
			if session.Root != "" {
				if info, err := os.Stat(session.Root); err == nil && info.IsDir() {
					start = session.Root
				}
			}
			openFolder(start)
			for _, p := range session.Tabs {
				if state.findTab(p) >= 0 {
					continue
				}
				tab, err := buildEditorTab(p)
				if err != nil {
					continue
				}
				state.tabs = append(state.tabs, tab)
			}
			recovered := 0
			for _, b := range loadBackups(state.backupDir) {
				tab, err := buildEditorTab(b.Path)
				if err != nil || !tab.Editable {
					removeBackup(state.backupDir, b.Path)
					continue
				}
				idx := state.findTab(b.Path)
				if idx < 0 {
					state.tabs = append(state.tabs, tab)
					idx = len(state.tabs) - 1
				}
				if b.Content != tab.Content {
					state.tabs[idx].Content = b.Content
					state.tabs[idx].Dirty = true
					recovered++
				} else {
					removeBackup(state.backupDir, b.Path)
				}
			}
			if len(state.tabs) > 0 {
				idx := state.findTab(session.Active)
				if idx < 0 {
					idx = 0
				}
				loadTab(idx)
			}
			if recovered > 0 {
				setStatus(fmt.Sprintf("Recovered %d unsaved file(s)", recovered))
			}
			persistSession()
		}
		autoStop := make(chan struct{})
		stopAuto = autoStop
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					app.Post(autoTick)
				case <-autoStop:
					return
				}
			}
		}()
		if state.watcher == nil && state.root != "" {
			watchRoot(state.root)
		}
		newTerminal()
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if stopAuto != nil {
		close(stopAuto)
	}
	if state.watcher != nil {
		_ = state.watcher.Close()
	}
	state.closeTerminals()
}

const welcomeText = `// Welcome to goi studio.

// Open a folder with the folder button in the Explorer, or with the command
// palette (Ctrl+Shift+P). Pick a file from the tree to edit it here.
//
// The bottom panel is a real shell. Files can be saved with Ctrl+S.`

func startTerminal(w *ui.Window, s *editorState, term *ui.Terminal, sess *termSession, app *ui.App) {
	sess.Node = term
	if sess.PTY != nil {
		return
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell)
	cmd.Dir = s.root
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 18, Cols: 100})
	if err != nil {
		if st := w.Store("Editor"); st != nil {
			st.SetData("status", "Shell unavailable: "+err.Error())
		}
		return
	}
	sess.Cmd = cmd
	sess.PTY = ptmx
	sess.Dir = s.root
	term.SetWriter(ptmx)
	term.SetReader(ptmx)
	term.SetWaiter(func() (int, error) {
		err := cmd.Wait()
		if cmd.ProcessState == nil {
			return -1, err
		}
		return cmd.ProcessState.ExitCode(), err
	})
	term.OnResize(func(size ui.TerminalSize) {
		_ = pty.Setsize(ptmx, &pty.Winsize{
			Rows: uint16(size.Rows),
			Cols: uint16(size.Cols),
		})
	})
	term.OnExit(func(exit ui.TerminalExit) {
		if exit.Err != nil {
			app.Post(func() {
				if st := w.Store("Editor"); st != nil {
					st.SetData("status", "Shell ended: "+exit.Err.Error())
				}
			})
		}
	})
}

func cdTerminal(s *editorState, dir string) {
	if dir == "" {
		return
	}
	for _, t := range s.termTabs {
		if t.PTY == nil {
			continue
		}
		if t.Dir != "" && filepath.Clean(t.Dir) == filepath.Clean(dir) {
			continue
		}
		_, _ = fmt.Fprintf(t.PTY, "cd %s\n", shellQuote(dir))
		t.Dir = dir
	}
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func validEntryName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		filepath.Base(name) == name && !strings.ContainsAny(name, `/\`)
}

func pathWithin(prefix, path string) bool {
	if path == prefix {
		return true
	}
	return strings.HasPrefix(path, prefix+string(filepath.Separator))
}

func renamedPath(path, oldPath, newPath string) string {
	if path == oldPath {
		return newPath
	}
	if strings.HasPrefix(path, oldPath+string(filepath.Separator)) {
		return newPath + path[len(oldPath):]
	}
	return path
}

func duplicateTarget(path string) string {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	ext := ""
	stem := base
	if !isDirPath(path) {
		ext = filepath.Ext(base)
		stem = strings.TrimSuffix(base, ext)
	}
	for i := 1; ; i++ {
		name := stem + " copy" + ext
		if i > 1 {
			name = fmt.Sprintf("%s copy %d%s", stem, i, ext)
		}
		candidate := filepath.Join(dir, name)
		if _, err := os.Lstat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
}

func isDirPath(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func copyPath(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return copyDir(src, dst)
	}
	return copyFile(src, dst)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		return copyFile(path, target)
	})
}

func (s *editorState) visibleFiles() []fileEntry {
	if s.root == "" {
		return nil
	}
	var out []fileEntry
	var walk func(string, int)
	walk = func(dir string, depth int) {
		if len(out) >= maxTreeEntries || depth > 16 {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		sort.SliceStable(entries, func(i, j int) bool {
			if entries[i].IsDir() != entries[j].IsDir() {
				return entries[i].IsDir()
			}
			return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
		})
		for _, entry := range entries {
			if len(out) >= maxTreeEntries {
				return
			}
			name := entry.Name()
			if skipName(name) {
				continue
			}
			path := filepath.Join(dir, name)
			dirEntry := entry.IsDir()
			expanded := s.expanded[path]
			out = append(out, fileEntry{
				Name:     name,
				Path:     path,
				Icon:     fileIcon(name, dirEntry, expanded),
				Depth:    depth,
				Dir:      dirEntry,
				Expanded: expanded,
			})
			if dirEntry && expanded {
				walk(path, depth+1)
			}
		}
	}
	walk(s.root, 0)
	return out
}

func skipName(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "node_modules", "vendor", "dist", "build", "target", ".cache", "__pycache__", "coverage":
		return true
	}
	return false
}

func fileIcon(name string, dir, expanded bool) string {
	if dir {
		if expanded {
			return "folder_open"
		}
		return "folder"
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".go":
		return "code"
	case ".goi":
		return "dashboard_customize"
	case ".md", ".txt":
		return "description"
	case ".json", ".yaml", ".yml", ".toml":
		return "data_object"
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return "image"
	case ".sh", ".zsh", ".bash":
		return "terminal"
	}
	return "description"
}

func languageLabel(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "go":
		return "Go"
	case "goi":
		return "Goi"
	case "python", "py":
		return "Python"
	case "javascript", "js":
		return "JavaScript"
	case "typescript", "ts":
		return "TypeScript"
	case "markdown", "md":
		return "Markdown"
	case "json":
		return "JSON"
	case "html":
		return "HTML"
	case "css":
		return "CSS"
	case "diff":
		return "Diff"
	case "yaml", "yml":
		return "YAML"
	case "shell", "bash", "sh":
		return "Shell"
	case "rust", "rs":
		return "Rust"
	case "c", "cpp", "c++":
		return "C/C++"
	case "text", "plain", "":
		return "Plain Text"
	default:
		return strings.ToUpper(lang[:1]) + lang[1:]
	}
}

func languageFor(path string) string {
	switch strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".") {
	case "go":
		return "go"
	case "goi":
		return "goi"
	case "md", "markdown":
		return "markdown"
	case "json":
		return "json"
	case "yaml", "yml":
		return "yaml"
	case "toml":
		return "toml"
	case "sh", "zsh", "bash":
		return "bash"
	case "js", "mjs":
		return "javascript"
	case "ts", "tsx":
		return "typescript"
	case "py":
		return "python"
	case "rs":
		return "rust"
	case "html", "htm":
		return "html"
	case "css":
		return "css"
	case "sql":
		return "sql"
	case "xml":
		return "xml"
	case "c", "h":
		return "c"
	case "cpp", "cc", "cxx", "hpp":
		return "cpp"
	case "java":
		return "java"
	default:
		return "text"
	}
}
