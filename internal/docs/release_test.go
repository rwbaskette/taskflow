package docs_test

import (
	"strings"
	"testing"
)

// TestReleaseVersionAndToolCount pins the 0.4.0 release documentation: the
// README states the version and lists exactly the 16 plugin tools.
func TestReleaseVersionAndToolCount(t *testing.T) {
	doc := readREADME(t)

	if !strings.Contains(doc, "0.4.0") {
		t.Error("README does not mention the 0.4.0 release")
	}

	plugin := section(doc, "OpenCode plugin")
	if strings.TrimSpace(plugin) == "" {
		t.Fatal("missing OpenCode plugin section")
	}

	tools := []string{
		"taskflow_add", "taskflow_update", "taskflow_start", "taskflow_touch",
		"taskflow_complete", "taskflow_block", "taskflow_unblock", "taskflow_delete",
		"taskflow_restore", "taskflow_list", "taskflow_reset_timedout",
		"taskflow_stats", "taskflow_doctor", "taskflow_log_add",
		"taskflow_log_search", "taskflow_log_tail",
	}
	for _, tool := range tools {
		if !strings.Contains(plugin, tool) {
			t.Errorf("plugin section does not list %q", tool)
		}
	}

	if !strings.Contains(plugin, "exactly 16") && !strings.Contains(plugin, "16 tools") {
		t.Error("plugin section does not state the 16-tool count")
	}
	if !strings.Contains(plugin, "taskflow tool-wrapper --output .opencode/plugins/taskflow.ts") {
		t.Error("plugin section does not state the regeneration command")
	}
}
