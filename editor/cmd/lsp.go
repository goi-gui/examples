package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type lspPosition struct {
	Line      int
	Character int
}

type lspRange struct {
	Start lspPosition
	End   lspPosition
}

type lspLocation struct {
	URI   string
	Range lspRange
}

type lspLocationLink struct {
	TargetURI            string
	TargetSelectionRange lspRange
}

type lspDiagnostic struct {
	Range    lspRange
	Severity int
	Message  string
	Source   string
}

type lspTextEdit struct {
	Range   lspRange
	NewText string
}

type lspCompletionItem struct {
	Label      string
	Kind       int
	Detail     string
	InsertText string
	SortText   string
	TextEdit   *lspTextEdit
}

type lspDocumentEdit struct {
	TextDocument struct {
		URI string
	}
	Edits []lspTextEdit
}

type lspWorkspaceEdit struct {
	Changes         map[string][]lspTextEdit
	DocumentChanges []lspDocumentEdit
}

type lspResponse struct {
	Result json.RawMessage
	Error  *struct {
		Code    int
		Message string
	}
}

type lspClient struct {
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	writeMu       sync.Mutex
	pendingMu     sync.Mutex
	nextID        int
	pending       map[int]chan lspResponse
	done          chan struct{}
	doneOnce      sync.Once
	closeOnce     sync.Once
	root          string
	onDiagnostics func(uri string, diags []lspDiagnostic)
}

func pathToURI(path string) string {
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
}

func uriToPath(uri string) string {
	u, err := url.Parse(uri)
	if err == nil && u.Scheme == "file" {
		return filepath.FromSlash(u.Path)
	}
	return uri
}

func resolveGoLSPServer() (string, []string, bool) {
	if path, err := exec.LookPath("gopls"); err == nil && path != "" {
		return path, nil, true
	}
	if home, err := os.UserHomeDir(); err == nil {
		cand := filepath.Join(home, "go", "bin", "gopls")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand, nil, true
		}
	}
	return "", nil, false
}

func (c *lspClient) closeDone() {
	c.doneOnce.Do(func() { close(c.done) })
}

func (c *lspClient) writeMessage(msg any) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := fmt.Fprintf(c.stdin, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
		return err
	}
	_, err = c.stdin.Write(body)
	return err
}

func (c *lspClient) notify(method string, params any) error {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	return c.writeMessage(msg)
}

func (c *lspClient) request(method string, params any) (json.RawMessage, error) {
	ch := make(chan lspResponse, 1)
	c.pendingMu.Lock()
	c.nextID++
	id := c.nextID
	c.pending[id] = ch
	c.pendingMu.Unlock()
	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if err := c.writeMessage(msg); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, err
	}
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case resp := <-ch:
		if resp.Error != nil {
			return nil, errors.New(resp.Error.Message)
		}
		return resp.Result, nil
	case <-c.done:
		return nil, errors.New("language server closed")
	case <-timer.C:
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, fmt.Errorf("%s timed out", method)
	}
}

func (c *lspClient) readLoop(stdout io.Reader) {
	defer c.closeDone()
	reader := bufio.NewReader(stdout)
	for {
		length := 0
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			lower := strings.ToLower(line)
			if strings.HasPrefix(lower, "content-length:") {
				if n, err := strconv.Atoi(strings.TrimSpace(line[len("content-length:"):])); err == nil {
					length = n
				}
			}
		}
		if length <= 0 {
			continue
		}
		buf := make([]byte, length)
		if _, err := io.ReadFull(reader, buf); err != nil {
			return
		}
		var msg struct {
			ID     json.RawMessage
			Method string
			Params json.RawMessage
			Result json.RawMessage
			Error  *struct {
				Code    int
				Message string
			}
		}
		if err := json.Unmarshal(buf, &msg); err != nil {
			continue
		}
		if msg.Method != "" {
			if len(msg.ID) > 0 {
				c.handleServerRequest(msg.ID, msg.Method, msg.Params)
			} else if msg.Method == "textDocument/publishDiagnostics" && c.onDiagnostics != nil {
				var params struct {
					URI         string
					Diagnostics []lspDiagnostic
				}
				if json.Unmarshal(msg.Params, &params) == nil {
					c.onDiagnostics(params.URI, params.Diagnostics)
				}
			}
			continue
		}
		if len(msg.ID) > 0 {
			var id int
			if json.Unmarshal(msg.ID, &id) == nil {
				c.pendingMu.Lock()
				ch := c.pending[id]
				delete(c.pending, id)
				c.pendingMu.Unlock()
				if ch != nil {
					ch <- lspResponse{Result: msg.Result, Error: msg.Error}
				}
			}
		}
	}
}

func (c *lspClient) handleServerRequest(id json.RawMessage, method string, params json.RawMessage) {
	var result any
	switch method {
	case "workspace/configuration":
		var p struct {
			Items []struct{ Section string }
		}
		n := 0
		if json.Unmarshal(params, &p) == nil {
			n = len(p.Items)
		}
		out := make([]any, n)
		for i := range out {
			out[i] = map[string]any{}
		}
		result = out
	default:
		result = nil
	}
	_ = c.writeMessage(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (c *lspClient) close() {
	c.closeOnce.Do(func() {
		_ = c.notify("exit", nil)
		_ = c.stdin.Close()
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		_ = c.cmd.Wait()
		c.closeDone()
	})
}

func startLSP(root, command string, args []string, onDiagnostics func(string, []lspDiagnostic)) (*lspClient, error) {
	cmd := exec.Command(command, args...)
	cmd.Dir = root
	cmd.Stderr = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &lspClient{
		cmd: cmd, stdin: stdin, pending: map[int]chan lspResponse{},
		done: make(chan struct{}), root: root, onDiagnostics: onDiagnostics,
	}
	go c.readLoop(stdout)
	rootURI := pathToURI(root)
	params := map[string]any{
		"processId": os.Getpid(),
		"rootUri":   rootURI,
		"rootPath":  root,
		"workspaceFolders": []map[string]string{
			{"uri": rootURI, "name": filepath.Base(root)},
		},
		"capabilities": map[string]any{
			"workspace": map[string]any{"workspaceFolders": true},
			"textDocument": map[string]any{
				"synchronization": map[string]any{"didSave": true},
				"completion": map[string]any{
					"completionItem": map[string]any{"snippetSupport": false},
				},
				"hover":              map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"definition":         map[string]any{"linkSupport": false},
				"formatting":         map[string]any{"dynamicRegistration": false},
				"rename":             map[string]any{"prepareSupport": false},
				"publishDiagnostics": map[string]any{},
			},
		},
	}
	if _, err := c.request("initialize", params); err != nil {
		c.close()
		return nil, err
	}
	if err := c.notify("initialized", map[string]any{}); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func byteOffsetToLSPPosition(text string, offset int) lspPosition {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	line := 0
	lineStart := 0
	for i := 0; i < offset; i++ {
		if text[i] == '\n' {
			line++
			lineStart = i + 1
		}
	}
	col := 0
	for _, r := range text[lineStart:offset] {
		if r > 0xFFFF {
			col += 2
		} else {
			col++
		}
	}
	return lspPosition{Line: line, Character: col}
}

func lspPositionToByteOffset(text string, pos lspPosition) int {
	line := 0
	off := 0
	for line < pos.Line && off < len(text) {
		idx := strings.IndexByte(text[off:], '\n')
		if idx < 0 {
			return len(text)
		}
		off += idx + 1
		line++
	}
	col := 0
	for off < len(text) && col < pos.Character && text[off] != '\n' {
		r, size := utf8.DecodeRuneInString(text[off:])
		if size < 1 {
			size = 1
		}
		units := 1
		if r > 0xFFFF {
			units = 2
		}
		if col+units > pos.Character {
			break
		}
		col += units
		off += size
	}
	return off
}

func lspEditsToText(content string, edits []lspTextEdit) (string, bool) {
	type byteEdit struct {
		start, end int
		text       string
	}
	list := make([]byteEdit, 0, len(edits))
	for _, e := range edits {
		start := lspPositionToByteOffset(content, e.Range.Start)
		end := lspPositionToByteOffset(content, e.Range.End)
		if start > end {
			start, end = end, start
		}
		if start < 0 {
			start = 0
		}
		if end > len(content) {
			end = len(content)
		}
		list = append(list, byteEdit{start: start, end: end, text: e.NewText})
	}
	if len(list) == 0 {
		return content, false
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].start != list[j].start {
			return list[i].start > list[j].start
		}
		return list[i].end > list[j].end
	})
	out := content
	for _, e := range list {
		if e.start > len(out) || e.end > len(out) || e.start > e.end {
			continue
		}
		out = out[:e.start] + e.text + out[e.end:]
	}
	return out, out != content
}

func parseWorkspaceEdit(raw json.RawMessage) map[string][]lspTextEdit {
	var we lspWorkspaceEdit
	if json.Unmarshal(raw, &we) != nil {
		return nil
	}
	out := map[string][]lspTextEdit{}
	for uri, edits := range we.Changes {
		out[uriToPath(uri)] = append(out[uriToPath(uri)], edits...)
	}
	for _, dc := range we.DocumentChanges {
		if dc.TextDocument.URI != "" {
			path := uriToPath(dc.TextDocument.URI)
			out[path] = append(out[path], dc.Edits...)
		}
	}
	return out
}

func parseDefinitionResult(raw json.RawMessage) []lspLocation {
	var locs []lspLocation
	if json.Unmarshal(raw, &locs) == nil && len(locs) > 0 {
		return locs
	}
	var one lspLocation
	if json.Unmarshal(raw, &one) == nil && one.URI != "" {
		return []lspLocation{one}
	}
	var links []lspLocationLink
	if json.Unmarshal(raw, &links) == nil {
		for _, link := range links {
			if link.TargetURI != "" {
				locs = append(locs, lspLocation{URI: link.TargetURI, Range: link.TargetSelectionRange})
			}
		}
	}
	return locs
}

func parseHoverText(raw json.RawMessage) string {
	var hover struct{ Contents json.RawMessage }
	if json.Unmarshal(raw, &hover) != nil || len(hover.Contents) == 0 {
		return ""
	}
	var marked struct {
		Kind  string
		Value string
	}
	if json.Unmarshal(hover.Contents, &marked) == nil && marked.Value != "" {
		return strings.TrimSpace(marked.Value)
	}
	var plain string
	if json.Unmarshal(hover.Contents, &plain) == nil {
		return strings.TrimSpace(plain)
	}
	var list []json.RawMessage
	if json.Unmarshal(hover.Contents, &list) == nil {
		var parts []string
		for _, item := range list {
			if json.Unmarshal(item, &plain) == nil && plain != "" {
				parts = append(parts, plain)
				continue
			}
			if json.Unmarshal(item, &marked) == nil && marked.Value != "" {
				parts = append(parts, marked.Value)
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n\n"))
	}
	return strings.TrimSpace(string(hover.Contents))
}

func parseCompletionResult(raw json.RawMessage) []lspCompletionItem {
	var items []lspCompletionItem
	if json.Unmarshal(raw, &items) == nil && len(items) > 0 {
		return items
	}
	var list struct{ Items []lspCompletionItem }
	if json.Unmarshal(raw, &list) == nil {
		return list.Items
	}
	return nil
}

func lspDiagnosticsToProblems(path string, diags []lspDiagnostic) []problemEntry {
	out := make([]problemEntry, 0, len(diags))
	for _, d := range diags {
		sev := "error"
		switch d.Severity {
		case 2:
			sev = "warning"
		case 3:
			sev = "info"
		case 4:
			sev = "hint"
		}
		line := d.Range.Start.Line + 1
		col := d.Range.Start.Character + 1
		if line < 1 {
			line = 1
		}
		if col < 1 {
			col = 1
		}
		out = append(out, problemEntry{
			File: path, Line: line, Col: col,
			Message: strings.TrimSpace(d.Message), Severity: sev,
		})
	}
	return out
}

func mergeProblems(task []problemEntry, lsp map[string][]problemEntry) []problemEntry {
	out := make([]problemEntry, 0, len(task))
	out = append(out, task...)
	for _, list := range lsp {
		out = append(out, list...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		if out[i].Col != out[j].Col {
			return out[i].Col < out[j].Col
		}
		return out[i].Message < out[j].Message
	})
	return out
}

func formatGoFallback(content string) (string, bool) {
	out, err := format.Source([]byte(content))
	if err != nil {
		return content, false
	}
	return string(out), string(out) != content
}
