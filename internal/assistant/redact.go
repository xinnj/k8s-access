package assistant

import "fmt"

// WithheldMarker replaces output that must never reach the provider.
const WithheldMarker = "[output withheld: contains Secret data or was display-only]"

// DisplayedMarker names output the user saw in a command card. The provider never gets
// that output; this text must read as a presentation choice, not a security block.
const DisplayedMarker = "[command output displayed to the user; not sent to you]"

// DisplayedResult is DisplayedMarker with the exit code, for a finished display run.
func DisplayedResult(exitCode int) string {
	return fmt.Sprintf("exit code %d; output displayed to the user and not sent to you", exitCode)
}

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
