package main

// completionPrefixAt returns the identifier being typed immediately before
// offset, for filtering IntelliSense items and replacing it on accept.
func completionPrefixAt(text string, offset int) string {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	isWord := func(b byte) bool {
		return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
	}
	start := offset
	for start > 0 && isWord(text[start-1]) {
		start--
	}
	return text[start:offset]
}

func lineIndentAt(text string, start int) string {
	end := start
	for end < len(text) && (text[end] == ' ' || text[end] == '\t') {
		end++
	}
	return text[start:end]
}

// deleteLineAt removes the line under caret and returns the new text and caret.
func deleteLineAt(text string, caret int) (string, int, bool) {
	if text == "" {
		return text, caret, false
	}
	_, start, end := lineBoundsAt(text, caret)
	if start >= len(text) {
		if start > 0 && text[start-1] == '\n' {
			out := text[:start-1] + text[start:]
			return out, len(out), true
		}
		return text, caret, false
	}
	hasNL := end < len(text) && text[end] == '\n'
	cutStart, cutEnd := start, end
	if hasNL {
		cutEnd = end + 1
	} else if start > 0 {
		cutStart = start - 1
	}
	out := text[:cutStart] + text[cutEnd:]
	newCaret := cutStart
	if newCaret > len(out) {
		newCaret = len(out)
	}
	return out, newCaret, true
}

// insertNewLine inserts a blank line above or below the caret's line, keeping
// its indentation, and moves the caret onto the new line.
func insertNewLine(text string, caret int, above bool) (string, int, bool) {
	_, start, end := lineBoundsAt(text, caret)
	indent := lineIndentAt(text, start)
	if above {
		out := text[:start] + indent + "\n" + text[start:]
		return out, start + len(indent), true
	}
	out := text[:end] + "\n" + indent + text[end:]
	return out, end + 1 + len(indent), true
}

func selectLineAt(text string, caret int) (int, int) {
	_, start, end := lineBoundsAt(text, caret)
	if end < len(text) && text[end] == '\n' {
		end++
	}
	return start, end
}

// completionPopupHeight sizes the IntelliSense popup to its rows, capped at a
// scrollable maximum so a short list does not leave a large empty card.
func completionPopupHeight(count int) float64 {
	if count < 0 {
		count = 0
	}
	rowsH := count * 46
	if rowsH > 184 {
		rowsH = 184
	}
	return float64(36 + 1 + 28 + 1 + rowsH + 8)
}
