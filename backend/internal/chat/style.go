package chat

import (
	"strings"
	"unicode"
)

// FormatAssistantProse enforces the assistant writing style on natural-language
// prose while preserving code blocks, inline code, and technical identifiers.
//
// Scope: only prose outside ``` fences and `inline code` is normalized. This
// avoids corrupting code, JSON, dataset IDs, model names, or numeric values.
//
// Rules applied to prose:
//   - Remove decorative symbols and emojis (checkmarks, stars, etc.) without
//     touching ordinary text or ASCII punctuation.
//   - Replace em dash (U+2014) and en dash (U+2013) with a comma, period, or
//     ordinary hyphen where grammatically appropriate. Technical hyphens in
//     identifiers such as muse-spark-816b, full_scan_threshold, or 512-d use
//     plain ASCII hyphen and are preserved.
func FormatAssistantProse(s string) string {
	if s == "" {
		return s
	}
	// Split by fenced code blocks first, then by inline code within prose.
	fenced := splitByDelimiter(s, "```")
	for i, seg := range fenced {
		if i%2 == 1 {
			// Inside ``` fence: preserve verbatim.
			continue
		}
		// Outside fence: handle inline `code`.
		inline := splitByDelimiter(seg, "`")
		for j, p := range inline {
			if j%2 == 1 {
				continue
			}
			inline[j] = formatProseSegment(p)
		}
		fenced[i] = strings.Join(inline, "`")
	}
	return strings.Join(fenced, "```")
}

func splitByDelimiter(s, delim string) []string {
	// strings.Split preserves empty segments and is fence-aware enough for
	// our use case (even indices are outside, odd are inside).
	return strings.Split(s, delim)
}

func formatProseSegment(s string) string {
	if s == "" {
		return s
	}
	// Normalize em dash and en dash in prose only.
	// Common editorial uses: "word — word" or "word – word" between clauses
	// should become ", " rather than a long dash. Ranges like "10–20" or
	// parenthetical dashes without spaces should become a plain hyphen.
	s = strings.ReplaceAll(s, " — ", ", ")
	s = strings.ReplaceAll(s, " – ", ", ")
	// Handle cases where only one side has a space.
	s = strings.ReplaceAll(s, " —", ",")
	s = strings.ReplaceAll(s, "— ", ", ")
	s = strings.ReplaceAll(s, " –", ",")
	s = strings.ReplaceAll(s, "– ", ", ")
	// Any remaining em/en dash becomes a plain hyphen.
	s = strings.ReplaceAll(s, "\u2014", "-")
	s = strings.ReplaceAll(s, "\u2013", "-")

	// Remove decorative symbols and emojis outside code.
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if isDecorativeRune(r) {
			// Drop the rune. We will clean up spacing afterwards.
			continue
		}
		b.WriteRune(r)
	}
	s = b.String()

	// Clean up artifacts from removal:
	// - Collapse double spaces that may appear after dropping symbols, but
	//   preserve line breaks and intentional indentation.
	s = collapseSpacesPreserveNewlines(s)
	// - Trim trailing commas left by dash replacement at line ends is not
	//   needed; keep simple.
	return s
}

func isDecorativeRune(r rune) bool {
	// Variation selectors and zero-width joiners used in emoji sequences.
	if r == 0xFE0F || r == 0xFE0E || r == 0x200D || r == 0x200C {
		return true
	}
	// Emoji and symbol blocks that are decorative in assistant prose.
	// Intentionally narrow: letters, numbers, common punctuation, and ASCII
	// hyphen/underscore are never stripped.
	switch {
	case r >= 0x2600 && r <= 0x27BF: // Misc symbols, dingbats, arrows
		return true
	case r >= 0x1F300 && r <= 0x1F5FF: // Symbols and pictographs
		return true
	case r >= 0x1F600 && r <= 0x1F64F: // Emoticons
		return true
	case r >= 0x1F680 && r <= 0x1F6FF: // Transport and map
		return true
	case r >= 0x1F700 && r <= 0x1F77F: // Alchemical
		return true
	case r >= 0x1F780 && r <= 0x1F7FF: // Geometric extended
		return true
	case r >= 0x1F800 && r <= 0x1F8FF: // Supplemental arrows
		return true
	case r >= 0x1F900 && r <= 0x1F9FF: // Supplemental symbols
		return true
	case r >= 0x1FA00 && r <= 0x1FAFF: // Chess etc.
		return true
	case r >= 0x1F1E6 && r <= 0x1F1FF: // Regional flags
		return true
	case r >= 0x2300 && r <= 0x23FF: // Misc technical (includes some stars)
		return true
	case r >= 0x2B50 && r <= 0x2B55: // Stars
		return true
	}
	// Explicit common decorative runes that fall outside the above but are
	// frequently used as status icons.
	switch r {
	case '✓', '✔', '✕', '✗', '✘', '★', '☆', '✅', '❌', '⭐', '✨', '🔥', '💡', '📌', '🎯':
		return true
	}
	// Keep everything else, including letters with diacritics, numbers, and
	// standard punctuation. We do not strip by unicode.IsSymbol to avoid
	// touching math or currency symbols that may appear in prose.
	_ = unicode.IsPrint // keep import used
	return false
}

func collapseSpacesPreserveNewlines(s string) string {
	// Collapse runs of spaces/tabs outside newlines without touching line
	// structure. This prevents "word  word" after emoji removal.
	var b strings.Builder
	b.Grow(len(s))
	inSpaces := false
	for _, r := range s {
		if r == '\n' || r == '\r' {
			b.WriteRune(r)
			inSpaces = false
			continue
		}
		if r == ' ' || r == '\t' {
			if !inSpaces {
				b.WriteRune(' ')
			}
			inSpaces = true
			continue
		}
		b.WriteRune(r)
		inSpaces = false
	}
	res := b.String()
	// Trim trailing/leading spaces per line but keep overall leading/trailing
	// newlines minimal. Simpler: trim overall and preserve internal newlines.
	// We do not aggressively trim each line to avoid altering markdown.
	return strings.TrimSpace(res) + preserveTrailingNewline(s, res)
}

func preserveTrailingNewline(orig, res string) string {
	if strings.HasSuffix(orig, "\n") && !strings.HasSuffix(res, "\n") {
		return "\n"
	}
	return ""
}
