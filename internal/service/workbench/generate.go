package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	scrapbookKeyRE       = regexp.MustCompile(`^    ([A-Za-z0-9_][A-Za-z0-9_-]*)\s*=\s*\{(.*)$`)
	scrapbookFieldRE     = regexp.MustCompile(`\b(name|tex|type|subcat|prefab|speechname)="([^"]*)"`)
	prefabCallRE         = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.])Prefab\s*\(\s*["']([A-Za-z0-9_][A-Za-z0-9_-]{0,79})["']\s*[,)]`)
	poFieldRE            = regexp.MustCompile(`^(msgctxt|msgid|msgstr)\s+"(.*)"$`)
	poEscapeRE           = regexp.MustCompile(`\\(.)`)
	atlasXMLNameRE       = regexp.MustCompile(`^images/(inventoryimages\d*|scrapbook_icons\d*)\.xml$`)
	inlineAtlasXMLNameRE = regexp.MustCompile(`^(inventoryimages\d*|scrapbook_icons\d*)\.xml$`)
	minimapXMLNameRE     = regexp.MustCompile(`^minimap_data\d*\.xml$`)
	atlasTextureRE       = regexp.MustCompile(`<Texture\s+filename="([^"]+)"`)
	atlasElementRE       = regexp.MustCompile(`<Element\s+name="([^"]+)"\s+u1="([^"]+)"\s+u2="([^"]+)"\s+v1="([^"]+)"\s+v2="([^"]+)"`)
	atlasExtRE           = regexp.MustCompile(`\.(?:tex|png)$`)
)

func unescapePO(value string) string {
	return poEscapeRE.ReplaceAllStringFunc(value, func(match string) string {
		if len(match) < 2 {
			return match
		}
		switch match[1] {
		case '"':
			return `"`
		case '\'':
			return `'`
		case '\\':
			return `\`
		case 'n':
			return "\n"
		case 'r':
			return "\r"
		case 't':
			return "\t"
		default:
			return match[1:2]
		}
	})
}

func parsePONames(text string) map[string][2]string {
	names := make(map[string][2]string)
	var msgCtx, msgID, msgStr, field string
	flush := func() {
		if strings.HasPrefix(msgCtx, "STRINGS.NAMES.") {
			key := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(msgCtx, "STRINGS.NAMES.")))
			if key != "" {
				if msgStr == "" {
					msgStr = msgID
				}
				names[key] = [2]string{msgID, msgStr}
			}
		}
		msgCtx, msgID, msgStr, field = "", "", "", ""
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if match := poFieldRE.FindStringSubmatch(line); match != nil {
			key, value := match[1], unescapePO(match[2])
			switch key {
			case "msgctxt":
				flush()
				msgCtx = value
			case "msgid":
				msgID = value
			case "msgstr":
				msgStr = value
			}
			field = key
		} else if len(line) >= 2 && strings.HasPrefix(line, `"`) && strings.HasSuffix(line, `"`) {
			value := unescapePO(line[1 : len(line)-1])
			switch field {
			case "msgctxt":
				msgCtx += value
			case "msgid":
				msgID += value
			case "msgstr":
				msgStr += value
			}
		}
	}
	flush()
	return names
}

func parseScrapbook(text string) map[string]map[string]string {
	entries := make(map[string]map[string]string)
	var currentID string
	var body []string
	finish := func() {
		if currentID == "" {
			return
		}
		fields := make(map[string]string)
		for _, match := range scrapbookFieldRE.FindAllStringSubmatch(strings.Join(body, " "), -1) {
			if _, exists := fields[match[1]]; !exists {
				fields[match[1]] = match[2]
			}
		}
		entries[currentID] = fields
		currentID = ""
		body = nil
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if match := scrapbookKeyRE.FindStringSubmatch(line); match != nil {
			finish()
			currentID = match[1]
			body = []string{match[2]}
		} else if currentID != "" {
			if strings.HasPrefix(line, "}") {
				finish()
			} else {
				body = append(body, line)
			}
		}
	}
	finish()
	return entries
}

func parsePrefabLiterals(scriptsZip *zip.Reader) (map[string]struct{}, error) {
	prefabs := make(map[string]struct{})
	for _, file := range scriptsZip.File {
		if !strings.HasSuffix(file.Name, ".lua") {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", file.Name, err)
		}
		data, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", file.Name, err)
		}
		for _, match := range prefabCallRE.FindAllSubmatch(data, -1) {
			prefabs[string(match[1])] = struct{}{}
		}
	}
	return prefabs, nil
}

type frameUV struct {
	u1, u2, v1, v2 float64
}

type atlasDef struct {
	id       string
	priority int
	elements map[string]frameUV
	texZip   *zip.File
	texDisk  string
}

func parseAtlasXML(data []byte) (string, map[string]frameUV, error) {
	textureMatch := atlasTextureRE.FindSubmatch(data)
	if textureMatch == nil {
		return "", nil, errors.New("atlas XML is missing Texture filename")
	}
	textureName := string(textureMatch[1])
	elements := make(map[string]frameUV)
	for _, match := range atlasElementRE.FindAllSubmatch(data, -1) {
		u1, err1 := strconv.ParseFloat(string(match[2]), 64)
		u2, err2 := strconv.ParseFloat(string(match[3]), 64)
		v1, err3 := strconv.ParseFloat(string(match[4]), 64)
		v2, err4 := strconv.ParseFloat(string(match[5]), 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			continue
		}
		key := atlasExtRE.ReplaceAllString(string(match[1]), "")
		elements[key] = frameUV{u1: u1, u2: u2, v1: v1, v2: v2}
	}
	return textureName, elements, nil
}

func collectAtlases(root string, imagesZip *zip.ReadCloser) ([]atlasDef, error) {
	var atlases []atlasDef
	seen := make(map[string]struct{})
	zipFiles := make(map[string]*zip.File)
	if imagesZip != nil {
		for _, file := range imagesZip.File {
			zipFiles[file.Name] = file
		}
	}
	add := func(id string, xmlData []byte, priority int, texZip *zip.File, texDisk string) error {
		if _, exists := seen[id]; exists {
			return nil
		}
		texName, elements, err := parseAtlasXML(xmlData)
		if err != nil {
			return err
		}
		if len(elements) == 0 {
			return nil
		}
		if texZip == nil && texDisk == "" {
			diskPath := filepath.Join(root, "data", "images", texName)
			if info, statErr := os.Stat(diskPath); statErr == nil && !info.IsDir() {
				texDisk = diskPath
			} else if file, ok := zipFiles["images/"+texName]; ok {
				texZip = file
			} else {
				return nil
			}
		}
		seen[id] = struct{}{}
		atlases = append(atlases, atlasDef{id: id, priority: priority, elements: elements, texZip: texZip, texDisk: texDisk})
		return nil
	}

	if imagesZip != nil {
		names := make([]string, 0, len(zipFiles))
		for name := range zipFiles {
			if atlasXMLNameRE.MatchString(name) {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			file := zipFiles[name]
			xmlData, err := readZipFile(file)
			if err != nil {
				return nil, err
			}
			base := path.Base(name)
			priority := 1
			if strings.HasPrefix(base, "scrapbook_icons") {
				priority = 0
			}
			texName, _, err := parseAtlasXML(xmlData)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			texZip := zipFiles["images/"+texName]
			texDisk := ""
			if texZip == nil {
				candidate := filepath.Join(root, "data", "images", texName)
				if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
					texDisk = candidate
				}
			}
			if texZip == nil && texDisk == "" {
				continue
			}
			if err := add(base, xmlData, priority, texZip, texDisk); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
	}

	inlineDir := filepath.Join(root, "data", "images")
	if entries, err := os.ReadDir(inlineDir); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			base := entry.Name()
			if entry.IsDir() || !inlineAtlasXMLNameRE.MatchString(base) {
				continue
			}
			xmlData, readErr := os.ReadFile(filepath.Join(inlineDir, base))
			if readErr != nil {
				return nil, readErr
			}
			priority := 1
			if strings.HasPrefix(base, "scrapbook_icons") {
				priority = 0
			}
			if err := add(base, xmlData, priority, nil, ""); err != nil {
				return nil, fmt.Errorf("%s: %w", base, err)
			}
		}
	}

	minimapDir := filepath.Join(root, "data", "minimap")
	if entries, err := os.ReadDir(minimapDir); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			base := entry.Name()
			if entry.IsDir() || !minimapXMLNameRE.MatchString(base) {
				continue
			}
			xmlData, readErr := os.ReadFile(filepath.Join(minimapDir, base))
			if readErr != nil {
				return nil, readErr
			}
			texName, _, parseErr := parseAtlasXML(xmlData)
			if parseErr != nil {
				return nil, fmt.Errorf("%s: %w", base, parseErr)
			}
			texDisk := filepath.Join(minimapDir, texName)
			if info, statErr := os.Stat(texDisk); statErr != nil || info.IsDir() {
				continue
			}
			if err := add(base, xmlData, 2, nil, texDisk); err != nil {
				return nil, fmt.Errorf("%s: %w", base, err)
			}
		}
	}
	return atlases, nil
}

func readZipFile(file *zip.File) ([]byte, error) {
	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

func readAtlasTexture(atlas *atlasDef) ([]byte, error) {
	if atlas.texZip != nil {
		return readZipFile(atlas.texZip)
	}
	return os.ReadFile(atlas.texDisk)
}

func lookupPrefabName(entry map[string]string, id string, names map[string][2]string) (string, string) {
	keys := make([]string, 0, 3)
	if entry != nil {
		if name := entry["name"]; name != "" {
			keys = append(keys, strings.ToUpper(name))
		}
		if speech := entry["speechname"]; speech != "" {
			keys = append(keys, strings.ToUpper(speech))
		}
	}
	keys = append(keys, strings.ToUpper(id))
	for _, key := range keys {
		if pair, ok := names[key]; ok {
			en := pair[0]
			zh := pair[1]
			if zh == "" {
				zh = en
			}
			if en == "" {
				en = id
			}
			if zh == "" {
				zh = id
			}
			return zh, en
		}
	}
	return id, id
}

func mapCategory(entry map[string]string, inferred string) string {
	if entry == nil {
		return inferred
	}
	kind, subcat := entry["type"], entry["subcat"]
	switch kind {
	case "food":
		return "food"
	case "creature":
		return "creature"
	case "giant":
		return "boss"
	case "POI":
		return "structure"
	case "thing":
		switch subcat {
		case "tree", "farmplant", "plant", "bush", "rock", "mound":
			return "nature"
		}
		return "structure"
	case "item":
		switch subcat {
		case "weapon", "hat", "armor", "clothing", "tool", "costume":
			return "equipment"
		}
		return "item"
	}
	return "other"
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func generatePack(ctx context.Context, installDir, outDir, gameVersion string, now func() time.Time) (packMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	scriptsPath := filepath.Join(installDir, "data", "databundles", "scripts.zip")
	imagesPath := filepath.Join(installDir, "data", "databundles", "images.zip")
	if info, err := os.Stat(scriptsPath); err != nil || info.IsDir() {
		return packMeta{}, fmt.Errorf("缺少 DST 脚本包: %s", scriptsPath)
	}
	scriptsZip, err := zip.OpenReader(scriptsPath)
	if err != nil {
		return packMeta{}, fmt.Errorf("打开 scripts.zip 失败: %w", err)
	}
	defer scriptsZip.Close()
	var imagesZip *zip.ReadCloser
	if info, statErr := os.Stat(imagesPath); statErr == nil && !info.IsDir() {
		imagesZip, err = zip.OpenReader(imagesPath)
		if err != nil {
			return packMeta{}, fmt.Errorf("打开 images.zip 失败: %w", err)
		}
		defer imagesZip.Close()
	}

	scriptsFiles := make(map[string]*zip.File)
	for _, file := range scriptsZip.File {
		scriptsFiles[file.Name] = file
	}
	scrapbookFile, ok := scriptsFiles["scripts/screens/redux/scrapbookdata.lua"]
	if !ok {
		return packMeta{}, errors.New("scripts.zip 中缺少 scrapbookdata.lua")
	}
	scrapbookData, err := readZipFile(scrapbookFile)
	if err != nil {
		return packMeta{}, err
	}
	scrapbook := parseScrapbook(string(scrapbookData))

	names := make(map[string][2]string)
	if poFile, ok := scriptsFiles["scripts/languages/chinese_s.po"]; ok {
		poData, readErr := readZipFile(poFile)
		if readErr != nil {
			return packMeta{}, readErr
		}
		names = parsePONames(string(poData))
	}
	prefabLiterals, err := parsePrefabLiterals(&scriptsZip.Reader)
	if err != nil {
		return packMeta{}, err
	}
	if contextDone(ctx) {
		return packMeta{}, ctx.Err()
	}
	atlases, err := collectAtlases(installDir, imagesZip)
	if err != nil {
		return packMeta{}, err
	}
	if len(atlases) == 0 {
		return packMeta{}, errors.New("未在 DST 安装目录中找到可用图集")
	}
	if contextDone(ctx) {
		return packMeta{}, ctx.Err()
	}

	sort.Slice(atlases, func(i, j int) bool {
		if atlases[i].priority != atlases[j].priority {
			return atlases[i].priority < atlases[j].priority
		}
		return atlases[i].id < atlases[j].id
	})
	atlasByID := make(map[string]*atlasDef, len(atlases))
	frames := make(map[string]struct {
		atlasID  string
		priority int
	})
	for i := range atlases {
		atlas := &atlases[i]
		atlasByID[atlas.id] = atlas
		keys := make([]string, 0, len(atlas.elements))
		for key := range atlas.elements {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if _, exists := frames[key]; !exists {
				frames[key] = struct {
					atlasID  string
					priority int
				}{atlasID: atlas.id, priority: atlas.priority}
			}
		}
	}

	entitySet := make(map[string]struct{})
	for id := range scrapbook {
		entitySet[id] = struct{}{}
	}
	for id := range prefabLiterals {
		entitySet[id] = struct{}{}
	}
	for key := range names {
		entitySet[strings.ToLower(key)] = struct{}{}
	}
	for key := range frames {
		entitySet[key] = struct{}{}
	}
	entities := make([]string, 0, len(entitySet))
	for id := range entitySet {
		if prefabIDRegex.MatchString(id) && !strings.HasSuffix(id, "_") {
			entities = append(entities, id)
		}
	}
	if len(entities) == 0 {
		return packMeta{}, errors.New("资源包没有可导出的实体")
	}
	sort.Strings(entities)

	type frameTarget struct {
		atlasID string
		key     string
	}
	entityFrame := make(map[string]frameTarget, len(entities))
	for _, id := range entities {
		if entry, ok := scrapbook[id]; ok {
			if tex := entry["tex"]; tex != "" {
				key := atlasExtRE.ReplaceAllString(tex, "")
				if _, exists := frames[key]; exists {
					entityFrame[id] = frameTarget{atlasID: frames[key].atlasID, key: key}
					continue
				}
			}
		}
		if frame, exists := frames[id]; exists {
			entityFrame[id] = frameTarget{atlasID: frame.atlasID, key: id}
		}
	}
	byAtlas := make(map[string]map[string][]string)
	for id, target := range entityFrame {
		if byAtlas[target.atlasID] == nil {
			byAtlas[target.atlasID] = make(map[string][]string)
		}
		byAtlas[target.atlasID][target.key] = append(byAtlas[target.atlasID][target.key], id)
	}

	imagesDir := filepath.Join(outDir, "images")
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		return packMeta{}, err
	}
	digestToFile := make(map[string]string)
	fileToDigest := make(map[string]string)
	imageByEntity := make(map[string]string)
	imageCount := 0

	atlasIDs := make([]string, 0, len(byAtlas))
	for atlasID := range byAtlas {
		atlasIDs = append(atlasIDs, atlasID)
	}
	sort.Strings(atlasIDs)
	for _, atlasID := range atlasIDs {
		if contextDone(ctx) {
			return packMeta{}, ctx.Err()
		}
		atlas := atlasByID[atlasID]
		if atlas == nil {
			continue
		}
		textureBytes, readErr := readAtlasTexture(atlas)
		if readErr != nil {
			return packMeta{}, fmt.Errorf("读取图集纹理 %s 失败: %w", atlasID, readErr)
		}
		texture, decodeErr := decodeKTEX(textureBytes)
		if decodeErr != nil {
			return packMeta{}, fmt.Errorf("解码图集纹理 %s 失败: %w", atlasID, decodeErr)
		}
		frameKeys := make([]string, 0, len(byAtlas[atlasID]))
		for key := range byAtlas[atlasID] {
			frameKeys = append(frameKeys, key)
		}
		sort.Strings(frameKeys)
		for _, frameKey := range frameKeys {
			if contextDone(ctx) {
				return packMeta{}, ctx.Err()
			}
			uv, exists := atlas.elements[frameKey]
			if !exists {
				continue
			}
			cropped := cropFrame(texture, [4]float64{uv.u1, uv.u2, uv.v1, uv.v2})
			pngData, encodeErr := encodePNG(cropped)
			if encodeErr != nil {
				return packMeta{}, encodeErr
			}
			digest := digestBytes(pngData)
			filename, seen := digestToFile[digest]
			if !seen {
				filename = "images/" + digest[:24] + ".png"
				if previous, collision := fileToDigest[filename]; collision && previous != digest {
					return packMeta{}, errors.New("资源包图片名称发生哈希碰撞")
				}
				fileToDigest[filename] = digest
				if writeErr := os.WriteFile(filepath.Join(outDir, filepath.FromSlash(filename)), pngData, 0o644); writeErr != nil {
					return packMeta{}, writeErr
				}
				digestToFile[digest] = filename
				imageCount++
			}
			for _, entityID := range byAtlas[atlasID][frameKey] {
				imageByEntity[entityID] = filename
			}
		}
	}

	items := make([]diskItem, 0, len(entities))
	illustrated := 0
	for _, id := range entities {
		entry := scrapbook[id]
		zh, en := lookupPrefabName(entry, id, names)
		inferred := "other"
		if target, ok := entityFrame[id]; ok {
			if atlas := atlasByID[target.atlasID]; atlas != nil && atlas.priority == 1 {
				inferred = "item"
			}
		}
		item := diskItem{
			ID:       id,
			NameZhCN: zh,
			NameEn:   en,
			Type:     mapCategory(entry, inferred),
		}
		if filename, ok := imageByEntity[id]; ok {
			item.Image = filename
			illustrated++
		}
		items = append(items, item)
	}
	catalog := diskCatalog{
		GameVersion: gameVersion,
		Entities:    len(items),
		Illustrated: illustrated,
		Items:       items,
	}
	catalogBytes, err := json.Marshal(catalog)
	if err != nil {
		return packMeta{}, err
	}
	if err := os.WriteFile(filepath.Join(outDir, "catalog.json"), catalogBytes, 0o644); err != nil {
		return packMeta{}, err
	}
	meta := packMeta{
		FormatVersion: packFormatVersion,
		Version:       fmt.Sprintf("%s.%d", gameVersion, packFormatVersion),
		GameVersion:   gameVersion,
		Entities:      len(items),
		Illustrated:   illustrated,
		Images:        imageCount,
		GeneratedAt:   now().UTC().Format(time.RFC3339),
		Source:        installDir,
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return packMeta{}, err
	}
	if err := os.WriteFile(filepath.Join(outDir, "pack.json"), metaBytes, 0o644); err != nil {
		return packMeta{}, err
	}
	return meta, nil
}

func contextDone(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	default:
		return false
	}
}
