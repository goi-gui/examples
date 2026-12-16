# Missing editor features

This example is a small VS Code-like workspace. These are the core features a
basic code editor should still have that are not implemented here yet.

## Editing
- [x] Undo / redo history for typing, deletion and selection replacement
- [x] Find and replace in the current file (regex, case-sensitive, whole word)
- [x] Workspace-wide search and replace with a results list
- [x] Line numbers / gutter and current-line highlight
- [x] Auto-indent, bracket matching, auto-closing brackets and quotes
- [x] Tab / spaces conversion and configurable tab size
- [x] Multi-cursor and column selection
- [x] Move/duplicate lines and toggle comment shortcuts
- [x] Word wrap toggle and editor font zoom

## Navigation and files
- [x] Quick open file (`Ctrl+P`)
- [x] Go to line and go to symbol
- [x] Outline / breadcrumbs for the active file
- [x] External file-change watcher and reload/conflict warning
- [x] Confirm before closing an unsaved tab; save all
- [x] Recent files, recent folders and session restore
- [x] Autosave and crash/backup recovery

## Workspace and UI
- [x] Split the editor area to show two files side by side
- [x] User settings (font, theme, tab size, key bindings) and persistence
- [x] Problems/output panel and build/task runner
- [x] Git status, diff view, branch and staging controls
- [x] Adjustable keyboard shortcuts and key binding editor

## Language and platform
- [x] Language server (LSP): diagnostics, completion, hover, go-to-definition, formatting, rename symbol
- [x] Extension/plugin system
- [x] Encoding and line-ending handling (UTF-8, UTF-16, CRLF/LF) with indicators
- [x] Line/column indicator and language mode indicator in the status bar
- [x] Accessibility: screen-reader labels, full keyboard navigation, high contrast
- [x] Consistent large-file and binary handling across open, save and tabs