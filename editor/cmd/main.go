// Command editor is a small VS Code-like workspace: a project tree on the
// left, an editable syntax-highlighted file in the middle, a shell at the
// bottom, and a command palette over the whole window.
//
// Run with: make editor (or cd editor && goi run)
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/creack/pty"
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

type editorState struct {
	root     string
	expanded map[string]bool
	current  string
	dirty    bool
	shell    *exec.Cmd
	terminal *os.File
	shellDir string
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

	state := &editorState{expanded: map[string]bool{}}
	err = win.Bind(func(w *ui.Window) error {
		editor := ui.MustByID[*ui.Code](w, "editor")
		palette := ui.MustByID[*ui.CommandPalette](w, "palette")
		folderDialog := ui.MustByID[*ui.Stack](w, "folderDialog")
		folderPath := ui.MustByID[*ui.TextField](w, "folderPath")
		term := ui.MustByID[*ui.Terminal](w, "term")
		store := w.Store("Editor")

		refresh := func() {
			store.SetData("files", state.visibleFiles())
		}
		setStatus := func(msg string) {
			store.SetData("status", msg)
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
			state.expanded = map[string]bool{}
			state.current = ""
			state.dirty = false
			store.SetData("dirty", false)
			folderDialog.SetVisible(false)
			store.SetData("project", filepath.Base(abs))
			store.SetData("fileName", "No file open")
			store.SetData("language", "goi")
			store.SetData("selected", "")
			store.SetData("status", "Opened "+abs)
			editor.Text.Set(welcomeText)
			editor.Language.Set("goi")
			editor.Editable.Set(false)
			refresh()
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
			data, err := os.ReadFile(path)
			if err != nil {
				setStatus("Could not open " + filepath.Base(path))
				return
			}
			state.current = path
			state.dirty = false
			store.SetData("dirty", false)
			store.SetData("selected", path)
			store.SetData("fileName", filepath.Base(path))
			lang := languageFor(path)
			store.SetData("language", lang)
			if bytes.IndexByte(data, 0) >= 0 {
				editor.Text.Set("Binary file — preview is not available.")
				editor.Language.Set("text")
				editor.Editable.Set(false)
				setStatus("Binary file: " + path)
				return
			}
			if len(data) > 2<<20 {
				editor.Text.Set(fmt.Sprintf("File is too large to preview (%d bytes).", len(data)))
				editor.Language.Set("text")
				editor.Editable.Set(false)
				setStatus("Large file: " + path)
				return
			}
			editor.Text.Set(string(data))
			editor.Language.Set(lang)
			editor.Editable.Set(true)
			setStatus(path)
		}
		saveFile := func() {
			if state.current == "" {
				setStatus("No file is open.")
				return
			}
			if err := os.WriteFile(state.current, []byte(editor.Text.Get()), 0o644); err != nil {
				setStatus("Could not save: " + err.Error())
				return
			}
			state.dirty = false
			store.SetData("dirty", false)
			store.SetData("status", "Saved "+filepath.Base(state.current))
		}
		reloadTree := func() {
			refresh()
			setStatus("File tree reloaded.")
		}
		setTheme := func(name string) {
			w.Root().Theme.Set(name)
			setStatus("Theme: " + name)
		}

		store.SetHandler("onOpenFolder", chooseFolder)
		store.SetHandler("onSave", saveFile)
		store.SetHandler("onPalette", palette.Toggle)
		store.SetHandler("onRow", func(path string, dir bool) {
			if !dir {
				openFile(path)
				return
			}
			state.expanded[path] = !state.expanded[path]
			refresh()
		})
		store.SetHandler("onFolderSubmit", func() {
			openFolder(folderPath.Text.Get())
		})
		store.SetHandler("onFolderSubmitPath", func(path string) {
			openFolder(path)
		})
		store.SetHandler("onFolderCancel", func() {
			folderDialog.SetVisible(false)
		})

		palette.SetCommands(
			ui.Command{ID: "open-folder", Label: "Open Folder…", Detail: "Open a project directory", Icon: "folder_open", Shortcut: "Ctrl+O", Keywords: "project workspace open", Run: chooseFolder},
			ui.Command{ID: "save", Label: "Save File", Detail: "Write the open file", Icon: "save", Shortcut: "Ctrl+S", Run: saveFile},
			ui.Command{ID: "reload", Label: "Reload File Tree", Detail: "Rescan the current project", Icon: "refresh", Keywords: "refresh scan", Run: reloadTree},
			ui.Command{ID: "clear-terminal", Label: "Clear Terminal", Detail: "Clear the shell view", Icon: "delete_sweep", Keywords: "shell console", Run: term.Clear},
			ui.Command{ID: "theme-light", Label: "Light Theme", Detail: "Switch to the light colour scheme", Icon: "light_mode", Keywords: "theme appearance color scheme light", Run: func() { setTheme("light") }},
			ui.Command{ID: "theme-dark", Label: "Dark Theme", Detail: "Switch to the dark colour scheme", Icon: "dark_mode", Keywords: "theme appearance color scheme dark", Run: func() { setTheme("dark") }},
		)
		_ = w.BindShortcut("Mod+Shift+P", palette.Toggle)
		_ = w.BindShortcut("Mod+O", chooseFolder)
		_ = w.BindShortcut("Mod+S", saveFile)

		editor.OnEdit(func(string) {
			if state.current != "" && !state.dirty {
				state.dirty = true
				store.SetData("dirty", true)
				store.SetData("status", "Modified "+filepath.Base(state.current))
			}
		})

		if cwd, err := os.Getwd(); err == nil {
			openFolder(cwd)
		}
		startTerminal(w, state, term, app)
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
	if state.terminal != nil {
		_ = state.terminal.Close()
	}
}

const welcomeText = `// Welcome to goi studio.

// Open a folder with the folder button in the Explorer, or with the command
// palette (Ctrl+Shift+P). Pick a file from the tree to edit it here.
//
// The bottom panel is a real shell. Files can be saved with Ctrl+S.`

func startTerminal(w *ui.Window, s *editorState, term *ui.Terminal, app *ui.App) {
	if s.terminal != nil {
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
	s.shell = cmd
	s.terminal = ptmx
	s.shellDir = s.root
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
	if s.terminal == nil || dir == "" || filepath.Clean(dir) == filepath.Clean(s.shellDir) {
		return
	}
	_, _ = fmt.Fprintf(s.terminal, "cd %s\n", shellQuote(dir))
	s.shellDir = dir
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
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
