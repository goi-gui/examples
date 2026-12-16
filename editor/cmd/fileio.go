package main

import (
	"fmt"
	"os"
)

const maxPreviewSize = 2 << 20

// buildEditorTab applies the editor's file policy consistently: text files up
// to maxPreviewSize open editable with their encoding and line endings detected,
// while binary files and large files open as read-only preview tabs.
func buildEditorTab(path string) (editorTab, error) {
	info, err := os.Stat(path)
	if err != nil {
		return editorTab{}, err
	}
	if info.IsDir() {
		return editorTab{}, fmt.Errorf("%s is a directory", path)
	}
	tab := editorTab{
		Path: path, Language: languageFor(path), Editable: true,
		Encoding: "UTF-8", LineEnding: "LF",
		SavedEncoding: "UTF-8", SavedLineEnding: "LF",
	}
	if info.Size() > maxPreviewSize {
		tab.Content = fmt.Sprintf("File is too large to preview (%d bytes).", info.Size())
		tab.SavedContent = tab.Content
		tab.Language = "text"
		tab.Editable = false
		return tab, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return editorTab{}, err
	}
	text, enc, eol, binary := decodeTextFile(data)
	tab.Encoding = enc
	tab.LineEnding = eol
	tab.SavedEncoding = enc
	tab.SavedLineEnding = eol
	if binary {
		tab.Content = "Binary file — preview is not available."
		tab.SavedContent = tab.Content
		tab.Language = "text"
		tab.Editable = false
		return tab, nil
	}
	tab.Content = text
	tab.SavedContent = text
	return tab, nil
}
