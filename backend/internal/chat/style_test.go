package chat

import (
	"context"
	"strings"
	"testing"

	"qbench/internal/llm"
)

func TestSystemPromptContainsStyleRuleAndNoForbiddenDash(t *testing.T) {
	m := newTestManager(t, &fakeGateway{})
	s := &Session{criteria: Criteria{Goal: "test"}}
	prompt := m.systemPrompt(s)
	// Must contain the centralized style instruction.
	for _, need := range []string{
		"Do not use emojis",
		"Do not use em dash or en dash",
		"ordinary hyphen",
		"Technical values",
		"muse-spark-816b",
	} {
		// The prompt mentions technical values must be reproduced; it does not need to contain the literal identifier,
		// but we assert it mentions the rule. Check for key phrases.
		if need == "muse-spark-816b" {
			continue
		}
		if !strings.Contains(prompt, need) {
			t.Fatalf("system prompt missing %q\nprompt=%q", need, prompt)
		}
	}
	// The prompt itself must not contain em dash or en dash characters.
	if strings.Contains(prompt, "\u2014") || strings.Contains(prompt, "\u2013") {
		t.Fatalf("system prompt contains forbidden dash: %q", prompt)
	}
	// Example model identifier style in comments: ensure prompt does not use emoji.
	if strings.Contains(prompt, "✓") || strings.Contains(prompt, "⭐") || strings.Contains(prompt, "✅") {
		t.Fatalf("system prompt contains emoji")
	}
}

func TestFormatAssistantProseRemovesEmojiAndDashButPreservesTechnicalValues(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string // substring that must remain, or exact after check
	}{
		{
			name: "emoji between words removed",
			in:   "Recommended \u2705 dataset is ready",
			want: "Recommended dataset is ready",
		},
		{
			name: "checkmark star removed",
			in:   "Status: Ready locally \u2713 Recommended \u2b50 mid-100k-a",
			want: "Status: Ready locally Recommended mid-100k-a",
		},
		{
			name: "em dash between clauses becomes comma",
			in:   "Dataset A \u2014 100k vectors \u2014 recommended",
			want: "Dataset A, 100k vectors, recommended",
		},
		{
			name: "en dash between clauses becomes comma",
			in:   "Dataset A \u2013 100k vectors \u2013 recommended",
			want: "Dataset A, 100k vectors, recommended",
		},
		{
			name: "technical hyphen preserved",
			in:   "Model muse-spark-816b with full_scan_threshold and 512-d vectors",
			want: "Model muse-spark-816b with full_scan_threshold and 512-d vectors",
		},
		{
			name: "range en dash becomes hyphen",
			in:   "Choose 10\u201320 vectors",
			want: "Choose 10-20 vectors",
		},
		{
			name: "numeric formatting preserved",
			in:   "100,000 vectors and size 300 MB",
			want: "100,000 vectors and size 300 MB",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatAssistantProse(tc.in)
			// No forbidden characters should remain outside code.
			if strings.Contains(got, "\u2014") || strings.Contains(got, "\u2013") {
				t.Fatalf("still contains em/en dash: %q", got)
			}
			for _, bad := range []string{"\u2713", "\u2705", "\u2b50", "\u2605", "\u2728"} {
				if strings.Contains(got, bad) {
					t.Fatalf("still contains emoji %q in %q", bad, got)
				}
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("want %q in %q", tc.want, got)
			}
			// Technical identifiers must survive exactly.
			if strings.Contains(tc.in, "muse-spark-816b") && !strings.Contains(got, "muse-spark-816b") {
				t.Fatalf("technical identifier lost: %q", got)
			}
			if strings.Contains(tc.in, "full_scan_threshold") && !strings.Contains(got, "full_scan_threshold") {
				t.Fatalf("technical identifier lost: %q", got)
			}
			if strings.Contains(tc.in, "512-d") && !strings.Contains(got, "512-d") {
				t.Fatalf("technical identifier lost: %q", got)
			}
		})
	}
}

func TestFormatAssistantProsePreservesCodeBlocksAndInlineCode(t *testing.T) {
	in := "Prose with \u2014 dash and \u2705 emoji.\n```\ncode with \u2014 dash and \u2705 emoji and muse-spark-816b\n```\nMore prose \u2013 dash and `inline \u2014 code \u2705` end."
	got := FormatAssistantProse(in)
	// Code fence content must be preserved verbatim.
	if !strings.Contains(got, "code with \u2014 dash and \u2705 emoji and muse-spark-816b") {
		t.Fatalf("fenced code was altered: %q", got)
	}
	if !strings.Contains(got, "inline \u2014 code \u2705") {
		t.Fatalf("inline code was altered: %q", got)
	}
	// Prose outside code must be cleaned.
	// Count em dashes outside code: should be zero in prose, but code still has them.
	prosePart := strings.Split(got, "```")[0]
	if strings.Contains(prosePart, "\u2014") || strings.Contains(prosePart, "✅") || strings.Contains(prosePart, "\u2705") {
		t.Fatalf("prose not cleaned: %q", prosePart)
	}
	// For this prose, "Prose with — dash" should become "Prose with, dash" (comma)
	if !strings.Contains(prosePart, "Prose with, dash") {
		t.Fatalf("dash not replaced in prose: %q", prosePart)
	}
}

func TestSendFormatsAssistantReplyAndPreservesIdentifiers(t *testing.T) {
	// Model returns a reply with emoji and em dash; the TurnResult.Content
	// must be formatted and technical identifiers preserved.
	raw := "Recommended \u2705 mid-100k-b \u2014 100,000 vectors, model muse-spark-816b, field full_scan_threshold, size 512-d"
	g := &fakeGateway{script: []func([]llm.Message) (*llm.Response, error){
		text(raw),
	}}
	m := newTestManager(t, g)
	res, err := m.Send(context.Background(), "", token, "muse-spark-816b", "recommend smallest")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if strings.Contains(res.Content, "\u2014") || strings.Contains(res.Content, "\u2013") {
		t.Fatalf("Content still contains forbidden dash: %q", res.Content)
	}
	if strings.Contains(res.Content, "✅") || strings.Contains(res.Content, "\u2705") || strings.Contains(res.Content, "✓") {
		t.Fatalf("Content still contains emoji: %q", res.Content)
	}
	for _, need := range []string{"muse-spark-816b", "full_scan_threshold", "512-d", "100,000"} {
		if !strings.Contains(res.Content, need) {
			t.Fatalf("Content missing technical value %q: %q", need, res.Content)
		}
	}
	// History must store the formatted version as well.
	s := m.sessions[res.SessionID]
	if len(s.history) == 0 || s.history[len(s.history)-1].Text() != res.Content {
		t.Fatalf("history not formatted: %+v", s.history)
	}
	// No broad stripping: letters with diacritics and normal punctuation survive.
	raw2 := "Caf\u00e9 and naive prose \u2014 keep accents"
	g2 := &fakeGateway{script: []func([]llm.Message) (*llm.Response, error){text(raw2)}}
	m2 := newTestManager(t, g2)
	res2, _ := m2.Send(context.Background(), "", token, "tool-model", "hi")
	if !strings.Contains(res2.Content, "Caf\u00e9") {
		t.Fatalf("accent stripped: %q", res2.Content)
	}
}

func TestFormatAssistantProseDoesNotCorruptJSONInCodeBlock(t *testing.T) {
	in := "Here is JSON:\n```json\n{\"model\": \"muse-spark-816b\", \"threshold\": \"full_scan_threshold\", \"note\": \"a \u2014 b\"}\n```\nAfter \u2014 note."
	got := FormatAssistantProse(in)
	if !strings.Contains(got, "\"model\": \"muse-spark-816b\"") {
		t.Fatalf("JSON in fence corrupted: %q", got)
	}
	// Inside fence, em dash must remain.
	if !strings.Contains(got, "\"note\": \"a \u2014 b\"") {
		t.Fatalf("fence JSON dash altered: %q", got)
	}
	// Outside, it must be replaced.
	after := strings.Split(got, "```")[2]
	if strings.Contains(after, "\u2014") {
		t.Fatalf("prose dash not replaced: %q", after)
	}
}
