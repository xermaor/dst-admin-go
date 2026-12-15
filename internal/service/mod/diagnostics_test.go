package mod

import (
	"dst-admin-go/internal/model"
	"testing"
)

func TestAnalyzeModConfig(t *testing.T) {
	content := `return {
		["workshop-111"] = { enabled = true },
		["workshop-222"] = { enabled = false },
		["workshop-333"] = { enabled = true },
		["workshop-333"] = { enabled = true }
	}`
	mods := []model.ModInfo{
		{Modid: "111", Update: true},
		{Modid: "222"},
	}
	enabled, issues, err := AnalyzeModConfig(content, mods, func(id string) bool { return id != "111" })
	if err != nil {
		t.Fatal(err)
	}
	if len(enabled) != 2 {
		t.Fatalf("enabled = %v", enabled)
	}
	codes := map[string]bool{}
	for _, issue := range issues {
		codes[issue.Code] = true
	}
	for _, want := range []string{"DUPLICATE_ENTRY", "UPDATE_AVAILABLE", "FILES_MISSING", "NOT_IN_DATABASE"} {
		if !codes[want] {
			t.Errorf("missing issue %s; all=%+v", want, issues)
		}
	}

	_, invalidIssues, err := AnalyzeModConfig(`return {`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(invalidIssues) != 1 || invalidIssues[0].Code != "MODOVERRIDES_INVALID" {
		t.Fatalf("invalid issues = %+v", invalidIssues)
	}
}
