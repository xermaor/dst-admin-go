package luaUtils

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLuaTable2Map(t *testing.T) {
	m, err := LuaTable2Map(`return {name = "mod", count = 3, has_os = (os ~= nil), has_io = (io ~= nil), has_dofile = (dofile ~= nil)}`)
	if err != nil {
		t.Fatal(err)
	}
	if m["name"] != "mod" {
		t.Fatalf("name = %v", m["name"])
	}
	if m["count"] != float64(3) {
		t.Fatalf("count = %v", m["count"])
	}
	for _, key := range []string{"has_os", "has_io", "has_dofile"} {
		if m[key] != false {
			t.Fatalf("%s = %v, want false", key, m[key])
		}
	}
}

func TestLuaSandboxBlocksOSExecute(t *testing.T) {
	target := filepath.Join(t.TempDir(), "pwned")
	script := fmt.Sprintf(`os.execute("touch %s")`, target)
	if _, err := LuaTable2Map(script); err == nil {
		t.Fatal("expected sandbox to reject os.execute")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("command executed: %v", err)
	}
}

func TestLuaSandboxTimeout(t *testing.T) {
	L, cancel := NewSandboxedState(50 * time.Millisecond)
	defer cancel()
	defer L.Close()
	start := time.Now()
	if err := L.DoString(`while true do end`); err == nil {
		t.Fatal("expected timeout error")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("sandbox timeout took too long")
	}
}

func TestLuaTable2MapRejectsOversizeAndInvalid(t *testing.T) {
	if _, err := LuaTable2Map(strings.Repeat("a", MaxScriptSize+1)); err == nil {
		t.Fatal("oversize script should be rejected")
	}
	if _, err := LuaTable2Map(`return "not a table"`); err == nil {
		t.Fatal("non-table return should be rejected")
	}
	if _, err := LuaTable2Map(`function (`); err == nil {
		t.Fatal("invalid lua should be rejected")
	}
}

func TestLuaTable2StructNestedAndMap(t *testing.T) {
	type inner struct {
		Enabled bool `lua:"enabled"`
	}
	type sample struct {
		Name  string         `lua:"name"`
		Count int            `lua:"count"`
		Inner inner          `lua:"inner"`
		Segs  map[string]int `lua:"segs"`
	}
	script := `return {name = "world", count = 7, inner = {enabled = true}, segs = {day = 1, night = 2}}`
	var out sample
	if err := LuaTable2Struct(script, reflect.ValueOf(&out)); err != nil {
		t.Fatal(err)
	}
	if out.Name != "world" || out.Count != 7 || !out.Inner.Enabled {
		t.Fatalf("unexpected struct: %+v", out)
	}
	if out.Segs["day"] != 1 || out.Segs["night"] != 2 {
		t.Fatalf("unexpected map: %+v", out.Segs)
	}
}
