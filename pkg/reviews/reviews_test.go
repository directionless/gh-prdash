package reviews

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sample() Review {
	return Review{
		Engine: "claude", Persona: "security", PersonaRev: "abcdef123456", Model: "m1",
		Truncated: true, HeadSHA: "04980575fb75d5", Verdict: Yellow,
		Summary:   "uses: colons --- and\nnewlines",
		CreatedAt: time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC),
		Details:   "## Details\nfoo\n---\nbar\n",
	}
}

func TestMarshalParseRoundTrip(t *testing.T) {
	r := sample()
	got, err := Parse(r.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	r.Summary = "uses: colons --- and newlines"
	if got != r {
		t.Fatalf("got %+v\nwant %+v", got, r)
	}
}

func TestMarshalOmitsTruncatedWhenFalse(t *testing.T) {
	r := sample()
	r.Truncated = false
	if strings.Contains(string(r.Marshal()), "truncated") {
		t.Fatal("truncated written")
	}
}

func TestParseRejects(t *testing.T) {
	good := string(sample().Marshal())
	cases := map[string]string{
		"no frontmatter": "just text\n",
		"unterminated":   "---\nengine: x\nverdict: green\n",
		"bad created_at": strings.Replace(good, "2026-12-18T10:00:00Z", "yesterday", 1),
		"bad verdict":    strings.Replace(good, "verdict: yellow", "verdict: purple", 1),
	}
	for name, in := range cases {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestSplitFrontmatterNone(t *testing.T) {
	f, body, err := SplitFrontmatter([]byte("hello\n"))
	if err != nil || len(f) != 0 || body != "hello\n" {
		t.Fatalf("got %v %q %v", f, body, err)
	}
}

func TestWorseFirst(t *testing.T) {
	if !(WorseFirst(Red) < WorseFirst(Unknown) && WorseFirst(Unknown) < WorseFirst(Yellow) && WorseFirst(Yellow) < WorseFirst(Green)) {
		t.Fatal("bad ordering")
	}
}

func TestPath(t *testing.T) {
	got := Path(PRKey{"github.com", "osquery", "osquery", 9438}, "claude", "security", "04980575fb75d5")
	want := "reviews/github.com/osquery/osquery/9438/claude-security-04980575.md"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got := Path(PRKey{"h", "o", "r", 1}, "e", "p", "abc"); got != "reviews/h/o/r/1/e-p-abc.md" {
		t.Fatalf("short sha: %q", got)
	}
}

func TestStripControl(t *testing.T) {
	in := "a\x1b[2Jb\x07c\r\nd\te\u009bf\x7f"
	if got, want := StripControl(in), "a[2Jbc d\tef"; got != want {
		t.Errorf("StripControl(%q) = %q, want %q", in, got, want)
	}
}

func TestParseOutput(t *testing.T) {
	tests := []struct {
		name, in         string
		v                Verdict
		summary, details string
	}{
		{"clean", "VERDICT: green\nSUMMARY: all good\n\n## Details\nlooks fine\n", Green, "all good", "looks fine"},
		{"preamble", "Thinking...\nsome text\nVERDICT: red\nSUMMARY: bad\n## Details\nwhy", Red, "bad", "why"},
		{"case", "verdict: Green\nsummary: ok\n## Details\nd", Green, "ok", "d"},
		{"bold", "**VERDICT:** red\n**SUMMARY:** x\n## Details\nd", Red, "x", "d"},
		{"no details", "VERDICT: yellow\nSUMMARY: s\nrest of it\nmore\n", Yellow, "s", "rest of it\nmore"},
		{"bad verdict", "VERDICT: purple\nSUMMARY: s\n", Unknown, "", "VERDICT: purple\nSUMMARY: s\n"},
		{"no summary", "VERDICT: green\nnothing\n", Unknown, "", "VERDICT: green\nnothing\n"},
		{"empty", "", Unknown, "", ""},
		{"escapes", "VERDICT: green\nSUMMARY: \x1b]0;pwned\x07ok \x1b[31mred\x1b[0m\u009b2J\tdone\n## Details\nd", Green, "]0;pwnedok [31mred[0m2J\tdone", "d"},
		{"only escapes", "VERDICT: green\nSUMMARY: \x1b\x07\nSUMMARY: real\n", Green, "real", ""},
	}
	for _, tt := range tests {
		v, s, d := ParseOutput(tt.in)
		if v != tt.v || s != tt.summary || d != tt.details {
			t.Errorf("%s: got %q %q %q; want %q %q %q", tt.name, v, s, d, tt.v, tt.summary, tt.details)
		}
	}
}

func TestReadTree(t *testing.T) {
	root := t.TempDir()
	write := func(k PRKey, name, content string) {
		t.Helper()
		dir := filepath.Join(root, filepath.FromSlash(k.Dir()))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	k1 := PRKey{"github.com", "o", "r", 1}
	k2 := PRKey{"github.com", "o", "r", 22}
	r := sample()
	write(k1, "a.md", string(r.Marshal()))
	write(k1, "b.md", string(r.Marshal()))
	write(k1, "garbage.md", "nope")
	write(k1, "notes.txt", "ignored")
	write(k2, "c.md", string(r.Marshal()))

	got, errs := ReadTree(root)
	if len(got) != 2 || len(got[k1]) != 2 || len(got[k2]) != 1 {
		t.Fatalf("got %v", got)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "garbage.md") {
		t.Fatalf("errs: %v", errs)
	}
	if got, errs := ReadTree(t.TempDir()); len(got) != 0 || len(errs) != 0 {
		t.Fatalf("empty root: %v %v", got, errs)
	}
}
