package level

import (
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/levelConfig"
	"os"
	"path/filepath"
	"testing"
)

type levelTestDstConfig struct {
	cfg dstConfig.DstConfig
}

func (c levelTestDstConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	return c.cfg, nil
}

func (c levelTestDstConfig) SaveDstConfig(string, dstConfig.DstConfig) error { return nil }

type levelTestGameProcess struct{}

func (levelTestGameProcess) SessionName(string, string) string           { return "" }
func (levelTestGameProcess) Start(string, string) error                  { return nil }
func (levelTestGameProcess) Stop(string, string) error                   { return nil }
func (levelTestGameProcess) StartAll(string) error                       { return nil }
func (levelTestGameProcess) StopAll(string) error                        { return nil }
func (levelTestGameProcess) Status(string, string) (bool, error)         { return false, nil }
func (levelTestGameProcess) Command(string, string, string) error        { return nil }
func (levelTestGameProcess) PsAuxSpecified(string, string) game.DstPsAux { return game.DstPsAux{} }

func newLevelTestService(t *testing.T, bin int) (*LevelService, string, string) {
	t.Helper()
	root := t.TempDir()
	dstCfg := levelTestDstConfig{cfg: dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Persistent_storage_root: root,
		Conf_dir:                "DoNotStarveTogether",
		Bin:                     bin,
	}}
	resolver, err := archive.NewPathResolver(nil, dstCfg)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewLevelService(levelTestGameProcess{}, dstCfg, resolver, levelConfig.NewLevelConfigUtils(resolver))
	clusterDir := resolver.ClusterPath("Cluster_1")
	for _, world := range []string{"Master", "Caves"} {
		worldDir := filepath.Join(clusterDir, world)
		if err := os.MkdirAll(worldDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, content := range map[string]string{
			"server.ini":            "",
			"leveldataoverride.lua": "return {}",
			"modoverrides.lua":      "return {}",
		} {
			if err := os.WriteFile(filepath.Join(worldDir, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	levelJSON := filepath.Join(clusterDir, "level.json")
	return svc, clusterDir, levelJSON
}

func TestGetLevelListPropagatesRuntimeModes(t *testing.T) {
	svc, clusterDir, levelJSON := newLevelTestService(t, 100)
	original := `{"levelList":[{"name":"Forest","file":"Master","runtimeMode":"arena-gc","lastRuntimeMode":"luajit"},{"name":"Caves","file":"Caves"}]}`
	if err := os.WriteFile(levelJSON, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	levels := svc.GetLevelList("Cluster_1")
	if len(levels) != 2 {
		t.Fatalf("levels = %d, want 2", len(levels))
	}
	if levels[0].Uuid != "Master" || levels[0].RuntimeMode != "arena-gc" || levels[0].LastRuntimeMode != "luajit" {
		t.Fatalf("master runtime modes not propagated: %+v", levels[0])
	}
	if levels[1].Uuid != "Caves" || levels[1].RuntimeMode != "luajit" || levels[1].LastRuntimeMode != "" {
		t.Fatalf("caves legacy Bin mode not mapped: %+v", levels[1])
	}

	master := svc.GetLevel("Cluster_1", "Master")
	if master.RuntimeMode != "arena-gc" || master.LastRuntimeMode != "luajit" {
		t.Fatalf("GetLevel runtime modes = %q/%q", master.RuntimeMode, master.LastRuntimeMode)
	}

	after, err := os.ReadFile(levelJSON)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != original {
		t.Fatalf("reading runtime modes must not rewrite level.json:\n got %s\nwant %s", after, original)
	}
	if _, err := os.Stat(filepath.Join(clusterDir, "Master", "server.ini")); err != nil {
		t.Fatalf("expected level read to initialize server.ini: %v", err)
	}
}

func TestGetLevelListLegacyRuntimeModeFallback(t *testing.T) {
	cases := map[int]string{
		32:  levelConfig.RuntimeModeGame,
		64:  levelConfig.RuntimeModeGame,
		164: levelConfig.RuntimeModeGame,
		100: levelConfig.RuntimeModeLuaJIT,
		200: levelConfig.RuntimeModeLuaJIT,
		999: "",
	}
	for bin, want := range cases {
		svc, _, levelJSON := newLevelTestService(t, bin)
		if err := os.WriteFile(levelJSON, []byte(`{"levelList":[{"name":"Forest","file":"Master"}]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		levels := svc.GetLevelList("Cluster_1")
		if len(levels) != 1 {
			t.Fatalf("bin %d: levels = %d", bin, len(levels))
		}
		if levels[0].RuntimeMode != want {
			t.Fatalf("bin %d: runtimeMode = %q, want %q", bin, levels[0].RuntimeMode, want)
		}
	}
}
