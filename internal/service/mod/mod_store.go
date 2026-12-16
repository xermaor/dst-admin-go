package mod

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/pkg/validate"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

func (s *ModService) SubscribeModByModId(clusterName, modId, lang string) (*model.ModInfo, error) {
	return s.runModOperation("mod.subscribe", clusterName, modId, func() (*model.ModInfo, error) {
		return s.subscribeModByModId(clusterName, modId, lang, false)
	})
}

// UpdateMod 强制刷新模组，下载失败时回滚本地文件
func (s *ModService) UpdateMod(clusterName, modId, lang string) (*model.ModInfo, error) {
	return s.runModOperation("mod.update", clusterName, modId, func() (*model.ModInfo, error) {
		return s.updateMod(clusterName, modId, lang)
	})
}

func (s *ModService) updateMod(clusterName, modId, lang string) (*model.ModInfo, error) {
	if err := validateModID(modId); err != nil {
		return nil, err
	}
	if !isWorkshopId(modId) {
		return s.subscribeModByModId(clusterName, modId, lang, true)
	}
	config, err := s.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return nil, err
	}
	backupPath := ""
	modPath := ""
	if config.Mod_download_path != "" {
		modPath = filepath.Join(config.Mod_download_path, "steamapps", "workshop", "content", "322330", modId)
		if fileUtils.Exists(modPath) {
			backupPath = modPath + ".bak-" + strconv.FormatInt(time.Now().UnixNano(), 10)
			if err := os.Rename(modPath, backupPath); err != nil {
				return nil, fmt.Errorf("暂存旧模组失败: %w", err)
			}
		}
	}
	updated := false
	defer func() {
		if backupPath == "" {
			return
		}
		if updated {
			_ = os.RemoveAll(backupPath)
			return
		}
		_ = os.RemoveAll(modPath)
		_ = os.Rename(backupPath, modPath)
	}()
	result, err := s.subscribeModByModId(clusterName, modId, lang, true)
	if err != nil {
		return nil, err
	}
	updated = true
	return result, nil
}

func (s *ModService) subscribeModByModId(clusterName, modId, lang string, force bool) (*model.ModInfo, error) {
	if err := validateModID(modId); err != nil {
		return nil, err
	}
	if !isWorkshopId(modId) {
		// 非workshop mod，从本地读取
		return s.getLocalModInfo(clusterName, lang, modId)
	}

	// 从Steam API获取mod信息
	urlStr := "https://api.steampowered.com/IPublishedFileService/GetDetails/v1/"
	data := url.Values{}
	data.Set("key", s.steamKey())
	data.Set("language", "6")
	data.Set("publishedfileids[0]", modId)
	urlStr = urlStr + "?" + data.Encode()

	req, err := http.NewRequest("GET", urlStr, nil)
	if err != nil {
		return nil, fmt.Errorf("创建请求失败: %w", err)
	}

	resp, err := steamHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求Steam API失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Steam API 返回状态码 %d", resp.StatusCode)
	}

	var result map[string]interface{}
	err = json.NewDecoder(io.LimitReader(resp.Body, maxSteamJSONSize)).Decode(&result)
	if err != nil {
		return nil, fmt.Errorf("解析响应失败: %w", err)
	}

	responseMap, ok := result["response"].(map[string]interface{})
	if !ok {
		return nil, errors.New("获取mod信息失败")
	}
	dataList, ok := responseMap["publishedfiledetails"].([]interface{})
	if !ok || len(dataList) == 0 {
		return nil, errors.New("获取mod信息失败")
	}
	data2, ok := dataList[0].(map[string]interface{})
	if !ok {
		return nil, errors.New("获取mod信息失败")
	}

	img := searchString(data2["preview_url"])
	auth := steamPersonaName(searchString(data2["creator"]))
	name := searchString(data2["title"])
	lastTime := searchFloat(data2["time_updated"])
	description := searchString(data2["file_description"])
	fileUrlStr := searchString(data2["file_url"])
	if img != "" {
		img = fmt.Sprintf("%s?imw=64&imh=64&ima=fit&impolicy=Letterbox&imcolor=%%23000000&letterbox=true", img)
	}
	v := s.getVersion(data2["tags"])
	creatorAppid := searchFloat(data2["creator_appid"])
	consumerAppid := searchFloat(data2["consumer_appid"])

	// 检查数据库中是否已存在
	existingMod, err := s.GetModByModId(modId)
	if err == nil && existingMod.Modid != "" {
		if lastTime == existingMod.LastTime && !force {
			return existingMod, nil
		}
		// 需要更新
		var modConfig string
		if fileUrlStr != "" {
			modConfigJson, _ := json.Marshal(s.getV1ModInfoConfig(clusterName, lang, modId, fileUrlStr))
			modConfig = string(modConfigJson)
		} else {
			modConfigJson, _ := json.Marshal(s.getModInfoConfig(clusterName, lang, modId))
			modConfig = string(modConfigJson)
		}

		existingMod.LastTime = lastTime
		existingMod.Name = name
		existingMod.Auth = auth
		existingMod.Description = description
		existingMod.Img = img
		existingMod.V = v
		existingMod.ModConfig = modConfig
		existingMod.Update = false
		if err := s.db.Save(existingMod).Error; err != nil {
			return nil, err
		}
		return existingMod, nil
	}

	// 新增mod
	var modConfig string
	if fileUrlStr != "" {
		modConfigJson, _ := json.Marshal(s.getV1ModInfoConfig(clusterName, lang, modId, fileUrlStr))
		modConfig = string(modConfigJson)
	} else {
		modConfigJson, _ := json.Marshal(s.getModInfoConfig(clusterName, lang, modId))
		modConfig = string(modConfigJson)
	}

	newModInfo := &model.ModInfo{
		Auth:          auth,
		ConsumerAppid: consumerAppid,
		CreatorAppid:  creatorAppid,
		Description:   description,
		FileUrl:       fileUrlStr,
		Modid:         modId,
		Img:           img,
		LastTime:      lastTime,
		Name:          name,
		V:             v,
		ModConfig:     modConfig,
	}

	err = s.db.Create(newModInfo).Error
	return newModInfo, err
}

// GetMyModList 获取已订阅的模组列表
func (s *ModService) GetMyModList() ([]model.ModInfo, error) {
	var modInfos []model.ModInfo
	err := s.db.Find(&modInfos).Error
	if err != nil {
		return modInfos, err
	}
	authorIDs := make([]string, 0, len(modInfos))
	for _, modInfo := range modInfos {
		if steamID := steamIDFromAuthor(modInfo.Auth); steamID != "" {
			authorIDs = append(authorIDs, steamID)
		}
	}
	authorNames := fetchSteamPersonaNames(authorIDs)
	for i := range modInfos {
		if name := authorNames[steamIDFromAuthor(modInfos[i].Auth)]; name != "" {
			modInfos[i].Auth = name
		}
	}
	return modInfos, nil
}

// GetModByModId 根据modId获取模组
func (s *ModService) GetModByModId(modId string) (*model.ModInfo, error) {
	var modInfo model.ModInfo
	err := s.db.Where("modid = ?", modId).First(&modInfo).Error
	return &modInfo, err
}

// DeleteMod 删除模组
func (s *ModService) DeleteMod(clusterName, modId string) error {
	if err := validateModID(modId); err != nil {
		return err
	}
	// 从数据库删除
	err := s.db.Where("modid = ?", modId).Delete(&model.ModInfo{}).Error
	if err != nil {
		return err
	}

	// 删除本地文件
	config, err := s.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	modDownloadPath := config.Mod_download_path
	if modDownloadPath == "" {
		return nil
	}
	modPath := filepath.Join(modDownloadPath, "steamapps", "workshop", "content", "322330", modId)
	return fileUtils.DeleteDir(modPath)
}

// UpdateAllModInfos 批量更新所有模组信息
func (s *ModService) UpdateAllModInfos(clusterName, lang string) error {
	run := func() error {
		if s.jobs == nil {
			return s.updateAllModInfos(clusterName, lang)
		}
		_, err := s.jobs.RunSync("mod.update_all", clusterName, "all", func(update func(int, string)) (interface{}, error) {
			update(5, "检查模组更新")
			if err := s.updateAllModInfos(clusterName, lang); err != nil {
				return nil, err
			}
			update(100, "完成")
			return nil, nil
		})
		return err
	}
	if s.leases == nil {
		return run()
	}
	return s.leases.WithLease("mod-update-all:"+clusterName, "mod-service", run)
}

func (s *ModService) updateAllModInfos(clusterName, lang string) error {
	var modInfos []model.ModInfo
	if err := s.db.Find(&modInfos).Error; err != nil {
		return err
	}
	if len(modInfos) == 0 {
		return nil
	}
	workshopIds := make([]string, 0, len(modInfos))
	for i := range modInfos {
		if validate.WorkshopID(modInfos[i].Modid) {
			workshopIds = append(workshopIds, modInfos[i].Modid)
		}
	}
	if len(workshopIds) == 0 {
		return nil
	}

	publishedFileDetails, err := s.getPublishedFileDetailsBatched(workshopIds, 20)
	if err != nil {
		return err
	}
	detailsByID := make(map[string]Publishedfiledetail, len(publishedFileDetails))
	for i := range publishedFileDetails {
		detailsByID[publishedFileDetails[i].Publishedfileid] = publishedFileDetails[i]
	}

	var errs []error
	for i := range modInfos {
		mod := modInfos[i]
		detail, ok := detailsByID[mod.Modid]
		if !ok || mod.LastTime >= detail.TimeUpdated {
			continue
		}
		if _, err := s.UpdateMod(clusterName, mod.Modid, lang); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", mod.Modid, err))
		}
	}
	return errors.Join(errs...)
}

// DeleteSetupWorkshop 删除所有workshop模组
func (s *ModService) DeleteSetupWorkshop(clusterName string) error {
	config, err := s.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}

	dstPath := config.Force_install_dir
	if dstPath == "" {
		return errors.New("游戏安装目录未配置")
	}
	modsPath := filepath.Join(dstPath, "mods")

	directories, err := fileUtils.ListDirectories(modsPath)
	if err != nil {
		return fmt.Errorf("列出目录失败: %w", err)
	}

	var workshopList []string
	for _, directory := range directories {
		if strings.Contains(filepath.Base(directory), "workshop") {
			workshopList = append(workshopList, directory)
		}
	}

	for _, workshop := range workshopList {
		if err := fileUtils.DeleteDir(workshop); err != nil {
			return err
		}
	}

	return nil
}

// SaveModInfo 保存模组信息；相同 modId 已存在时更新原记录而不是插入重复行。
func (s *ModService) SaveModInfo(modInfo *model.ModInfo) error {
	if err := validateModID(modInfo.Modid); err != nil {
		return err
	}
	if modInfo.ID == 0 {
		var existing model.ModInfo
		err := s.db.Where("modid = ?", modInfo.Modid).First(&existing).Error
		switch {
		case err == nil:
			modInfo.ID = existing.ID
			modInfo.CreatedAt = existing.CreatedAt
			modInfo.DeletedAt = existing.DeletedAt
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return err
		}
	}
	return s.db.Save(modInfo).Error
}

// AddModInfo 手动添加模组
func (s *ModService) AddModInfo(clusterName, lang, modid, modinfo, modDownloadPath string) error {
	if err := validateModID(modid); err != nil {
		return err
	}
	if modDownloadPath == "" {
		return errors.New("模组下载目录未配置")
	}
	// 创建workshop文件
	workshopDirPath := filepath.Join(modDownloadPath, "steamapps", "workshop", "content", "322330", modid)
	if err := os.MkdirAll(workshopDirPath, 0755); err != nil {
		return fmt.Errorf("创建模组目录失败: %w", err)
	}

	modinfoPath := filepath.Join(workshopDirPath, "modinfo.lua")
	if err := fileUtils.CreateFileIfNotExists(modinfoPath); err != nil {
		return fmt.Errorf("创建modinfo.lua失败: %w", err)
	}
	if err := fileUtils.WriterTXT(modinfoPath, modinfo); err != nil {
		return fmt.Errorf("写入modinfo.lua失败: %w", err)
	}

	// 添加到数据库
	return s.addModInfoToDb(clusterName, lang, modid)
}

// GetUgcModInfo 获取UGC模组信息
func (s *ModService) getLocalModInfo(clusterName, lang, modId string) (*model.ModInfo, error) {
	if err := validateModID(modId); err != nil {
		return nil, err
	}
	modConfigJson, _ := json.Marshal(s.getModInfoConfig(clusterName, lang, modId))
	modConfig := string(modConfigJson)

	newModInfo := &model.ModInfo{
		Auth:          "",
		ConsumerAppid: 0,
		CreatorAppid:  0,
		Description:   "",
		Modid:         modId,
		Img:           "xxx",
		LastTime:      0,
		Name:          modId,
		V:             "",
		ModConfig:     modConfig,
	}

	err := s.db.Create(newModInfo).Error
	return newModInfo, err
}

// addModInfoToDb 添加mod信息到数据库
func (s *ModService) addModInfoToDb(clusterName, lang, modid string) error {
	if err := validateModID(modid); err != nil {
		return err
	}
	var modInfo *model.ModInfo
	var err error

	if !isWorkshopId(modid) {
		modInfo, err = s.getLocalModInfo(clusterName, lang, modid)
	} else {
		// 从Steam获取mod基本信息
		modInfo, err = s.getModInfo2(modid)
	}

	if err != nil {
		return fmt.Errorf("获取modinfo失败: %w", err)
	}

	// 从数据库查找是否已存在
	oldModinfo, err := s.GetModByModId(modid)
	var modConfig string
	modConfigJson, _ := json.Marshal(s.getModInfoConfig(clusterName, lang, modid))
	modConfig = string(modConfigJson)

	if err == nil && oldModinfo.Modid != "" {
		// 更新
		oldModinfo.LastTime = modInfo.LastTime
		oldModinfo.Name = modInfo.Name
		oldModinfo.Auth = modInfo.Auth
		oldModinfo.Description = modInfo.Description
		oldModinfo.Img = modInfo.Img
		oldModinfo.V = modInfo.V
		oldModinfo.ModConfig = modConfig
		return s.db.Save(oldModinfo).Error
	}

	// 新增
	modInfo.ModConfig = modConfig
	return s.db.Create(modInfo).Error
}
