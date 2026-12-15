package update

import (
	"dst-admin-go/internal/service/dstConfig"
	"fmt"
	"log"
	"os/exec"
	"path/filepath"
)

type WindowUpdate struct {
	dstConfig dstConfig.Config
}

func NewWindowUpdate(dstConfig dstConfig.Config) *WindowUpdate {
	return &WindowUpdate{
		dstConfig: dstConfig,
	}
}

func (u WindowUpdate) Update(clusterName string) error {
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
	cmd := exec.Command(filepath.Join(steamcmd, "steamcmd.exe"), args...)
	cmd.Dir = steamcmd
	log.Println("正在更新游戏", "cluster: ", clusterName, "command: ", cmd)
	output, err := cmd.CombinedOutput()
	if len(output) > 0 {
		log.Println(string(output))
	}
	if err != nil {
		return fmt.Errorf("更新游戏失败: %w", err)
	}
	return nil
}
