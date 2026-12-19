package assistant

import (
	"archive/zip"
	"bytes"
	"os"
	"strings"
	"testing"
)

type zipEntry struct {
	name    string
	content []byte
	mode    os.FileMode
}

func makeSkillZip(t *testing.T, entries []zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		if entry.mode != 0 {
			header.SetMode(entry.mode)
		}
		writer, err := w.CreateHeader(header)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", entry.name, err)
		}
		if _, err := writer.Write(entry.content); err != nil {
			t.Fatalf("write zip entry %s: %v", entry.name, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func validSkillMarkdown() []byte {
	return []byte("---\nname: checkout\ndescription: \"  Checkout troubleshooting  \"\nlicense: MIT\nallowed-tools: Bash\n---\n\n# Title\n\nSteps\n")
}

func requireSkillError(t *testing.T, err error, substr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error containing %q, got nil", substr)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Fatalf("error = %q, want substring %q", err.Error(), substr)
	}
}

func TestParseSkillMarkdown(t *testing.T) {
	bundle, err := ParseSkillMarkdown(validSkillMarkdown())
	if err != nil {
		t.Fatalf("ParseSkillMarkdown: %v", err)
	}
	if bundle.Name != "checkout" {
		t.Errorf("name = %q, want checkout", bundle.Name)
	}
	if bundle.Description != "Checkout troubleshooting" {
		t.Errorf("description = %q, want trimmed description", bundle.Description)
	}
	if bundle.Body != "# Title\n\nSteps" {
		t.Errorf("body = %q", bundle.Body)
	}
	if len(bundle.Files) != 0 {
		t.Errorf("files = %+v, want none", bundle.Files)
	}
}

func TestParseSkillMarkdownRejectsBadInput(t *testing.T) {
	cases := []struct {
		name   string
		md     string
		substr string
	}{
		{"no front matter", "# just a body", "front matter"},
		{"missing closing", "---\nname: checkout\ndescription: x\n# body", "closing"},
		{"bad yaml", "---\nname: [unclosed\ndescription: x\n---\nbody", "invalid YAML"},
		{"missing name", "---\ndescription: x\n---\nbody", "name is required"},
		{"missing description", "---\nname: checkout\n---\nbody", "description is required"},
		{"uppercase name", "---\nname: Checkout\ndescription: x\n---\nbody", "invalid skill name"},
		{"leading hyphen", "---\nname: -checkout\ndescription: x\n---\nbody", "invalid skill name"},
		{"trailing hyphen", "---\nname: checkout-\ndescription: x\n---\nbody", "invalid skill name"},
		{"underscore", "---\nname: check_out\ndescription: x\n---\nbody", "invalid skill name"},
		{"name too long", "---\nname: " + strings.Repeat("a", 65) + "\ndescription: x\n---\nbody", "invalid skill name"},
		{"description too long", "---\nname: ok\ndescription: " + strings.Repeat("a", 1025) + "\n---\nbody", "description is too long"},
		{"empty body", "---\nname: ok\ndescription: x\n---\n   \n", "body is required"},
		{"body too large", "---\nname: ok\ndescription: x\n---\n" + strings.Repeat("a", MaxSkillBodyBytes+1), "body is too large"},
		{"file too large", strings.Repeat("a", MaxSkillSingleFileBytes+1), "too large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseSkillMarkdown([]byte(tc.md))
			requireSkillError(t, err, tc.substr)
		})
	}
}

func TestParseSkillZip(t *testing.T) {
	md := []byte("---\nname: checkout\ndescription: Checkout troubleshooting\n---\n# Body\n")
	entries := []zipEntry{
		{name: "SKILL.md", content: md},
		{name: "references/runbook.md", content: []byte("runbook")},
		{name: "notes.txt", content: []byte("notes")},
		{name: "__MACOSX/._SKILL.md", content: []byte("junk")},
		{name: "references/.DS_Store", content: []byte("junk")},
	}
	bundle, err := ParseSkillZip(makeSkillZip(t, entries))
	if err != nil {
		t.Fatalf("ParseSkillZip root: %v", err)
	}
	if bundle.Name != "checkout" {
		t.Errorf("name = %q", bundle.Name)
	}
	if bundle.Body != "# Body" {
		t.Errorf("body = %q", bundle.Body)
	}
	if len(bundle.Files) != 2 || bundle.Files[0].Path != "notes.txt" || bundle.Files[1].Path != "references/runbook.md" {
		t.Fatalf("files = %+v", bundle.Files)
	}
	if bundle.Files[0].Size != len("notes") || bundle.Files[1].Content != "runbook" {
		t.Fatalf("files content/size = %+v", bundle.Files)
	}

	t.Run("single top-level folder", func(t *testing.T) {
		zipBytes := makeSkillZip(t, []zipEntry{
			{name: "my-skill/SKILL.md", content: md},
			{name: "my-skill/references/a.md", content: []byte("a")},
		})
		bundle, err := ParseSkillZip(zipBytes)
		if err != nil {
			t.Fatalf("ParseSkillZip nested: %v", err)
		}
		if len(bundle.Files) != 1 || bundle.Files[0].Path != "references/a.md" {
			t.Fatalf("files = %+v", bundle.Files)
		}
	})
}

func TestParseSkillZipRejectsUnsafeAndInvalidEntries(t *testing.T) {
	md := []byte("---\nname: checkout\ndescription: Checkout troubleshooting\n---\n# Body\n")
	valid := zipEntry{name: "SKILL.md", content: md}
	cases := []struct {
		name    string
		entries []zipEntry
		raw     []byte
		substr  string
	}{
		{"traversal", []zipEntry{valid, {name: "../evil.md", content: []byte("x")}}, nil, "invalid file path"},
		{"absolute", []zipEntry{valid, {name: "/abs.md", content: []byte("x")}}, nil, "invalid file path"},
		{"backslash", []zipEntry{valid, {name: `a\b.md`, content: []byte("x")}}, nil, "invalid file path"},
		{"double slash", []zipEntry{valid, {name: "a//b.md", content: []byte("x")}}, nil, "invalid file path"},
		{"dot segment", []zipEntry{valid, {name: "a/./b.md", content: []byte("x")}}, nil, "invalid file path"},
		{"duplicate", []zipEntry{valid, {name: "notes.md", content: []byte("a")}, {name: "notes.md", content: []byte("b")}}, nil, "duplicate file"},
		{"symlink", []zipEntry{valid, {name: "link.md", content: []byte("/etc/passwd"), mode: os.ModeSymlink | 0o777}}, nil, "symlinks are not allowed"},
		{"unsupported script", []zipEntry{valid, {name: "tools/run.sh", content: []byte("rm -rf /")}}, nil, "unsupported file type"},
		{"binary image", []zipEntry{valid, {name: "logo.png", content: []byte("png")}}, nil, "unsupported file type"},
		{"supporting too large", []zipEntry{valid, {name: "big.md", content: bytes.Repeat([]byte("a"), MaxSkillFileBytes+1)}}, nil, "too large"},
		{"no root skill md", []zipEntry{{name: "one/a.md", content: []byte("a")}, {name: "two/b.md", content: []byte("b")}}, nil, "SKILL.md must be at the root"},
		{"empty bundle", []zipEntry{}, nil, "SKILL.md"},
		{"invalid utf8", []zipEntry{valid, {name: "notes.md", content: []byte{0xff, 0xfe}}}, nil, "not valid UTF-8"},
		{"invalid utf8 path", []zipEntry{valid, {name: "bad\xff.md", content: []byte("x")}}, nil, "path is not valid UTF-8"},
		{"zip too large", nil, make([]byte, MaxSkillZipBytes+1), "zip is too large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := tc.raw
			if data == nil {
				data = makeSkillZip(t, tc.entries)
			}
			_, err := ParseSkillZip(data)
			requireSkillError(t, err, tc.substr)
		})
	}

	t.Run("too many files", func(t *testing.T) {
		entries := []zipEntry{valid}
		for i := 0; i < MaxSkillFiles; i++ {
			entries = append(entries, zipEntry{
				name:    "notes-" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".md",
				content: []byte("x"),
			})
		}
		_, err := ParseSkillZip(makeSkillZip(t, entries))
		requireSkillError(t, err, "too many files")
	})

	t.Run("bundle too large", func(t *testing.T) {
		entries := []zipEntry{valid}
		for i := 0; i < 5; i++ {
			entries = append(entries, zipEntry{
				name:    "chunk-" + string(rune('a'+i)) + ".md",
				content: bytes.Repeat([]byte("a"), 120*1024),
			})
		}
		_, err := ParseSkillZip(makeSkillZip(t, entries))
		requireSkillError(t, err, "bundle is too large")
	})
}
