package router

import (
	"net/http"

	"dst-admin-go/internal/platform/version"

	"github.com/gin-gonic/gin"
)

func registerOpenAPI(p *gin.RouterGroup) {
	spec := buildOpenAPISpec()
	p.GET("/openapi.json", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, spec)
	})
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func int64Prop(desc string) map[string]any {
	return map[string]any{"type": "integer", "format": "int64", "description": desc}
}

func numProp(desc string) map[string]any {
	return map[string]any{"type": "number", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func timeProp(desc string) map[string]any {
	return map[string]any{"type": "string", "format": "date-time", "description": desc}
}

func nullableStringProp(desc string) map[string]any {
	return map[string]any{"type": "string", "x-nullable": true, "description": desc}
}

func stringArrayProp(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func refSchema(name string) map[string]any {
	return map[string]any{"$ref": "#/definitions/" + name}
}

func arraySchema(ref string) map[string]any {
	return map[string]any{"type": "array", "items": refSchema(ref)}
}

func objectSchema(required []string, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func envelopeSchema(dataRef string) map[string]any {
	if dataRef == "" {
		return map[string]any{"$ref": "#/definitions/Envelope"}
	}
	return map[string]any{
		"allOf": []any{
			map[string]any{"$ref": "#/definitions/Envelope"},
			map[string]any{
				"type": "object",
				"properties": map[string]any{
					"data": map[string]any{"$ref": "#/definitions/" + dataRef},
				},
			},
		},
	}
}

func jsonResponse(desc string, status int, msg string, data any, dataRef string) map[string]any {
	return map[string]any{
		"description": desc,
		"schema":      envelopeSchema(dataRef),
		"examples": map[string]any{
			"application/json": map[string]any{
				"code": status,
				"msg":  msg,
				"data": data,
			},
		},
	}
}

func binaryResponse(desc, mime, example string) map[string]any {
	return map[string]any{
		"description": desc,
		"schema":      map[string]any{"type": "string", "format": "binary"},
		"examples": map[string]any{
			mime: example,
		},
	}
}

func errorResponse(status int, errorCode, message string) map[string]any {
	return map[string]any{
		"description": message,
		"schema":      map[string]any{"$ref": "#/definitions/ErrorEnvelope"},
		"examples": map[string]any{
			"application/json": map[string]any{
				"code":      status,
				"msg":       message,
				"data":      nil,
				"errorCode": errorCode,
			},
		},
	}
}

func bodyParam(name string, schema map[string]any, required bool) map[string]any {
	return map[string]any{
		"name":     name,
		"in":       "body",
		"required": required,
		"schema":   schema,
	}
}

func bodyRefParam(name, ref string, required bool) map[string]any {
	return bodyParam(name, refSchema(ref), required)
}

func queryParam(name, typ, desc string, required bool) map[string]any {
	return map[string]any{
		"name":        name,
		"in":          "query",
		"type":        typ,
		"description": desc,
		"required":    required,
	}
}

func queryEnumParam(name, typ, desc string, values []string) map[string]any {
	p := queryParam(name, typ, desc, false)
	p["enum"] = values
	return p
}

func pathParam(name, typ, desc string) map[string]any {
	return map[string]any{
		"name":        name,
		"in":          "path",
		"type":        typ,
		"description": desc,
		"required":    true,
	}
}

func pathEnumParam(name, typ, desc string, values []string) map[string]any {
	p := pathParam(name, typ, desc)
	p["enum"] = values
	return p
}

func headerParam(name, desc string, required bool) map[string]any {
	return map[string]any{
		"name":        name,
		"in":          "header",
		"type":        "string",
		"description": desc,
		"required":    required,
	}
}

func formFileParam(name, desc string) map[string]any {
	return map[string]any{
		"name":        name,
		"in":          "formData",
		"type":        "file",
		"description": desc,
		"required":    true,
	}
}

func pathIDParam() map[string]any {
	return map[string]any{
		"name":        "id",
		"in":          "path",
		"type":        "integer",
		"format":      "int64",
		"description": "任务 ID",
		"required":    true,
	}
}

func operation(summary, tag string, params []any, responses map[string]any, public bool) map[string]any {
	op := map[string]any{
		"summary":   summary,
		"tags":      []string{tag},
		"produces":  []string{"application/json"},
		"responses": responses,
	}
	if len(params) > 0 {
		op["parameters"] = params
	}
	if public {
		op["security"] = []any{}
	}
	return op
}

func operationWithProduces(summary, tag string, params []any, responses map[string]any, public bool, produces []string) map[string]any {
	op := operation(summary, tag, params, responses, public)
	op["produces"] = produces
	return op
}

func operationMultipart(summary, tag string, params []any, responses map[string]any) map[string]any {
	op := operation(summary, tag, params, responses, false)
	op["consumes"] = []string{"multipart/form-data"}
	return op
}

func pagingParams() []any {
	return []any{
		queryParam("page", "integer", "页码，默认 1", false),
		queryParam("pageSize", "integer", "每页数量，默认 20，最大 100", false),
	}
}

func pageData(items any, total, page, pageSize, totalPages int) map[string]any {
	return map[string]any{
		"items":      items,
		"total":      total,
		"page":       page,
		"pageSize":   pageSize,
		"totalPages": totalPages,
	}
}

func jobExample(status string) map[string]any {
	return map[string]any{
		"id":             1,
		"kind":           "backup",
		"clusterName":    "Cluster_1",
		"target":         "master",
		"targetId":       "local",
		"installationId": "default",
		"operator":       "admin",
		"status":         status,
		"progress":       0,
		"message":        "",
		"error":          "",
		"errorCode":      "",
		"stage":          "",
		"detail":         "",
		"currentBytes":   0,
		"totalBytes":     0,
		"cancelable":     status == "pending" || status == "running",
		"result":         nil,
		"startedAt":      nil,
		"finishedAt":     nil,
		"createdAt":      "2026-01-01T00:00:00Z",
	}
}

func jobAcceptedExample(status string) map[string]any {
	id := 1
	return map[string]any{
		"jobId": id,
		"job":   jobExample(status),
	}
}

func buildOpenAPISpec() map[string]any {
	userExample := map[string]any{
		"username":    "admin",
		"displayName": "Admin",
		"photoURL":    "",
	}
	errorInternal := errorResponse(500, "ERR_INTERNAL", "internal server error")
	errorUnauthorized := errorResponse(401, "ERR_UNAUTHORIZED", "未登录")
	errorForbidden := errorResponse(403, "ERR_FORBIDDEN", "跨站请求被拒绝")
	errorInvalidRequest := errorResponse(400, "ERR_INVALID_REQUEST", "请求体格式错误")
	errorInvalidParams := errorResponse(400, "ERR_INVALID_PARAMS", "请求参数错误")
	errorNotFound := errorResponse(404, "ERR_NOT_FOUND", "资源不存在")
	errorConflict := errorResponse(409, "ERR_CONFLICT", "资源状态冲突")
	errorPreconditionFailed := errorResponse(412, "ERR_PRECONDITION_FAILED", "版本条件不满足")
	errorUnprocessable := errorResponse(422, "ERR_UNPROCESSABLE", "请求无法处理")
	errorPreconditionRequired := errorResponse(428, "ERR_PRECONDITION_REQUIRED", "缺少版本条件")
	errorRateLimited := errorResponse(429, "ERR_RATE_LIMITED", "too many requests")
	errorAlreadyInitialized := errorResponse(409, "ERR_ALREADY_INITIALIZED", "系统已初始化")
	errorInvalidCredentials := errorResponse(401, "ERR_INVALID_CREDENTIALS", "用户名或密码错误")
	errorInvalidAction := errorResponse(400, "ERR_INVALID_ACTION", "不支持的操作")
	errorConfirmRequired := errorResponse(422, "ERR_CONFIRM_REQUIRED", "需要 confirm=true 确认")
	errorLeaseBusy := errorResponse(409, "ERR_LEASE_BUSY", "操作正在进行中")
	errorGameRunning := errorResponse(409, "ERR_GAME_RUNNING", "世界正在运行，无法执行该操作")
	errorUpstream := errorResponse(502, "ERR_UPSTREAM", "上游服务请求失败")
	errorBadGateway := errorResponse(502, "ERR_AGENT_REQUEST_FAILED", "远程 Agent 请求失败")
	errorLuaJitUnsupported := errorResponse(422, "ERR_LUAJIT_UNSUPPORTED", "当前环境不支持 LuaJIT2")
	errorInvalidPackage := errorResponse(422, "ERR_INVALID_PACKAGE", "LuaJIT2 安装包无效")

	idempotencyHeader := headerParam("Idempotency-Key", "幂等键，最长 128 字符", true)
	ifMatchHeader := headerParam("If-Match", "资源版本 ETag；缺失返回 428，不匹配返回 412", true)

	definitions := map[string]any{
		"Envelope": map[string]any{
			"type":     "object",
			"required": []string{"code", "msg", "data"},
			"properties": map[string]any{
				"code":      intProp("业务/HTTP 状态码"),
				"msg":       strProp("消息"),
				"data":      map[string]any{"type": "object", "x-nullable": true, "description": "响应数据"},
				"requestId": strProp("请求追踪 ID"),
			},
		},
		"ErrorEnvelope": map[string]any{
			"type":     "object",
			"required": []string{"code", "msg", "errorCode"},
			"properties": map[string]any{
				"code":      intProp("业务/HTTP 状态码"),
				"msg":       strProp("错误消息"),
				"data":      map[string]any{"type": "object", "x-nullable": true},
				"errorCode": strProp("稳定错误码"),
				"details":   map[string]any{"type": "object", "x-nullable": true},
				"requestId": strProp("请求追踪 ID"),
			},
		},
		"Page": map[string]any{
			"type":     "object",
			"required": []string{"items", "total", "page", "pageSize", "totalPages"},
			"properties": map[string]any{
				"items": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "object"},
				},
				"total":      int64Prop("总数"),
				"page":       intProp("当前页"),
				"pageSize":   intProp("每页数量"),
				"totalPages": intProp("总页数"),
			},
		},
		"User": map[string]any{
			"type":     "object",
			"required": []string{"username"},
			"properties": map[string]any{
				"username":    strProp("登录用户名"),
				"displayName": strProp("显示名称"),
				"photoURL":    strProp("头像 URL"),
			},
		},
		"Job": map[string]any{
			"type":     "object",
			"required": []string{"id", "kind", "status", "progress", "cancelable"},
			"properties": map[string]any{
				"id":             intProp("任务 ID"),
				"kind":           strProp("任务类型"),
				"clusterName":    strProp("集群名称"),
				"target":         strProp("目标"),
				"targetId":       strProp("目标 ID"),
				"installationId": strProp("安装 ID"),
				"operator":       strProp("发起人"),
				"status": map[string]any{
					"type": "string",
					"enum": []string{"pending", "running", "cancelling", "succeeded", "failed", "cancelled", "interrupted"},
				},
				"progress":     intProp("进度 0-100"),
				"message":      strProp("当前消息"),
				"error":        strProp("错误信息"),
				"errorCode":    strProp("错误码"),
				"stage":        strProp("阶段"),
				"detail":       strProp("详情"),
				"currentBytes": int64Prop("当前字节数"),
				"totalBytes":   int64Prop("总字节数"),
				"cancelable":   boolProp("是否可取消"),
				"result":       map[string]any{"type": "object", "x-nullable": true},
				"startedAt":    map[string]any{"type": "string", "format": "date-time", "x-nullable": true},
				"finishedAt":   map[string]any{"type": "string", "format": "date-time", "x-nullable": true},
				"createdAt":    strProp("创建时间 RFC3339"),
			},
		},
		"JobPage": map[string]any{
			"type":     "object",
			"required": []string{"items", "total", "page", "pageSize", "totalPages"},
			"properties": map[string]any{
				"items": map[string]any{
					"type":  "array",
					"items": refSchema("Job"),
				},
				"total":      int64Prop("总数"),
				"page":       intProp("当前页"),
				"pageSize":   intProp("每页数量"),
				"totalPages": intProp("总页数"),
			},
		},
		"JobAccepted": map[string]any{
			"type":     "object",
			"required": []string{"jobId", "job"},
			"properties": map[string]any{
				"jobId": intProp("任务 ID"),
				"job":   refSchema("Job"),
			},
		},
		"InitStatus": map[string]any{
			"type":     "object",
			"required": []string{"initialized"},
			"properties": map[string]any{
				"initialized": boolProp("是否已完成首次初始化"),
			},
		},
		"SystemDiagnostics": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"version":         strProp("面板版本"),
				"goVersion":       strProp("Go 运行时版本"),
				"goroutines":      intProp("Goroutine 数量"),
				"checkedAt":       strProp("检查时间"),
				"dataDir":         strProp("数据目录"),
				"bindAddress":     strProp("绑定地址"),
				"port":            strProp("端口"),
				"configValid":     boolProp("配置是否有效"),
				"ready":           boolProp("是否就绪"),
				"readyReason":     strProp("未就绪原因"),
				"startedAt":       strProp("启动时间"),
				"uptimeSeconds":   int64Prop("运行时长（秒）"),
				"db":              map[string]any{"type": "object", "x-nullable": true, "description": "数据库连接池统计"},
				"activeLeases":    intProp("活动租约数量"),
				"activeLeaseKeys": stringArrayProp("活动租约键"),
				"hubEpoch":        strProp("SSE Hub Epoch"),
				"hubDropped":      int64Prop("SSE Hub 丢弃数"),
				"jobs":            map[string]any{"type": "object", "description": "按状态统计的任务数量"},
				"initialized":     boolProp("是否已初始化"),
			},
		},
		"RoomWorldSummary": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"uuid":          strProp("世界 UUID"),
				"name":          strProp("世界名称"),
				"isMaster":      boolProp("是否主世界"),
				"running":       boolProp("是否运行中"),
				"status":        strProp("运行状态"),
				"port":          intProp("端口"),
				"cpuPercent":    numProp("CPU 使用率"),
				"rssBytes":      int64Prop("RSS 内存"),
				"playersOnline": intProp("在线玩家数"),
			},
		},
		"SaveHealthSummary": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"status":     strProp("健康状态"),
				"issueCount": intProp("问题数量"),
				"issues":     stringArrayProp("问题列表"),
			},
		},
		"RoomOverview": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"clusterName":   strProp("集群名称"),
				"worlds":        arraySchema("RoomWorldSummary"),
				"runningWorlds": intProp("运行中的世界数"),
				"totalWorlds":   intProp("世界总数"),
				"saveHealth":    refSchema("SaveHealthSummary"),
				"luaJit": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"installed": boolProp("是否已安装"),
						"version":   strProp("版本"),
					},
				},
				"generatedAt": strProp("生成时间"),
			},
		},
		"RoomConfig": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"clusterName":        strProp("集群名称"),
				"clusterDescription": strProp("集群描述"),
				"clusterIntention":   strProp("集群用途"),
				"clusterPassword":    strProp("集群密码"),
				"clusterLanguage":    strProp("集群语言"),
				"maxPlayers":         intProp("最大玩家数"),
				"gameMode":           strProp("游戏模式"),
				"pvp":                boolProp("是否开启 PVP"),
				"pauseWhenNoPlayers": boolProp("无玩家时暂停"),
				"voteEnabled":        boolProp("投票功能"),
				"voteKickEnabled":    boolProp("投票踢人"),
				"lanOnlyCluster":     boolProp("仅局域网"),
				"offlineCluster":     boolProp("离线集群"),
				"whitelistSlots":     intProp("白名单槽位"),
				"tickRate":           intProp("Tick 频率"),
				"consoleEnabled":     boolProp("控制台开关"),
				"maxSnapshots":       intProp("最大快照数"),
				"shardEnabled":       boolProp("分片开关"),
				"bindIp":             strProp("绑定 IP"),
				"masterIp":           strProp("主世界 IP"),
				"masterPort":         intProp("主世界端口"),
				"clusterKey":         strProp("集群密钥"),
				"steamGroupId":       strProp("Steam 组 ID"),
				"steamGroupOnly":     boolProp("仅 Steam 组"),
				"steamGroupAdmins":   boolProp("Steam 组管理员"),
				"clusterToken":       strProp("集群 Token（仅在 revealToken 时返回）"),
				"tokenSet":           boolProp("是否已设置 Token"),
				"etag":               strProp("版本 ETag"),
			},
		},
		"RoomConfigUpdate": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"clusterName":        nullableStringProp("集群名称"),
				"clusterDescription": nullableStringProp("集群描述"),
				"clusterIntention":   nullableStringProp("集群用途"),
				"clusterPassword":    nullableStringProp("集群密码"),
				"clusterLanguage":    nullableStringProp("集群语言"),
				"maxPlayers":         map[string]any{"type": "integer", "x-nullable": true},
				"gameMode":           nullableStringProp("游戏模式"),
				"pvp":                map[string]any{"type": "boolean", "x-nullable": true},
				"pauseWhenNoPlayers": map[string]any{"type": "boolean", "x-nullable": true},
				"voteEnabled":        map[string]any{"type": "boolean", "x-nullable": true},
				"voteKickEnabled":    map[string]any{"type": "boolean", "x-nullable": true},
				"lanOnlyCluster":     map[string]any{"type": "boolean", "x-nullable": true},
				"offlineCluster":     map[string]any{"type": "boolean", "x-nullable": true},
				"whitelistSlots":     map[string]any{"type": "integer", "x-nullable": true},
				"tickRate":           map[string]any{"type": "integer", "x-nullable": true},
				"consoleEnabled":     map[string]any{"type": "boolean", "x-nullable": true},
				"maxSnapshots":       map[string]any{"type": "integer", "x-nullable": true},
				"shardEnabled":       map[string]any{"type": "boolean", "x-nullable": true},
				"bindIp":             nullableStringProp("绑定 IP"),
				"masterIp":           nullableStringProp("主世界 IP"),
				"masterPort":         map[string]any{"type": "integer", "x-nullable": true},
				"clusterKey":         nullableStringProp("集群密钥"),
				"steamGroupId":       nullableStringProp("Steam 组 ID"),
				"steamGroupOnly":     map[string]any{"type": "boolean", "x-nullable": true},
				"steamGroupAdmins":   map[string]any{"type": "boolean", "x-nullable": true},
				"clusterToken":       strProp("新集群 Token"),
				"clearToken":         boolProp("是否清除 Token"),
			},
		},
		"RoomConfigUpdateResult": map[string]any{
			"type":     "object",
			"required": []string{"config", "etag", "diff"},
			"properties": map[string]any{
				"config": refSchema("RoomConfig"),
				"etag":   strProp("新版本 ETag"),
				"diff":   stringArrayProp("变更字段"),
			},
		},
		"AccessList": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"list":      strProp("列表类型"),
				"items":     stringArrayProp("列表项"),
				"etag":      strProp("版本 ETag"),
				"updatedAt": strProp("更新时间"),
			},
		},
		"AccessListUpdate": map[string]any{
			"type":     "object",
			"required": []string{"items"},
			"properties": map[string]any{
				"items": stringArrayProp("完整列表项"),
			},
		},
		"RoomActionRequest": map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action": strProp("房间操作，如 start/stop/restart/update_config"),
			},
		},
		"RoomHealth": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"status": strProp("整体状态"),
				"checks": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":      strProp("检查 ID"),
							"name":    strProp("检查名称"),
							"status":  strProp("状态"),
							"message": strProp("消息"),
							"fixable": boolProp("是否可修复"),
						},
					},
				},
				"checkedAt": strProp("检查时间"),
			},
		},
		"World": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"uuid":            strProp("世界 UUID"),
				"name":            strProp("世界名称"),
				"isMaster":        boolProp("是否主世界"),
				"running":         boolProp("是否运行中"),
				"status":          strProp("状态"),
				"port":            intProp("端口"),
				"playersOnline":   intProp("在线玩家数"),
				"modsEnabled":     intProp("启用模组数"),
				"runtimeMode":     strProp("期望运行模式"),
				"lastRuntimeMode": strProp("上次成功运行的模式"),
				"actualMode":      nullableStringProp("当前进程的实际运行模式，未知或已停止时为 null"),
				"exists":          boolProp("目录是否存在"),
			},
		},
		"WorldList": map[string]any{
			"type":     "object",
			"required": []string{"items"},
			"properties": map[string]any{
				"items": arraySchema("World"),
			},
		},
		"WorldCreateRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":     strProp("世界名称"),
				"uuid":     strProp("世界 UUID"),
				"isMaster": boolProp("是否主世界"),
				"port":     intProp("端口"),
				"template": strProp("预装模板名称"),
			},
		},
		"WorldConfig": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"etag":              strProp("版本 ETag"),
				"serverIni":         strProp("server.ini 内容"),
				"levelDataOverride": strProp("leveldataoverride.lua 内容"),
				"modOverrides":      strProp("modoverrides.lua 内容"),
			},
		},
		"WorldConfigUpdate": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"serverIni":         nullableStringProp("server.ini 新内容"),
				"levelDataOverride": nullableStringProp("leveldataoverride.lua 新内容"),
				"modOverrides":      nullableStringProp("modoverrides.lua 新内容"),
			},
		},
		"WorldConfigUpdateResult": map[string]any{
			"type":     "object",
			"required": []string{"config", "etag", "diff"},
			"properties": map[string]any{
				"config": refSchema("WorldConfig"),
				"etag":   strProp("新版本 ETag"),
				"diff":   stringArrayProp("变更摘要"),
			},
		},
		"PreflightIssue": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"code":    strProp("问题码"),
				"message": strProp("问题描述"),
			},
		},
		"WorldPreflight": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"world":             refSchema("World"),
				"action":            strProp("目标操作"),
				"running":           boolProp("是否运行中"),
				"canProceed":        boolProp("是否可继续"),
				"backupRecommended": boolProp("是否建议先备份"),
				"blockers":          arraySchema("PreflightIssue"),
				"warnings":          arraySchema("PreflightIssue"),
			},
		},
		"WorldTemplate": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":        strProp("模板名称"),
				"path":        strProp("模板路径"),
				"isMaster":    boolProp("是否主世界模板"),
				"canApply":    boolProp("可作为完整集群模板应用"),
				"description": strProp("模板描述"),
			},
		},
		"TemplateList": map[string]any{
			"type":     "object",
			"required": []string{"items"},
			"properties": map[string]any{
				"items": arraySchema("WorldTemplate"),
			},
		},
		"WorldMapStatus": objectSchema([]string{"worldUuid", "worldName", "saveAvailable", "imageAvailable", "stale"}, map[string]any{
			"worldUuid": strProp("世界 UUID"), "worldName": strProp("世界名称"),
			"saveAvailable": boolProp("是否有存档"), "saveUpdatedAt": nullableStringProp("存档更新时间"),
			"imageAvailable": boolProp("是否已生成地图"), "imageUpdatedAt": nullableStringProp("地图更新时间"),
			"stale": boolProp("地图是否已过期"), "imageVersion": strProp("地图版本"),
			"width": intProp("宽度"), "height": intProp("高度"), "sizeBytes": int64Prop("图片字节数"),
		}),
		"SaveSummary": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"worldUuid": strProp("世界 UUID"),
				"dirExists": boolProp("存档目录是否存在"),
				"saveFiles": intProp("存档文件数"),
				"backups":   intProp("备份数量"),
				"sizeBytes": int64Prop("大小（字节）"),
			},
		},
		"WorldActionRequest": map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action": map[string]any{
					"type": "string",
					"enum": []string{"start", "stop", "restart", "clean"},
				},
			},
		},
		"WorldDeleteRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"confirmName": strProp("确认删除的世界名称或 UUID"),
			},
		},
		"RuntimeInstallation": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":        strProp("安装 ID"),
				"name":      strProp("名称"),
				"path":      strProp("路径"),
				"supported": boolProp("是否支持"),
			},
		},
		"RuntimeTarget": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":            strProp("目标 ID"),
				"name":          strProp("目标名称"),
				"online":        boolProp("是否在线"),
				"os":            strProp("操作系统"),
				"arch":          strProp("架构"),
				"installations": arraySchema("RuntimeInstallation"),
			},
		},
		"RuntimeTargetList": map[string]any{
			"type":     "object",
			"required": []string{"items"},
			"properties": map[string]any{
				"items": arraySchema("RuntimeTarget"),
			},
		},
		"WorldRuntimeStatus": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"uuid":       strProp("世界 UUID"),
				"name":       strProp("名称"),
				"isMaster":   boolProp("是否主世界"),
				"running":    boolProp("是否运行中"),
				"status":     strProp("状态"),
				"pid":        map[string]any{"type": "integer", "x-nullable": true},
				"cpuPercent": numProp("CPU 使用率"),
				"rssBytes":   int64Prop("RSS 内存"),
				"vszBytes":   int64Prop("VSZ 内存"),
				"port":       intProp("端口"),
				"startedAt":  map[string]any{"type": "string", "format": "date-time", "x-nullable": true},
			},
		},
		"RuntimeStatus": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"clusterName": strProp("集群名称"),
				"os":          strProp("操作系统"),
				"arch":        strProp("架构"),
				"worlds":      arraySchema("WorldRuntimeStatus"),
				"targets":     arraySchema("RuntimeTarget"),
			},
		},
		"WorldLogTail": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"worldUuid":  strProp("世界 UUID"),
				"path":       strProp("日志路径"),
				"lines":      stringArrayProp("日志行"),
				"totalBytes": int64Prop("日志总字节数"),
				"updatedAt":  map[string]any{"type": "string", "format": "date-time", "x-nullable": true},
			},
		},
		"ConsoleRequest": map[string]any{
			"type":     "object",
			"required": []string{"command", "confirm"},
			"properties": map[string]any{
				"command": strProp("控制台命令"),
				"confirm": boolProp("必须为 true 才能执行"),
			},
		},
		"ConsoleResult": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"worldUuid":  strProp("世界 UUID"),
				"command":    strProp("执行的命令"),
				"success":    boolProp("是否成功"),
				"message":    strProp("结果消息"),
				"recordedAt": timeProp("记录时间"),
			},
		},
		"LuaJitRelease": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":        strProp("版本 ID (SHA-256)"),
				"version":   strProp("版本"),
				"revision":  strProp("修订号"),
				"os":        strProp("操作系统"),
				"arch":      strProp("架构"),
				"sha256":    strProp("SHA-256"),
				"size":      int64Prop("大小"),
				"channel":   strProp("发布渠道"),
				"sourceUrl": strProp("来源 URL"),
			},
		},
		"LuaJitInstallation": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":         strProp("安装 ID"),
				"name":       strProp("名称"),
				"supported":  boolProp("是否支持"),
				"reason":     strProp("原因"),
				"layoutRoot": strProp("布局目录"),
				"canInstall": boolProp("是否可安装"),
			},
		},
		"LuaJitCatalog": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"installations":     arraySchema("LuaJitInstallation"),
				"releases":          arraySchema("LuaJitRelease"),
				"recommendedId":     strProp("推荐版本 ID"),
				"cached":            boolProp("是否来自缓存"),
				"upstreamCheckedAt": map[string]any{"type": "string", "format": "date-time", "x-nullable": true},
				"warning":           strProp("警告信息"),
			},
		},
		"LuaJitStatus": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"supported":          boolProp("平台是否支持"),
				"reason":             strProp("原因"),
				"installed":          boolProp("是否已安装"),
				"installedReleaseId": strProp("已安装版本 ID"),
				"version":            strProp("版本"),
				"revision":           strProp("修订号"),
				"channel":            strProp("渠道"),
				"canEnable":          boolProp("是否可启用"),
				"packageVersion":     strProp("安装包版本"),
				"needsRepair":        boolProp("是否需要修复"),
				"issues":             stringArrayProp("问题列表"),
				"latestVersion":      strProp("最新版本"),
				"latestReleaseId":    strProp("最新版本 ID"),
				"updateAvailable":    boolProp("是否有更新"),
				"gameRunning":        boolProp("游戏是否运行中"),
				"lastCheckedAt":      timeProp("最后检查时间"),
				"warning":            strProp("警告信息"),
			},
		},
		"LuaJitReleases": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"releases":      arraySchema("LuaJitRelease"),
				"recommendedId": strProp("推荐版本 ID"),
				"cached":        boolProp("是否来自缓存"),
				"warning":       strProp("警告信息"),
			},
		},
		"LuaJitDownloadRequest": map[string]any{
			"type":     "object",
			"required": []string{"url"},
			"properties": map[string]any{
				"url":    strProp("下载 URL"),
				"sha256": strProp("期望的 SHA-256"),
			},
		},
		"LuaJitInstallRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"releaseId": strProp("版本 ID"),
				"source":    strProp("安装包来源"),
			},
		},
		"LuaJitModeRequest": map[string]any{
			"type":     "object",
			"required": []string{"worldUuid", "mode"},
			"properties": map[string]any{
				"worldUuid": strProp("世界 UUID"),
				"mode":      strProp("运行时模式"),
			},
		},
		"LuaJitModeResult": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"worldUuid":       strProp("世界 UUID"),
				"mode":            strProp("目标模式"),
				"actualMode":      nullableStringProp("实际模式"),
				"lastRuntimeMode": strProp("上次运行时模式"),
				"restartRequired": boolProp("是否需要重启"),
			},
		},
		"PlayerVital": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"current": numProp("当前值"),
				"max":     numProp("最大值"),
				"percent": numProp("百分比"),
			},
		},
		"PlayerEquipment": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"hand": strProp("手持"),
				"head": strProp("头部"),
				"body": strProp("身体"),
			},
		},
		"PlayerSnapshot": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kuId":             strProp("KU ID"),
				"steamId":          strProp("Steam ID"),
				"name":             strProp("玩家名"),
				"prefab":           strProp("角色 prefab"),
				"worldUuid":        strProp("世界 UUID"),
				"day":              numProp("天数"),
				"health":           refSchema("PlayerVital"),
				"hunger":           refSchema("PlayerVital"),
				"sanity":           refSchema("PlayerVital"),
				"temperature":      numProp("体温"),
				"moisture":         numProp("潮湿度"),
				"isGhost":          boolProp("是否幽灵"),
				"isInvincible":     boolProp("是否无敌"),
				"position":         map[string]any{"type": "object", "properties": map[string]any{"x": numProp("X"), "z": numProp("Z")}},
				"equipment":        refSchema("PlayerEquipment"),
				"inventorySummary": map[string]any{"type": "object", "properties": map[string]any{"items": intProp("物品数"), "backpackItems": intProp("背包物品数")}},
				"roles":            stringArrayProp("身份列表"),
				"sessionStartedAt": nullableStringProp("会话开始时间"),
			},
		},
		"PlayerIdentity": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kuId":         strProp("KU ID"),
				"steamId":      strProp("Steam ID"),
				"name":         strProp("玩家名"),
				"prefab":       strProp("角色 prefab"),
				"lastOnlineAt": map[string]any{"type": "string", "format": "date-time", "x-nullable": true},
				"lastWorld":    strProp("最后所在世界"),
				"ip":           strProp("IP"),
				"roles":        stringArrayProp("身份列表"),
				"online":       boolProp("是否在线"),
				"worldUuid":    strProp("世界 UUID"),
			},
		},
		"PlayerEvent": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"type":      strProp("事件类型"),
				"time":      strProp("时间"),
				"worldUuid": strProp("世界 UUID"),
				"name":      strProp("玩家名"),
				"kuId":      strProp("KU ID"),
				"role":      strProp("角色"),
				"detail":    strProp("详情"),
				"source":    strProp("来源"),
			},
		},
		"PlayerWorldSnapshot": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"worldUuid":   strProp("世界 UUID"),
				"requestedAt": timeProp("请求时间"),
				"players":     arraySchema("PlayerSnapshot"),
			},
		},
		"PlayerWorldError": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"worldUuid": strProp("世界 UUID"),
				"errorCode": strProp("错误码"),
				"message":   strProp("错误消息"),
			},
		},
		"PlayersOnline": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"worlds":      arraySchema("PlayerWorldSnapshot"),
				"errors":      arraySchema("PlayerWorldError"),
				"requestedAt": timeProp("请求时间"),
			},
		},
		"PlayerDetail": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"online":       boolProp("是否在线"),
				"snapshot":     refSchema("PlayerSnapshot"),
				"identity":     refSchema("PlayerIdentity"),
				"recentEvents": arraySchema("PlayerEvent"),
			},
		},
		"PlayerInventory": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kuId":       strProp("KU ID"),
				"worldUuid":  strProp("世界 UUID"),
				"capturedAt": timeProp("捕获时间"),
				"levelName":  strProp("世界名称"),
				"sessionId":  strProp("会话 ID"),
				"fileName":   strProp("存档文件名"),
				"character":  strProp("角色"),
				"equipment":  map[string]any{"type": "object"},
				"inventory":  map[string]any{"type": "object"},
				"activeItem": map[string]any{"type": "object"},
				"warnings":   stringArrayProp("警告"),
				"partial":    boolProp("是否部分结果"),
				"source":     strProp("数据来源"),
			},
		},
		"PlayerActionParam": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":        strProp("参数名"),
				"type":        strProp("参数类型"),
				"min":         numProp("最小值"),
				"max":         numProp("最大值"),
				"enum":        stringArrayProp("枚举值"),
				"pattern":     strProp("正则"),
				"required":    boolProp("是否必填"),
				"default":     map[string]any{"description": "默认值"},
				"description": strProp("描述"),
			},
		},
		"PlayerActionMeta": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":                  strProp("操作 ID"),
				"group":               strProp("分组"),
				"labelKey":            strProp("标签键"),
				"descriptionKey":      strProp("描述键"),
				"params":              arraySchema("PlayerActionParam"),
				"risk":                strProp("风险等级"),
				"requiresConfirm":     boolProp("是否需要确认"),
				"requiresConfirmText": boolProp("是否需要确认文本"),
				"requiresReason":      boolProp("是否需要原因"),
				"onlineOnly":          boolProp("是否仅在线"),
				"batchable":           boolProp("是否可批量"),
				"idempotent":          boolProp("是否幂等"),
				"confirmText":         strProp("确认文本"),
				"verify":              strProp("验证方式"),
				"enabled":             boolProp("是否启用"),
				"verificationNote":    strProp("验证说明"),
			},
		},
		"PlayerOperationRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"worldUuid":   strProp("世界 UUID"),
				"playerIds":   stringArrayProp("目标玩家 KuId"),
				"action":      strProp("操作 ID"),
				"params":      map[string]any{"type": "object", "description": "操作参数"},
				"reason":      strProp("操作原因"),
				"confirm":     boolProp("是否确认"),
				"confirmText": strProp("确认文本"),
			},
		},
		"PlayerOperationResult": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kuId":       strProp("KU ID"),
				"status":     strProp("状态"),
				"ok":         boolProp("是否成功"),
				"message":    strProp("消息"),
				"errorCode":  strProp("错误码"),
				"before":     map[string]any{"description": "操作前状态"},
				"after":      map[string]any{"description": "操作后状态"},
				"listStatus": strProp("列表状态"),
				"kickStatus": strProp("踢出状态"),
			},
		},
		"PlayerOperationResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"results": arraySchema("PlayerOperationResult"),
				"jobId":   map[string]any{"type": "integer", "x-nullable": true},
			},
		},
		"PlayerLog": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":          intProp("日志 ID"),
				"name":        strProp("玩家名"),
				"role":        strProp("角色"),
				"kuId":        strProp("KU ID"),
				"steamId":     strProp("Steam ID"),
				"time":        strProp("时间"),
				"action":      strProp("动作"),
				"actionDesc":  strProp("动作描述"),
				"ip":          strProp("IP"),
				"clusterName": strProp("集群名称"),
				"createdAt":   timeProp("创建时间"),
				"updatedAt":   timeProp("更新时间"),
			},
		},
		"PlayerLogDeleteRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer", "format": "int64"}, "description": "日志 ID 列表"},
				"all": boolProp("是否清空全部日志"),
			},
		},
		"ActiveUserAxis": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"x":  map[string]any{"type": "array", "items": map[string]any{"type": "integer", "format": "int64"}, "description": "时间戳（毫秒）"},
				"y1": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "活跃玩家数"},
				"y2": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "加入公告数"},
			},
		},
		"TopStatistics": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":         intProp("ID"),
				"count":      intProp("次数"),
				"name":       strProp("玩家名"),
				"kuId":       strProp("KU ID"),
				"steamId":    strProp("Steam ID"),
				"role":       strProp("角色"),
				"actionDesc": strProp("动作描述"),
				"createdAt":  strProp("创建时间"),
			},
		},
		"RoleRateStatistics": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"role":  strProp("角色"),
				"count": intProp("数量"),
			},
		},
		"RegenerateItem": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":          intProp("ID"),
				"clusterName": strProp("集群名称"),
				"createdAt":   timeProp("创建时间"),
				"updatedAt":   timeProp("更新时间"),
			},
		},
		"MonitorAlert": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":       strProp("告警 ID"),
				"rule":     strProp("规则"),
				"severity": strProp("级别"),
				"target": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"kuId":      strProp("KU ID"),
						"worldUuid": strProp("世界 UUID"),
					},
				},
				"message": strProp("消息"),
				"ts":      timeProp("时间"),
				"read":    boolProp("是否已读"),
			},
		},
		"MonitorAlerts": map[string]any{
			"type":     "object",
			"required": []string{"items"},
			"properties": map[string]any{
				"items": arraySchema("MonitorAlert"),
			},
		},
		"MonitorSnapshot": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"epoch":       strProp("Hub epoch"),
				"seq":         int64Prop("序列号"),
				"ts":          timeProp("采样时间"),
				"clusterName": strProp("集群名称"),
				"worlds": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"uuid":          strProp("世界 UUID"),
							"name":          strProp("名称"),
							"isMaster":      boolProp("是否主世界"),
							"running":       boolProp("是否运行中"),
							"pid":           intProp("PID"),
							"cpuPercent":    numProp("CPU 使用率"),
							"rssBytes":      int64Prop("RSS 内存"),
							"playersOnline": intProp("在线玩家数"),
							"day":           numProp("天数"),
							"season":        strProp("季节"),
							"phase":         strProp("阶段"),
						},
					},
				},
				"players":       map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"events":        arraySchema("PlayerEvent"),
				"alerts":        arraySchema("MonitorAlert"),
				"jobs":          map[string]any{"type": "array", "items": refSchema("Job")},
				"luajit":        map[string]any{"type": "object", "x-nullable": true},
				"system":        map[string]any{"type": "object", "description": "主机资源指标"},
				"worldsHistory": map[string]any{"type": "object", "description": "各世界历史采样"},
			},
		},
		"ModInfo": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":            intProp("记录 ID"),
				"modId":         strProp("模组 ID"),
				"name":          strProp("名称"),
				"auth":          strProp("作者"),
				"consumerAppid": numProp("Consumer AppID"),
				"creatorAppid":  numProp("Creator AppID"),
				"description":   strProp("描述"),
				"fileUrl":       strProp("文件 URL"),
				"img":           strProp("图片 URL"),
				"lastTime":      numProp("最后更新时间"),
				"version":       strProp("版本"),
				"modConfig":     map[string]any{"type": "object"},
				"update":        boolProp("是否有更新"),
			},
		},
		"ModSearchItem": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":            strProp("模组 ID"),
				"name":          strProp("名称"),
				"author":        strProp("作者"),
				"description":   strProp("描述"),
				"time":          intProp("时间"),
				"subscriptions": intProp("订阅数"),
				"img":           strProp("图片 URL"),
				"fileUrl":       strProp("文件 URL"),
				"version":       strProp("版本"),
				"lastTime":      numProp("最后更新时间"),
				"consumerAppid": numProp("Consumer AppID"),
				"creatorAppid":  numProp("Creator AppID"),
				"vote":          map[string]any{"type": "object", "properties": map[string]any{"star": intProp("星级"), "num": intProp("数量")}},
				"child":         stringArrayProp("依赖模组"),
			},
		},
		"ModCatalogEntry": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"modId":           strProp("模组 ID"),
				"name":            strProp("名称"),
				"category":        strProp("分类"),
				"description":     strProp("描述"),
				"tags":            stringArrayProp("标签"),
				"version":         strProp("版本"),
				"author":          strProp("作者"),
				"installed":       boolProp("是否已安装"),
				"updateAvailable": boolProp("是否有更新"),
				"source":          strProp("来源"),
			},
		},
		"ModCatalogResult": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"entries":     arraySchema("ModCatalogEntry"),
				"warnings":    stringArrayProp("警告"),
				"generatedAt": timeProp("生成时间"),
			},
		},
		"ModDiagnosticIssue": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"severity": strProp("级别"),
				"code":     strProp("问题码"),
				"modId":    strProp("模组 ID"),
				"message":  strProp("消息"),
			},
		},
		"ModDiagnosticReport": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"clusterName": strProp("集群名称"),
				"levelName":   strProp("世界名称"),
				"checkedAt":   timeProp("检查时间"),
				"enabledMods": stringArrayProp("已启用模组"),
				"issues":      arraySchema("ModDiagnosticIssue"),
				"healthy":     boolProp("是否健康"),
			},
		},
		"ModInfoInput": map[string]any{
			"type":     "object",
			"required": []string{"modId"},
			"properties": map[string]any{
				"modId":         strProp("模组 ID"),
				"name":          strProp("名称"),
				"auth":          strProp("作者"),
				"consumerAppid": numProp("Consumer AppID"),
				"creatorAppid":  numProp("Creator AppID"),
				"description":   strProp("描述"),
				"fileUrl":       strProp("文件 URL"),
				"img":           strProp("图片 URL"),
				"lastTime":      numProp("最后更新时间"),
				"version":       strProp("版本"),
				"modConfig":     map[string]any{"description": "Lua 配置文本或对象"},
				"update":        boolProp("是否有更新"),
			},
		},
		"ModAddInfoRequest": map[string]any{
			"type":     "object",
			"required": []string{"workshopId"},
			"properties": map[string]any{
				"workshopId": strProp("创意工坊 ID"),
				"modinfo":    strProp("modinfo.lua 文本"),
			},
		},
		"ModCatalogInstallResult": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"modId":     strProp("模组 ID"),
				"name":      strProp("名称"),
				"installed": boolProp("是否已安装"),
			},
		},
		"ModUpdateCandidate": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"modId":           strProp("模组 ID"),
				"name":            strProp("名称"),
				"localUpdatedAt":  numProp("本地更新时间"),
				"remoteUpdatedAt": numProp("远端更新时间"),
			},
		},
		"ModUpdateCheck": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"clusterName": strProp("集群名称"),
				"checkedAt":   timeProp("检查时间"),
				"checked":     intProp("检查数量"),
				"updates":     arraySchema("ModUpdateCandidate"),
			},
		},
		"BackupInfo": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"fileName":   strProp("文件名"),
				"fileSize":   int64Prop("大小"),
				"createTime": timeProp("创建时间"),
				"time":       int64Prop("时间戳"),
			},
		},
		"BackupCreateRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"backupName": strProp("备份文件名（可选）"),
			},
		},
		"BackupDeleteRequest": map[string]any{
			"type":     "object",
			"required": []string{"fileNames"},
			"properties": map[string]any{
				"fileNames": stringArrayProp("待删除的备份文件名"),
				"names":     stringArrayProp("fileNames 的别名"),
			},
		},
		"BackupRenameRequest": map[string]any{
			"type":     "object",
			"required": []string{"fileName", "newName"},
			"properties": map[string]any{
				"fileName": strProp("原文件名"),
				"newName":  strProp("新文件名"),
			},
		},
		"BackupRestoreRequest": map[string]any{
			"type":     "object",
			"required": []string{"confirm"},
			"properties": map[string]any{
				"backupName": strProp("备份文件名"),
				"fileName":   strProp("备份文件名别名"),
				"confirm":    boolProp("必须为 true"),
			},
		},
		"SnapshotSetting": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":           intProp("ID"),
				"name":         strProp("名称"),
				"enable":       intProp("是否启用"),
				"interval":     intProp("间隔"),
				"maxSnapshots": intProp("最大快照数"),
				"isCSave":      intProp("是否 C 存档"),
			},
		},
		"SaveHealthLevel": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"uuid":              strProp("世界 UUID"),
				"name":              strProp("世界名称"),
				"dirExists":         boolProp("目录是否存在"),
				"serverIni":         boolProp("server.ini 是否存在"),
				"modoverrides":      boolProp("modoverrides.lua 是否存在"),
				"leveldataoverride": boolProp("leveldataoverride.lua 是否存在"),
				"sessionDir":        boolProp("会话目录是否存在"),
			},
		},
		"SaveHealth": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"status":        strProp("状态"),
				"healthy":       boolProp("是否健康"),
				"clusterName":   strProp("集群名称"),
				"clusterDir":    strProp("集群目录"),
				"checkedAt":     timeProp("检查时间"),
				"hasClusterIni": boolProp("是否有 cluster.ini"),
				"hasToken":      boolProp("是否有 cluster_token.txt"),
				"hasLevelJSON":  boolProp("是否有 level.json"),
				"hasModSetup":   boolProp("是否有 mods setup"),
				"levels":        arraySchema("SaveHealthLevel"),
				"issues":        stringArrayProp("问题"),
				"warnings":      stringArrayProp("警告"),
			},
		},
		"ScheduledTask": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"jobId":        intProp("调度任务 ID"),
				"clusterName":  strProp("集群名称"),
				"levelName":    strProp("世界名称"),
				"uuid":         strProp("世界 UUID"),
				"cron":         strProp("Cron 表达式"),
				"category":     strProp("任务类别"),
				"comment":      strProp("备注"),
				"announcement": strProp("公告"),
				"next":         map[string]any{"type": "string", "format": "date-time", "x-nullable": true},
				"prev":         map[string]any{"type": "string", "format": "date-time", "x-nullable": true},
				"valid":        boolProp("是否有效"),
			},
		},
		"TaskCreateRequest": map[string]any{
			"type":     "object",
			"required": []string{"cron"},
			"properties": map[string]any{
				"levelName":    strProp("世界名称"),
				"uuid":         strProp("世界 UUID"),
				"cron":         strProp("Cron 表达式"),
				"category":     strProp("任务类别"),
				"comment":      strProp("备注"),
				"announcement": strProp("公告"),
				"sleep":        intProp("等待秒数"),
				"times":        intProp("次数"),
				"script":       intProp("脚本编号"),
			},
		},
		"TaskInstruct": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"key":   strProp("键"),
				"label": strProp("标签"),
			},
		},
		"AutoCheck": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":           intProp("ID"),
				"name":         strProp("名称"),
				"clusterName":  strProp("集群名称"),
				"levelName":    strProp("世界名称"),
				"uuid":         strProp("世界 UUID"),
				"enable":       intProp("是否启用"),
				"announcement": strProp("公告"),
				"times":        intProp("次数"),
				"sleep":        intProp("等待秒数"),
				"interval":     intProp("间隔"),
				"checkType":    strProp("检查类型"),
			},
		},
		"AutoCheckInput": map[string]any{
			"type":     "object",
			"required": []string{"uuid"},
			"properties": map[string]any{
				"checkType":    strProp("检查类型"),
				"levelName":    strProp("世界名称"),
				"uuid":         strProp("世界 UUID"),
				"enable":       map[string]any{"description": "0/1 或布尔值"},
				"interval":     intProp("间隔"),
				"announcement": strProp("公告"),
				"sleep":        intProp("等待秒数"),
				"times":        intProp("次数"),
			},
		},
		"FLPatchStatus": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"supported":      boolProp("是否支持"),
				"reason":         strProp("原因"),
				"installed":      boolProp("是否已安装"),
				"enabled":        boolProp("是否启用"),
				"managed":        boolProp("是否托管"),
				"version":        strProp("版本"),
				"directory":      strProp("目录"),
				"arch":           intProp("服务器架构"),
				"bin":            intProp("旧版兼容 bin"),
				"config":         strProp("配置文本"),
				"defaultConfig":  strProp("默认配置"),
				"defaultVersion": strProp("默认版本"),
				"metadataSource": strProp("元数据来源"),
				"aliases":        map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				"cpuConfig":      strProp("CPU 配置"),
				"configError":    strProp("配置错误"),
				"schema":         map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"processes":      map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"processError":   strProp("进程错误"),
				"configExists":   boolProp("配置是否存在"),
			},
		},
		"FleetAgent": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":         intProp("Agent ID"),
				"name":       strProp("名称"),
				"baseUrl":    strProp("基础 URL"),
				"enabled":    boolProp("是否启用"),
				"hasToken":   boolProp("是否已设置 Token"),
				"lastStatus": strProp("最后状态"),
				"lastError":  strProp("最后错误"),
				"lastSeen":   map[string]any{"type": "string", "format": "date-time", "x-nullable": true},
				"createdAt":  timeProp("创建时间"),
				"updatedAt":  timeProp("更新时间"),
			},
		},
		"FleetAgentRequest": map[string]any{
			"type":     "object",
			"required": []string{"name", "baseUrl"},
			"properties": map[string]any{
				"name":    strProp("Agent 名称"),
				"baseUrl": strProp("Agent HTTP(S) 地址"),
				"token":   strProp("Agent 访问 Token"),
				"enabled": boolProp("是否启用"),
			},
		},
		"FleetActionRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"levelName": strProp("世界名称"),
			},
		},
		"FleetConsoleRequest": map[string]any{
			"type":     "object",
			"required": []string{"levelName", "command"},
			"properties": map[string]any{
				"levelName": strProp("世界名称"),
				"command":   strProp("控制台命令"),
			},
		},
		"FleetBackupRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"backupName": strProp("备份文件名"),
			},
		},
		"ContainerInfo": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":    strProp("容器名"),
				"image":   strProp("镜像"),
				"state":   strProp("状态"),
				"status":  strProp("状态文本"),
				"cluster": strProp("集群标签"),
				"level":   strProp("世界标签"),
			},
		},
		"ContainerStatus": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"available":     boolProp("Docker 是否可用"),
				"reason":        strProp("不可用原因"),
				"engineVersion": strProp("Docker 引擎版本"),
				"containers":    arraySchema("ContainerInfo"),
			},
		},
		"ContainerLogs": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"levelName": strProp("世界名称"),
				"tail":      intProp("日志行数"),
				"logs":      strProp("日志文本"),
			},
		},
		"ContainerActionRequest": map[string]any{
			"type":     "object",
			"required": []string{"levelName", "confirm"},
			"properties": map[string]any{
				"levelName": strProp("世界名称"),
				"confirm":   boolProp("必须为 true"),
			},
		},
		"WebLink": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":        intProp("ID"),
				"title":     strProp("标题"),
				"url":       strProp("URL"),
				"width":     strProp("宽度"),
				"height":    strProp("高度"),
				"createdAt": timeProp("创建时间"),
				"updatedAt": timeProp("更新时间"),
			},
		},
		"WebLinkRequest": map[string]any{
			"type":     "object",
			"required": []string{"title", "url"},
			"properties": map[string]any{
				"title":  strProp("标题，最长 128 字符"),
				"url":    strProp("HTTP(S) 地址，最长 2048 字节"),
				"width":  map[string]any{"description": "宽度，字符串或数字"},
				"height": map[string]any{"description": "高度，字符串或数字"},
			},
		},
		"KVItem": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"key":   strProp("键"),
				"value": strProp("值"),
			},
		},
		"KVPutRequest": map[string]any{
			"type":     "object",
			"required": []string{"key"},
			"properties": map[string]any{
				"key":   strProp("键，最长 128 字符"),
				"value": strProp("值，最大 1 MiB 且必须为 UTF-8"),
			},
		},
		"AITool": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":        strProp("工具名"),
				"description": strProp("描述"),
				"inputSchema": map[string]any{"type": "object", "description": "JSON Schema"},
			},
		},
		"AICallRequest": map[string]any{
			"type":     "object",
			"required": []string{"name"},
			"properties": map[string]any{
				"name":      strProp("工具名"),
				"arguments": map[string]any{"type": "object", "description": "工具参数"},
			},
		},
		"MCPRequest": map[string]any{
			"type":     "object",
			"required": []string{"jsonrpc", "method"},
			"properties": map[string]any{
				"jsonrpc": strProp("固定为 2.0"),
				"id":      map[string]any{"description": "请求 ID"},
				"method":  map[string]any{"type": "string", "description": "JSON-RPC 方法", "enum": []string{"initialize", "notifications/initialized", "tools/list", "tools/call"}},
				"params":  map[string]any{"type": "object", "description": "方法参数"},
			},
		},
		"MCPResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"jsonrpc": strProp("固定为 2.0"),
				"id":      map[string]any{"description": "请求 ID"},
				"result":  map[string]any{"type": "object", "x-nullable": true},
				"error": map[string]any{
					"type":       "object",
					"x-nullable": true,
					"properties": map[string]any{
						"code":    intProp("错误码"),
						"message": strProp("错误消息"),
					},
				},
			},
		},
		"LobbyServersRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"page":          intProp("页码，>=0"),
				"paginate":      intProp("每页数量，0-100"),
				"sortType":      strProp("排序字段"),
				"sortWay":       intProp("排序方向"),
				"searchType":    intProp("搜索类型"),
				"searchContent": strProp("搜索内容"),
				"mode":          strProp("游戏模式"),
				"mod":           map[string]any{"type": "integer", "x-nullable": true},
				"season":        strProp("季节"),
				"pvp":           map[string]any{"type": "integer", "x-nullable": true},
				"password":      map[string]any{"type": "integer", "x-nullable": true},
				"world":         map[string]any{"type": "integer", "x-nullable": true},
				"playerPercent": strProp("玩家百分比"),
			},
		},
		"LobbyServerDetailRequest": map[string]any{
			"type":     "object",
			"required": []string{"rowId"},
			"properties": map[string]any{
				"rowId":  strProp("大厅服务器行 ID"),
				"region": strProp("区域"),
			},
		},
		"WorkbenchEntry": map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id":       strProp("实体 prefab"),
				"nameZhCN": strProp("中文名称"),
				"nameEn":   strProp("英文名称"),
				"type":     strProp("实体分类"),
				"imageUrl": strProp("图标地址（无图时省略）"),
			},
		},
		"WorkbenchCatalog": map[string]any{
			"type":     "object",
			"required": []string{"gameVersion", "entities", "illustrated", "items"},
			"properties": map[string]any{
				"gameVersion": strProp("资源包对应的游戏版本"),
				"entities":    intProp("实体数量"),
				"illustrated": intProp("有图实体数量"),
				"items":       map[string]any{"type": "array", "items": refSchema("WorkbenchEntry")},
			},
		},
		"WorkbenchPackStatus": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ready":       boolProp("是否已有可用资源包"),
				"syncing":     boolProp("是否正在同步"),
				"gameVersion": strProp("资源包对应的游戏版本"),
				"version":     strProp("资源包版本"),
				"entities":    intProp("实体数量"),
				"illustrated": intProp("有图实体数量"),
				"images":      intProp("图片数量"),
				"generatedAt": strProp("生成时间"),
				"updatedAt":   strProp("激活时间"),
				"source":      strProp("生成来源安装目录"),
				"lastError":   strProp("最近一次同步错误"),
			},
		},
	}

	initRequest := objectSchema(
		[]string{"username", "password"},
		map[string]any{
			"username":    strProp("管理员用户名"),
			"password":    strProp("管理员密码"),
			"displayName": strProp("显示名称"),
			"photoURL":    strProp("头像 URL"),
		},
	)
	loginRequest := objectSchema(
		[]string{"username", "password"},
		map[string]any{
			"username": strProp("用户名"),
			"password": strProp("密码"),
		},
	)
	updateUserRequest := objectSchema(
		[]string{"username"},
		map[string]any{
			"username":    strProp("用户名"),
			"password":    strProp("新密码（可选）"),
			"displayName": strProp("显示名称"),
			"photoURL":    strProp("头像 URL"),
		},
	)
	changePasswordRequest := objectSchema(
		[]string{"newPassword"},
		map[string]any{
			"password":    strProp("当前密码（可选，兼容字段）"),
			"newPassword": strProp("新密码"),
		},
	)

	userParam := pathParam("uuid", "string", "世界 UUID")
	modIDParam := pathParam("modId", "string", "模组 ID")
	kuIDParam := pathParam("kuId", "string", "玩家 KuId")
	idParam := pathParam("id", "integer", "资源 ID")
	jobIDParam := pathParam("jobId", "integer", "调度任务 ID")
	releaseIDParam := pathParam("releaseId", "string", "LuaJIT 版本 ID（SHA-256）")
	actionPathParam := pathEnumParam("action", "string", "操作类型", []string{"start", "stop", "restart"})
	fleetActionPathParam := pathEnumParam("action", "string", "操作类型", []string{"start", "stop", "restart", "startAll", "stopAll"})
	keyPathParam := pathParam("key", "string", "KV 键名")

	paths := map[string]any{
		"/openapi.json": map[string]any{
			"get": operation(
				"获取 OpenAPI (Swagger 2.0) 描述",
				"system",
				nil,
				map[string]any{
					"200": map[string]any{
						"description": "Swagger 2.0 文档",
						"schema":      map[string]any{"type": "object"},
						"examples": map[string]any{
							"application/json": map[string]any{"swagger": "2.0", "basePath": "/api/v2"},
						},
					},
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/init": map[string]any{
			"get": operation(
				"查询系统是否已完成初始化",
				"auth",
				nil,
				map[string]any{
					"200": jsonResponse("初始化状态", 200, "success", map[string]any{"initialized": false}, "InitStatus"),
					"429": errorRateLimited,
					"500": errorInternal,
				},
				true,
			),
			"post": operation(
				"首次初始化管理员账户",
				"auth",
				[]any{bodyParam("body", initRequest, true)},
				map[string]any{
					"201": jsonResponse("初始化成功", 201, "success", map[string]any{"initialized": true}, "InitStatus"),
					"400": errorInvalidRequest,
					"403": errorForbidden,
					"409": errorAlreadyInitialized,
					"429": errorRateLimited,
					"500": errorInternal,
				},
				true,
			),
		},
		"/auth/login": map[string]any{
			"post": operation(
				"登录",
				"auth",
				[]any{bodyParam("body", loginRequest, true)},
				map[string]any{
					"200": jsonResponse("登录成功", 200, "success", userExample, "User"),
					"400": errorInvalidRequest,
					"401": errorInvalidCredentials,
					"403": errorForbidden,
					"429": errorRateLimited,
					"500": errorInternal,
				},
				true,
			),
		},
		"/auth/logout": map[string]any{
			"post": operation(
				"登出",
				"auth",
				nil,
				map[string]any{
					"200": jsonResponse("登出成功", 200, "success", nil, ""),
					"401": errorUnauthorized,
					"403": errorForbidden,
					"429": errorRateLimited,
					"500": errorInternal,
				},
				true,
			),
		},
		"/auth/change-password": map[string]any{
			"post": operation(
				"修改密码",
				"auth",
				[]any{bodyParam("body", changePasswordRequest, true)},
				map[string]any{
					"200": jsonResponse("密码已更新", 200, "success", nil, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
		},
		"/user": map[string]any{
			"get": operation(
				"获取当前用户信息",
				"auth",
				nil,
				map[string]any{
					"200": jsonResponse("当前用户", 200, "success", userExample, "User"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"put": operation(
				"更新当前用户信息",
				"auth",
				[]any{bodyParam("body", updateUserRequest, true)},
				map[string]any{
					"200": jsonResponse("更新后的用户", 200, "success", userExample, "User"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
		},
		"/jobs": map[string]any{
			"get": operation(
				"查询任务列表",
				"jobs",
				[]any{
					queryParam("page", "integer", "页码，默认 1", false),
					queryParam("pageSize", "integer", "每页数量，默认 20，最大 100", false),
					queryEnumParam("status", "string", "按状态过滤", []string{"pending", "running", "cancelling", "succeeded", "failed", "cancelled", "interrupted"}),
					queryParam("kind", "string", "按任务类型过滤", false),
				},
				map[string]any{
					"200": jsonResponse("任务分页列表", 200, "success", map[string]any{
						"items":      []any{jobExample("pending")},
						"total":      1,
						"page":       1,
						"pageSize":   20,
						"totalPages": 1,
					}, "JobPage"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/jobs/{id}": map[string]any{
			"get": operation(
				"查询任务详情",
				"jobs",
				[]any{pathIDParam()},
				map[string]any{
					"200": jsonResponse("任务详情", 200, "success", jobExample("pending"), "Job"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"404": errorResponse(404, "ERR_NOT_FOUND", "任务不存在"),
					"500": errorInternal,
				},
				false,
			),
		},
		"/jobs/{id}/cancel": map[string]any{
			"post": operation(
				"取消任务",
				"jobs",
				[]any{pathIDParam()},
				map[string]any{
					"200": jsonResponse("已请求取消（cancelling）或已取消（cancelled）", 200, "success", jobExample("cancelling"), "Job"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorResponse(404, "ERR_NOT_FOUND", "任务不存在"),
					"409": errorResponse(409, "ERR_JOB_NOT_CANCELABLE", "任务已结束或不可取消"),
					"500": errorInternal,
				},
				false,
			),
		},
		"/system/version": map[string]any{
			"get": operation(
				"面板版本",
				"system",
				nil,
				map[string]any{
					"200": jsonResponse("版本信息", 200, "success", map[string]any{"version": version.PanelVersion}, ""),
					"500": errorInternal,
				},
				true,
			),
		},
		"/system/diagnostics": map[string]any{
			"get": operation(
				"系统诊断信息",
				"system",
				nil,
				map[string]any{
					"200": jsonResponse("诊断信息", 200, "success", map[string]any{
						"version":         version.PanelVersion,
						"goVersion":       "go1.27",
						"goroutines":      12,
						"checkedAt":       "2026-01-01T00:00:00Z",
						"dataDir":         "./data",
						"bindAddress":     "",
						"port":            "8082",
						"configValid":     true,
						"ready":           true,
						"activeLeases":    0,
						"activeLeaseKeys": []string{},
						"hubEpoch":        "epoch",
						"hubDropped":      0,
						"jobs":            map[string]any{"pending": 0, "running": 0, "failed": 0},
					}, "SystemDiagnostics"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/room/overview": map[string]any{
			"get": operation(
				"房间概览",
				"room",
				nil,
				map[string]any{
					"200": jsonResponse("房间概览", 200, "success", map[string]any{
						"clusterName":   "Cluster_1",
						"worlds":        []any{map[string]any{"uuid": "Master", "name": "Master", "isMaster": true, "running": true, "status": "running", "port": 10999}},
						"runningWorlds": 1,
						"totalWorlds":   1,
						"generatedAt":   "2026-01-01T00:00:00Z",
					}, "RoomOverview"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/room/config": map[string]any{
			"get": operation(
				"读取房间配置",
				"room",
				[]any{queryParam("revealToken", "boolean", "为 true 时返回明文 clusterToken", false)},
				map[string]any{
					"200": jsonResponse("房间配置", 200, "success", map[string]any{
						"clusterName": "Cluster_1",
						"maxPlayers":  6,
						"gameMode":    "survival",
						"pvp":         false,
						"tokenSet":    true,
						"etag":        "\"etag-1\"",
					}, "RoomConfig"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"put": operation(
				"更新房间配置",
				"room",
				[]any{ifMatchHeader, bodyRefParam("body", "RoomConfigUpdate", true)},
				map[string]any{
					"200": jsonResponse("更新后的配置", 200, "success", map[string]any{
						"config": map[string]any{"clusterName": "Cluster_1", "maxPlayers": 8, "etag": "\"etag-2\""},
						"etag":   "\"etag-2\"",
						"diff":   []string{"maxPlayers"},
					}, "RoomConfigUpdateResult"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"409": errorConflict,
					"412": errorPreconditionFailed,
					"428": errorPreconditionRequired,
					"500": errorInternal,
				},
				false,
			),
		},
		"/room/access-lists/{list}": map[string]any{
			"get": operation(
				"读取房间访问列表",
				"room",
				[]any{pathEnumParam("list", "string", "列表类型", []string{"admins", "whitelist", "blacklist"})},
				map[string]any{
					"200": jsonResponse("访问列表", 200, "success", map[string]any{
						"list":  "admins",
						"items": []string{"KU_abc"},
						"etag":  "\"etag-1\"",
					}, "AccessList"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
			"put": operation(
				"更新房间访问列表",
				"room",
				[]any{
					pathEnumParam("list", "string", "列表类型", []string{"admins", "whitelist", "blacklist"}),
					ifMatchHeader,
					bodyRefParam("body", "AccessListUpdate", true),
				},
				map[string]any{
					"200": jsonResponse("更新后的访问列表", 200, "success", map[string]any{
						"list":  "admins",
						"items": []string{"KU_abc", "KU_def"},
						"etag":  "\"etag-2\"",
					}, "AccessList"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorConflict,
					"412": errorPreconditionFailed,
					"428": errorPreconditionRequired,
					"500": errorInternal,
				},
				false,
			),
		},
		"/room/actions": map[string]any{
			"post": operation(
				"执行房间操作",
				"room",
				[]any{idempotencyHeader, bodyRefParam("body", "RoomActionRequest", true)},
				map[string]any{
					"202": jsonResponse("已接受操作任务", 202, "accepted", jobAcceptedExample("pending"), "JobAccepted"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"409": errorLeaseBusy,
					"422": errorInvalidAction,
					"500": errorInternal,
				},
				false,
			),
		},
		"/room/health": map[string]any{
			"get": operation(
				"房间健康检查",
				"room",
				nil,
				map[string]any{
					"200": jsonResponse("健康检查结果", 200, "success", map[string]any{
						"status":    "healthy",
						"checks":    []any{map[string]any{"id": "cluster_ini", "name": "cluster.ini", "status": "ok", "message": "", "fixable": false}},
						"checkedAt": "2026-01-01T00:00:00Z",
					}, "RoomHealth"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/worlds": map[string]any{
			"get": operation(
				"列出世界",
				"worlds",
				nil,
				map[string]any{
					"200": jsonResponse("世界列表", 200, "success", map[string]any{
						"items": []any{map[string]any{"uuid": "Master", "name": "Master", "isMaster": true, "running": false, "status": "stopped", "port": 10999, "exists": true}},
					}, "WorldList"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"post": operation(
				"创建世界",
				"worlds",
				[]any{idempotencyHeader, bodyRefParam("body", "WorldCreateRequest", true)},
				map[string]any{
					"202": jsonResponse("已接受创建任务", 202, "accepted", jobAcceptedExample("pending"), "JobAccepted"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"409": errorConflict,
					"422": errorUnprocessable,
					"500": errorInternal,
				},
				false,
			),
		},
		"/worlds/{uuid}": map[string]any{
			"get": operation(
				"获取世界详情",
				"worlds",
				[]any{userParam},
				map[string]any{
					"200": jsonResponse("世界详情", 200, "success", map[string]any{"uuid": "Master", "name": "Master", "isMaster": true, "running": false, "status": "stopped", "port": 10999, "exists": true}, "World"),
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
			"put": operation(
				"更新世界配置（别名）",
				"worlds",
				[]any{userParam, ifMatchHeader, bodyRefParam("body", "WorldConfigUpdate", true)},
				map[string]any{
					"200": jsonResponse("更新后的世界配置", 200, "success", map[string]any{
						"config": map[string]any{"etag": "\"etag-2\"", "serverIni": "[network]"},
						"etag":   "\"etag-2\"",
						"diff":   []string{"serverIni"},
					}, "WorldConfigUpdateResult"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorConflict,
					"412": errorPreconditionFailed,
					"428": errorPreconditionRequired,
					"500": errorInternal,
				},
				false,
			),
			"delete": operation(
				"删除世界",
				"worlds",
				[]any{userParam, idempotencyHeader, bodyRefParam("body", "WorldDeleteRequest", false)},
				map[string]any{
					"202": jsonResponse("已接受删除任务", 202, "accepted", jobAcceptedExample("pending"), "JobAccepted"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorConflict,
					"422": errorUnprocessable,
					"500": errorInternal,
				},
				false,
			),
		},
		"/worlds/{uuid}/config": map[string]any{
			"get": operation(
				"读取世界配置",
				"worlds",
				[]any{userParam},
				map[string]any{
					"200": jsonResponse("世界配置", 200, "success", map[string]any{"etag": "\"etag-1\"", "serverIni": "[network]", "levelDataOverride": "return {}", "modOverrides": "return {}"}, "WorldConfig"),
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
			"put": operation(
				"更新世界配置",
				"worlds",
				[]any{userParam, ifMatchHeader, bodyRefParam("body", "WorldConfigUpdate", true)},
				map[string]any{
					"200": jsonResponse("更新后的世界配置", 200, "success", map[string]any{
						"config": map[string]any{"etag": "\"etag-2\"", "serverIni": "[network]"},
						"etag":   "\"etag-2\"",
						"diff":   []string{"serverIni"},
					}, "WorldConfigUpdateResult"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorConflict,
					"412": errorPreconditionFailed,
					"428": errorPreconditionRequired,
					"500": errorInternal,
				},
				false,
			),
		},
		"/worlds/{uuid}/preflight": map[string]any{
			"get": operation(
				"世界操作预检",
				"worlds",
				[]any{
					userParam,
					queryEnumParam("action", "string", "待检查的操作", []string{"start", "stop", "restart", "clean", "delete", "update_config"}),
				},
				map[string]any{
					"200": jsonResponse("预检结果", 200, "success", map[string]any{
						"world":             map[string]any{"uuid": "Master", "running": false},
						"action":            "start",
						"running":           false,
						"canProceed":        true,
						"backupRecommended": false,
						"blockers":          []any{},
						"warnings":          []any{},
					}, "WorldPreflight"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/worlds/{uuid}/actions": map[string]any{
			"post": operation(
				"执行世界操作",
				"worlds",
				[]any{userParam, idempotencyHeader, bodyRefParam("body", "WorldActionRequest", true)},
				map[string]any{
					"202": jsonResponse("已接受世界操作任务", 202, "accepted", jobAcceptedExample("pending"), "JobAccepted"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorConflict,
					"422": errorInvalidAction,
					"500": errorInternal,
				},
				false,
			),
		},
		"/worlds/{uuid}/save-summary": map[string]any{
			"get": operation(
				"世界存档摘要",
				"worlds",
				[]any{userParam},
				map[string]any{
					"200": jsonResponse("存档摘要", 200, "success", map[string]any{"worldUuid": "Master", "dirExists": true, "saveFiles": 12, "backups": 2, "sizeBytes": 1048576}, "SaveSummary"),
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/worlds/{uuid}/map": map[string]any{
			"get": operation("查询世界地图缓存状态", "worlds", []any{userParam}, map[string]any{
				"200": jsonResponse("地图状态", 200, "success", map[string]any{
					"worldUuid": "Master", "worldName": "Master", "saveAvailable": true, "imageAvailable": false, "stale": true,
					"saveUpdatedAt": "2026-12-01T12:00:00Z", "imageUpdatedAt": nil, "width": 0, "height": 0, "sizeBytes": 0, "imageVersion": "",
				}, "WorldMapStatus"),
				"401": errorUnauthorized, "404": errorNotFound, "500": errorInternal,
			}, false),
		},
		"/worlds/{uuid}/map/render": map[string]any{
			"post": operation("生成世界地图", "worlds", []any{userParam, idempotencyHeader,
				bodyParam("body", objectSchema(nil, map[string]any{"force": boolProp("强制重新生成")}), false),
			}, map[string]any{
				"202": jsonResponse("已接受生成任务", 202, "accepted", jobAcceptedExample("pending"), "JobAccepted"),
				"400": errorInvalidRequest, "401": errorUnauthorized, "403": errorForbidden, "404": errorNotFound, "409": errorConflict,
				"422": errorResponse(422, "ERR_INVALID_PARAMS", "未找到可用的世界存档"), "500": errorInternal,
			}, false),
		},
		"/worlds/{uuid}/map/image": map[string]any{
			"get": operationWithProduces("查看已生成的地图", "worlds", []any{userParam}, map[string]any{
				"200": binaryResponse("PNG 地图图片", "image/png", "PNG image bytes"),
				"401": errorUnauthorized, "404": errorNotFound, "500": errorInternal,
			}, false, []string{"image/png"}),
		},
		"/preinstall": map[string]any{
			"post": operation("应用预装世界模板", "worlds", []any{idempotencyHeader,
				bodyParam("body", objectSchema([]string{"name"}, map[string]any{"name": strProp("模板名称")}), false),
				queryParam("name", "string", "未提供请求体时使用的模板名称", false),
			}, map[string]any{
				"202": jsonResponse("已接受模板任务", 202, "accepted", jobAcceptedExample("pending"), "JobAccepted"),
				"400": errorInvalidRequest, "401": errorUnauthorized, "403": errorForbidden, "404": errorNotFound, "409": errorConflict,
				"422": errorResponse(422, "ERR_INVALID_PARAMS", "模板无效"), "500": errorInternal,
			}, false),
			"get": operation(
				"列出预装世界模板",
				"worlds",
				nil,
				map[string]any{
					"200": jsonResponse("模板列表", 200, "success", map[string]any{
						"items": []any{map[string]any{"name": "Master", "path": "preinstall/Master", "isMaster": true, "description": "默认主世界模板"}},
					}, "TemplateList"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/runtime/targets": map[string]any{
			"get": operation(
				"列出运行目标",
				"runtime",
				nil,
				map[string]any{
					"200": jsonResponse("运行目标列表", 200, "success", map[string]any{
						"items": []any{map[string]any{"id": "local", "name": "local", "online": true, "os": "windows", "arch": "amd64", "installations": []any{}}},
					}, "RuntimeTargetList"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/runtime/status": map[string]any{
			"get": operation(
				"运行时状态",
				"runtime",
				nil,
				map[string]any{
					"200": jsonResponse("运行时状态", 200, "success", map[string]any{
						"clusterName": "Cluster_1",
						"os":          "windows",
						"arch":        "amd64",
						"worlds":      []any{map[string]any{"uuid": "Master", "name": "Master", "isMaster": true, "running": true, "status": "running", "cpuPercent": 1.5, "rssBytes": 104857600, "vszBytes": 0, "port": 10999}},
						"targets":     []any{},
					}, "RuntimeStatus"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/runtime/game-update": map[string]any{
			"post": operation(
				"触发游戏更新任务",
				"runtime",
				[]any{idempotencyHeader},
				map[string]any{
					"202": jsonResponse("已接受更新任务", 202, "accepted", jobAcceptedExample("pending"), "JobAccepted"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorConflict,
					"500": errorInternal,
				},
				false,
			),
		},
		"/worlds/{uuid}/logs": map[string]any{
			"get": operation(
				"读取世界服务端日志尾部",
				"runtime",
				[]any{
					userParam,
					queryParam("lines", "integer", "返回行数，默认 500，最大 5000", false),
				},
				map[string]any{
					"200": jsonResponse("日志尾部", 200, "success", map[string]any{
						"worldUuid":  "Master",
						"path":       "Master/server_log.txt",
						"lines":      []string{"[00:00:00] server started"},
						"totalBytes": 1024,
					}, "WorldLogTail"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/worlds/{uuid}/logs/stream": map[string]any{
			"get": operationWithProduces(
				"流式追踪世界日志 (SSE)",
				"runtime",
				[]any{
					userParam,
					queryParam("lines", "integer", "初始快照行数，默认 200", false),
				},
				map[string]any{
					"200": map[string]any{
						"description": "text/event-stream 日志流（非 JSON Envelope）；连接建立时先发送 snapshot 事件（data 为日志快照 {worldUuid, path, lines, totalBytes, updatedAt}）作为唯一基线，随后增量发送 log 事件（data 为 {\"line\": string}），异常时发送 error 事件，心跳为注释行",
						"schema":      map[string]any{"type": "string"},
						"examples": map[string]any{
							"text/event-stream": "event: snapshot\ndata: {\"worldUuid\":\"Master\",\"path\":\"server_log.txt\",\"lines\":[\"[00:00:00] hello\"],\"totalBytes\":21}\n\nevent: log\ndata: {\"line\":\"[00:00:01] world\"}\n\n",
						},
					},
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
				[]string{"text/event-stream"},
			),
		},
		"/worlds/{uuid}/logs/download": map[string]any{
			"get": operationWithProduces(
				"下载世界服务端日志文件",
				"runtime",
				[]any{userParam},
				map[string]any{
					"200": binaryResponse("日志文件二进制流（非 JSON Envelope），Content-Disposition 为附件", "application/octet-stream", "server log file bytes"),
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
				[]string{"application/octet-stream"},
			),
		},
		"/worlds/{uuid}/console": map[string]any{
			"post": operation(
				"向世界发送控制台命令",
				"runtime",
				[]any{userParam, idempotencyHeader, bodyRefParam("body", "ConsoleRequest", true)},
				map[string]any{
					"200": jsonResponse("命令执行结果", 200, "success", map[string]any{
						"worldUuid":  "Master",
						"command":    "c_announce('hello')",
						"success":    true,
						"message":    "ok",
						"recordedAt": "2026-01-01T00:00:00Z",
					}, "ConsoleResult"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorConflict,
					"422": errorConfirmRequired,
					"429": errorRateLimited,
					"500": errorInternal,
				},
				false,
			),
		},
		"/luajit/catalog": map[string]any{
			"get": operation(
				"LuaJIT2 安装目录",
				"luajit",
				[]any{
					queryParam("refreshUpstream", "boolean", "是否刷新上游目录", false),
					queryParam("refresh", "boolean", "refreshUpstream 的别名", false),
				},
				map[string]any{
					"200": jsonResponse("LuaJIT2 目录", 200, "success", map[string]any{
						"installations": []any{},
						"releases":      []any{map[string]any{"id": "a1b2c3", "version": "2.1.0", "revision": "1", "os": "windows", "arch": "amd64", "sha256": "a1b2c3", "size": 1024, "channel": "upstream", "sourceUrl": "https://example.com/luajit.zip"}},
						"recommendedId": "a1b2c3",
						"cached":        true,
					}, "LuaJitCatalog"),
					"401": errorUnauthorized,
					"422": errorLuaJitUnsupported,
					"500": errorInternal,
				},
				false,
			),
		},
		"/luajit/status": map[string]any{
			"get": operation(
				"LuaJIT2 安装状态",
				"luajit",
				[]any{queryParam("refreshUpstream", "boolean", "是否刷新上游信息", false)},
				map[string]any{
					"200": jsonResponse("LuaJIT2 状态", 200, "success", map[string]any{
						"supported":          true,
						"installed":          false,
						"installedReleaseId": "",
						"version":            "",
						"canEnable":          false,
						"needsRepair":        false,
						"issues":             []string{},
						"updateAvailable":    false,
						"gameRunning":        false,
						"lastCheckedAt":      "2026-01-01T00:00:00Z",
					}, "LuaJitStatus"),
					"401": errorUnauthorized,
					"422": errorLuaJitUnsupported,
					"500": errorInternal,
				},
				false,
			),
		},
		"/luajit/releases": map[string]any{
			"get": operation(
				"LuaJIT2 可安装版本",
				"luajit",
				[]any{queryParam("refresh", "boolean", "是否刷新版本列表", false)},
				map[string]any{
					"200": jsonResponse("LuaJIT2 版本列表", 200, "success", map[string]any{
						"releases":      []any{map[string]any{"id": "a1b2c3", "version": "2.1.0"}},
						"recommendedId": "a1b2c3",
						"cached":        true,
					}, "LuaJitReleases"),
					"401": errorUnauthorized,
					"422": errorLuaJitUnsupported,
					"500": errorInternal,
				},
				false,
			),
		},
		"/luajit/packages": map[string]any{
			"post": operationMultipart(
				"上传 LuaJIT2 ZIP 安装包",
				"luajit",
				[]any{
					formFileParam("file", "LuaJIT2 ZIP 安装包，最大 256 MiB"),
					queryParam("sha256", "string", "期望的 SHA-256（可选）", false),
					queryParam("expectedSha", "string", "sha256 的别名", false),
					headerParam("X-Content-SHA256", "期望的 SHA-256 请求头（可选）", false),
				},
				map[string]any{
					"201": jsonResponse("安装包已上传", 201, "success", map[string]any{
						"id":        "a1b2c3",
						"version":   "2.1.0",
						"revision":  "1",
						"os":        "windows",
						"arch":      "amd64",
						"sha256":    "a1b2c3",
						"size":      1024,
						"channel":   "upstream",
						"sourceUrl": "upload",
					}, "LuaJitRelease"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"422": errorInvalidPackage,
					"500": errorInternal,
				},
			),
		},
		"/luajit/actions/download": map[string]any{
			"post": operation(
				"下载 LuaJIT2 安装包",
				"luajit",
				[]any{idempotencyHeader, bodyRefParam("body", "LuaJitDownloadRequest", true)},
				map[string]any{
					"202": jsonResponse("已接受下载任务", 202, "accepted", jobAcceptedExample("pending"), "JobAccepted"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"409": errorLeaseBusy,
					"422": errorUnprocessable,
					"500": errorInternal,
				},
				false,
			),
		},
		"/luajit/actions/install": map[string]any{
			"post": operation(
				"安装 LuaJIT2",
				"luajit",
				[]any{idempotencyHeader, bodyRefParam("body", "LuaJitInstallRequest", true)},
				map[string]any{
					"202": jsonResponse("已接受安装任务", 202, "accepted", jobAcceptedExample("pending"), "JobAccepted"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorGameRunning,
					"422": errorInvalidPackage,
					"500": errorInternal,
				},
				false,
			),
		},
		"/luajit/actions/uninstall": map[string]any{
			"post": operation(
				"卸载 LuaJIT2",
				"luajit",
				[]any{idempotencyHeader},
				map[string]any{
					"202": jsonResponse("已接受卸载任务", 202, "accepted", jobAcceptedExample("pending"), "JobAccepted"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"409": errorGameRunning,
					"422": errorUnprocessable,
					"500": errorInternal,
				},
				false,
			),
		},
		"/luajit/actions/rollback": map[string]any{
			"post": operation(
				"回滚 LuaJIT2",
				"luajit",
				[]any{idempotencyHeader},
				map[string]any{
					"202": jsonResponse("已接受回滚任务", 202, "accepted", jobAcceptedExample("pending"), "JobAccepted"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"409": errorGameRunning,
					"422": errorUnprocessable,
					"500": errorInternal,
				},
				false,
			),
		},
		"/luajit/mode": map[string]any{
			"put": operation(
				"设置世界 LuaJIT 运行时模式",
				"luajit",
				[]any{idempotencyHeader, bodyRefParam("body", "LuaJitModeRequest", true)},
				map[string]any{
					"200": jsonResponse("运行时模式已保存", 200, "success", map[string]any{
						"worldUuid":       "Master",
						"mode":            "luajit",
						"actualMode":      "luajit",
						"lastRuntimeMode": "luajit",
						"restartRequired": false,
					}, "LuaJitModeResult"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorGameRunning,
					"422": errorUnprocessable,
					"500": errorInternal,
				},
				false,
			),
		},
		"/luajit/relay/{releaseId}": map[string]any{
			"get": operationWithProduces(
				"中继下载已缓存 LuaJIT2 安装包",
				"luajit",
				[]any{
					releaseIDParam,
					headerParam("Authorization", "Bearer <一次性传包凭据>", true),
				},
				map[string]any{
					"200": binaryResponse("ZIP 安装包二进制流（非 JSON Envelope）", "application/zip", "ZIP archive bytes"),
					"400": errorInvalidParams,
					"401": errorResponse(401, "ERR_UNAUTHORIZED", "传包凭据无效或已过期"),
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
				[]string{"application/zip"},
			),
		},
		"/players/online": map[string]any{
			"get": operation(
				"在线玩家",
				"players",
				[]any{queryParam("world", "string", "世界 UUID 过滤", false)},
				map[string]any{
					"200": jsonResponse("在线玩家快照", 200, "success", map[string]any{
						"worlds":      []any{map[string]any{"worldUuid": "Master", "requestedAt": "2026-01-01T00:00:00Z", "players": []any{}}},
						"errors":      []any{},
						"requestedAt": "2026-01-01T00:00:00Z",
					}, "PlayersOnline"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/players": map[string]any{
			"get": operation(
				"已知玩家分页列表",
				"players",
				[]any{
					queryParam("page", "integer", "页码，默认 1", false),
					queryParam("pageSize", "integer", "每页数量，默认 20，最大 100", false),
					queryParam("q", "string", "搜索关键字", false),
					queryParam("status", "string", "按在线状态过滤", false),
					queryParam("role", "string", "按角色过滤", false),
					queryParam("world", "string", "按世界过滤", false),
				},
				map[string]any{
					"200": jsonResponse("玩家分页列表", 200, "success", pageData([]any{map[string]any{
						"kuId": "KU_abc", "steamId": "76561198000000000", "name": "Wilson", "prefab": "wilson", "online": false, "roles": []string{},
					}}, 1, 1, 20, 1), "Page"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/players/actions": map[string]any{
			"get": operation(
				"玩家操作目录",
				"players",
				nil,
				map[string]any{
					"200": jsonResponse("操作目录", 200, "success", map[string]any{
						"items": []any{map[string]any{"id": "heal", "group": "vitals", "labelKey": "player.action.heal", "params": []any{}, "risk": "low", "enabled": true}},
					}, ""),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/workbench/catalog": map[string]any{
			"get": operation(
				"工作台实体目录",
				"workbench",
				nil,
				map[string]any{
					"200": jsonResponse("实体目录", 200, "success", map[string]any{
						"gameVersion": "765779",
						"entities":    1,
						"illustrated": 1,
						"items": []any{
							map[string]any{
								"id":       "twigs",
								"nameZhCN": "树枝",
								"nameEn":   "Twigs",
								"type":     "item",
								"imageUrl": "/api/v2/workbench/artwork/twigs",
							},
						},
					}, "WorkbenchCatalog"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/workbench/artwork/{prefab}": map[string]any{
			"get": operationWithProduces("查看实体图标", "workbench", []any{
				pathParam("prefab", "string", "实体 prefab"),
			}, map[string]any{
				"200": binaryResponse("PNG 实体图标", "image/png", "PNG image bytes"),
				"304": map[string]any{"description": "图片未变更"},
				"401": errorUnauthorized,
				"404": errorNotFound,
				"500": errorInternal,
			}, false, []string{"image/png"}),
		},
		"/workbench/pack": map[string]any{
			"get": operation(
				"工作台资源包状态",
				"workbench",
				nil,
				map[string]any{
					"200": jsonResponse("资源包状态", 200, "success", map[string]any{
						"ready":       true,
						"syncing":     false,
						"gameVersion": "765779",
						"version":     "765779.1",
						"entities":    5894,
						"illustrated": 4303,
						"images":      4223,
						"generatedAt": "2026-01-01T00:00:00Z",
						"updatedAt":   "2026-01-01T00:00:00Z",
						"source":      "/opt/dst",
					}, "WorkbenchPackStatus"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/workbench/pack/sync": map[string]any{
			"post": operation(
				"同步工作台资源包",
				"workbench",
				[]any{
					idempotencyHeader,
					bodyParam("body", objectSchema(nil, map[string]any{"force": boolProp("强制重新生成")}), false),
				},
				map[string]any{
					"200": jsonResponse("同步完成", 200, "success", map[string]any{
						"ready":       true,
						"syncing":     false,
						"gameVersion": "765779",
						"version":     "765779.1",
						"entities":    5894,
						"illustrated": 4303,
						"images":      4223,
					}, "WorkbenchPackStatus"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/players/operations": map[string]any{
			"get": operation(
				"玩家操作历史",
				"players",
				[]any{
					queryParam("page", "integer", "页码", false),
					queryParam("pageSize", "integer", "每页数量", false),
					queryParam("operator", "string", "操作人", false),
					queryParam("action", "string", "操作类型", false),
					queryParam("kuId", "string", "玩家 KuId", false),
					queryParam("world", "string", "世界 UUID", false),
					queryParam("status", "string", "操作状态", false),
					queryParam("from", "string", "开始时间（RFC3339 或 YYYY-MM-DD）", false),
					queryParam("to", "string", "结束时间（RFC3339 或 YYYY-MM-DD）", false),
				},
				map[string]any{
					"200": jsonResponse("操作历史", 200, "success", pageData([]any{}, 0, 1, 20, 0), "Page"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"post": operation(
				"执行玩家操作",
				"players",
				[]any{idempotencyHeader, bodyRefParam("body", "PlayerOperationRequest", true)},
				map[string]any{
					"200": jsonResponse("操作结果", 200, "success", map[string]any{
						"results": []any{map[string]any{"kuId": "KU_abc", "status": "confirmed", "ok": true, "message": "ok", "errorCode": ""}},
						"jobId":   nil,
					}, "PlayerOperationResponse"),
					"202": jsonResponse("已接受异步操作", 202, "accepted", map[string]any{
						"results": []any{},
						"jobId":   1,
					}, "PlayerOperationResponse"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorConflict,
					"422": errorUnprocessable,
					"500": errorInternal,
				},
				false,
			),
		},
		"/players/{kuId}": map[string]any{
			"get": operation(
				"玩家详情",
				"players",
				[]any{kuIDParam, queryParam("world", "string", "世界 UUID", false)},
				map[string]any{
					"200": jsonResponse("玩家详情", 200, "success", map[string]any{
						"online":       false,
						"snapshot":     nil,
						"identity":     map[string]any{"kuId": "KU_abc", "name": "Wilson", "online": false, "roles": []string{}},
						"recentEvents": []any{},
					}, "PlayerDetail"),
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/players/{kuId}/history": map[string]any{
			"get": operation(
				"玩家时间线",
				"players",
				[]any{
					kuIDParam,
					queryParam("page", "integer", "页码", false),
					queryParam("pageSize", "integer", "每页数量", false),
					queryParam("from", "string", "开始时间（RFC3339 或 YYYY-MM-DD）", false),
					queryParam("to", "string", "结束时间（RFC3339 或 YYYY-MM-DD）", false),
					queryParam("types", "string", "逗号分隔的事件类型", false),
				},
				map[string]any{
					"200": jsonResponse("玩家时间线", 200, "success", pageData([]any{map[string]any{
						"type": "login", "time": "2026-01-01T00:00:00Z", "worldUuid": "Master", "name": "Wilson", "kuId": "KU_abc", "role": "wilson", "detail": "", "source": "log",
					}}, 1, 1, 20, 1), "Page"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/players/{kuId}/inventory": map[string]any{
			"get": operation(
				"玩家背包快照",
				"players",
				[]any{
					kuIDParam,
					queryParam("world", "string", "世界 UUID", false),
					queryParam("session", "string", "会话 ID", false),
				},
				map[string]any{
					"200": jsonResponse("玩家背包", 200, "success", map[string]any{
						"kuId":       "KU_abc",
						"worldUuid":  "Master",
						"capturedAt": "2026-01-01T00:00:00Z",
						"levelName":  "Master",
						"sessionId":  "",
						"fileName":   "Master/save/session/0000000001",
						"equipment":  map[string]any{},
						"inventory":  map[string]any{},
						"warnings":   []string{},
						"partial":    false,
						"source":     "save",
					}, "PlayerInventory"),
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/player-logs": map[string]any{
			"get": operation(
				"玩家日志分页列表",
				"player-logs",
				[]any{
					queryParam("page", "integer", "页码，默认 1", false),
					queryParam("pageSize", "integer", "每页数量，默认 10，最大 100", false),
					queryParam("size", "integer", "pageSize 的别名", false),
					queryParam("name", "string", "玩家名", false),
					queryParam("kuId", "string", "KuId", false),
					queryParam("steamId", "string", "Steam ID", false),
					queryParam("role", "string", "角色", false),
					queryParam("action", "string", "动作", false),
					queryParam("type", "string", "action 的别名", false),
					queryParam("ip", "string", "IP", false),
				},
				map[string]any{
					"200": jsonResponse("玩家日志", 200, "success", pageData([]any{map[string]any{
						"id": 1, "name": "Wilson", "role": "wilson", "kuId": "KU_abc", "action": "[JoinAnnouncement]", "actionDesc": "加入游戏", "clusterName": "Cluster_1",
					}}, 1, 1, 10, 1), "Page"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"delete": operation(
				"删除玩家日志",
				"player-logs",
				[]any{
					idempotencyHeader,
					queryParam("ids", "string", "逗号分隔的日志 ID（可重复）", false),
					queryParam("all", "boolean", "是否清空全部日志", false),
					bodyRefParam("body", "PlayerLogDeleteRequest", false),
				},
				map[string]any{
					"200": jsonResponse("删除结果", 200, "success", map[string]any{"deleted": 2}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
		},
		"/statistics/active/user": map[string]any{
			"get": operation(
				"活跃用户统计",
				"statistics",
				[]any{
					queryEnumParam("unit", "string", "统计粒度", []string{"DAY", "MONTH"}),
					queryParam("startDate", "string", "开始时间（RFC3339）", false),
					queryParam("endDate", "string", "结束时间（RFC3339）", false),
				},
				map[string]any{
					"200": jsonResponse("活跃用户轴", 200, "success", map[string]any{
						"x": []int64{1767225600000}, "y1": []int{3}, "y2": []int{3},
					}, "ActiveUserAxis"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/statistics/top/death": map[string]any{
			"get": operation(
				"死亡排行",
				"statistics",
				[]any{
					queryParam("startDate", "string", "开始时间（RFC3339）", false),
					queryParam("endDate", "string", "结束时间（RFC3339）", false),
					queryParam("N", "integer", "返回数量，默认 10，最大 100", false),
				},
				map[string]any{
					"200": jsonResponse("死亡排行", 200, "success", []any{map[string]any{"id": 1, "count": 2, "name": "Wilson", "kuId": "KU_abc", "steamId": "", "role": "wilson", "actionDesc": "死亡", "createdAt": "2026-01-01T00:00:00Z"}}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/statistics/top/login": map[string]any{
			"get": operation(
				"登录排行",
				"statistics",
				[]any{
					queryParam("startDate", "string", "开始时间（RFC3339）", false),
					queryParam("endDate", "string", "结束时间（RFC3339）", false),
					queryParam("N", "integer", "返回数量，默认 10，最大 100", false),
				},
				map[string]any{
					"200": jsonResponse("登录排行", 200, "success", []any{map[string]any{"id": 1, "count": 5, "name": "Wilson", "kuId": "KU_abc", "steamId": "", "role": "wilson", "actionDesc": "登录", "createdAt": "2026-01-01T00:00:00Z"}}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/statistics/top/active": map[string]any{
			"get": operation(
				"活跃时长排行",
				"statistics",
				[]any{
					queryParam("startDate", "string", "开始时间（RFC3339）", false),
					queryParam("endDate", "string", "结束时间（RFC3339）", false),
					queryParam("N", "integer", "返回数量，默认 10，最大 100", false),
				},
				map[string]any{
					"200": jsonResponse("活跃排行", 200, "success", []any{map[string]any{"id": 1, "count": 8, "name": "Wilson", "kuId": "KU_abc", "steamId": "", "role": "wilson", "actionDesc": "加入", "createdAt": "2026-01-01T00:00:00Z"}}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/statistics/rate/role": map[string]any{
			"get": operation(
				"角色分布",
				"statistics",
				[]any{
					queryParam("startDate", "string", "开始时间（RFC3339）", false),
					queryParam("endDate", "string", "结束时间（RFC3339）", false),
				},
				map[string]any{
					"200": jsonResponse("角色分布", 200, "success", []any{map[string]any{"role": "wilson", "count": 4}}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/statistics/regenerate": map[string]any{
			"get": operation(
				"最近重置时间",
				"statistics",
				[]any{queryParam("N", "integer", "返回数量", false)},
				map[string]any{
					"200": jsonResponse("重置记录", 200, "success", []any{map[string]any{"id": 1, "clusterName": "Cluster_1", "createdAt": "2026-01-01T00:00:00Z", "updatedAt": "2026-01-01T00:00:00Z"}}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/monitor/stream": map[string]any{
			"get": operationWithProduces(
				"监控 SSE 事件流",
				"monitor",
				[]any{
					queryParam("topics", "string", "逗号分隔的订阅主题，默认 world,players,player,event,job,luajit,alerts,system", false),
					queryParam("cursor", "string", "事件游标（Last-Event-ID 的查询参数形式）", false),
					headerParam("Last-Event-ID", "上次收到的事件 ID", false),
				},
				map[string]any{
					"200": map[string]any{
						"description": "text/event-stream 监控流（非 JSON Envelope）。首帧 retry，随后发送 reset（游标无效时）与 snapshot 事件，之后按主题推送事件；data 为 {epoch,seq,ts,payload}",
						"schema":      map[string]any{"type": "string"},
						"examples": map[string]any{
							"text/event-stream": "retry: 3000\n\nid: epoch:1\nevent: snapshot\ndata: {\"epoch\":\"epoch\",\"seq\":1,\"ts\":\"2026-01-01T00:00:00Z\",\"payload\":{}}\n\n",
						},
					},
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
				[]string{"text/event-stream"},
			),
		},
		"/monitor/snapshot": map[string]any{
			"get": operation(
				"监控快照",
				"monitor",
				nil,
				map[string]any{
					"200": jsonResponse("监控快照", 200, "success", map[string]any{
						"epoch": "epoch", "seq": 1, "ts": "2026-01-01T00:00:00Z",
						"worlds": []any{}, "players": []any{}, "events": []any{}, "alerts": []any{}, "jobs": []any{},
						"system": map[string]any{"cpuPercent": 1.0, "memPercent": 20.0},
					}, "MonitorSnapshot"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/monitor/alerts": map[string]any{
			"get": operation(
				"监控告警列表",
				"monitor",
				nil,
				map[string]any{
					"200": jsonResponse("告警列表", 200, "success", map[string]any{"items": []any{}}, "MonitorAlerts"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods": map[string]any{
			"get": operation(
				"模组列表（或带搜索词时搜索工坊）",
				"mods",
				[]any{
					queryParam("page", "integer", "页码", false),
					queryParam("pageSize", "integer", "每页数量", false),
					queryParam("size", "integer", "pageSize 的别名", false),
					queryParam("text", "string", "搜索关键词；q/search/keyword 为别名", false),
					queryParam("q", "string", "搜索关键词别名", false),
					queryParam("search", "string", "搜索关键词别名", false),
					queryParam("keyword", "string", "搜索关键词别名", false),
					queryParam("modId", "string", "按模组 ID/名称过滤", false),
					queryParam("filter", "string", "modId 的别名", false),
					queryParam("name", "string", "filter 的别名", false),
					queryParam("updatable", "boolean", "仅返回有更新的模组", false),
					queryParam("lang", "string", "语言，默认 zh", false),
					queryParam("sort", "string", "排序，默认 hot", false),
				},
				map[string]any{
					"200": jsonResponse("模组分页列表", 200, "success", pageData([]any{map[string]any{"modId": "workshop-123", "name": "Example Mod", "version": "1.0", "update": false}}, 1, 1, 20, 1), "Page"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"put": operation(
				"刷新全部模组元数据（别名）",
				"mods",
				[]any{
					idempotencyHeader,
					queryParam("lang", "string", "语言，默认 zh", false),
					queryParam("levelName", "string", "世界名称", false),
				},
				map[string]any{
					"200": jsonResponse("已刷新", 200, "success", map[string]any{"updated": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"409": errorLeaseBusy,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/search": map[string]any{
			"get": operation(
				"搜索 Steam 创意工坊模组",
				"mods",
				[]any{
					queryParam("page", "integer", "页码", false),
					queryParam("pageSize", "integer", "每页数量", false),
					queryParam("text", "string", "搜索关键词", false),
					queryParam("q", "string", "关键词别名", false),
					queryParam("search", "string", "关键词别名", false),
					queryParam("keyword", "string", "关键词别名", false),
					queryParam("lang", "string", "语言，默认 zh", false),
					queryParam("sort", "string", "排序，默认 hot", false),
				},
				map[string]any{
					"200": jsonResponse("搜索结果", 200, "success", pageData([]any{map[string]any{
						"id": "123", "name": "Example Mod", "author": "Author", "description": "Desc", "subscriptions": 1000, "version": "1.0", "vote": map[string]any{"star": 5, "num": 10},
					}}, 1, 1, 20, 1), "Page"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/catalog": map[string]any{
			"get": operation(
				"内置/远程模组目录",
				"mods",
				[]any{
					queryParam("refresh", "boolean", "是否刷新目录", false),
					queryParam("modId", "string", "返回单个目录项", false),
					queryParam("id", "string", "modId 的别名", false),
					queryParam("q", "string", "关键词过滤", false),
					queryParam("search", "string", "q 的别名", false),
					queryParam("text", "string", "q 的别名", false),
					queryParam("category", "string", "分类过滤", false),
					queryParam("source", "string", "来源过滤", false),
					queryParam("installed", "boolean", "按已安装状态过滤", false),
					queryParam("updateAvailable", "boolean", "按可更新状态过滤", false),
				},
				map[string]any{
					"200": jsonResponse("模组目录", 200, "success", map[string]any{
						"entries":     []any{map[string]any{"modId": "123456", "name": "Example Mod", "category": "gameplay", "description": "Desc", "tags": []string{}, "installed": false, "updateAvailable": false, "source": "builtin"}},
						"warnings":    []string{},
						"generatedAt": "2026-01-01T00:00:00Z",
					}, "ModCatalogResult"),
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/catalog/{modId}/install": map[string]any{
			"post": operation(
				"安装目录中的模组",
				"mods",
				[]any{modIDParam, idempotencyHeader, queryParam("lang", "string", "语言，默认 zh", false)},
				map[string]any{
					"200": jsonResponse("安装结果", 200, "success", map[string]any{"modId": "123456", "name": "Example Mod", "installed": true}, "ModCatalogInstallResult"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorLeaseBusy,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/updates": map[string]any{
			"get": operation(
				"检查模组更新",
				"mods",
				[]any{queryParam("lang", "string", "语言，默认 zh", false)},
				map[string]any{
					"200": jsonResponse("更新检查结果", 200, "success", map[string]any{
						"clusterName": "Cluster_1", "checkedAt": "2026-01-01T00:00:00Z", "checked": 1, "updates": []any{},
					}, "ModUpdateCheck"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/diagnostics": map[string]any{
			"get": operation(
				"模组配置诊断",
				"mods",
				[]any{queryParam("levelName", "string", "世界名称（必填）", true), queryParam("uuid", "string", "levelName 的别名", false)},
				map[string]any{
					"200": jsonResponse("诊断报告", 200, "success", map[string]any{
						"clusterName": "Cluster_1", "levelName": "Master", "checkedAt": "2026-01-01T00:00:00Z", "enabledMods": []string{}, "issues": []any{}, "healthy": true,
					}, "ModDiagnosticReport"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/modinfo": map[string]any{
			"post": operation(
				"保存模组信息记录",
				"mods",
				[]any{idempotencyHeader, bodyRefParam("body", "ModInfoInput", true)},
				map[string]any{
					"200": jsonResponse("已保存模组信息", 200, "success", map[string]any{"modId": "workshop-123", "name": "Example Mod", "version": "1.0", "update": false}, "ModInfo"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
			"put": operation(
				"刷新全部模组元数据",
				"mods",
				[]any{
					idempotencyHeader,
					queryParam("lang", "string", "语言，默认 zh", false),
					queryParam("levelName", "string", "世界名称", false),
				},
				map[string]any{
					"200": jsonResponse("已刷新", 200, "success", map[string]any{"updated": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"409": errorLeaseBusy,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/modinfo/{modId}": map[string]any{
			"get": operation(
				"读取模组信息记录",
				"mods",
				[]any{modIDParam},
				map[string]any{
					"200": jsonResponse("模组信息", 200, "success", map[string]any{"modId": "workshop-123", "name": "Example Mod", "version": "1.0", "modConfig": map[string]any{}, "update": false}, "ModInfo"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/modinfo/file": map[string]any{
			"post": operation(
				"手动添加模组目录与记录",
				"mods",
				[]any{
					idempotencyHeader,
					queryParam("lang", "string", "语言，默认 zh", false),
					bodyRefParam("body", "ModAddInfoRequest", true),
				},
				map[string]any{
					"200": jsonResponse("已添加", 200, "success", map[string]any{"workshopId": "123456", "added": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/ugc/acf": map[string]any{
			"get": operation(
				"读取 UGC 模组 ACF 信息",
				"mods",
				[]any{queryParam("levelName", "string", "世界名称（必填）", true)},
				map[string]any{
					"200": jsonResponse("UGC 模组信息", 200, "success", map[string]any{"items": []any{map[string]any{"workshopId": "123456", "name": "Example Mod", "timeupdated": 1767225600, "timelast": 0, "img": ""}}}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/ugc": map[string]any{
			"delete": operation(
				"删除已下载的 UGC 模组文件",
				"mods",
				[]any{
					idempotencyHeader,
					queryParam("levelName", "string", "世界名称（必填）", true),
					queryParam("workshopId", "string", "创意工坊 ID（必填）", true),
				},
				map[string]any{
					"200": jsonResponse("已删除", 200, "success", map[string]any{"workshopId": "123456", "deleted": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/setup/workshop": map[string]any{
			"delete": operation(
				"删除全部工坊模组文件",
				"mods",
				[]any{idempotencyHeader},
				map[string]any{
					"200": jsonResponse("已删除", 200, "success", map[string]any{"deleted": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/repair-download": map[string]any{
			"post": operation(
				"修复模组下载库",
				"mods",
				[]any{idempotencyHeader},
				map[string]any{
					"200": jsonResponse("已修复", 200, "success", map[string]any{"repaired": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/{modId}": map[string]any{
			"get": operation(
				"获取模组详情",
				"mods",
				[]any{modIDParam},
				map[string]any{
					"200": jsonResponse("模组详情", 200, "success", map[string]any{"modId": "workshop-123", "name": "Example Mod", "version": "1.0", "modConfig": map[string]any{}, "update": false}, "ModInfo"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
			"post": operation(
				"订阅/安装模组",
				"mods",
				[]any{modIDParam, idempotencyHeader, queryParam("lang", "string", "语言，默认 zh", false)},
				map[string]any{
					"200": jsonResponse("模组信息", 200, "success", map[string]any{"modId": "workshop-123", "name": "Example Mod", "version": "1.0", "update": false}, "ModInfo"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorLeaseBusy,
					"500": errorInternal,
				},
				false,
			),
			"put": operation(
				"强制更新模组",
				"mods",
				[]any{modIDParam, idempotencyHeader, queryParam("lang", "string", "语言，默认 zh", false)},
				map[string]any{
					"200": jsonResponse("更新后的模组信息", 200, "success", map[string]any{"modId": "workshop-123", "name": "Example Mod", "version": "1.1", "update": false}, "ModInfo"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorLeaseBusy,
					"500": errorInternal,
				},
				false,
			),
			"delete": operation(
				"删除本地模组及文件",
				"mods",
				[]any{modIDParam, idempotencyHeader},
				map[string]any{
					"200": jsonResponse("已删除", 200, "success", map[string]any{"modId": "workshop-123", "deleted": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/{modId}/install": map[string]any{
			"post": operation(
				"订阅/安装模组（安装别名）",
				"mods",
				[]any{modIDParam, idempotencyHeader, queryParam("lang", "string", "语言，默认 zh", false)},
				map[string]any{
					"200": jsonResponse("模组信息", 200, "success", map[string]any{"modId": "workshop-123", "name": "Example Mod", "version": "1.0", "update": false}, "ModInfo"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorLeaseBusy,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mods/{modId}/detail": map[string]any{
			"get": operation(
				"获取模组详情（别名）",
				"mods",
				[]any{modIDParam},
				map[string]any{
					"200": jsonResponse("模组详情", 200, "success", map[string]any{"modId": "workshop-123", "name": "Example Mod", "version": "1.0", "modConfig": map[string]any{}, "update": false}, "ModInfo"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/backups": map[string]any{
			"get": operation(
				"备份列表",
				"backups",
				[]any{
					queryParam("page", "integer", "页码", false),
					queryParam("pageSize", "integer", "每页数量", false),
					queryParam("q", "string", "按文件名过滤", false),
					queryParam("search", "string", "q 的别名", false),
					queryParam("name", "string", "q 的别名", false),
					queryParam("snapshot", "boolean", "仅返回快照备份", false),
				},
				map[string]any{
					"200": jsonResponse("备份分页列表", 200, "success", pageData([]any{map[string]any{
						"fileName": "Cluster_1_20260101.zip", "fileSize": 1024, "createTime": "2026-01-01T00:00:00Z", "time": 1767225600,
					}}, 1, 1, 20, 1), "Page"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"post": operation(
				"创建备份",
				"backups",
				[]any{
					idempotencyHeader,
					bodyRefParam("body", "BackupCreateRequest", false),
					queryParam("backupName", "string", "备份文件名（可选）", false),
					queryParam("name", "string", "backupName 的别名", false),
				},
				map[string]any{
					"201": jsonResponse("备份已创建", 201, "success", map[string]any{"backupName": "Cluster_1_20260101.zip"}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorConflict,
					"500": errorInternal,
				},
				false,
			),
			"delete": operation(
				"删除备份",
				"backups",
				[]any{idempotencyHeader, bodyRefParam("body", "BackupDeleteRequest", true)},
				map[string]any{
					"200": jsonResponse("已删除备份", 200, "success", map[string]any{"deleted": []string{"Cluster_1_20260101.zip"}}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
			"put": operation(
				"重命名备份",
				"backups",
				[]any{idempotencyHeader, bodyRefParam("body", "BackupRenameRequest", true)},
				map[string]any{
					"200": jsonResponse("已重命名", 200, "success", map[string]any{"fileName": "new.zip"}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorConflict,
					"500": errorInternal,
				},
				false,
			),
		},
		"/backups/rename": map[string]any{
			"put": operation(
				"重命名备份（别名）",
				"backups",
				[]any{idempotencyHeader, bodyRefParam("body", "BackupRenameRequest", true)},
				map[string]any{
					"200": jsonResponse("已重命名", 200, "success", map[string]any{"fileName": "new.zip"}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorConflict,
					"500": errorInternal,
				},
				false,
			),
		},
		"/backups/restore": map[string]any{
			"post": operation(
				"恢复备份",
				"backups",
				[]any{
					idempotencyHeader,
					queryParam("backupName", "string", "备份文件名（可选，也可在 body 提供）", false),
					queryParam("fileName", "string", "backupName 的别名", false),
					bodyRefParam("body", "BackupRestoreRequest", true),
				},
				map[string]any{
					"200": jsonResponse("已恢复备份", 200, "success", map[string]any{"restored": "Cluster_1_20260101.zip"}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"409": errorConflict,
					"422": errorConfirmRequired,
					"500": errorInternal,
				},
				false,
			),
		},
		"/backups/download": map[string]any{
			"get": operationWithProduces(
				"下载备份 ZIP",
				"backups",
				[]any{
					queryParam("fileName", "string", "备份文件名（必填）", true),
					queryParam("backupName", "string", "fileName 的别名", false),
					queryParam("name", "string", "fileName 的别名", false),
				},
				map[string]any{
					"200": binaryResponse("ZIP 备份二进制流（非 JSON Envelope）", "application/octet-stream", "ZIP archive bytes"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
				[]string{"application/octet-stream"},
			),
		},
		"/backups/upload": map[string]any{
			"post": operationMultipart(
				"上传备份 ZIP",
				"backups",
				[]any{
					idempotencyHeader,
					formFileParam("file", "备份 ZIP 文件"),
				},
				map[string]any{
					"201": jsonResponse("备份已上传", 201, "success", map[string]any{"fileName": "upload.zip", "uploaded": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"409": errorConflict,
					"500": errorInternal,
				},
			),
		},
		"/backups/snapshot/setting": map[string]any{
			"get": operation(
				"读取自动快照设置",
				"backups",
				nil,
				map[string]any{
					"200": jsonResponse("快照设置", 200, "success", map[string]any{"id": 1, "name": "default", "enable": 1, "interval": 60, "maxSnapshots": 5, "isCSave": 0}, "SnapshotSetting"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"put": operation(
				"保存自动快照设置",
				"backups",
				[]any{idempotencyHeader, bodyRefParam("body", "SnapshotSetting", true)},
				map[string]any{
					"200": jsonResponse("已保存快照设置", 200, "success", map[string]any{"id": 1, "name": "default", "enable": 1, "interval": 60, "maxSnapshots": 5, "isCSave": 0}, "SnapshotSetting"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
		},
		"/backups/snapshots": map[string]any{
			"get": operation(
				"快照备份列表",
				"backups",
				pagingParams(),
				map[string]any{
					"200": jsonResponse("快照分页列表", 200, "success", pageData([]any{map[string]any{"fileName": "(snapshot)Cluster_1_20260101.zip", "fileSize": 1024}}, 1, 1, 20, 1), "Page"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/backups/snapshot/list": map[string]any{
			"get": operation(
				"快照备份列表（别名）",
				"backups",
				pagingParams(),
				map[string]any{
					"200": jsonResponse("快照分页列表", 200, "success", pageData([]any{map[string]any{"fileName": "(snapshot)Cluster_1_20260101.zip", "fileSize": 1024}}, 1, 1, 20, 1), "Page"),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/save-health": map[string]any{
			"get": operation(
				"存档健康检查",
				"backups",
				nil,
				map[string]any{
					"200": jsonResponse("存档健康报告", 200, "success", map[string]any{
						"status": "healthy", "healthy": true, "clusterName": "Cluster_1", "clusterDir": "/data/Cluster_1",
						"checkedAt": "2026-01-01T00:00:00Z", "hasClusterIni": true, "hasToken": true, "hasLevelJSON": true, "hasModSetup": true,
						"levels": []any{}, "issues": []string{}, "warnings": []string{},
					}, "SaveHealth"),
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/tasks": map[string]any{
			"get": operation(
				"定时任务列表",
				"automation",
				nil,
				map[string]any{
					"200": jsonResponse("调度任务列表", 200, "success", map[string]any{
						"items": []any{map[string]any{"jobId": 1, "clusterName": "Cluster_1", "levelName": "Master", "uuid": "Master", "cron": "0 4 * * *", "category": "LEVEL_DOWN", "valid": true}},
					}, ""),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"post": operation(
				"创建定时任务",
				"automation",
				[]any{idempotencyHeader, bodyRefParam("body", "TaskCreateRequest", true)},
				map[string]any{
					"202": jsonResponse("任务已创建", 202, "accepted", map[string]any{
						"jobId": 1,
						"job":   map[string]any{"jobId": 1, "clusterName": "Cluster_1", "levelName": "Master", "uuid": "Master", "cron": "0 4 * * *", "category": "LEVEL_DOWN", "valid": true},
					}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"409": errorConflict,
					"500": errorInternal,
				},
				false,
			),
			"delete": operation(
				"删除定时任务（通过 query 传 jobId）",
				"automation",
				[]any{idempotencyHeader, queryParam("jobId", "integer", "调度任务 ID（必填）", true)},
				map[string]any{
					"200": jsonResponse("任务已删除", 200, "success", map[string]any{"jobId": 1, "deleted": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/tasks/{jobId}": map[string]any{
			"delete": operation(
				"删除定时任务",
				"automation",
				[]any{jobIDParam, idempotencyHeader},
				map[string]any{
					"200": jsonResponse("任务已删除", 200, "success", map[string]any{"jobId": 1, "deleted": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/tasks/time": map[string]any{
			"get": operation(
				"服务器当前时间",
				"automation",
				nil,
				map[string]any{
					"200": jsonResponse("当前时间", 200, "success", map[string]any{"unixMs": 1767225600000}, ""),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/tasks/instruct": map[string]any{
			"get": operation(
				"任务指令/类别元数据",
				"automation",
				nil,
				map[string]any{
					"200": jsonResponse("指令列表", 200, "success", map[string]any{
						"items": []any{map[string]any{"key": "LEVEL_DOWN", "label": "世界关闭维护"}},
					}, ""),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/auto-check": map[string]any{
			"get": operation(
				"自动维护规则列表",
				"automation",
				[]any{
					queryParam("checkType", "string", "检查类型（必填）", true),
					queryParam("type", "string", "checkType 的别名", false),
				},
				map[string]any{
					"200": jsonResponse("自动维护规则", 200, "success", map[string]any{
						"items": []any{map[string]any{"id": 1, "name": "auto", "clusterName": "Cluster_1", "levelName": "Master", "uuid": "Master", "enable": 1, "checkType": "LEVEL_DOWN", "interval": 60}},
					}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"post": operation(
				"保存自动维护规则",
				"automation",
				[]any{idempotencyHeader, bodyRefParam("body", "AutoCheckInput", true)},
				map[string]any{
					"200": jsonResponse("已保存规则", 200, "success", map[string]any{
						"id": 1, "name": "auto", "clusterName": "Cluster_1", "levelName": "Master", "uuid": "Master", "enable": 1, "checkType": "LEVEL_DOWN", "interval": 60,
					}, "AutoCheck"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
			"delete": operation(
				"禁用自动维护规则",
				"automation",
				[]any{
					idempotencyHeader,
					queryParam("uuid", "string", "世界 UUID（必填）", true),
					queryParam("checkType", "string", "检查类型", false),
					queryParam("type", "string", "checkType 的别名", false),
				},
				map[string]any{
					"200": jsonResponse("已禁用规则", 200, "success", map[string]any{
						"id": 1, "name": "auto", "clusterName": "Cluster_1", "levelName": "Master", "uuid": "Master", "enable": 0, "checkType": "LEVEL_DOWN", "interval": 60,
					}, "AutoCheck"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/fl-patch": map[string]any{
			"get": operation(
				"FL 补丁状态",
				"automation",
				nil,
				map[string]any{
					"200": jsonResponse("FL 补丁状态", 200, "success", map[string]any{
						"supported": true, "reason": "", "installed": false, "enabled": false, "managed": false,
						"version": "", "directory": "", "bin": 0, "config": "", "defaultConfig": "", "defaultVersion": "",
						"metadataSource": "builtin", "aliases": map[string]any{}, "cpuConfig": "", "configError": "",
						"schema": []any{}, "processes": []any{}, "processError": "", "configExists": false,
					}, "FLPatchStatus"),
					"401": errorUnauthorized,
					"422": errorUnprocessable,
					"500": errorInternal,
				},
				false,
			),
		},
		"/fl-patch/enabled": map[string]any{
			"put": operation(
				"启用/禁用 FL 补丁",
				"automation",
				[]any{
					idempotencyHeader,
					bodyParam("body", objectSchema([]string{"enabled"}, map[string]any{"enabled": boolProp("是否启用")}), true),
				},
				map[string]any{
					"200": jsonResponse("已更新", 200, "success", map[string]any{"enabled": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"422": errorUnprocessable,
					"500": errorInternal,
				},
				false,
			),
		},
		"/fl-patch/config": map[string]any{
			"put": operation(
				"保存 FL 补丁配置",
				"automation",
				[]any{
					idempotencyHeader,
					bodyParam("body", objectSchema([]string{"config"}, map[string]any{
						"config":     strProp("FL 补丁主配置文本"),
						"cpuConfig":  strProp("CPU 配置文本（可选）"),
						"cpu_config": strProp("cpuConfig 的别名"),
					}), true),
				},
				map[string]any{
					"200": jsonResponse("已保存", 200, "success", map[string]any{"saved": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"422": errorUnprocessable,
					"500": errorInternal,
				},
				false,
			),
		},
		"/fl-patch/install": map[string]any{
			"post": operationMultipart(
				"上传安装 FL 补丁 ZIP",
				"automation",
				[]any{
					idempotencyHeader,
					formFileParam("file", "FL 补丁 ZIP 安装包，最大 64 MiB"),
				},
				map[string]any{
					"200": jsonResponse("安装成功", 200, "success", map[string]any{"version": "1.0.0"}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"422": errorUnprocessable,
					"500": errorInternal,
				},
			),
		},
		"/fleet/agents": map[string]any{
			"get": operation(
				"Fleet Agent 列表",
				"fleet",
				nil,
				map[string]any{
					"200": jsonResponse("Agent 列表", 200, "success", map[string]any{
						"items": []any{map[string]any{"id": 1, "name": "remote-1", "baseUrl": "http://10.0.0.2:8082", "enabled": true, "hasToken": true, "lastStatus": "online", "lastError": ""}},
						"total": 1,
					}, ""),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"post": operation(
				"注册 Fleet Agent",
				"fleet",
				[]any{idempotencyHeader, bodyRefParam("body", "FleetAgentRequest", true)},
				map[string]any{
					"201": jsonResponse("Agent 已注册", 201, "success", map[string]any{
						"id": 1, "name": "remote-1", "baseUrl": "http://10.0.0.2:8082", "enabled": true, "hasToken": true, "lastStatus": "", "lastError": "",
					}, "FleetAgent"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"409": errorConflict,
					"500": errorInternal,
				},
				false,
			),
		},
		"/fleet/agents/{id}": map[string]any{
			"put": operation(
				"更新 Fleet Agent",
				"fleet",
				[]any{idParam, idempotencyHeader, bodyRefParam("body", "FleetAgentRequest", true)},
				map[string]any{
					"200": jsonResponse("Agent 已更新", 200, "success", map[string]any{
						"id": 1, "name": "remote-1", "baseUrl": "http://10.0.0.2:8082", "enabled": true, "hasToken": true, "lastStatus": "online", "lastError": "",
					}, "FleetAgent"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
			"delete": operation(
				"删除 Fleet Agent",
				"fleet",
				[]any{idParam, idempotencyHeader},
				map[string]any{
					"200": jsonResponse("Agent 已删除", 200, "success", map[string]any{"id": 1, "deleted": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/fleet/agents/{id}/check": map[string]any{
			"post": operation(
				"检查 Fleet Agent 连通性",
				"fleet",
				[]any{idParam, idempotencyHeader},
				map[string]any{
					"200": jsonResponse("检查结果", 200, "success", map[string]any{"online": true, "status": "online"}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
					"502": errorBadGateway,
				},
				false,
			),
		},
		"/fleet/agents/{id}/status": map[string]any{
			"get": operation(
				"获取 Fleet Agent 状态",
				"fleet",
				[]any{idParam},
				map[string]any{
					"200": jsonResponse("Agent 状态", 200, "success", map[string]any{"online": true, "worlds": []any{}}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
					"502": errorBadGateway,
				},
				false,
			),
		},
		"/fleet/agents/{id}/game/{action}": map[string]any{
			"post": operation(
				"远程执行游戏操作",
				"fleet",
				[]any{idParam, fleetActionPathParam, idempotencyHeader, bodyRefParam("body", "FleetActionRequest", false)},
				map[string]any{
					"200": jsonResponse("远程操作结果", 200, "success", map[string]any{"action": "restart", "success": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
					"502": errorBadGateway,
				},
				false,
			),
		},
		"/fleet/agents/{id}/command": map[string]any{
			"post": operation(
				"远程发送控制台命令",
				"fleet",
				[]any{idParam, idempotencyHeader, bodyRefParam("body", "FleetConsoleRequest", true)},
				map[string]any{
					"200": jsonResponse("远程命令结果", 200, "success", map[string]any{"success": true, "output": "ok"}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
					"502": errorBadGateway,
				},
				false,
			),
		},
		"/fleet/agents/{id}/backups": map[string]any{
			"get": operation(
				"远程备份列表",
				"fleet",
				[]any{idParam},
				map[string]any{
					"200": jsonResponse("远程备份列表", 200, "success", []any{map[string]any{"fileName": "Cluster_1.zip", "fileSize": 1024}}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
					"502": errorBadGateway,
				},
				false,
			),
			"post": operation(
				"创建远程备份",
				"fleet",
				[]any{idParam, idempotencyHeader, bodyRefParam("body", "FleetBackupRequest", false)},
				map[string]any{
					"200": jsonResponse("远程备份结果", 200, "success", map[string]any{"backupName": "Cluster_1.zip"}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
					"502": errorBadGateway,
				},
				false,
			),
		},
		"/fleet/agents/{id}/backups/restore": map[string]any{
			"post": operation(
				"恢复远程备份",
				"fleet",
				[]any{idParam, idempotencyHeader, bodyRefParam("body", "FleetBackupRequest", true)},
				map[string]any{
					"200": jsonResponse("远程恢复结果", 200, "success", map[string]any{"restored": "Cluster_1.zip"}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
					"502": errorBadGateway,
				},
				false,
			),
		},
		"/container/status": map[string]any{
			"get": operation(
				"容器运行时状态",
				"container",
				nil,
				map[string]any{
					"200": jsonResponse("容器状态", 200, "success", map[string]any{
						"available": true, "reason": "", "engineVersion": "27.0.0", "containers": []any{},
					}, "ContainerStatus"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/container/logs": map[string]any{
			"get": operation(
				"容器日志",
				"container",
				[]any{
					queryParam("levelName", "string", "世界名称（必填）", true),
					queryParam("tail", "integer", "日志行数，默认 100，最大 1000", false),
				},
				map[string]any{
					"200": jsonResponse("容器日志", 200, "success", map[string]any{
						"levelName": "Master", "tail": 100, "logs": "container log text",
					}, "ContainerLogs"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"404": errorNotFound,
					"500": errorInternal,
					"502": errorResponse(502, "ERR_CONTAINER_RUNTIME", "容器运行时调用失败"),
				},
				false,
			),
		},
		"/container/game/{action}": map[string]any{
			"post": operation(
				"容器游戏操作",
				"container",
				[]any{actionPathParam, idempotencyHeader, bodyRefParam("body", "ContainerActionRequest", true)},
				map[string]any{
					"200": jsonResponse("操作成功", 200, "success", map[string]any{
						"action": "restart", "levelName": "Master", "success": true,
					}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"422": errorConfirmRequired,
					"500": errorInternal,
					"502": errorResponse(502, "ERR_CONTAINER_RUNTIME", "容器运行时调用失败"),
				},
				false,
			),
		},
		"/web-links": map[string]any{
			"get": operation(
				"外链列表",
				"integrations",
				nil,
				map[string]any{
					"200": jsonResponse("外链列表", 200, "success", map[string]any{
						"items": []any{map[string]any{"id": 1, "title": "Wiki", "url": "https://example.com", "width": "", "height": ""}},
						"total": 1,
					}, ""),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"post": operation(
				"创建外链",
				"integrations",
				[]any{idempotencyHeader, bodyRefParam("body", "WebLinkRequest", true)},
				map[string]any{
					"201": jsonResponse("外链已创建", 201, "success", map[string]any{
						"id": 1, "title": "Wiki", "url": "https://example.com", "width": "", "height": "", "createdAt": "2026-01-01T00:00:00Z", "updatedAt": "2026-01-01T00:00:00Z",
					}, "WebLink"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
			"delete": operation(
				"删除外链",
				"integrations",
				[]any{
					idempotencyHeader,
					queryParam("id", "integer", "外链 ID（必填）", true),
					queryParam("ID", "integer", "id 的别名", false),
				},
				map[string]any{
					"200": jsonResponse("外链已删除", 200, "success", map[string]any{"id": 1, "deleted": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/web-links/{id}": map[string]any{
			"put": operation(
				"更新外链",
				"integrations",
				[]any{idParam, idempotencyHeader, bodyRefParam("body", "WebLinkRequest", true)},
				map[string]any{
					"200": jsonResponse("外链已更新", 200, "success", map[string]any{
						"id": 1, "title": "Wiki", "url": "https://example.com", "width": "", "height": "", "createdAt": "2026-01-01T00:00:00Z", "updatedAt": "2026-01-01T00:00:00Z",
					}, "WebLink"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"404": errorNotFound,
					"500": errorInternal,
				},
				false,
			),
		},
		"/kv": map[string]any{
			"get": operation(
				"读取 KV",
				"integrations",
				[]any{queryParam("key", "string", "键名（必填）", true)},
				map[string]any{
					"200": jsonResponse("KV 值", 200, "success", map[string]any{"key": "notice", "value": "hello"}, "KVItem"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"put": operation(
				"写入 KV",
				"integrations",
				[]any{idempotencyHeader, bodyRefParam("body", "KVPutRequest", true)},
				map[string]any{
					"200": jsonResponse("已写入", 200, "success", map[string]any{"key": "notice", "value": "hello"}, "KVItem"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
			"post": operation(
				"写入 KV（POST 别名）",
				"integrations",
				[]any{idempotencyHeader, bodyRefParam("body", "KVPutRequest", true)},
				map[string]any{
					"200": jsonResponse("已写入", 200, "success", map[string]any{"key": "notice", "value": "hello"}, "KVItem"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
			"delete": operation(
				"删除 KV（key 通过 query 或 body 提供）",
				"integrations",
				[]any{
					idempotencyHeader,
					queryParam("key", "string", "键名（必填，或使用 body.key）", false),
					bodyParam("body", objectSchema([]string{"key"}, map[string]any{"key": strProp("键名")}), false),
				},
				map[string]any{
					"200": jsonResponse("已删除", 200, "success", map[string]any{"key": "notice", "deleted": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
		},
		"/kv/{key}": map[string]any{
			"get": operation(
				"按路径读取 KV",
				"integrations",
				[]any{keyPathParam},
				map[string]any{
					"200": jsonResponse("KV 值", 200, "success", map[string]any{"key": "notice", "value": "hello"}, "KVItem"),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
			"delete": operation(
				"按路径删除 KV",
				"integrations",
				[]any{keyPathParam, idempotencyHeader},
				map[string]any{
					"200": jsonResponse("已删除", 200, "success", map[string]any{"key": "notice", "deleted": true}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
		},
		"/ai/tools": map[string]any{
			"get": operation(
				"AI 工具列表",
				"integrations",
				nil,
				map[string]any{
					"200": jsonResponse("工具列表", 200, "success", map[string]any{
						"items": []any{map[string]any{"name": "dst_status", "description": "查询当前集群各世界的运行状态。", "inputSchema": map[string]any{"type": "object"}}},
						"total": 1,
					}, ""),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/ai/call": map[string]any{
			"post": operation(
				"调用 AI 工具",
				"integrations",
				[]any{idempotencyHeader, bodyRefParam("body", "AICallRequest", true)},
				map[string]any{
					"200": jsonResponse("工具调用结果", 200, "success", map[string]any{"result": "ok"}, ""),
					"400": errorInvalidParams,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
				},
				false,
			),
		},
		"/mcp": map[string]any{
			"post": operation(
				"MCP JSON-RPC 端点",
				"integrations",
				[]any{bodyRefParam("body", "MCPRequest", true)},
				map[string]any{
					"200": jsonResponse("JSON-RPC 响应（非 Envelope）", 200, "success", map[string]any{
						"jsonrpc": "2.0",
						"id":      1,
						"result":  map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "dst-admin-go", "version": "1.0.0"}},
					}, "MCPResponse"),
					"202": map[string]any{
						"description": "notifications/initialized 无响应体",
						"schema":      map[string]any{"type": "object"},
						"examples":    map[string]any{"application/json": nil},
					},
					"400": errorResponse(400, "ERR_INVALID_REQUEST", "parse error"),
					"401": errorUnauthorized,
					"500": errorInternal,
				},
				false,
			),
		},
		"/lobby/servers": map[string]any{
			"post": operation(
				"查询大厅服务器列表",
				"integrations",
				[]any{bodyRefParam("body", "LobbyServersRequest", true)},
				map[string]any{
					"200": jsonResponse("大厅服务器列表（透传上游 JSON）", 200, "success", map[string]any{"page": 1, "data": []any{}}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
					"502": errorUpstream,
				},
				false,
			),
		},
		"/lobby/servers/detail": map[string]any{
			"post": operation(
				"查询大厅服务器详情",
				"integrations",
				[]any{bodyRefParam("body", "LobbyServerDetailRequest", true)},
				map[string]any{
					"200": jsonResponse("大厅服务器详情（透传上游 JSON）", 200, "success", map[string]any{"rowId": "1", "name": "Server"}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"403": errorForbidden,
					"500": errorInternal,
					"502": errorUpstream,
				},
				false,
			),
		},
		"/lobby/servers2": map[string]any{
			"get": operation(
				"查询大厅服务器列表 v2",
				"integrations",
				[]any{
					queryParam("current", "integer", "页码，默认 1", false),
					queryParam("pageSize", "integer", "每页数量，默认 10，最大 100", false),
					queryParam("name", "string", "服务器名称过滤", false),
					queryParam("Name", "string", "name 的别名", false),
				},
				map[string]any{
					"200": jsonResponse("大厅服务器列表 v2（透传上游 JSON）", 200, "success", map[string]any{"data": []any{}}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"500": errorInternal,
					"502": errorUpstream,
				},
				false,
			),
		},
		"/lobby/servers/detail2": map[string]any{
			"get": operation(
				"查询大厅服务器详情 v2",
				"integrations",
				[]any{
					queryParam("rowId", "string", "大厅服务器行 ID（必填）", true),
					queryParam("RowId", "string", "rowId 的别名", false),
				},
				map[string]any{
					"200": jsonResponse("大厅服务器详情 v2（透传上游 JSON）", 200, "success", map[string]any{"rowId": "1", "name": "Server"}, ""),
					"400": errorInvalidRequest,
					"401": errorUnauthorized,
					"500": errorInternal,
					"502": errorUpstream,
				},
				false,
			),
		},
	}

	return map[string]any{
		"swagger": "2.0",
		"info": map[string]any{
			"title": "DST Admin Go API v2",
			"description": "Don't Starve Together 管理面板 v2 接口。会话通过 Cookie 认证；写操作通常还需要 Idempotency-Key 或 If-Match 请求头。" +
				"SSE、日志/备份下载与 LuaJIT relay 返回流或二进制而非 JSON Envelope。" +
				"未带 /api/v2 前缀的探针 GET /healthz（200 {\"status\":\"ok\"}）与 GET /readyz（200 {\"status\":\"ready\"} 或 503 {\"status\":\"not_ready\",\"reason\":\"...\"}）不在本 basePath 内，单独说明。",
			"version": version.PanelVersion,
		},
		"basePath": "/api/v2",
		"consumes": []string{"application/json"},
		"produces": []string{"application/json"},
		"securityDefinitions": map[string]any{
			"cookieAuth": map[string]any{
				"type": "apiKey",
				"in":   "header",
				"name": "Cookie",
			},
			"bearerAuth": map[string]any{
				"type":        "apiKey",
				"in":          "header",
				"name":        "Authorization",
				"description": "LuaJIT relay 使用 Bearer 一次性传包凭据",
			},
		},
		"security":    []any{map[string]any{"cookieAuth": []any{}}},
		"definitions": definitions,
		"paths":       paths,
	}
}
