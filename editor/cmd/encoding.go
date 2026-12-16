package main

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"
)

func normalizeLineEndings(text string) (string, string) {
	if strings.Contains(text, "\r\n") {
		text = strings.ReplaceAll(text, "\r\n", "\n")
		text = strings.ReplaceAll(text, "\r", "\n")
		return text, "CRLF"
	}
	if strings.Contains(text, "\r") {
		text = strings.ReplaceAll(text, "\r", "\n")
		return text, "CR"
	}
	return text, "LF"
}

func applyLineEnding(text, ending string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	switch ending {
	case "CRLF":
		return strings.ReplaceAll(text, "\n", "\r\n")
	case "CR":
		return strings.ReplaceAll(text, "\n", "\r")
	default:
		return text
	}
}

func detectEncoding(data []byte) string {
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		return "UTF-8 BOM"
	}
	if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE {
		return "UTF-16LE"
	}
	if len(data) >= 2 && data[0] == 0xFE && data[1] == 0xFF {
		return "UTF-16BE"
	}
	return "UTF-8"
}

func decodeUTF16(data []byte, bigEndian bool) string {
	if len(data)%2 != 0 {
		data = data[:len(data)-1]
	}
	units := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		if bigEndian {
			units = append(units, binary.BigEndian.Uint16(data[i:]))
		} else {
			units = append(units, binary.LittleEndian.Uint16(data[i:]))
		}
	}
	return string(utf16.Decode(units))
}

func encodeUTF16(text string, bigEndian bool, bom bool) []byte {
	units := utf16.Encode([]rune(text))
	out := make([]byte, 0, len(units)*2+2)
	if bom {
		if bigEndian {
			out = append(out, 0xFE, 0xFF)
		} else {
			out = append(out, 0xFF, 0xFE)
		}
	}
	for _, u := range units {
		var b [2]byte
		if bigEndian {
			binary.BigEndian.PutUint16(b[:], u)
		} else {
			binary.LittleEndian.PutUint16(b[:], u)
		}
		out = append(out, b[0], b[1])
	}
	return out
}

func decodeTextFile(data []byte) (text, encoding, lineEnding string, binary bool) {
	encoding = detectEncoding(data)
	switch encoding {
	case "UTF-8 BOM":
		data = data[3:]
	case "UTF-16LE":
		data = data[2:]
		text = decodeUTF16(data, false)
		if strings.IndexByte(text, 0) >= 0 {
			binary = true
		}
		text, lineEnding = normalizeLineEndings(text)
		return text, encoding, lineEnding, binary
	case "UTF-16BE":
		data = data[2:]
		text = decodeUTF16(data, true)
		if strings.IndexByte(text, 0) >= 0 {
			binary = true
		}
		text, lineEnding = normalizeLineEndings(text)
		return text, encoding, lineEnding, binary
	}
	if strings.IndexByte(string(data), 0) >= 0 {
		return "", encoding, "LF", true
	}
	text = string(data)
	text, lineEnding = normalizeLineEndings(text)
	return text, encoding, lineEnding, false
}

func encodeTextFile(text, encoding, lineEnding string) []byte {
	if encoding == "" {
		encoding = "UTF-8"
	}
	if lineEnding == "" {
		lineEnding = "LF"
	}
	text = applyLineEnding(text, lineEnding)
	switch encoding {
	case "UTF-16LE":
		return encodeUTF16(text, false, true)
	case "UTF-16BE":
		return encodeUTF16(text, true, true)
	case "UTF-8 BOM":
		return append([]byte{0xEF, 0xBB, 0xBF}, []byte(text)...)
	default:
		return []byte(text)
	}
}

func effectiveEncoding(tab *editorTab) string {
	if tab == nil || tab.Encoding == "" {
		return "UTF-8"
	}
	return tab.Encoding
}

func effectiveLineEnding(tab *editorTab) string {
	if tab == nil || tab.LineEnding == "" {
		return "LF"
	}
	return tab.LineEnding
}
