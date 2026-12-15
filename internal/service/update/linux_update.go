package update

import (
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/moddownload"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
)

type LinuxUpdate struct {
	dstConfig dstConfig.Config
	repair    *moddownload.Service
}

func NewLinuxUpdate(dstConfig dstConfig.Config, repair *moddownload.Service) *LinuxUpdate {
	return &LinuxUpdate{
		dstConfig: dstConfig,
		repair:    repair,
	}
}

func (u LinuxUpdate) Update(clusterName string) error {
	config, err := u.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	steamcmd := config.Steamcmd
	if steamcmd == "" {
		return fmt.Errorf("未配置 steamcmd 路径")
	}
	installDir := config.Force_install_dir
	if config.Beta == 1 {
		installDir += "-beta"
	}
	args := []string{"+login", "anonymous", "+force_install_dir", installDir, "+app_update", "343050"}
	if config.Beta == 1 {
		args = append(args, "-beta", "updatebeta")
	}
	args = append(args, "validate", "+quit")

	run := func() error {
		var cmd *exec.Cmd
		if config.Bin == 86 {
			cmd = exec.Command("box86", append([]string{"./linux32/steamcmd"}, args...)...)
			cmd.Dir = steamcmd
		} else if fileUtils.Exists(filepath.Join(steamcmd, "steamcmd.sh")) {
			cmd = exec.Command(filepath.Join(steamcmd, "steamcmd.sh"), args...)
		} else {
			cmd = exec.Command(filepath.Join(steamcmd, "steamcmd"), args...)
		}
		log.Println("正在更新游戏", "cluster: ", clusterName, "command: ", cmd)
		output, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("更新游戏失败: %w: %s", err, string(output))
		}
		return nil
	}

	if err := run(); err != nil {
		log.Println("更新游戏失败，清理 Steam 下载缓存后重试一次", "cluster: ", clusterName, "error: ", err)
		cleanupSteamDownloadCache(config)
		if retryErr := run(); retryErr != nil {
			return retryErr
		}
	}
	return u.repairAfterUpdate(clusterName)
}

func (u LinuxUpdate) repairAfterUpdate(clusterName string) error {
	if err := u.repair.Ensure(clusterName); err != nil {
		return fmt.Errorf("游戏已更新，但模组下载自动修复失败: %w", err)
	}
	return nil
}

func cleanupSteamDownloadCache(config dstConfig.DstConfig) {
	dstInstallDir := config.Force_install_dir
	if config.Beta == 1 {
		dstInstallDir += "-beta"
	}
	paths := []string{
		filepath.Join(dstInstallDir, "steamapps", "downloading"),
		filepath.Join(dstInstallDir, "steamapps", "temp"),
		filepath.Join(dstInstallDir, "steamapps", "appmanifest_343050.acf"),
	}
	for _, path := range paths {
		if err := os.RemoveAll(path); err != nil {
			log.Println("清理 Steam 下载缓存失败", "path: ", path, "error: ", err)
		}
	}
}
