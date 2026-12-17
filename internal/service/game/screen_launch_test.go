package game

import (
	"strings"
	"testing"
)

func TestScreenLaunchArgsRedirectOutputAndKeepShellExec(t *testing.T) {
	args := screenLaunchArgs("DST_test", []string{
		"env",
		"-u",
		"FL_SERVER_PATCH_ENABLED",
		"LD_PRELOAD=",
		"./dontstarve_dedicated_server_nullrenderer_x64",
		"-console",
		"-cluster",
		"Cluster 1",
		"-shard",
		"it's",
	})
	if len(args) != 7 {
		t.Fatalf("screen args length = %d, want 7: %#v", len(args), args)
	}
	if args[0] != "-d" || args[1] != "-m" || args[2] != "-S" || args[3] != "DST_test" {
		t.Fatalf("unexpected screen session args: %#v", args[:4])
	}
	if args[4] != "sh" || args[5] != "-c" {
		t.Fatalf("expected sh -c wrapper, got %#v", args[4:6])
	}
	command := args[6]
	if !strings.HasSuffix(command, " >/dev/null 2>&1") {
		t.Fatalf("command must redirect stdout/stderr away from PTY: %q", command)
	}
	if strings.Contains(command, "|") || strings.Contains(command, "<") {
		t.Fatalf("command must not replace stdin: %q", command)
	}
	if !strings.Contains(command, "'env' '-u' 'FL_SERVER_PATCH_ENABLED' 'LD_PRELOAD='") {
		t.Fatalf("arguments not quoted correctly: %q", command)
	}
	if !strings.Contains(command, "'Cluster 1'") {
		t.Fatalf("space-containing argument not quoted: %q", command)
	}
	if !strings.Contains(command, `'it'"'"'s'`) {
		t.Fatalf("single quote not escaped: %q", command)
	}
}

func TestShellQuoteArgEmptyValue(t *testing.T) {
	if got := shellQuoteArg(""); got != "''" {
		t.Fatalf("shellQuoteArg(\"\") = %q, want ''", got)
	}
}
