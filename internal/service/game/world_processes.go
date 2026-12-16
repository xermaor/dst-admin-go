package game

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"dst-admin-go/internal/service/levelConfig"
)

func parseClusterShardArgs(args []string) (cluster, shard string) {
	for i := 1; i+1 < len(args); i++ {
		switch args[i] {
		case "-cluster":
			cluster = args[i+1]
			i++
		case "-shard":
			shard = args[i+1]
			i++
		}
	}
	return cluster, shard
}

func isDstServerExecutable(arg string) bool {
	switch filepath.Base(arg) {
	case "dontstarve_dedicated_server_nullrenderer",
		"dontstarve_dedicated_server_nullrenderer_x64",
		"dontstarve_dedicated_server_nullrenderer_x64_1",
		"dontstarve_dedicated_server_nullrenderer_x64_luajit":
		return true
	}
	return false
}

// runtimeModeFromProcessArgs derives the actual runtime mode from a DST server
// command line. The explicit -lua_vm_type argument wins; otherwise the legacy
// _luajit binary means LuaJIT and base binaries mean Game Lua.
func runtimeModeFromProcessArgs(args []string) (string, bool) {
	if len(args) == 0 {
		return "", false
	}
	vmType := ""
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "-lua_vm_type" && i+1 < len(args):
			vmType = args[i+1]
			i++
		case strings.HasPrefix(args[i], "-lua_vm_type="):
			vmType = strings.TrimPrefix(args[i], "-lua_vm_type=")
		}
	}
	if vmType != "" {
		if mode := levelConfig.RuntimeModeFromVMType(vmType); mode != "" {
			return mode, true
		}
		return "", false
	}
	switch filepath.Base(args[0]) {
	case "dontstarve_dedicated_server_nullrenderer_x64_luajit":
		return levelConfig.RuntimeModeLuaJIT, true
	case "dontstarve_dedicated_server_nullrenderer",
		"dontstarve_dedicated_server_nullrenderer_x64",
		"dontstarve_dedicated_server_nullrenderer_x64_1":
		return levelConfig.RuntimeModeGame, true
	default:
		return "", false
	}
}

// ActualRuntimeMode returns the running world's runtime mode when it can be
// determined from the server process arguments.
func ActualRuntimeMode(cluster, level string) (string, bool) {
	args, ok, err := levelProcessArgs(cluster, level)
	if err != nil || !ok {
		return "", false
	}
	return runtimeModeFromProcessArgs(args)
}

func linuxLevelProcessArgs(cluster, level string) ([]string, bool, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false, err
	}
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
		if len(args) == 0 || !isDstServerExecutable(args[0]) {
			continue
		}
		processCluster, shard := parseClusterShardArgs(args)
		if processCluster == cluster && shard == level {
			return args, true, nil
		}
	}
	return nil, false, nil
}

func psLevelProcessArgs(cluster, level string) ([]string, bool, error) {
	output, err := exec.Command("ps", "-eo", "pid=,args=").Output()
	if err != nil {
		return nil, false, err
	}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if _, err := strconv.Atoi(fields[0]); err != nil {
			continue
		}
		args := fields[1:]
		if !isDstServerExecutable(args[0]) {
			continue
		}
		processCluster, shard := parseClusterShardArgs(args)
		if processCluster == cluster && shard == level {
			return args, true, nil
		}
	}
	return nil, false, nil
}

func levelProcessArgs(cluster, level string) ([]string, bool, error) {
	if runtime.GOOS == "linux" {
		return linuxLevelProcessArgs(cluster, level)
	}
	return psLevelProcessArgs(cluster, level)
}

func linuxLevelProcessPIDs(cluster, level string) ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
		if len(args) == 0 || !isDstServerExecutable(args[0]) {
			continue
		}
		processCluster, shard := parseClusterShardArgs(args)
		if processCluster == cluster && shard == level {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

func psLevelProcessPIDs(cluster, level string) ([]int, error) {
	output, err := exec.Command("ps", "-eo", "pid=,args=").Output()
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		args := fields[1:]
		if !isDstServerExecutable(args[0]) {
			continue
		}
		processCluster, shard := parseClusterShardArgs(args)
		if processCluster == cluster && shard == level {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

func levelProcessPIDs(cluster, level string) ([]int, error) {
	if runtime.GOOS == "linux" {
		return linuxLevelProcessPIDs(cluster, level)
	}
	return psLevelProcessPIDs(cluster, level)
}

func levelProcessStats(cluster, level string) (DstPsAux, error) {
	output, err := exec.Command("ps", "-eo", "pid=,pcpu=,pmem=,vsz=,rss=,args=").Output()
	if err != nil {
		return DstPsAux{}, err
	}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		if _, err := strconv.Atoi(fields[0]); err != nil {
			continue
		}
		args := fields[5:]
		if !isDstServerExecutable(args[0]) {
			continue
		}
		processCluster, shard := parseClusterShardArgs(args)
		if processCluster == cluster && shard == level {
			return DstPsAux{
				CpuUage: fields[1],
				MemUage: fields[2],
				VSZ:     fields[3],
				RSS:     fields[4],
			}, nil
		}
	}
	return DstPsAux{}, nil
}

// LinuxWorldProcesses matches complete argv values rather than fixed ps columns.
func LinuxWorldProcesses(cluster string) (map[string]DstPsAux, error) {
	output, err := exec.Command("ps", "-eo", "pid=,pcpu=,pmem=,vsz=,rss=").Output()
	if err != nil {
		return nil, err
	}
	result := map[string]DstPsAux{}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 5 {
			continue
		}
		if _, err := strconv.ParseUint(fields[0], 10, 32); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", fields[0], "cmdline"))
		if err != nil {
			continue // A process may exit between the snapshot and this read.
		}
		args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
		if len(args) == 0 || !isDstServerExecutable(args[0]) {
			continue
		}
		processCluster, shard := parseClusterShardArgs(args)
		if processCluster != cluster || shard == "" {
			continue
		}
		result[shard] = DstPsAux{CpuUage: fields[1], MemUage: fields[2], VSZ: fields[3], RSS: fields[4]}
	}
	return result, nil
}
