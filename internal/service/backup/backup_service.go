package backup

import (
	archivezip "archive/zip"
	"context"
	"dst-admin-go/internal/model"
	pkcontext "dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/pkg/utils/dstUtils"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/pkg/utils/zip"
	"dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/operation"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// MaxBackupUploadSize limits the entire multipart request to 2 GiB.
const MaxBackupUploadSize = int64(2 << 30)

type BackupService struct {
	db          *gorm.DB
	archive     *archive.PathResolver
	dstConfig   dstConfig.Config
	gameProcess game.Process
	leases      *operation.LeaseManager
	jobs        *operation.JobService

	snapshotMu     sync.Mutex
	snapshotCancel context.CancelFunc
	snapshotWg     sync.WaitGroup
}

func NewBackupService(db *gorm.DB, archive *archive.PathResolver, dstConfig dstConfig.Config, gameProcess game.Process) *BackupService {
	return &BackupService{
		db:          db,
		archive:     archive,
		dstConfig:   dstConfig,
		gameProcess: gameProcess,
		leases:      operation.NewLeaseManager(),
	}
}

// SetLeaseManager injects the shared operation lease manager.
func (b *BackupService) SetLeaseManager(leases *operation.LeaseManager) {
	if leases != nil {
		b.leases = leases
	}
}

// SetJobService injects the shared job/progress service.
func (b *BackupService) SetJobService(jobs *operation.JobService) {
	b.jobs = jobs
}

func (b *BackupService) runOperation(kind, clusterName, target string, fn func() error) error {
	run := func() error {
		if b.jobs == nil {
			return fn()
		}
		_, err := b.jobs.RunSync(kind, clusterName, target, func(update func(int, string)) (interface{}, error) {
			update(10, "准备中")
			if err := fn(); err != nil {
				return nil, err
			}
			update(100, "完成")
			return nil, nil
		})
		return err
	}
	if b.leases == nil {
		return run()
	}
	return b.leases.WithLease("backup:"+clusterName, "backup-service", run)
}

type BackupInfo struct {
	FileName   string    `json:"fileName"`
	FileSize   int64     `json:"fileSize"`
	CreateTime time.Time `json:"createTime"`
	Time       int64     `json:"time"`
}

type BackupSnapshot struct {
	Enable       int `json:"enable"`
	Interval     int `json:"interval"`
	MaxSnapshots int `json:"maxSnapshots"`
	IsCSave      int `json:"isCSave"`
}

func (b *BackupService) GetBackupList(clusterName string) ([]BackupInfo, error) {
	config, err := b.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return nil, err
	}
	backupPath := config.Backup
	if backupPath == "" || !fileUtils.Exists(backupPath) {
		return []BackupInfo{}, nil
	}
	entries, err := os.ReadDir(backupPath)
	if err != nil {
		return nil, err
	}
	backupList := make([]BackupInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !isZipBackupName(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		backupList = append(backupList, BackupInfo{
			FileName:   entry.Name(),
			FileSize:   info.Size(),
			CreateTime: info.ModTime(),
			Time:       info.ModTime().Unix(),
		})
	}
	return backupList, nil
}

func (b *BackupService) RenameBackup(clusterName, fileName, newName string) error {
	if b.leases != nil {
		return b.leases.WithLease("backup:"+clusterName, "backup-service", func() error {
			return b.renameBackup(clusterName, fileName, newName)
		})
	}
	return b.renameBackup(clusterName, fileName, newName)
}

func (b *BackupService) renameBackup(clusterName, fileName, newName string) error {
	config, err := b.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	fileName = strings.TrimSpace(fileName)
	newName = strings.TrimSpace(newName)
	if !isZipBackupName(fileName) {
		return errors.New("只允许重命名 .zip 备份文件")
	}
	if !strings.HasSuffix(strings.ToLower(newName), ".zip") {
		newName += ".zip"
	}
	if !isZipBackupName(newName) {
		return errors.New("非法的新备份文件名")
	}
	src, err := validate.SafeJoin(config.Backup, fileName)
	if err != nil {
		return err
	}
	dst, err := validate.SafeJoin(config.Backup, newName)
	if err != nil {
		return err
	}
	if !fileUtils.Exists(src) {
		return errors.New("备份文件不存在")
	}
	return os.Rename(src, dst)
}

func (b *BackupService) DeleteBackup(clusterName string, fileNames []string) error {
	if b.leases != nil {
		return b.leases.WithLease("backup:"+clusterName, "backup-service", func() error {
			return b.deleteBackup(clusterName, fileNames)
		})
	}
	return b.deleteBackup(clusterName, fileNames)
}

func (b *BackupService) deleteBackup(clusterName string, fileNames []string) error {
	config, err := b.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	for _, fileName := range fileNames {
		if !isZipBackupName(fileName) {
			return errors.New("只允许删除 .zip 备份文件: " + fileName)
		}
		filePath, err := validate.SafeJoin(config.Backup, fileName)
		if err != nil {
			return err
		}
		if !fileUtils.Exists(filePath) {
			continue
		}
		if err := os.Remove(filePath); err != nil {
			return err
		}
	}
	return nil
}

func (b *BackupService) RestoreBackup(clusterName, backupName string) error {
	return b.runOperation("backup.restore", clusterName, backupName, func() error {
		return b.restoreBackup(clusterName, backupName)
	})
}

func (b *BackupService) restoreBackup(clusterName, backupName string) error {
	if !isZipBackupName(backupName) {
		return errors.New("只允许恢复 .zip 备份文件")
	}
	config, err := b.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	filePath, err := validate.SafeJoin(config.Backup, backupName)
	if err != nil {
		return err
	}
	info, err := os.Stat(filePath)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("备份文件不是普通文件")
	}
	clusterName = strings.TrimSpace(clusterName)
	if clusterName == "" || strings.ContainsAny(clusterName, `/\`) || strings.Contains(clusterName, "..") {
		return errors.New("集群名称无效")
	}
	for _, lv := range []string{"Master", "Caves"} {
		if b.gameProcess == nil {
			break
		}
		running, err := b.gameProcess.Status(clusterName, lv)
		if err != nil {
			return err
		}
		if running {
			return errors.New("请先停止所有世界再恢复备份")
		}
	}

	clusterPath := b.archive.ClusterPath(clusterName)
	parent := filepath.Dir(clusterPath)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp(parent, ".restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	if err := zip.Unzip3(filePath, tmpDir); err != nil {
		return err
	}
	if !fileUtils.Exists(filepath.Join(tmpDir, "cluster.ini")) {
		return errors.New("备份文件中缺少 cluster.ini")
	}

	oldPath := ""
	if fileUtils.Exists(clusterPath) {
		oldPath = clusterPath + ".restore-old-" + time.Now().Format("20060102150405.000000000")
		if err := os.Rename(clusterPath, oldPath); err != nil {
			return err
		}
	}
	if err := os.Rename(tmpDir, clusterPath); err != nil {
		if oldPath != "" {
			_ = os.Rename(oldPath, clusterPath)
		}
		return err
	}
	if oldPath != "" {
		_ = os.RemoveAll(oldPath)
	}

	modoverride, err := fileUtils.ReadFile(b.archive.ModoverridesPath(clusterName, "Master"))
	if err != nil {
		log.Println("读取模组失败", err)
		return nil
	}
	config, err = b.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		log.Println(err.Error())
		return nil
	}
	if err := dstUtils.DedicatedServerModsSetup(config, modoverride); err != nil {
		log.Println(err.Error())
	}
	return nil
}

func (b *BackupService) CreateBackup(clusterName, backupName string) error {
	return b.runOperation("backup.create", clusterName, backupName, func() error {
		return b.createBackup(clusterName, backupName)
	})
}

func (b *BackupService) createBackup(clusterName, backupName string) error {
	config, err := b.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	backupPath := config.Backup
	if backupPath == "" {
		return errors.New("备份目录未配置")
	}
	backupName = strings.TrimSpace(backupName)
	if backupName == "" {
		backupName = b.GenGameBackUpName(clusterName)
	} else if !strings.HasSuffix(strings.ToLower(backupName), ".zip") {
		backupName += ".zip"
	}
	if !isZipBackupName(backupName) {
		return errors.New("非法备份文件名")
	}
	dst, err := validate.SafeJoin(backupPath, backupName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(backupPath, 0755); err != nil {
		return err
	}

	// 执行 CSave 命令
	if b.gameProcess != nil {
		if err := b.gameProcess.Command(clusterName, "Master", "c_save()"); err != nil {
			log.Println("CSave command error:", err)
		}
		time.Sleep(2 * time.Second)
	}

	src := b.archive.ClusterPath(clusterName)
	if !fileUtils.Exists(src) {
		return errors.New("存档目录不存在")
	}
	tmp, err := os.CreateTemp(backupPath, ".backup-*.zip")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	tmp.Close()
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)
	if err := zip.Zip(src, tmpPath); err != nil {
		return err
	}
	return os.Rename(tmpPath, dst)
}

func (b *BackupService) DownloadBackup(c *gin.Context) {
	fileName := c.Query("fileName")
	if !isZipBackupName(fileName) {
		c.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
			Code: http.StatusBadRequest,
			Msg:  "只允许下载 .zip 格式的存档或备份文件",
		})
		return
	}

	clusterName := pkcontext.GetClusterName(c)
	config, err := b.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, response.Response{
			Code: http.StatusInternalServerError,
			Msg:  "无法读取备份目录配置",
		})
		return
	}
	filePath, err := validate.SafeJoin(config.Backup, fileName)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, response.Response{Code: http.StatusBadRequest, Msg: "非法文件名"})
		return
	}
	file, err := os.Open(filePath)
	if err != nil {
		status := http.StatusInternalServerError
		if os.IsNotExist(err) {
			status = http.StatusNotFound
		}
		c.AbortWithStatusJSON(status, response.Response{Code: status, Msg: "无法打开备份文件"})
		return
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, response.Response{
			Code: http.StatusInternalServerError,
			Msg:  "无法读取备份文件信息",
		})
		return
	}
	if !info.Mode().IsRegular() {
		c.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
			Code: http.StatusBadRequest,
			Msg:  "只允许下载 ZIP 文件",
		})
		return
	}
	if _, err := archivezip.NewReader(file, info.Size()); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
			Code: http.StatusBadRequest,
			Msg:  "备份文件不是有效的 ZIP 压缩包",
		})
		return
	}
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": fileName}))
	c.Header("Content-Transfer-Encoding", "binary")
	http.ServeContent(c.Writer, c.Request, fileName, info.ModTime(), file)
}

func isZipBackupName(fileName string) bool {
	return validate.BackupZipName(fileName)
}

func (b *BackupService) UploadBackup(c *gin.Context) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxBackupUploadSize)
	file, err := c.FormFile("file")
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
			Code: http.StatusBadRequest,
			Msg:  "请通过 file 字段上传 ZIP 存档或备份文件（最大 2 GiB）",
		})
		return false
	}
	if !isZipBackupName(file.Filename) {
		c.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
			Code: http.StatusBadRequest,
			Msg:  "只允许上传 .zip 格式的存档或备份文件",
		})
		return false
	}
	upload, err := file.Open()
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, response.Response{
			Code: http.StatusInternalServerError,
			Msg:  "无法读取上传文件",
		})
		return false
	}
	defer upload.Close()
	if _, err := archivezip.NewReader(upload, file.Size); err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
			Code: http.StatusBadRequest,
			Msg:  "上传文件不是有效的 ZIP 压缩包",
		})
		return false
	}

	clusterName := pkcontext.GetClusterName(c)
	config, err := b.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, response.Response{
			Code: http.StatusInternalServerError,
			Msg:  "无法读取备份目录配置",
		})
		return false
	}
	dst, err := validate.SafeJoin(config.Backup, file.Filename)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
			Code: http.StatusBadRequest,
			Msg:  "非法备份文件名",
		})
		return false
	}
	if fileUtils.Exists(dst) {
		c.AbortWithStatusJSON(http.StatusConflict, response.Response{
			Code: http.StatusConflict,
			Msg:  "同名备份已存在",
		})
		return false
	}
	if err := os.MkdirAll(config.Backup, 0755); err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, response.Response{Code: 500, Msg: "无法创建备份目录"})
		return false
	}

	// 上传文件至指定的完整文件路径
	if err := c.SaveUploadedFile(file, dst); err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, response.Response{
			Code: http.StatusInternalServerError,
			Msg:  "保存备份文件失败",
		})
		return false
	}

	return true
}

func (b *BackupService) GetSnapshotSetting() (model.BackupSnapshot, error) {
	var snapshot model.BackupSnapshot
	err := b.db.First(&snapshot).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return snapshot, nil
	}
	return snapshot, err
}

func (b *BackupService) SaveSnapshotSetting(input model.BackupSnapshot) (model.BackupSnapshot, error) {
	var snapshot model.BackupSnapshot
	err := b.db.First(&snapshot).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return snapshot, err
	}
	snapshot.Name = input.Name
	snapshot.Enable = input.Enable
	snapshot.Interval = input.Interval
	snapshot.MaxSnapshots = input.MaxSnapshots
	snapshot.IsCSave = input.IsCSave
	if snapshot.ID == 0 {
		err = b.db.Create(&snapshot).Error
	} else {
		err = b.db.Save(&snapshot).Error
	}
	return snapshot, err
}

// StartSnapshotSchedule runs the snapshot loop until ctx is cancelled. Calling
// StartSnapshotSchedule twice is a no-op; StopSnapshotSchedule waits for exit.
func (b *BackupService) StartSnapshotSchedule(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	b.snapshotMu.Lock()
	if b.snapshotCancel != nil {
		b.snapshotMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	b.snapshotCancel = cancel
	b.snapshotMu.Unlock()

	b.snapshotWg.Add(1)
	go func() {
		defer b.snapshotWg.Done()
		b.snapshotLoop(ctx)
	}()
}

// StopSnapshotSchedule stops the snapshot loop and waits for it.
func (b *BackupService) StopSnapshotSchedule() {
	b.snapshotMu.Lock()
	cancel := b.snapshotCancel
	b.snapshotCancel = nil
	b.snapshotMu.Unlock()
	if cancel != nil {
		cancel()
	}
	b.snapshotWg.Wait()
}

func (b *BackupService) snapshotLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	var lastRun time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := b.RunSnapshotOnce(ctx, &lastRun); err != nil {
				log.Println("[Snapshot]", err)
			}
		}
	}
}

// RunSnapshotOnce performs one scheduled-snapshot check. lastRun is updated
// when a snapshot is created so the interval survives across ticks.
func (b *BackupService) RunSnapshotOnce(ctx context.Context, lastRun *time.Time) error {
	snapshot, err := b.GetSnapshotSetting()
	if err != nil {
		return fmt.Errorf("读取快照配置失败: %w", err)
	}
	if snapshot.Enable != 1 {
		return nil
	}
	if snapshot.Interval <= 0 {
		snapshot.Interval = 8
	}
	if snapshot.MaxSnapshots <= 0 {
		snapshot.MaxSnapshots = 6
	}
	if lastRun != nil && !lastRun.IsZero() && time.Since(*lastRun) < time.Duration(snapshot.Interval)*time.Minute {
		return nil
	}
	config, err := b.dstConfig.GetDstConfig("")
	if err != nil {
		return fmt.Errorf("读取集群配置失败: %w", err)
	}
	clusterName := config.Cluster
	if clusterName == "" {
		return errors.New("集群名称为空")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	snapshotPrefix := "(snapshot)"
	if snapshot.IsCSave == 1 {
		if err := b.gameProcess.Command(clusterName, "Master", "c_save()"); err != nil {
			log.Println("CSave command error:", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	if err := b.CreateSnapshotBackup(snapshotPrefix, clusterName); err != nil {
		return fmt.Errorf("创建快照失败: %w", err)
	}
	if lastRun != nil {
		*lastRun = time.Now()
	}
	if err := b.DeleteBackupSnapshots(snapshotPrefix, snapshot.MaxSnapshots, clusterName, config.Backup); err != nil {
		return fmt.Errorf("清理旧快照失败: %w", err)
	}
	return nil
}

func (b *BackupService) CreateSnapshotBackup(prefix, clusterName string) error {
	config, err := b.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(config.Backup, 0755); err != nil {
		return err
	}
	src := b.archive.ClusterPath(clusterName)
	backupName := b.GenBackUpSnapshotName(prefix, clusterName)
	dst, err := validate.SafeJoin(config.Backup, backupName)
	if err != nil {
		return err
	}
	log.Println("[Snapshot]正在定时创建游戏备份", "src: ", src, "dst: ", dst)
	return zip.Zip(src, dst)
}

func (b *BackupService) DeleteBackupSnapshots(prefix string, maxSnapshots int, clusterName, backupPath string) error {
	if maxSnapshots <= 0 {
		return nil
	}
	log.Println("[Snapshot]正在删除快照备份", "maxSnapshots", maxSnapshots, "clusterName: ", clusterName)

	backupList, err := b.GetBackupList(clusterName)
	if err != nil {
		return err
	}
	newBackupList := make([]BackupInfo, 0, len(backupList))
	for i := range backupList {
		name := backupList[i].FileName
		if strings.HasPrefix(name, prefix) {
			newBackupList = append(newBackupList, backupList[i])
		}
	}
	if len(newBackupList) > maxSnapshots {
		deleteBackupList := newBackupList[:len(newBackupList)-maxSnapshots]
		for i := range deleteBackupList {
			filePath, err := validate.SafeJoin(backupPath, deleteBackupList[i].FileName)
			if err != nil {
				return err
			}
			log.Println("删除快照备份", filePath)
			if !fileUtils.Exists(filePath) {
				continue
			}
			if err := os.Remove(filePath); err != nil {
				return err
			}
		}
	}
	return nil
}

// GenGameBackUpName 备份名称增加存档信息如  猜猜我是谁的世界-10天-spring-1-20-2023071415
func (b *BackupService) GenGameBackUpName(clusterName string) string {
	return time.Now().Format("2006年01月02日15点04分05秒") + "_" + clusterName + ".zip"
}

func (b *BackupService) GenBackUpSnapshotName(prefix, clusterName string) string {
	return prefix + b.GenGameBackUpName(clusterName)
}
