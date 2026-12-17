package game

import (
	"bytes"
	luajitlauncher "dst-admin-go/internal/luajit/launcher"
	"dst-admin-go/internal/pkg/utils/shellUtils"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/flpatch"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/moddownload"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	dstX64BinaryName      = "dontstarve_dedicated_server_nullrenderer_x64"
	dstLegacyLuaJITBinary = "dontstarve_dedicated_server_nullrenderer_x64_luajit"
	// Keep in sync with internal/luajit launcherPrefixText.
	managedLauncherPrefix = "#!/bin/sh\n# DST Admin LuaJIT launcher v1\n"
)

type LinuxProcess struct {
	dstConfig        dstConfig.Config
	levelConfigUtils *levelConfig.LevelConfigUtils
	mu               sync.Mutex // 保护启动/停止操作，防止并发执行
	patch            *flpatch.Service
	repair           *moddownload.Service
}

func NewLinuxProcess(dstConfig dstConfig.Config, levelConfigUtils *levelConfig.LevelConfigUtils, patch *flpatch.Service, repair *moddownload.Service) *LinuxProcess {
	return &LinuxProcess{
		dstConfig:        dstConfig,
		levelConfigUtils: levelConfigUtils,
		patch:            patch,
		repair:           repair,
	}
}

func (p *LinuxProcess) SessionName(clusterName, levelName string) string {
	return "DST_8level_" + levelName + "_" + clusterName
}

func (p *LinuxProcess) Start(clusterName, levelName string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if err := p.repair.Ensure(clusterName); err != nil {
		return err
	}
	managed, _, patchEnv, err := p.patch.LaunchSettings(clusterName)
	if err != nil {
		return err
	}
	if err := p.stop(clusterName, levelName); err != nil {
		return err
	}
	return p.launchLevel(clusterName, levelName, managed, patchEnv)
}

func (p *LinuxProcess) launchLevel(clusterName, levelName string, managed bool, patchEnv []string) error {
	cluster, err := p.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	bin := cluster.LaunchArch()
	runtimeMode := ""
	lastRuntimeMode := ""
	if p.levelConfigUtils != nil {
		if lc, err := p.levelConfigUtils.GetLevelConfig(clusterName); err == nil {
			for _, item := range lc.LevelList {
				if item.File == levelName {
					runtimeMode = item.RuntimeMode
					lastRuntimeMode = item.LastRuntimeMode
					break
				}
			}
		}
	}
	effectiveMode := levelConfig.ResolveLaunchRuntimeMode(runtimeMode, lastRuntimeMode, cluster.Bin)
	dstInstallDir := cluster.Force_install_dir
	if cluster.Beta == 1 {
		dstInstallDir = dstInstallDir + "-beta"
	}
	ugcDirectory := cluster.Ugc_directory
	persistent_storage_root := cluster.Persistent_storage_root
	conf_dir := cluster.Conf_dir
	sessionName := p.SessionName(clusterName, levelName)
	target := resolveLinuxLaunchTarget(bin, dstInstallDir, effectiveMode)
	binDir := target.binDir
	if binDir == "bin64" {
		changed, upgradeErr := luajitlauncher.EnsureManaged(dstInstallDir)
		if upgradeErr != nil {
			return upgradeErr
		}
		if changed {
			log.Println("已自动升级 LuaJIT 托管启动器（补全注入环境并迁移 libInjector.so）")
		}
	}
	executable := target.executable
	prefix := target.prefix
	commandArgs := make([]string, 0, 12+len(patchEnv)+len(prefix))
	if managed {
		commandArgs = append(commandArgs, "env")
		commandArgs = append(commandArgs, patchEnv...)
	}
	commandArgs = append(commandArgs, prefix...)
	commandArgs = append(commandArgs, executable, "-console", "-cluster", clusterName, "-shard", levelName)
	if binDir == "bin64" && !target.legacyJIT {
		if vmType := levelConfig.VMTypeFromRuntimeMode(effectiveMode); vmType != "" {
			commandArgs = append(commandArgs, "-lua_vm_type="+vmType)
		}
	}

	if ugcDirectory != "" {
		commandArgs = append(commandArgs, "-ugc_directory", ugcDirectory)
	}
	if persistent_storage_root != "" {
		commandArgs = append(commandArgs, "-persistent_storage_root", persistent_storage_root)
	}
	if conf_dir != "" {
		commandArgs = append(commandArgs, "-conf_dir", conf_dir)
	}
	cmd := exec.Command("screen", screenLaunchArgs(sessionName, commandArgs)...)
	cmd.Dir = filepath.Join(dstInstallDir, binDir)
	log.Println("正在启动世界", "cluster:", clusterName, "level:", levelName, "补丁由面板管理:", managed)
	return cmd.Run()
}

// shellQuoteArg safely quotes one launcher argument for the sh -c command used
// by screen.
func shellQuoteArg(arg string) string {
	if arg == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(arg, "'", `'"'"'`) + "'"
}

// screenLaunchArgs keeps stdin attached to screen's PTY so screen -X stuff can
// still deliver console commands, while redirecting stdout/stderr away from
// the PTY. Detached screen windows can stop draining stdout (for example while
// loading many workshop mods), which blocks DST on a full PTY write buffer and
// makes world startup hang indefinitely. DST writes its own server_log.txt, so
// console output does not need the PTY.
func screenLaunchArgs(sessionName string, commandArgs []string) []string {
	quoted := make([]string, len(commandArgs))
	for i, arg := range commandArgs {
		quoted[i] = shellQuoteArg(arg)
	}
	command := strings.Join(quoted, " ") + " >/dev/null 2>&1"
	return []string{"-d", "-m", "-S", sessionName, "sh", "-c", command}
}

type linuxLaunchTarget struct {
	binDir     string
	executable string
	prefix     []string
	legacyJIT  bool
}

func resolveLinuxLaunchTarget(baseBin int, installDir, effectiveMode string) linuxLaunchTarget {
	target := linuxLaunchTarget{
		binDir:     "bin64",
		executable: "./" + dstX64BinaryName,
	}
	switch baseBin {
	case 64, 100:
	case 86:
		target.prefix = []string{"box86"}
	case 2664:
		target.prefix = []string{"box64"}
	default:
		target.binDir = "bin"
		target.executable = "./dontstarve_dedicated_server_nullrenderer"
		return target
	}
	x64Path := filepath.Join(installDir, "bin64", dstX64BinaryName)
	legacyPath := filepath.Join(installDir, "bin64", dstLegacyLuaJITBinary)
	// The managed v2 launcher replaces the x64 entry point and execs the
	// original binary as x64_1. Only prefer the legacy v1 _luajit binary when
	// the managed launcher is not installed and LuaJIT is requested.
	if (baseBin == 64 || baseBin == 100) && effectiveMode == levelConfig.RuntimeModeLuaJIT &&
		!isManagedLauncher(x64Path) && isRegularFile(legacyPath) {
		target.executable = "./" + dstLegacyLuaJITBinary
		target.legacyJIT = true
	}
	return target
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func isManagedLauncher(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	header := make([]byte, len(managedLauncherPrefix))
	if _, err := io.ReadFull(f, header); err != nil {
		return false
	}
	return bytes.Equal(header, []byte(managedLauncherPrefix))
}

func (p *LinuxProcess) shutdownLevel(clusterName, levelName string) error {
	ok, err := p.Status(clusterName, levelName)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	log.Println("正在shutdown世界", "cluster: ", clusterName, "level: ", levelName)
	return p.Command(clusterName, levelName, "c_shutdown(true)")
}

func (p *LinuxProcess) killLevel(clusterName, level string) error {
	pids, err := levelProcessPIDs(clusterName, level)
	if err != nil {
		return err
	}
	var errs []error
	for _, pid := range pids {
		proc, err := os.FindProcess(pid)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		log.Println("正在kill世界", "pid:", pid, "cluster: ", clusterName, "level: ", level)
		if err := proc.Kill(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (p *LinuxProcess) Stop(clusterName, levelName string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stop(clusterName, levelName)
}

// stop 内部实现，不加锁，供 Start 等方法内部使用
func (p *LinuxProcess) stop(clusterName, levelName string) error {
	running, err := p.Status(clusterName, levelName)
	if err == nil && !running {
		// 世界未运行时直接返回，避免启动流程白白等待 3 秒。
		return nil
	}

	_ = p.shutdownLevel(clusterName, levelName)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ok, statusErr := p.Status(clusterName, levelName); statusErr == nil && !ok {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}

	for i := uint8(1); i <= 3; i++ {
		if ok, statusErr := p.Status(clusterName, levelName); statusErr == nil && !ok {
			return nil
		}
		_ = p.shutdownLevel(clusterName, levelName)
		log.Println("正在第", i, "次stop世界", "cluster: ", clusterName, "level: ", levelName)
		time.Sleep(1 * time.Second)
	}
	if ok, statusErr := p.Status(clusterName, levelName); statusErr == nil && !ok {
		return nil
	}
	log.Println("使用kill命令强制结束世界", "cluster: ", clusterName, "level: ", levelName)
	return p.killLevel(clusterName, levelName)
}

func (p *LinuxProcess) StartAll(clusterName string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if err := p.repair.Ensure(clusterName); err != nil {
		return err
	}
	managed, _, patchEnv, err := p.patch.LaunchSettings(clusterName)
	if err != nil {
		return err
	}
	err = p.stopAll(clusterName)
	if err != nil {
		return err
	}
	config, err := p.levelConfigUtils.GetLevelConfig(clusterName)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	errorsByLevel := make([]error, len(config.LevelList))
	wg.Add(len(config.LevelList))
	for i := range config.LevelList {
		go func(i int) {
			defer func() {
				wg.Done()
				if r := recover(); r != nil {
					log.Println(r)
					errorsByLevel[i] = fmt.Errorf("启动世界异常：%v", r)
				}
			}()
			levelName := config.LevelList[i].File
			err := p.launchLevel(clusterName, levelName, managed, patchEnv)
			if err != nil {
				log.Println(err)
				errorsByLevel[i] = fmt.Errorf("%s: %w", levelName, err)
				return
			}
		}(i)
	}
	ClearScreen()
	wg.Wait()
	return errors.Join(errorsByLevel...)
}

func (p *LinuxProcess) StopAll(clusterName string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopAll(clusterName)
}

// stopAll 内部实现，不加锁，供 StartAll 等方法内部调用
func (p *LinuxProcess) stopAll(clusterName string) error {
	config, err := p.levelConfigUtils.GetLevelConfig(clusterName)
	if err != nil {
		log.Panicln(err)
	}
	var wg sync.WaitGroup
	wg.Add(len(config.LevelList))
	for i := range config.LevelList {
		go func(i int) {
			defer func() {
				wg.Done()
				if r := recover(); r != nil {
					log.Println(r)
				}
			}()
			levelName := config.LevelList[i].File
			err := p.stop(clusterName, levelName)
			if err != nil {
				return
			}
		}(i)
	}
	wg.Wait()
	return nil
}

func (p *LinuxProcess) Status(clusterName, levelName string) (bool, error) {
	pids, err := levelProcessPIDs(clusterName, levelName)
	if err != nil {
		return false, err
	}
	return len(pids) > 0, nil
}

func (p *LinuxProcess) Command(clusterName, levelName, command string) error {
	// Do not route remote console commands through `sh -c`: panel commands often
	// contain Lua string quotes (for example c_give("cutgrass", 1)).  Shell
	// parsing strips or reinterprets those quotes before `screen` receives them,
	// causing DST to execute c_give(cutgrass, 1) or print(FOO) instead of the
	// intended Lua.  Pass argv directly so the command text is delivered exactly.
	return exec.Command(
		"screen",
		"-S", p.SessionName(clusterName, levelName),
		"-p", "0",
		"-X", "stuff",
		command+"\n",
	).Run()
}

func (p *LinuxProcess) PsAuxSpecified(clusterName, levelName string) DstPsAux {
	aux, err := levelProcessStats(clusterName, levelName)
	if err != nil {
		log.Println("读取进程状态失败:", err)
		return DstPsAux{}
	}
	return aux
}

const (
	// ClearScreenCmd 检查目前所有的screen作业，并删除已经无法使用的screen作业
	ClearScreenCmd = "screen -wipe "
)

func ClearScreen() bool {
	result, err := shellUtils.Shell(ClearScreenCmd)
	if err != nil {
		return false
	}
	res := strings.Split(result, "\n")[0]
	return res != ""
}
