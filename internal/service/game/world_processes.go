package game

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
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
	case "dontstarve_dedicated_server_nullrenderer", "dontstarve_dedicated_server_nullrenderer_x64", "dontstarve_dedicated_server_nullrenderer_x64_luajit":
		return true
	}
	return false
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
