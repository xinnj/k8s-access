package portal

import "strings"

// conversationTitleMaxRunes bounds a derived title. Runes, not bytes, so a non-Latin
// question is not cut in the middle of a character.
const conversationTitleMaxRunes = 60

// conversationTitle turns a user input into a conversation title: the first non-empty
// line, internal whitespace collapsed, at most 60 runes. Blank input returns "".
func conversationTitle(input string) string {
	for _, line := range strings.Split(input, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		title := strings.Join(fields, " ")
		runes := []rune(title)
		if len(runes) > conversationTitleMaxRunes {
			title = string(runes[:conversationTitleMaxRunes])
		}
		return title
	}
	return ""
}
