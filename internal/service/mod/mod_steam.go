package mod

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/validate"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

func steamAuthorProfileURL(steamID string) string {
	if steamID == "" {
		return ""
	}
	return fmt.Sprintf("https://steamcommunity.com/profiles/%s/", steamID)
}

func steamIDFromAuthor(author string) string {
	author = strings.TrimSpace(author)
	if author == "" {
		return ""
	}
	if matched, _ := regexp.MatchString(`^\d{17}$`, author); matched {
		return author
	}
	re := regexp.MustCompile(`profiles/(\d{17})`)
	matches := re.FindStringSubmatch(author)
	if len(matches) > 1 {
		return matches[1]
	}
	return ""
}

func fetchSteamPersonaNames(steamIDs []string) map[string]string {
	result := make(map[string]string)
	seen := make(map[string]bool)
	unique := make([]string, 0, len(steamIDs))
	for _, steamID := range steamIDs {
		steamID = steamIDFromAuthor(steamID)
		if steamID == "" || seen[steamID] {
			continue
		}
		seen[steamID] = true
		unique = append(unique, steamID)
	}
	if len(unique) == 0 {
		return result
	}

	client := &http.Client{Timeout: 8 * time.Second}
	for i := 0; i < len(unique); i += 100 {
		end := i + 100
		if end > len(unique) {
			end = len(unique)
		}
		data := url.Values{}
		data.Set("key", defaultSteamAPIKey)
		data.Set("steamids", strings.Join(unique[i:end], ","))
		urlStr := "https://api.steampowered.com/ISteamUser/GetPlayerSummaries/v2/?" + data.Encode()
		resp, err := client.Get(urlStr)
		if err != nil {
			continue
		}
		func() {
			defer resp.Body.Close()
			var payload struct {
				Response struct {
					Players []struct {
						SteamID     string `json:"steamid"`
						PersonaName string `json:"personaname"`
					} `json:"players"`
				} `json:"response"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
				return
			}
			for _, player := range payload.Response.Players {
				if player.SteamID != "" && player.PersonaName != "" {
					result[player.SteamID] = player.PersonaName
				}
			}
		}()
	}
	return result
}

func steamPersonaName(steamID string) string {
	steamID = steamIDFromAuthor(steamID)
	if steamID == "" {
		return ""
	}
	if names := fetchSteamPersonaNames([]string{steamID}); names[steamID] != "" {
		return names[steamID]
	}
	return steamID
}
func (s *ModService) SearchModList(text string, page, size int, lang, sortBy string) (*SearchResult, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 10
	}
	if size > 100 {
		size = 100
	}
	// 判断是否是modID搜索
	modId, ok := isModId(text)
	if ok {
		modInfo := s.searchModInfoByWorkshopId(modId)
		data := []ModInfo{}
		if modInfo.ID != "" {
			data = append(data, modInfo)
		}
		return &SearchResult{
			Page:      1,
			Size:      1,
			Total:     1,
			TotalPage: 1,
			Data:      data,
		}, nil
	}

	sortBy = strings.ToLower(sortBy)
	baseParams := url.Values{
		"key":              {s.steamKey()},
		"appid":            {"322330"},
		"language":         {"6"},
		"return_tags":      {"true"},
		"search_text":      {text},
		"return_vote_data": {"true"},
		"return_children":  {"true"},
	}
	if strings.HasPrefix(lang, "zh") {
		baseParams.Set("language", "6")
	} else {
		baseParams.Set("language", "")
	}

	total := 0
	var modList []ModInfo
	if strings.TrimSpace(text) != "" && sortBy != "" && sortBy != "hot" && sortBy != "relevance" {
		// Steam 的订阅/更新/最新排序会忽略搜索词排名，这里先按文本搜索取候选集再在本地排序。
		baseParams.Set("query_type", "12")
		baseParams.Set("numperpage", "100")
		seen := make(map[string]bool)
		rawItems := make([]map[string]interface{}, 0)
		for p := 1; p <= 3; p++ {
			baseParams.Set("page", strconv.Itoa(p))
			modResponse, err := fetchSteamQueryFiles(baseParams)
			if err != nil {
				return nil, err
			}
			if p == 1 {
				total = int(searchFloat(modResponse["total"]))
			}
			rawList, _ := modResponse["publishedfiledetails"].([]interface{})
			for _, raw := range rawList {
				item, ok := raw.(map[string]interface{})
				if !ok {
					continue
				}
				if result := searchFloat(item["result"]); result != 0 && result != 1 {
					continue
				}
				id := searchString(item["publishedfileid"])
				if id == "" || seen[id] {
					continue
				}
				seen[id] = true
				rawItems = append(rawItems, item)
			}
			if len(rawList) < 100 || (total > 0 && len(rawItems) >= total) {
				break
			}
		}
		sort.SliceStable(rawItems, func(i, j int) bool {
			switch sortBy {
			case "subscribed":
				return searchFloat(rawItems[i]["subscriptions"]) > searchFloat(rawItems[j]["subscriptions"])
			case "updated":
				return searchFloat(rawItems[i]["time_updated"]) > searchFloat(rawItems[j]["time_updated"])
			case "newest":
				left := searchFloat(rawItems[i]["time_created"])
				right := searchFloat(rawItems[j]["time_created"])
				if left == right {
					return searchFloat(rawItems[i]["time_updated"]) > searchFloat(rawItems[j]["time_updated"])
				}
				return left > right
			default:
				return false
			}
		})
		total = len(rawItems)
		from := (page - 1) * size
		if from > total {
			from = total
		}
		to := from + size
		if to > total {
			to = total
		}
		rawItems = rawItems[from:to]
		modList = make([]ModInfo, 0, len(rawItems))
		for _, item := range rawItems {
			if mod, ok := parseSteamModInfo(item); ok {
				modList = append(modList, mod)
			}
		}
	} else {
		baseParams.Set("query_type", strconv.Itoa(modQueryType(sortBy)))
		baseParams.Set("numperpage", strconv.Itoa(size))
		baseParams.Set("page", strconv.Itoa(page))
		modResponse, err := fetchSteamQueryFiles(baseParams)
		if err != nil {
			return nil, err
		}
		total = int(searchFloat(modResponse["total"]))
		rawList, _ := modResponse["publishedfiledetails"].([]interface{})
		modList = make([]ModInfo, 0, len(rawList))
		for _, raw := range rawList {
			item, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			if result := searchFloat(item["result"]); result != 0 && result != 1 {
				continue
			}
			if mod, ok := parseSteamModInfo(item); ok {
				modList = append(modList, mod)
			}
		}
	}

	authorIDs := make([]string, 0, len(modList))
	for _, mod := range modList {
		authorIDs = append(authorIDs, mod.Author)
	}
	authorNames := fetchSteamPersonaNames(authorIDs)
	for i := range modList {
		if name := authorNames[steamIDFromAuthor(modList[i].Author)]; name != "" {
			modList[i].Author = name
		}
	}

	return &SearchResult{
		Page:      page,
		Size:      size,
		Total:     total,
		TotalPage: int(math.Ceil(float64(total) / float64(size))),
		Data:      modList,
	}, nil
}

func fetchSteamQueryFiles(params url.Values) (map[string]interface{}, error) {
	urlStr := "https://api.steampowered.com/IPublishedFileService/QueryFiles/v1/?" + params.Encode()
	var lastErr error
	for range 2 {
		resp, err := steamHTTPClient.Get(urlStr)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			resp.Body.Close()
			lastErr = fmt.Errorf("Steam API 返回状态码 %d", resp.StatusCode)
			continue
		}
		var modData map[string]interface{}
		err = json.NewDecoder(io.LimitReader(resp.Body, maxSteamJSONSize)).Decode(&modData)
		resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		if modResponse, ok := modData["response"].(map[string]interface{}); ok {
			return modResponse, nil
		}
		lastErr = errors.New("no response found in mod data")
	}
	return nil, fmt.Errorf("搜索mod失败: %w", lastErr)
}

func parseSteamModInfo(modInfo map[string]interface{}) (ModInfo, bool) {
	voteData, _ := modInfo["vote_data"].(map[string]interface{})
	mod := ModInfo{
		ID:     searchString(modInfo["publishedfileid"]),
		Name:   searchString(modInfo["title"]),
		Author: searchString(modInfo["creator"]),
		Desc:   searchString(modInfo["file_description"]),
		Time:   int(searchFloat(modInfo["time_updated"])),
		Sub:    int(searchFloat(modInfo["subscriptions"])),
		Img:    searchString(modInfo["preview_url"]),
		Vote: struct {
			Star int `json:"star"`
			Num  int `json:"num"`
		}{
			Star: int(searchFloat(voteData["score"])*5) + 1,
			Num:  int(searchFloat(voteData["votes_up"]) + searchFloat(voteData["votes_down"])),
		},
	}
	if mod.ID == "" {
		return ModInfo{}, false
	}
	if children, ok := modInfo["children"].([]interface{}); ok && len(children) > 0 {
		child := make([]string, 0, len(children))
		for _, c := range children {
			childInfo, ok := c.(map[string]interface{})
			if !ok {
				continue
			}
			if id := searchString(childInfo["publishedfileid"]); id != "" {
				child = append(child, id)
			}
		}
		mod.Child = child
	}
	return mod, true
}

// modQueryType 将前端排序类型映射为 Steam EPublishedFileQueryType。
func modQueryType(sort string) int {
	switch strings.ToLower(sort) {
	case "subscribed":
		return 9 // RankedByTotalUniqueSubscriptions
	case "updated":
		return 21 // RankedByLastUpdatedDate
	case "newest":
		return 1 // RankedByPublicationDate
	default:
		return 0 // RankedByVote
	}
}

func searchString(value interface{}) string {
	if value == nil {
		return ""
	}
	if s, ok := value.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", value)
}

func searchFloat(value interface{}) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	default:
		return 0
	}
}

// SubscribeModByModId 订阅并下载模组
func (s *ModService) getVersion(tags interface{}) string {
	tagList, ok := tags.([]interface{})
	if !ok {
		return ""
	}
	for _, tag := range tagList {
		tagMap, ok := tag.(map[string]interface{})
		if !ok {
			continue
		}
		tagStr, ok := tagMap["tag"].(string)
		if !ok {
			continue
		}
		if len(tagStr) > 8 && tagStr[:8] == "version:" {
			return tagStr[8:]
		}
	}
	return ""
}

func (s *ModService) searchModInfoByWorkshopId(modID int) ModInfo {
	urlStr := "https://api.steampowered.com/IPublishedFileService/GetDetails/v1/"
	data := url.Values{}
	data.Set("key", s.steamKey())
	data.Set("language", "6")
	data.Set("publishedfileids[0]", strconv.Itoa(modID))
	urlStr = urlStr + "?" + data.Encode()

	req, err := http.NewRequest("GET", urlStr, nil)
	if err != nil {
		return ModInfo{}
	}

	resp, err := steamHTTPClient.Do(req)
	if err != nil {
		return ModInfo{}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ModInfo{}
	}

	var result map[string]interface{}
	err = json.NewDecoder(io.LimitReader(resp.Body, maxSteamJSONSize)).Decode(&result)
	if err != nil {
		return ModInfo{}
	}

	response, ok := result["response"].(map[string]interface{})
	if !ok {
		return ModInfo{}
	}
	dataList, ok := response["publishedfiledetails"].([]interface{})
	if !ok || len(dataList) == 0 {
		return ModInfo{}
	}

	data2, ok := dataList[0].(map[string]interface{})
	if !ok {
		return ModInfo{}
	}
	if searchFloat(data2["consumer_appid"]) != 322330 {
		return ModInfo{}
	}

	img := searchString(data2["preview_url"])
	if img != "" {
		img = fmt.Sprintf("%s?imw=64&imh=64&ima=fit&impolicy=Letterbox&impcolor=%%23000000&letterbox=true", img)
	}
	auth := steamPersonaName(searchString(data2["creator"]))

	return ModInfo{
		ID:     searchString(data2["publishedfileid"]),
		Name:   searchString(data2["title"]),
		Author: auth,
		Desc:   searchString(data2["file_description"]),
		Time:   int(searchFloat(data2["time_updated"])),
		Sub:    int(searchFloat(data2["subscriptions"])),
		Img:    img,
	}
}

// getLocalModInfo 获取本地mod信息
func (s *ModService) getModInfo2(modID string) (*model.ModInfo, error) {
	if !validate.WorkshopID(modID) {
		return nil, errors.New("无效的 Workshop ID")
	}
	urlStr := "https://api.steampowered.com/IPublishedFileService/GetDetails/v1/"
	data := url.Values{}
	data.Set("key", s.steamKey())
	data.Set("language", "6")
	data.Set("publishedfileids[0]", modID)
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
	modId := searchString(data2["publishedfileid"])
	if modId == "" {
		return nil, errors.New("获取mod信息失败")
	}
	name := searchString(data2["title"])
	lastTime := searchFloat(data2["time_updated"])
	description := searchString(data2["file_description"])
	fileUrlStr := searchString(data2["file_url"])
	if img != "" {
		img = fmt.Sprintf("%s?imw=64&imh=64&ima=fit&impolicy=Letterbox&impcolor=%%23000000&letterbox=true", img)
	}
	v := s.getVersion(data2["tags"])
	creatorAppid := searchFloat(data2["creator_appid"])
	consumerAppid := searchFloat(data2["consumer_appid"])

	return &model.ModInfo{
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
	}, nil
}

// getPublishedFileDetailsBatched 批量获取mod详情
func (s *ModService) getPublishedFileDetailsBatched(workshopIds []string, batchSize int) ([]Publishedfiledetail, error) {
	var allPublishedFileDetails []Publishedfiledetail

	for i := 0; i < len(workshopIds); i += batchSize {
		end := i + batchSize
		if end > len(workshopIds) {
			end = len(workshopIds)
		}

		batch := workshopIds[i:end]
		publishedFileDetails, err := s.getPublishedFileDetailsWithGet(batch)
		if err != nil {
			return nil, err
		}

		allPublishedFileDetails = append(allPublishedFileDetails, publishedFileDetails...)
	}

	return allPublishedFileDetails, nil
}

// getPublishedFileDetailsWithGet 通过GET方式获取mod详情
func (s *ModService) getPublishedFileDetailsWithGet(workshopIds []string) ([]Publishedfiledetail, error) {
	urlStr := "https://api.steampowered.com/IPublishedFileService/GetDetails/v1/"
	data := url.Values{}
	data.Set("key", s.steamKey())
	data.Set("language", "6")
	for i := range workshopIds {
		data.Set("publishedfileids["+strconv.Itoa(i)+"]", workshopIds[i])
	}
	urlStr = urlStr + "?" + data.Encode()

	req, err := http.NewRequest("GET", urlStr, nil)
	if err != nil {
		return nil, err
	}

	res, err := steamHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("Steam API 返回状态码 %d", res.StatusCode)
	}

	var publishedFileDetailsData struct {
		Response struct {
			Publishedfiledetails []Publishedfiledetail `json:"publishedfiledetails"`
		} `json:"response"`
	}

	err = json.NewDecoder(io.LimitReader(res.Body, maxSteamJSONSize)).Decode(&publishedFileDetailsData)
	if err != nil {
		return nil, err
	}

	return publishedFileDetailsData.Response.Publishedfiledetails, nil
}
