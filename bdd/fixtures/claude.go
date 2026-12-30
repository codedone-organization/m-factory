// Package fixtures supplies test data for the scenarios.
package fixtures

// claudeScript is the fake claude the agent pipeline runs: it writes the
// system prompt it was given to output/system and reports success.
func ClaudeScript(output string) string {
	return "#!/bin/sh\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = --append-system-prompt ]; then printf '%s' \"$2\" > " + output + "/system; fi\n  shift\ndone\ncat > /dev/null\n" +
		`echo '{"type":"result","subtype":"success","num_turns":1,"duration_ms":10,"total_cost_usd":0,"usage":{"input_tokens":1,"output_tokens":1}}'` + "\n"
}
