package fstools

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditFileKeepsLineEnds(t *testing.T) {
	const memory = "# Memory\r\n\r\n## Important Notes\r\n\r\n(Things to remember)\r\n"
	tests := []struct {
		name                  string
		content, old, new     string
		want                  string // empty means that the edit is refused
		added, removed, error string
	}{
		{
			name: "several lines in a CRLF file", content: memory,
			old: "## Important Notes\n\n(Things to remember)", new: "## Important Notes\n\n- likes tea\n- has a cat",
			want:    "# Memory\r\n\r\n## Important Notes\r\n\r\n- likes tea\r\n- has a cat\r\n",
			removed: "(Things to remember)", added: "- likes tea|- has a cat",
		},
		{
			name: "one line becomes two in a CRLF file", content: memory,
			old: "(Things to remember)", new: "(Things to remember)\n- likes tea",
			want: strings.Replace(memory, "remember)\r\n", "remember)\r\n- likes tea\r\n", 1), added: "- likes tea",
		},
		{
			name: "CRLF text in a CRLF file", content: memory,
			old: "Notes\r\n\r\n(Things", new: "Notes\r\n(Things",
			want: "# Memory\r\n\r\n## Important Notes\r\n(Things to remember)\r\n", removed: "",
		},
		{
			name: "CRLF text in an LF file", content: "a\nb\nc\n",
			old: "a\r\nb", new: "a\r\nx\r\nb", want: "a\nx\nb\nc\n", added: "x",
		},
		{
			name: "one line becomes two in an LF file", content: "a\nb\n",
			old: "a", new: "a\r\nx", want: "a\nx\nb\n", added: "x",
		},
		{
			name: "text starts with a line end", content: "a\r\nb\r\n",
			old: "\nb", new: "\nx\nb", want: "a\r\nx\r\nb\r\n", added: "x",
		},
		{
			name: "text ends with a line end", content: "a\r\nb\r\nc\r\n",
			old: "b\n", new: "b\nx\n", want: "a\r\nb\r\nx\r\nc\r\n", added: "x",
		},
		{
			name: "text ends in the middle of a line end", content: "a\r\nb\r\n",
			old: "a\r", new: "x\r", want: "x\r\nb\r\n", removed: "a", added: "x",
		},
		{
			name: "a line is removed", content: "a\r\nb\r\nc\r\n",
			old: "b\n", new: "", want: "a\r\nc\r\n", removed: "b",
		},
		{
			name: "no line end at the end of the file", content: "a\r\nb",
			old: "a\nb", new: "a\nb\nc", want: "a\r\nb\r\nc", added: "c",
		},
		{
			name: "mixed file, place with CRLF", content: "a\nb\nc\r\nd\r\ne\n",
			old: "c\nd", new: "c\nx\nd", want: "a\nb\nc\r\nx\r\nd\r\ne\n", added: "x",
		},
		{
			name: "mixed file, place with LF", content: "a\r\nb\r\nc\nd\ne\r\n",
			old: "c\nd", new: "c\nx\nd", want: "a\r\nb\r\nc\nx\nd\ne\r\n", added: "x",
		},
		{
			name: "mixed file, one line with CRLF", content: "a\nb\r\nc\n",
			old: "b", new: "b\nx", want: "a\nb\r\nx\r\nc\n", added: "x",
		},
		{
			name: "mixed file, last line without a line end", content: "a\nb\r\nc",
			old: "c", new: "c\nx", want: "a\nb\r\nc\r\nx", added: "x",
		},
		{
			// This is what 0.1.74 could leave behind: one LF line in a CRLF file.
			name: "mixed place keeps the lines that stay", content: "a\r\nb\nc\r\nd\r\n",
			old: "a\nb\nc\nd", new: "a\nb\nx\nd", want: "a\r\nb\nx\r\nd\r\n", removed: "c", added: "x",
		},
		{
			name: "the exact text comes first", content: "a\r\nb\r\na\nb\n",
			old: "a\nb", new: "a\nx", want: "a\r\nb\r\na\nx\n", removed: "b", added: "x",
		},
		{
			name: "a line end alone is no line end", content: "a\rb\r\nc\r\n",
			old: "a\rb\nc", new: "a\rb\nx", want: "a\rb\r\nx\r\n", removed: "c", added: "x",
		},
		{name: "two places in a CRLF file", content: "a\r\nb\r\n-\r\na\r\nb\r\n", old: "a\nb", new: "x", error: "2 times"},
		{name: "two exact places", content: "a\nb\na\nb\n", old: "a\nb", new: "x", error: "2 times"},
		{name: "another indent", content: "a\r\n  b\r\n", old: "a\nb", new: "x", error: "not found"},
		{name: "a tab for spaces", content: "a\r\n\tb\r\n", old: "a\n  b", new: "x", error: "not found"},
		{name: "a space at the end of the line", content: "a \r\nb\r\n", old: "a\nb", new: "x", error: "not found"},
		{name: "other letters", content: "A\r\nb\r\n", old: "a\nb", new: "x", error: "not found"},
		{name: "an empty line less", content: "a\r\n\r\nb\r\n", old: "a\nb", new: "x", error: "not found"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "file.md")
			if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			result := NewEditFileTool("", false).Execute(context.Background(), map[string]any{
				"path": path, "old_text": test.old, "new_text": test.new,
			})
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if test.error != "" {
				if !result.IsError || !strings.Contains(result.ForLLM, test.error) || string(data) != test.content {
					t.Errorf("result = %q, file = %q; want an error with %q and the same file", result.ForLLM, data, test.error)
				}
				return
			}
			if result.IsError || string(data) != test.want {
				t.Fatalf("result = %q\nfile = %q\nwant = %q", result.ForLLM, data, test.want)
			}
			var added, removed []string
			for _, line := range strings.Split(result.ForUser, "\n") {
				line = strings.TrimSuffix(line, "\r")
				if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") {
					continue
				}
				if text, ok := strings.CutPrefix(line, "+"); ok {
					added = append(added, text)
				} else if text, ok := strings.CutPrefix(line, "-"); ok {
					removed = append(removed, text)
				}
			}
			if !strings.HasSuffix(test.content, "\n") || test.old == "Notes\r\n\r\n(Things" {
				return // the end of the file, or an empty line, is in the lines as well
			}
			if strings.Join(added, "|") != test.added || strings.Join(removed, "|") != test.removed {
				t.Errorf("shown as added: %q, removed: %q, want %q and %q", added, removed, test.added, test.removed)
			}
		})
	}
}

// Only the line ends differ: the file stays as it is, and the model must not think that it
// has changed something.
func TestEditFileThatChangesNothing(t *testing.T) {
	tests := map[string][3]string{
		"to LF":               {"a\r\nb\r\n", "a\r\nb", "a\nb"},
		"to CRLF":             {"a\nb\n", "a\nb", "a\r\nb"},
		"without exact match": {"a\r\nb\r\n", "a\nb", "a\nb"},
		"the same text":       {"a\r\nb\r\n", "b", "b"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "file.md")
			if err := os.WriteFile(path, []byte(test[0]), 0o600); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			result := NewEditFileTool("", false).Execute(context.Background(), map[string]any{
				"path": path, "old_text": test[1], "new_text": test[2],
			})
			after, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if data, _ := os.ReadFile(path); string(data) != test[0] || !os.SameFile(before, after) {
				t.Errorf("the file was written: %q", data)
			}
			text := result.ForLLM + result.ForUser
			if strings.Contains(text, "File edited") || !strings.Contains(text, "not changed") || !strings.Contains(text, "line endings") {
				t.Errorf("result = %q", text)
			}
		})
	}
}

// Many small files, with every mix of line ends and places that start or end anywhere.
func TestReplaceEditContentKeepsTheRest(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	pick := func(parts ...string) string {
		var text strings.Builder
		for range random.IntN(7) {
			text.WriteString(parts[random.IntN(len(parts))])
		}
		return text.String()
	}
	edited := 0
	for range 200000 {
		var text string
		ends := [][]string{{lf}, {crlf}, {lf, crlf}}[random.IntN(3)]
		text = pick(append(ends, "a", "b", "ç")...)
		from := random.IntN(len(text) + 1)
		oldText := text[from : from+random.IntN(len(text)-from+1)]
		if random.IntN(2) == 0 {
			oldText = withLF(oldText)
		}
		newText := pick(lf, crlf, "a", "b", "ç")
		result, err := replaceEditContent([]byte(text), oldText, newText)
		if err != nil {
			continue
		}
		edited++
		got := string(result)
		if strings.Contains(text, lf) && len(ends) == 1 && strings.Count(got, crlf) != strings.Count(got, lf)*(len(ends[0])-1) {
			t.Fatalf("%q: %q -> %q gives other line ends: %q", text, oldText, newText, got)
		}
		start, end, _ := findEditPlace(text, oldText)
		before, after := strings.TrimSuffix(text[:start], "\r"), strings.TrimPrefix(text[end:], lf)
		if !strings.HasPrefix(got, before) || !strings.HasSuffix(got, after) {
			t.Fatalf("%q: %q -> %q changes the rest: %q", text, oldText, newText, got)
		}
		if want := withLF(text[:start] + newText + text[end:]); strings.ReplaceAll(withLF(got), "\r", "") != strings.ReplaceAll(want, "\r", "") {
			t.Fatalf("%q: %q -> %q = %q, want the text %q", text, oldText, newText, got, want)
		}
	}
	if edited < 50000 {
		t.Errorf("only %d edits", edited)
	}
}
