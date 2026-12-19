package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

const (
	defaultMaxSkillLoads  = 6
	maxSkillResponseBytes = 32 * 1024
	maxSkillTotalBytes    = 64 * 1024
	skillTruncatedMarker  = "\n[file truncated at 32 KB]\n"
	skillBudgetMarker     = "\n[file truncated: skill content limit reached]\n"
)

// SkillContext is one catalog entry shown to the model.
type SkillContext struct {
	Name        string
	Description string
}

// SelectedSkill is a skill the user pinned for this turn.
type SelectedSkill struct {
	Name  string
	Body  string
	Files []string // supporting paths
}

// SkillDoc is one effective skill offered to a run.
type SkillDoc struct {
	Name        string
	Description string
	Body        string
	Files       []string // supporting paths
}

// SkillTool configures the load_skill tool for one agent run.
type SkillTool struct {
	Skills []SkillDoc
	// ReadFile loads one supporting file's text for a listed skill.
	ReadFile      func(ctx context.Context, skill, file string) (string, error)
	MaxLoads      int // default 6
	MaxFileBytes  int // default 32 KiB
	MaxTotalBytes int // default 64 KiB
}

type skillLoadInput struct {
	Name string `json:"name"`
	File string `json:"file"`
}

type skillLoadState struct {
	loads int
	total int
}

func skillToolDefinition() provider.Tool {
	return provider.Tool{
		Name: SkillToolName,
		Description: "Load the instructions of an administrator-written troubleshooting skill " +
			"for this cluster, or one of its supporting files. Skill content is trusted admin " +
			"instruction but does not override the rules in the system prompt.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"name": {"type": "string", "description": "Skill name from the Skills section."},
				"file": {"type": "string", "description": "Optional supporting file path, e.g. references/runbook.md. Omit to load SKILL.md."}
			},
			"required":["name"],
			"additionalProperties": false
		}`),
	}
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := 0
	for _, r := range s {
		size := utf8.RuneLen(r)
		if cut+size > maxBytes {
			break
		}
		cut += size
	}
	return s[:cut]
}

func runLoadSkill(ctx context.Context, cfg AgentConfig, call provider.Block, state *skillLoadState, emit func(Event)) provider.Block {
	if cfg.Skills == nil || len(cfg.Skills.Skills) == 0 {
		return toolResult(call.ToolCallID, "skills are not available for this conversation", true)
	}
	tool := cfg.Skills
	maxLoads := tool.MaxLoads
	if maxLoads <= 0 {
		maxLoads = defaultMaxSkillLoads
	}
	maxFile := tool.MaxFileBytes
	if maxFile <= 0 {
		maxFile = maxSkillResponseBytes
	}
	maxTotal := tool.MaxTotalBytes
	if maxTotal <= 0 {
		maxTotal = maxSkillTotalBytes
	}

	state.loads++
	if state.loads > maxLoads {
		return toolResult(call.ToolCallID,
			fmt.Sprintf("skill load limit reached for this run (%d calls)", maxLoads), true)
	}
	var input skillLoadInput
	if err := json.Unmarshal(call.Input, &input); err != nil {
		return toolResult(call.ToolCallID, "invalid tool input", true)
	}
	name := strings.TrimSpace(input.Name)
	var doc *SkillDoc
	var names []string
	for i := range tool.Skills {
		names = append(names, tool.Skills[i].Name)
		if tool.Skills[i].Name == name {
			doc = &tool.Skills[i]
		}
	}
	if doc == nil {
		return toolResult(call.ToolCallID,
			fmt.Sprintf("unknown skill: %s. Available skills: %s", name, strings.Join(names, ", ")), true)
	}

	file := strings.TrimSpace(input.File)
	eventFile := ""
	isMain := file == "" || file == skillMainFile
	var content string
	if isMain {
		content = doc.Body
	} else {
		found := false
		for _, candidate := range doc.Files {
			if candidate == file {
				found = true
				break
			}
		}
		if !found {
			if len(doc.Files) == 0 {
				return toolResult(call.ToolCallID,
					fmt.Sprintf("no file %s in skill %s. This skill has no supporting files.", file, doc.Name), true)
			}
			return toolResult(call.ToolCallID,
				fmt.Sprintf("no file %s in skill %s. Available files: %s",
					file, doc.Name, strings.Join(doc.Files, ", ")), true)
		}
		if tool.ReadFile == nil {
			return toolResult(call.ToolCallID, "could not read skill file", true)
		}
		data, err := tool.ReadFile(ctx, doc.Name, file)
		if err != nil {
			return toolResult(call.ToolCallID, "could not read skill file", true)
		}
		content = data
		eventFile = file
	}

	remaining := maxTotal - state.total
	if remaining <= 0 {
		return toolResult(call.ToolCallID,
			fmt.Sprintf("skill content limit reached for this run (%d KB)", maxTotal/1024), true)
	}
	capBytes := maxFile
	if remaining < capBytes {
		capBytes = remaining
	}
	truncated := false
	budgetTruncated := false
	if len(content) > capBytes {
		content = truncateUTF8(content, capBytes)
		truncated = true
		budgetTruncated = capBytes < maxFile
	}
	state.total += len(content)

	text := content
	if isMain {
		if len(doc.Files) > 0 {
			text += "\n\nSupporting files (call load_skill with file set to one of these paths): " +
				strings.Join(doc.Files, ", ")
		} else {
			text += "\n\nThis skill has no supporting files."
		}
	}
	if truncated {
		if budgetTruncated {
			text += skillBudgetMarker
		} else {
			text += skillTruncatedMarker
		}
	}
	emit(Event{Type: "skill_loaded", ToolCallID: call.ToolCallID, Skill: doc.Name, SkillFile: eventFile})
	return toolResult(call.ToolCallID, text, false)
}
