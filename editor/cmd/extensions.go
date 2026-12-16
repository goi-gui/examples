package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type extensionCommand struct {
	ID     string
	Title  string
	Detail string
	Icon   string
	Shell  string
}

type extensionManifest struct {
	Name        string
	Version     string
	Description string
	Author      string
	Commands    []extensionCommand
	Hooks       map[string]string
}

type loadedExtension struct {
	Manifest extensionManifest
	Path     string
	Enabled  bool
}

type extensionInfo struct {
	Name         string
	Version      string
	Description  string
	Author       string
	Enabled      bool
	CommandCount int
	Path         string
}

func userExtensionsDir() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "goi-studio", "extensions")
}

func workspaceExtensionsDir(root string) string {
	if root == "" {
		return ""
	}
	return filepath.Join(root, ".goi-studio", "extensions")
}

func validExtensionName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == ' ' {
			continue
		}
		return false
	}
	return !strings.Contains(name, "..")
}

func parseExtensionPath(path string) (extensionManifest, bool) {
	var m extensionManifest
	info, err := os.Stat(path)
	if err == nil && info.IsDir() {
		path = filepath.Join(path, "extension.json")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return m, false
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, false
	}
	m.Name = strings.TrimSpace(m.Name)
	m.Version = strings.TrimSpace(m.Version)
	m.Description = strings.TrimSpace(m.Description)
	if !validExtensionName(m.Name) {
		return m, false
	}
	if m.Version == "" {
		m.Version = "0.0.1"
	}
	var commands []extensionCommand
	seen := map[string]bool{}
	for i, cmd := range m.Commands {
		cmd.Title = strings.TrimSpace(cmd.Title)
		cmd.Shell = strings.TrimSpace(cmd.Shell)
		if cmd.Title == "" || cmd.Shell == "" {
			continue
		}
		cmd.ID = strings.TrimSpace(cmd.ID)
		if cmd.ID == "" {
			cmd.ID = "command-" + strings.ReplaceAll(strings.ToLower(cmd.Title), " ", "-")
		}
		if seen[cmd.ID] {
			cmd.ID = cmd.ID + "-" + string(rune('a'+i%26))
		}
		seen[cmd.ID] = true
		commands = append(commands, cmd)
	}
	m.Commands = commands
	return m, true
}

func scanExtensionDir(dir string) []loadedExtension {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []loadedExtension
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		var manifestPath string
		if entry.IsDir() {
			manifestPath = filepath.Join(path, "extension.json")
		} else if strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			manifestPath = path
		} else {
			continue
		}
		m, ok := parseExtensionPath(manifestPath)
		if !ok {
			continue
		}
		out = append(out, loadedExtension{Manifest: m, Path: manifestPath})
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Manifest.Name) < strings.ToLower(out[j].Manifest.Name)
	})
	return out
}

func extensionDisabled(disabled []string, name string) bool {
	for _, d := range disabled {
		if d == name {
			return true
		}
	}
	return false
}

func loadExtensionDirs(userDir, workspaceDir string, disabled []string) []loadedExtension {
	byName := map[string]loadedExtension{}
	var order []string
	add := func(list []loadedExtension) {
		for _, ext := range list {
			if _, ok := byName[ext.Manifest.Name]; ok {
				byName[ext.Manifest.Name] = ext
				continue
			}
			byName[ext.Manifest.Name] = ext
			order = append(order, ext.Manifest.Name)
		}
	}
	add(scanExtensionDir(userDir))
	add(scanExtensionDir(workspaceDir))
	out := make([]loadedExtension, 0, len(order))
	for _, name := range order {
		ext := byName[name]
		ext.Enabled = !extensionDisabled(disabled, name)
		out = append(out, ext)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Manifest.Name) < strings.ToLower(out[j].Manifest.Name)
	})
	return out
}

func loadExtensions(root string, disabled []string) []loadedExtension {
	return loadExtensionDirs(userExtensionsDir(), workspaceExtensionsDir(root), disabled)
}

func installExtension(src, userDir string) (string, error) {
	src = strings.TrimSpace(src)
	if src == "" {
		return "", errors.New("empty extension path")
	}
	abs, err := filepath.Abs(src)
	if err == nil {
		src = abs
	}
	manifest, ok := parseExtensionPath(src)
	if !ok {
		return "", errors.New("not a valid extension manifest")
	}
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(userDir, manifest.Name)
	_ = os.RemoveAll(dst)
	info, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		if err := copyDir(src, dst); err != nil {
			return "", err
		}
		return dst, nil
	}
	if err := copyFile(src, filepath.Join(dst, "extension.json")); err != nil {
		return "", err
	}
	return dst, nil
}

func extensionEnvironment(root, name, file string) []string {
	env := append([]string{}, os.Environ()...)
	env = append(env, "GOI_ROOT="+root, "GOI_WORKSPACE="+root, "GOI_EXTENSION="+name, "GOI_FILE="+file)
	return env
}
