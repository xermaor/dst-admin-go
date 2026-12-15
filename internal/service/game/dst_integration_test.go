package game

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/flpatch"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/moddownload"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type integrationDstConfig struct {
	cfg dstConfig.DstConfig
}

func (c integrationDstConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	return c.cfg, nil
}

func (c integrationDstConfig) SaveDstConfig(string, dstConfig.DstConfig) error {
	return nil
}

func prepareIntegrationCluster(t *testing.T, storageRoot, clusterName string, withToken string) {
	t.Helper()
	clusterDir := filepath.Join(storageRoot, "DoNotStarveTogether", clusterName)
	masterDir := filepath.Join(clusterDir, "Master")
	if err := os.MkdirAll(masterDir, 0755); err != nil {
		t.Fatal(err)
	}
	clusterIni := "[GAMEPLAY]\n" +
		"game_mode = survival\n" +
		"max_players = 2\n" +
		"pause_when_empty = true\n" +
		"[NETWORK]\n" +
		"cluster_name = dst-admin-go integration\n" +
		"cluster_description = automated integration test\n" +
		"cluster_password =\n" +
		"cluster_intention = cooperative\n" +
		"[SHARD]\n" +
		"shard_enabled = false\n" +
		"bind_ip = 127.0.0.1\n" +
		"master_ip = 127.0.0.1\n" +
		"master_port = 10889\n" +
		"cluster_key = defaultPass\n" +
		"[ACCOUNT]\n" +
		"encode_user_path = true\n"
	files := map[string]string{
		filepath.Join(clusterDir, "cluster.ini"):          clusterIni,
		filepath.Join(clusterDir, "cluster_token.txt"):    withToken,
		filepath.Join(clusterDir, "level.json"):           `{"levelList":[{"name":"Forest","file":"Master"}]}`,
		filepath.Join(masterDir, "server.ini"):            "[NETWORK]\nserver_port = 10999\n[SHARD]\nis_master = true\n[ACCOUNT]\nencode_user_path = true\n",
		filepath.Join(masterDir, "leveldataoverride.lua"): "return {}\n",
		filepath.Join(masterDir, "modoverrides.lua"):      "return {}\n",
	}
	for path, content := range files {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func waitForProcessState(t *testing.T, process *LinuxProcess, clusterName, levelName string, wantRunning bool, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		ok, err := process.Status(clusterName, levelName)
		if err != nil {
			t.Fatalf("status check failed: %v", err)
		}
		if ok == wantRunning {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process running=%v after %s, want %v", ok, timeout, wantRunning)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func cleanupScreenSession(process *LinuxProcess, clusterName, levelName string) {
	_ = exec.Command("screen", "-S", process.SessionName(clusterName, levelName), "-X", "quit").Run()
	ClearScreen()
}

func TestLinuxProcessScreenLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("screen-based process test is not applicable on Windows")
	}
	if _, err := exec.LookPath("screen"); err != nil {
		t.Skip("screen binary is not available")
	}

	root := t.TempDir()
	installDir := filepath.Join(root, "dst-install")
	binDir := filepath.Join(installDir, "bin64")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	helperDir := filepath.Join(root, "fake-dst")
	if err := os.MkdirAll(helperDir, 0755); err != nil {
		t.Fatal(err)
	}
	helperSource := `package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

func main() {
	fmt.Println("fake DST started", strings.Join(os.Args, " "))
	reader := bufio.NewReader(os.Stdin)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			continue
		}
		if strings.Contains(line, "c_shutdown") {
			return
		}
	}
}
`
	sourcePath := filepath.Join(helperDir, "main.go")
	if err := os.WriteFile(sourcePath, []byte(helperSource), 0600); err != nil {
		t.Fatal(err)
	}
	binaryName := "dontstarve_dedicated_server_nullrenderer_x64"
	binaryPath := filepath.Join(binDir, binaryName)
	build := exec.Command("go", "build", "-o", binaryPath, sourcePath)
	build.Env = append(os.Environ(), "GO111MODULE=off")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fake DST binary: %v\n%s", err, output)
	}

	storageRoot := filepath.Join(root, "storage")
	clusterName := "Cluster_1"
	levelName := "Master"
	prepareIntegrationCluster(t, storageRoot, clusterName, "integration-token")
	dataDir := filepath.Join(root, "data")
	cfgService := integrationDstConfig{cfg: dstConfig.DstConfig{
		Cluster:                 clusterName,
		Force_install_dir:       installDir,
		Persistent_storage_root: storageRoot,
		Conf_dir:                "DoNotStarveTogether",
		Bin:                     64,
	}}
	resolver, err := archive.NewPathResolver(&config.Config{DataDir: dataDir}, cfgService)
	if err != nil {
		t.Fatal(err)
	}
	process := NewLinuxProcess(
		cfgService,
		levelConfig.NewLevelConfigUtils(resolver),
		flpatch.NewService(cfgService),
		moddownload.NewService(cfgService, dataDir),
	)
	defer cleanupScreenSession(process, clusterName, levelName)
	defer func() { _ = process.killLevel(clusterName, levelName) }()

	if err := process.Start(clusterName, levelName); err != nil {
		t.Fatalf("start fake DST process: %v", err)
	}
	waitForProcessState(t, process, clusterName, levelName, true, 15*time.Second)
	if aux := process.PsAuxSpecified(clusterName, levelName); aux.RSS == "" && aux.VSZ == "" {
		t.Logf("process stats were empty right after start: %+v", aux)
	}
	if err := process.Command(clusterName, levelName, "c_announce('integration test')"); err != nil {
		t.Fatalf("send command: %v", err)
	}
	if err := process.Stop(clusterName, levelName); err != nil {
		t.Fatalf("stop fake DST process: %v", err)
	}
	waitForProcessState(t, process, clusterName, levelName, false, 15*time.Second)
}

func TestRealDSTLifecycle(t *testing.T) {
	if os.Getenv("DST_INTEGRATION") != "1" {
		t.Skip("set DST_INTEGRATION=1, DST_INTEGRATION_INSTALL_DIR and DST_INTEGRATION_TOKEN to run against a real DST dedicated server")
	}
	if runtime.GOOS != "linux" {
		t.Skip("real DST dedicated server integration requires Linux")
	}
	if _, err := exec.LookPath("screen"); err != nil {
		t.Fatal("screen is required for DST integration test")
	}
	installDir := strings.TrimSpace(os.Getenv("DST_INTEGRATION_INSTALL_DIR"))
	token := strings.TrimSpace(os.Getenv("DST_INTEGRATION_TOKEN"))
	if installDir == "" || token == "" {
		t.Fatal("DST_INTEGRATION_INSTALL_DIR and DST_INTEGRATION_TOKEN are required")
	}
	binaryPath := filepath.Join(installDir, "bin64", "dontstarve_dedicated_server_nullrenderer_x64")
	if info, err := os.Stat(binaryPath); err != nil || info.IsDir() {
		t.Fatalf("DST dedicated server binary not found at %s", binaryPath)
	}

	root := t.TempDir()
	storageRoot := filepath.Join(root, "storage")
	clusterName := "Cluster_1"
	levelName := "Master"
	prepareIntegrationCluster(t, storageRoot, clusterName, token)
	dataDir := filepath.Join(root, "data")
	cfgService := integrationDstConfig{cfg: dstConfig.DstConfig{
		Cluster:                 clusterName,
		Force_install_dir:       installDir,
		Persistent_storage_root: storageRoot,
		Conf_dir:                "DoNotStarveTogether",
		Bin:                     64,
	}}
	resolver, err := archive.NewPathResolver(&config.Config{DataDir: dataDir}, cfgService)
	if err != nil {
		t.Fatal(err)
	}
	process := NewLinuxProcess(
		cfgService,
		levelConfig.NewLevelConfigUtils(resolver),
		flpatch.NewService(cfgService),
		moddownload.NewService(cfgService, dataDir),
	)
	defer cleanupScreenSession(process, clusterName, levelName)
	defer func() { _ = process.killLevel(clusterName, levelName) }()

	if err := process.Start(clusterName, levelName); err != nil {
		t.Fatalf("start real DST server: %v", err)
	}
	waitForProcessState(t, process, clusterName, levelName, true, 120*time.Second)
	time.Sleep(5 * time.Second)
	waitForProcessState(t, process, clusterName, levelName, true, 5*time.Second)
	aux := process.PsAuxSpecified(clusterName, levelName)
	if aux.RSS == "" {
		t.Fatalf("expected process stats for running DST server, got %+v", aux)
	}
	if err := process.Command(clusterName, levelName, "c_announce('dst-admin-go integration test')"); err != nil {
		t.Fatalf("send console command to DST server: %v", err)
	}
	if err := process.Stop(clusterName, levelName); err != nil {
		t.Fatalf("stop real DST server: %v", err)
	}
	waitForProcessState(t, process, clusterName, levelName, false, 60*time.Second)
}
