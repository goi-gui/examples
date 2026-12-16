# Editor

A VS Code-like workspace built with goi's own components: an Explorer tree, an
editable syntax-highlighted `Code` pane, a real shell in a `Terminal`, and a
`CommandPalette` that also switches the light and dark themes.

```sh
goi run
```

The design lives in `assets/ui/Main.goi` and the workspace, file and pty
behaviour in `cmd/main.go`. `FEATURES.md` tracks the editor feature checklist.
