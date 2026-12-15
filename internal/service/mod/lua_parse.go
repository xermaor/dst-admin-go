package mod

import "dst-admin-go/internal/pkg/utils/luaUtils"

func luaTableToMapSafe(content string) (map[string]interface{}, error) {
	return luaUtils.LuaTable2Map(content)
}
