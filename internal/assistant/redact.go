package assistant

import "fmt"

// WithheldMarker replaces output that must never reach the provider.
const WithheldMarker = "[output withheld: contains Secret data or was display-only]"

// OmittedMarker is used when an older tool result is dropped from the context.
func OmittedMarker(bytes int64) string {
	return fmt.Sprintf("[output omitted: %d bytes]", bytes)
}

// ModelCopy returns the text sent to the provider for a finished tool run. Sensitive
// output and display-mode output produce an empty string; the agent substitutes a
// marker that names the reason but never the content.
func ModelCopy(output string, verdict Verdict, mode string) string {
	if verdict.Sensitive {
		return ""
	}
	if mode != "analysis" {
		return ""
	}
	return output
}
