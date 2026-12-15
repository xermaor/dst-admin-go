package mod

import (
	"archive/zip"
	"bytes"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/pkg/utils/luaUtils"
	"dst-admin-go/internal/pkg/validate"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

func (s *ModService) GetUgcModInfo(clusterName, levelName string) ([]WorkshopItemDetail, error) {
	if !validate.SafeName(levelName) {
		return nil, errors.New("无效的世界名称")
	}
	acfPath := s.pathResolver.GetUgcAcfPath(clusterName, levelName)
	acfWorkshops := s.parseACFFile(acfPath)

	var workshopItemDetails []WorkshopItemDetail
	var modIds []string
	for key := range acfWorkshops {
		if validate.WorkshopID(key) {
			modIds = append(modIds, key)
		}
	}
	if len(modIds) == 0 {
		return workshopItemDetails, nil
	}

	urlStr := "https://api.steampowered.com/IPublishedFileService/GetDetails/v1/"
	data := url.Values{}
	data.Set("key", s.steamKey())
	data.Set("language", "6")
	for i := range modIds {
		data.Set("publishedfileids["+strconv.Itoa(i)+"]", modIds[i])
	}
	urlStr = urlStr + "?" + data.Encode()

	req, err := http.NewRequest("GET", urlStr, nil)
	if err != nil {
		return nil, err
	}
	resp, err := steamHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Steam API 返回状态码 %d", resp.StatusCode)
	}

	var result map[string]interface{}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxSteamJSONSize)).Decode(&result); err != nil {
		return nil, err
	}

	responseMap, ok := result["response"].(map[string]interface{})
	if !ok {
		return nil, errors.New("解析响应失败")
	}
	dataList, ok := responseMap["publishedfiledetails"].([]interface{})
	if !ok {
		return nil, errors.New("解析响应失败")
	}

	for i := range dataList {
		workshop, ok := dataList[i].(map[string]interface{})
		if !ok {
			continue
		}
		timeUpdated, ok := workshop["time_updated"]
		if !ok {
			continue
		}
		modId := searchString(workshop["publishedfileid"])
		value, ok := acfWorkshops[modId]
		if !ok {
			continue
		}
		img := searchString(workshop["preview_url"])
		if img != "" {
			img = fmt.Sprintf("%s?imw=64&imh=64&ima=fit&impolicy=Letterbox&impcolor=%%23000000&letterbox=true", img)
		}
		workshopItemDetails = append(workshopItemDetails, WorkshopItemDetail{
			WorkShopId:  modId,
			Timeupdated: value.TimeUpdated,
			Timelast:    searchFloat(timeUpdated),
			Img:         img,
			Name:        searchString(workshop["title"]),
		})
	}

	return workshopItemDetails, nil
}

// DeleteUgcModFile 删除UGC模组文件
func (s *ModService) DeleteUgcModFile(clusterName, levelName, workshopId string) error {
	if !validate.SafeName(levelName) {
		return errors.New("无效的世界名称")
	}
	if !validate.WorkshopID(workshopId) {
		return errors.New("无效的 Workshop ID")
	}
	modFilePath := s.pathResolver.GetUgcWorkshopModPath(clusterName, levelName, workshopId)
	if fileUtils.Exists(modFilePath) {
		return fileUtils.DeleteDir(modFilePath)
	}
	return nil
}

// ===== 私有方法 =====

// parseACFFile 解析ACF文件
func (s *ModService) parseACFFile(filePath string) map[string]WorkshopItem {
	lines, err := fileUtils.ReadLnFile(filePath)
	if err != nil {
		log.Println(err)
		return nil
	}
	parsingWorkshopItemsInstalled := false
	workshopItems := make(map[string]WorkshopItem)
	var currentItemID string
	var currentItem WorkshopItem

	for _, line := range lines {
		if strings.Contains(line, "WorkshopItemsInstalled") {
			parsingWorkshopItemsInstalled = true
			continue
		}

		if strings.Contains(line, "{") && parsingWorkshopItemsInstalled {
			continue
		}

		if strings.Contains(line, "}") {
			continue
		}

		if parsingWorkshopItemsInstalled {
			replace := strings.Replace(line, "\t\t", "", -1)
			replace = strings.Replace(replace, "\"", "", -1)
			if _, err := strconv.Atoi(replace); err == nil {
				// This line contains the Workshop Item ID
				fields := strings.Fields(line)
				value := strings.Replace(fields[0], "\"", "", -1)
				currentItemID = value
			} else {
				// This line contains the Workshop Item details
				fields := strings.Fields(line)
				if len(fields) == 2 {
					key := strings.Replace(fields[0], "\"", "", -1)
					value := strings.Replace(fields[1], "\"", "", -1)
					// Remove double quotes from keys
					key = strings.ReplaceAll(key, "\"", "")
					switch key {
					case "timeupdated":
						currentItem.TimeUpdated, _ = strconv.ParseInt(value, 10, 64)
					case "manifest":
						currentItem.Manifest = strings.ReplaceAll(value, "\"", "")
					case "ugchandle":
						currentItem.Ugchandle = strings.ReplaceAll(value, "\"", "")
					}
				}
			}

			if currentItemID != "" && currentItem.TimeUpdated != 0 {
				workshopItems[currentItemID] = currentItem
				currentItemID = ""
				currentItem = WorkshopItem{}
			}
		}
	}

	return workshopItems
}

// getModInfoConfig 获取mod配置信息
func (s *ModService) getModInfoConfig(clusterName, lang, modId string) map[string]interface{} {
	if err := validateModID(modId); err != nil {
		log.Println("无效模组 ID:", modId)
		return map[string]interface{}{}
	}
	// 从服务器本地读取mod信息
	if dstModInstalledPath, ok := s.getDstUcgsModsInstalledPath(clusterName, modId); ok {
		modinfoPath := filepath.Join(dstModInstalledPath, "modinfo.lua")
		if _, err := os.Stat(modinfoPath); err == nil {
			return s.readModInfo(lang, modId, modinfoPath)
		}
	}

	// 检查mod文件是否已经存在
	config, err := s.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		log.Println("获取 dst 配置失败:", err)
		return map[string]interface{}{}
	}
	modDownloadPath := config.Mod_download_path
	if modDownloadPath == "" {
		return map[string]interface{}{}
	}
	if err := os.MkdirAll(modDownloadPath, 0755); err != nil {
		log.Println("创建模组下载目录失败:", err)
		return map[string]interface{}{}
	}

	// 下载的模组位置
	modPath := filepath.Join(modDownloadPath, "steamapps", "workshop", "content", "322330", modId)
	if _, err := os.Stat(modPath); err == nil {
		log.Println("Mod already downloaded to:", modPath)
	} else if validate.WorkshopID(modId) {
		// 调用 SteamCMD 命令下载 mod
		steamcmd := config.Steamcmd
		if steamcmd == "" {
			log.Println("未配置 SteamCMD")
			return map[string]interface{}{}
		}
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			exe := filepath.Join(steamcmd, "steamcmd.exe")
			cmd = exec.Command(exe, "+login", "anonymous", "+force_install_dir", modDownloadPath, "+workshop_download_item 322330 "+modId, "+quit")
			cmd.Dir = steamcmd
		} else {
			if fileUtils.Exists(filepath.Join(steamcmd, "steamcmd")) {
				cmd = exec.Command(filepath.Join(steamcmd, "steamcmd"), "+login", "anonymous", "+force_install_dir", modDownloadPath, "+workshop_download_item 322330 "+modId, "+quit")
			} else {
				cmd = exec.Command(filepath.Join(steamcmd, "steamcmd.sh"), "+login", "anonymous", "+force_install_dir", modDownloadPath, "+workshop_download_item 322330 "+modId, "+quit")
			}
		}

		log.Println("正在下载模组 command:", cmd)
		output, err := cmd.CombinedOutput()
		if err != nil {
			log.Println("下载mod失败，请检查steamcmd路径是否配置正确", err)
			return map[string]interface{}{}
		}
		if runtime.GOOS != "windows" {
			re := regexp.MustCompile(`Downloaded item \d+ to "([^"]+)"`)
			match := re.FindStringSubmatch(string(output))
			if len(match) < 2 {
				log.Println("Error parsing output:", string(output))
				return map[string]interface{}{}
			}
			log.Println("Mod downloaded to:", match[1])
		}
	}

	// 查找 modinfo.lua 文件
	modinfoPath := filepath.Join(modPath, "modinfo.lua")
	if _, err := os.Stat(modinfoPath); err != nil {
		log.Println("Error finding modinfo.lua:", err)
		return map[string]interface{}{}
	}
	return s.readModInfo(lang, modId, modinfoPath)
}

// getV1ModInfoConfig 从v1 mod中获取配置
func (s *ModService) getV1ModInfoConfig(clusterName, lang, modid, fileUrl string) map[string]interface{} {
	if err := validateModID(modid); err != nil {
		log.Println("无效模组 ID:", modid)
		return map[string]interface{}{}
	}
	log.Println("开始下载 v1 mod，并提取 modinfo.lua 文件")
	modinfo := map[string][]byte{"modinfo": nil, "modinfo_chs": nil}
	var tmp bytes.Buffer

	client := http.Client{Timeout: 10 * time.Second}
	for range 3 {
		tmp.Reset()
		req, err := http.NewRequest("GET", fileUrl, nil)
		if err != nil {
			log.Println(fileUrl, "下载失败", err)
			continue
		}
		res, err := client.Do(req)
		if err != nil {
			log.Println(fileUrl, "下载失败", err)
			continue
		}
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			res.Body.Close()
			log.Println(fileUrl, "下载失败，状态码:", res.StatusCode)
			continue
		}
		_, err = io.Copy(&tmp, io.LimitReader(res.Body, maxModArchiveSize+1))
		res.Body.Close()
		if err != nil {
			log.Println(err)
			continue
		}
		if int64(tmp.Len()) > maxModArchiveSize {
			log.Println(fileUrl, "模组包过大")
			continue
		}
		break
	}

	if tmp.Len() == 0 {
		log.Println(fileUrl, "下载失败 3 次，不再尝试")
		return map[string]interface{}{}
	}

	log.Println(fileUrl, "下载成功，开始解压")
	zipReader, err := zip.NewReader(bytes.NewReader(tmp.Bytes()), int64(tmp.Len()))
	if err != nil {
		log.Println("模组zip解压失败", err)
		return map[string]interface{}{}
	}
	ugcModPath := s.pathResolver.GetUgcModPath(clusterName)
	if ugcModPath == "" {
		log.Println("UGC 模组目录未配置")
		return map[string]interface{}{}
	}
	destDir := filepath.Join(ugcModPath, "content", "322330", modid)
	if !validate.PathWithin(ugcModPath, destDir) {
		log.Println("非法模组路径")
		return map[string]interface{}{}
	}
	_ = s.unzipToDir(zipReader, destDir)

	for _, file := range zipReader.File {
		switch file.Name {
		case "modinfo.lua":
			f, err := file.Open()
			if err != nil {
				continue
			}
			modinfoBytes, err := io.ReadAll(io.LimitReader(f, luaUtils.MaxScriptSize+1))
			f.Close()
			if err != nil || len(modinfoBytes) > luaUtils.MaxScriptSize {
				log.Println(fileUrl, "解压 modinfo.lua 失败")
				continue
			}
			modinfo["modinfo"] = modinfoBytes
		case "modinfo_chs.lua":
			f, err := file.Open()
			if err != nil {
				continue
			}
			modinfoBytes, err := io.ReadAll(io.LimitReader(f, luaUtils.MaxScriptSize+1))
			f.Close()
			if err != nil || len(modinfoBytes) > luaUtils.MaxScriptSize {
				log.Println(fileUrl, "解压 modinfo_chs.lua 失败")
				continue
			}
			modinfo["modinfo_chs"] = modinfoBytes
		}
	}

	if modinfo["modinfo"] != nil {
		return s.parseModInfoLua(lang, modid, string(modinfo["modinfo"]))
	}
	return map[string]interface{}{}
}

// getDstUcgsModsInstalledPath 获取饥荒本身modid的位置
func (s *ModService) getDstUcgsModsInstalledPath(clusterName, modid string) (string, bool) {
	if err := validateModID(modid); err != nil {
		return "", false
	}
	config, err := s.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		log.Println("获取 dst 配置失败:", err)
		return "", false
	}
	var masterModFilePath, caveModFilePath string

	if config.Ugc_directory != "" {
		ugcModPath := s.pathResolver.GetUgcModPath(clusterName)
		if ugcModPath == "" {
			return "", false
		}
		masterModFilePath = filepath.Join(ugcModPath, "content", "322330", modid)
		caveModFilePath = masterModFilePath
	} else {
		if config.Force_install_dir == "" {
			return "", false
		}
		masterModFilePath = filepath.Join(config.Force_install_dir, "ugc_mods", clusterName, "Master", "content", "322330", modid)
		caveModFilePath = filepath.Join(config.Force_install_dir, "ugc_mods", clusterName, "Caves", "content", "322330", modid)
	}

	if fileUtils.Exists(masterModFilePath) {
		return masterModFilePath, true
	}
	if fileUtils.Exists(caveModFilePath) {
		return caveModFilePath, true
	}
	return "", false
}

// readModInfo 读取modinfo.lua文件
func (s *ModService) readModInfo(lang, modId, modinfoPath string) map[string]interface{} {
	script, err := os.ReadFile(modinfoPath)
	if err != nil {
		log.Println("Error reading modinfo.lua:", err)
		return map[string]interface{}{}
	}
	if len(script) > luaUtils.MaxScriptSize {
		log.Println("modinfo.lua 超过大小限制")
		return map[string]interface{}{}
	}
	return s.parseModInfoLua(lang, modId, string(script))
}

// parseModInfoLua 解析modinfo.lua文件
func (s *ModService) parseModInfoLua(lang, modId, script string) map[string]interface{} {
	if len(script) > luaUtils.MaxScriptSize {
		log.Println("modinfo.lua 超过大小限制")
		return map[string]interface{}{}
	}
	L, cancel := luaUtils.NewSandboxedState(2 * time.Second)
	defer cancel()
	defer L.Close()

	L.SetGlobal("locale", lua.LString(lang))
	L.SetGlobal("folder_name", lua.LString(fmt.Sprintf("workshop-%s", modId)))
	L.SetGlobal("ChooseTranslationTable", L.NewFunction(func(L *lua.LState) int {
		tbl, ok := L.Get(1).(*lua.LTable)
		if !ok || tbl == nil {
			L.Push(lua.LNil)
			return 1
		}
		langTbl := tbl.RawGetString(lang)
		if langTbl != lua.LNil {
			L.Push(langTbl)
		} else {
			L.Push(tbl.RawGetInt(1))
		}
		return 1
	}))

	if err := L.DoString(script); err != nil {
		log.Println("解析 modinfo.lua 失败:", err)
		return map[string]interface{}{}
	}

	global, ok := L.Get(lua.GlobalsIndex).(*lua.LTable)
	if !ok {
		return map[string]interface{}{}
	}
	m := make(map[string]interface{})
	global.ForEach(func(k lua.LValue, v lua.LValue) {
		if !excludeList[k.String()] && v.Type() != lua.LTFunction {
			m[k.String()] = toInterface(v)
		}
	})

	return m
}

func (s *ModService) unzipToDir(zipReader *zip.Reader, destDir string) error {
	if len(zipReader.File) > 200000 {
		return errors.New("压缩包条目过多")
	}
	cleanDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	var total uint64
	for _, file := range zipReader.File {
		total += file.UncompressedSize64
		if total > 4<<30 {
			return errors.New("压缩包解压后体积过大")
		}
		if file.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("压缩包不允许符号链接: %s", file.Name)
		}
		cleaned, err := validate.CleanZipEntry(file.Name)
		if err != nil {
			return fmt.Errorf("%w: %s", err, file.Name)
		}
		destPath := filepath.Join(cleanDest, filepath.FromSlash(cleaned))
		if destPath == cleanDest || !validate.PathWithin(cleanDest, destPath) {
			return fmt.Errorf("非法文件路径: %s", destPath)
		}

		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(destPath, 0755); err != nil {
				return err
			}
			continue
		}

		if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
			return err
		}

		outFile, err := os.OpenFile(destPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, file.Mode().Perm())
		if err != nil {
			return err
		}
		rc, err := file.Open()
		if err != nil {
			outFile.Close()
			return err
		}
		_, copyErr := io.Copy(outFile, rc)
		rc.Close()
		closeErr := outFile.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

// ===== 辅助函数 =====

// excludeList Lua自带对象名称
var excludeList = map[string]bool{
	"_G": true, "assert": true, "collectgarbage": true, "dofile": true, "error": true,
	"getmetatable": true, "ipairs": true, "load": true, "loadfile": true, "module": true,
	"next": true, "pairs": true, "pcall": true, "print": true, "rawequal": true, "rawget": true,
	"rawset": true, "require": true, "select": true, "setmetatable": true, "tonumber": true,
	"tostring": true, "type": true, "unpack": true, "xpcall": true, "debug": true, "_VERSION": true,
	"os": true, "_GOPHER_LUA_VERSION": true, "string": true, "math": true, "io": true, "channel": true,
	"package": true, "coroutine": true, "table": true,
}

// toInterface 将Lua值转换为interface{}
func toInterface(lv lua.LValue) interface{} {
	switch lv.Type() {
	case lua.LTNil:
		return nil
	case lua.LTBool:
		return bool(lv.(lua.LBool))
	case lua.LTNumber:
		return float64(lv.(lua.LNumber))
	case lua.LTString:
		return lv.String()
	case lua.LTTable:
		t := lv.(*lua.LTable)
		if isTableArray(t) {
			arr := make([]interface{}, t.Len())
			t.ForEach(func(i lua.LValue, v lua.LValue) {
				index := int(float64(i.(lua.LNumber)) - 1)
				if index != -1 && index < len(arr) {
					arr[index] = toInterface(v)
				}
			})
			return arr
		}
		return toMap(t)
	default:
		return lv.String()
	}
}

// toMap 将Lua table转换为map
func toMap(t *lua.LTable) map[string]interface{} {
	m := make(map[string]interface{})
	t.ForEach(func(k lua.LValue, v lua.LValue) {
		key := ""
		switch k.Type() {
		case lua.LTString:
			key = k.String()
		case lua.LTNumber:
			key = fmt.Sprintf("%g", float64(k.(lua.LNumber)))
		default:
			key = fmt.Sprintf("%v", k)
		}
		m[key] = toInterface(v)
	})
	return m
}

// isTableArray 判断Lua table是否为数组
func isTableArray(t *lua.LTable) bool {
	maxIndex := 0
	isSequential := true
	t.ForEach(func(k lua.LValue, v lua.LValue) {
		if i, ok := k.(lua.LNumber); ok {
			if i != lua.LNumber(int(i)) {
				isSequential = false
			} else if int(i) > maxIndex {
				maxIndex = int(i)
			}
		} else {
			isSequential = false
		}
	})
	return isSequential && maxIndex == t.Len()
}

// isWorkshopId 判断是否为workshop ID
func isWorkshopId(id string) bool {
	_, err := strconv.Atoi(id)
	return err == nil
}

// isModId 判断字符串是否为modID
func isModId(str string) (int, bool) {
	id, err := strconv.Atoi(str)
	return id, err == nil
}
