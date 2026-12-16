package flpatch

import "testing"

func TestIsRunningDstProcessRecognizesManagedOriginal(t *testing.T) {
	for _, name := range []string{
		"dontstarve_dedicated_server_nullrenderer_x64",
		"dontstarve_dedicated_server_nullrenderer_x64_1",
		"dontstarve_dedicated_server_nullrenderer_x64_luajit",
	} {
		if !isRunningDstProcess(name) {
			t.Fatalf("expected %q to be recognized as a DST server process", name)
		}
	}
	for _, name := range []string{"", "dontstarve_dedicated_server_nullrenderer", "other"} {
		if isRunningDstProcess(name) {
			t.Fatalf("unexpected match for %q", name)
		}
	}
}
