package cli

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/app"
	jstore "github.com/josuebrunel/jokod/internal/infra/store"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func bufioReader(s string) *bufio.Reader { return bufio.NewReader(strings.NewReader(s)) }

func TestParsePermissionFlagsAndCommand(t *testing.T) {
	opts, err := parseArgs([]string{"run", "--allow", "bash", "--allow", "write:note.txt", "--deny", "edit", "do it"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if opts.permissions["bash"] != "allow" || opts.permissions["write:note.txt"] != "allow" || opts.permissions["edit"] != "deny" {
		t.Errorf("permissions = %+v", opts.permissions)
	}
	if _, err := parseArgs([]string{"--allow", "bash", "--deny", "bash"}); err == nil {
		t.Error("expected conflicting permission error")
	}

	opts, err = parseArgs([]string{"permissions", "allow", "bash:git status"})
	if err != nil || opts.command != cmdPermissions || opts.permissionAct != "allow" || opts.permissionRule != "bash:git status" {
		t.Errorf("permissions allow parse = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"permissions"})
	if err != nil || opts.command != cmdPermissions || opts.permissionAct != "list" {
		t.Errorf("permissions default parse = %+v, %v", opts, err)
	}
	if _, err := parseArgs([]string{"permissions", "allow"}); err == nil {
		t.Error("expected permissions argument error")
	}
}

func TestWritePermissions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	var buf bytes.Buffer
	if err := writePermissions(&buf, store); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "No custom permission rules") {
		t.Errorf("empty permissions output = %q", buf.String())
	}
	if err := store.SetPermissionRule("bash", "ls", "allow"); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := writePermissions(&buf, store); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "bash:ls") || !strings.Contains(buf.String(), "allow") {
		t.Errorf("permissions output = %q", buf.String())
	}
}

func TestPromptHeadlessApprovalChoices(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	msg := app.ApprovalMsg{Prompt: "bash echo hi", Tool: "bash", Target: "echo hi"}
	cases := []struct {
		name      string
		input     string
		want      bool
		wantRule  string
		wantLabel string
	}{
		{"allow once", "1\n", true, "", "Permission required: bash"},
		{"always allow", "2\n", true, "allow", "1) Allow once"},
		{"deny", "3\n", false, "", "3) Deny"},
		{"invalid then deny", "wat\nn\n", false, "", "Enter 1, 2, or 3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_ = store.SetPermissionRule("bash", "echo hi", "ask")
			var buf bytes.Buffer
			got := promptHeadlessApproval(&msg, bufioReader(tc.input), &buf, store)
			if got != tc.want {
				t.Errorf("approval = %v, want %v (output=%s)", got, tc.want, buf.String())
			}
			if !strings.Contains(buf.String(), tc.wantLabel) {
				t.Errorf("prompt output missing %q:\n%s", tc.wantLabel, buf.String())
			}
			action := store.PermissionRule("bash", "echo hi")
			if tc.wantRule == "" && action != "ask" {
				t.Errorf("rule saved unexpectedly: %q", action)
			}
			if tc.wantRule != "" && action != tc.wantRule {
				t.Errorf("rule = %q, want %q", action, tc.wantRule)
			}
		})
	}
}
