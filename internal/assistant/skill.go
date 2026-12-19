package assistant

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"sigs.k8s.io/yaml"
)

// Skill tool and bundle limits (design D148, §6.5).
const (
	SkillToolName              = "load_skill"
	skillMainFile              = "SKILL.md"
	MaxSkillNameLen            = 64
	MaxSkillDescriptionRunes   = 1024
	MaxSkillBodyBytes          = 32 * 1024
	MaxSkillFiles              = 30
	MaxSkillFileBytes          = 128 * 1024
	MaxSkillBundleBytes        = 512 * 1024
	MaxSkillZipBytes           = 1 << 20
	MaxSkillSingleFileBytes    = 64 * 1024
	MaxSkillUploadRequestBytes = 2 << 20
)

var skillNamePattern = func(name string) bool {
	if name == "" || len(name) > MaxSkillNameLen {
		return false
	}
	prevHyphen := true
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			prevHyphen = false
		case c == '-':
			if prevHyphen {
				return false
			}
			prevHyphen = true
		default:
			return false
		}
	}
	return !prevHyphen
}

// SkillFile is one supporting file of a parsed bundle.
type SkillFile struct {
	Path    string
	Content string
	Size    int
}

// SkillBundle is the normalized result of parsing a pasted Markdown, .md or .zip upload.
type SkillBundle struct {
	Name        string
	Description string
	Body        string
	Files       []SkillFile // supporting files only, sorted by Path
}

type skillFrontMatter struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// ParseSkillMarkdown parses a single-file skill (pasted text or .md upload).
func ParseSkillMarkdown(data []byte) (*SkillBundle, error) {
	if len(data) > MaxSkillSingleFileBytes {
		return nil, fmt.Errorf("skill Markdown is too large (max 64 KiB)")
	}
	return parseSkillMarkdown(data)
}

func parseSkillMarkdown(data []byte) (*SkillBundle, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("SKILL.md is not valid UTF-8")
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || lines[0] != "---" {
		return nil, errors.New("SKILL.md front matter: missing opening ---")
	}
	closing := -1
	for i := 1; i < len(lines); i++ {
		if lines[i] == "---" {
			closing = i
			break
		}
	}
	if closing < 0 {
		return nil, errors.New("SKILL.md front matter: missing closing ---")
	}
	var front skillFrontMatter
	if err := yaml.Unmarshal([]byte(strings.Join(lines[1:closing], "\n")), &front); err != nil {
		return nil, fmt.Errorf("SKILL.md front matter: invalid YAML: %v", err)
	}
	name := strings.TrimSpace(front.Name)
	description := strings.TrimSpace(front.Description)
	if name == "" {
		return nil, errors.New("SKILL.md front matter: name is required")
	}
	if !skillNamePattern(name) {
		return nil, errors.New("invalid skill name: use lowercase letters, digits and hyphens (max 64)")
	}
	if description == "" {
		return nil, errors.New("SKILL.md front matter: description is required")
	}
	if utf8.RuneCountInString(description) > MaxSkillDescriptionRunes {
		return nil, errors.New("description is too long (max 1024 characters)")
	}
	body := strings.TrimSpace(strings.Join(lines[closing+1:], "\n"))
	if body == "" {
		return nil, errors.New("SKILL.md body is required")
	}
	if len(body) > MaxSkillBodyBytes {
		return nil, errors.New("SKILL.md body is too large (max 32 KiB)")
	}
	return &SkillBundle{Name: name, Description: description, Body: body}, nil
}

func validSkillFilePath(raw string) (string, bool) {
	if raw == "" || strings.ContainsAny(raw, "\\\x00") || strings.HasPrefix(raw, "/") {
		return "", false
	}
	parts := strings.Split(raw, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", false
		}
	}
	return strings.Join(parts, "/"), true
}

var skillTextExtensions = map[string]bool{
	".md": true, ".txt": true, ".yaml": true, ".yml": true, ".json": true,
}

type zipSkillEntry struct {
	file *zip.File
	path string
}

// ParseSkillZip parses an Agent Skills zip bundle in memory. Nothing is written to disk.
func ParseSkillZip(data []byte) (*SkillBundle, error) {
	if len(data) > MaxSkillZipBytes {
		return nil, errors.New("zip is too large (max 1 MiB)")
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("invalid zip: %v", err)
	}
	var entries []zipSkillEntry
	for _, file := range reader.File {
		name := file.Name
		if file.FileInfo().IsDir() || strings.HasSuffix(name, "/") {
			continue
		}
		if strings.HasPrefix(name, "__MACOSX/") || path.Base(name) == ".DS_Store" {
			continue
		}
		if !utf8.ValidString(name) {
			return nil, fmt.Errorf("file path is not valid UTF-8: %q", name)
		}
		if file.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("symlinks are not allowed: %s", name)
		}
		clean, ok := validSkillFilePath(name)
		if !ok {
			return nil, fmt.Errorf("invalid file path: %s", name)
		}
		entries = append(entries, zipSkillEntry{file: file, path: clean})
	}
	if len(entries) > MaxSkillFiles {
		return nil, fmt.Errorf("bundle has too many files (max %d)", MaxSkillFiles)
	}
	if len(entries) == 0 {
		return nil, errors.New("SKILL.md must be at the root of the bundle")
	}

	// A zip made by zipping a folder puts everything under one top-level directory.
	hasRoot := false
	for _, entry := range entries {
		if entry.path == skillMainFile {
			hasRoot = true
			break
		}
	}
	stripPrefix := ""
	if !hasRoot {
		prefix, _, hasSlash := strings.Cut(entries[0].path, "/")
		if hasSlash {
			allShare := true
			hasNestedMain := false
			for _, entry := range entries {
				first, _, ok := strings.Cut(entry.path, "/")
				if !ok || first != prefix {
					allShare = false
					break
				}
				if entry.path == prefix+"/"+skillMainFile {
					hasNestedMain = true
				}
			}
			if allShare && hasNestedMain {
				stripPrefix = prefix + "/"
			}
		}
	}
	if stripPrefix != "" {
		for i := range entries {
			entries[i].path = strings.TrimPrefix(entries[i].path, stripPrefix)
		}
	}

	seen := map[string]bool{}
	var mainEntry *zipSkillEntry
	var supporting []zipSkillEntry
	for i := range entries {
		entry := &entries[i]
		if seen[entry.path] {
			return nil, fmt.Errorf("duplicate file: %s", entry.path)
		}
		seen[entry.path] = true
		if entry.path == skillMainFile {
			mainEntry = entry
			continue
		}
		ext := strings.ToLower(path.Ext(entry.path))
		if !skillTextExtensions[ext] {
			return nil, fmt.Errorf("file %s: unsupported file type; only text files are allowed", entry.path)
		}
		supporting = append(supporting, *entry)
	}
	if mainEntry == nil {
		return nil, errors.New("SKILL.md must be at the root of the bundle")
	}

	total := 0
	readEntry := func(entry zipSkillEntry, limit int) ([]byte, error) {
		rc, err := entry.file.Open()
		if err != nil {
			return nil, fmt.Errorf("read %s: %v", entry.path, err)
		}
		defer rc.Close()
		data, err := io.ReadAll(io.LimitReader(rc, int64(limit)+1))
		if err != nil {
			return nil, fmt.Errorf("read %s: %v", entry.path, err)
		}
		if len(data) > limit {
			return nil, fmt.Errorf("file %s: too large (max %d KiB)", entry.path, limit/1024)
		}
		total += len(data)
		if total > MaxSkillBundleBytes {
			return nil, errors.New("bundle is too large (max 512 KiB)")
		}
		return data, nil
	}

	mainData, err := readEntry(*mainEntry, MaxSkillSingleFileBytes)
	if err != nil {
		return nil, err
	}
	bundle, err := parseSkillMarkdown(mainData)
	if err != nil {
		return nil, err
	}

	for _, entry := range supporting {
		data, err := readEntry(entry, MaxSkillFileBytes)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(data) {
			return nil, fmt.Errorf("file %s is not valid UTF-8", entry.path)
		}
		bundle.Files = append(bundle.Files, SkillFile{
			Path: entry.path, Content: string(data), Size: len(data),
		})
	}
	sort.Slice(bundle.Files, func(i, j int) bool { return bundle.Files[i].Path < bundle.Files[j].Path })
	return bundle, nil
}
