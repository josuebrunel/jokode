package ui

import (
	"strings"
	"testing"
)

func TestNavigationStatusLabels(t *testing.T) {
	for _, name := range []string{"grep", "glob", "ls"} {
		if toolRunningAction(name) == "" || !strings.HasPrefix(toolStatusAction(name+" target"), "Preparing") {
			t.Errorf("%s status labels missing", name)
		}
	}
}

func TestApplyPatchStatusLabels(t *testing.T) {
	if got := toolRunningAction("apply_patch"); got != "Applying patch…" {
		t.Errorf("apply_patch running action = %q", got)
	}
	if got := toolStatusAction("apply_patch a.txt"); got != "Preparing patch…" {
		t.Errorf("apply_patch status action = %q", got)
	}
}
