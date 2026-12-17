package playerops

// PoiWhitelist returns the server-side whitelist of location prefabs accepted
// by goto_poi. It mirrors the legacy PlayerBtn destination buttons.
func PoiWhitelist() []string {
	return []string{
		"pigking",
		"dragonfly",
		"malbatross",
		"beequeenhivegrown",
		"crabking",
		"klaus_sack",
		"moonbase",
		"critterlab",
		"stagehand",
		"multiplayer_portal",
		"oasislake",
		"lava_pond",
		"moon_fissure",
		"hermitcrab",
		"wormhole",
		"statueglommer",
		"walrus_camp",
		"beequeenhive",
		"chester_eyebone",
		"lightninggoat",
		"beefalo",
		"sculpture_bishophead",
		"sculpture_knighthead",
		"sculpture_rooknose",
		"toadstool_cap",
		"atrium_gate",
		"minotaur",
		"hutch_fishbowl",
		"archive_security_desk",
		"ancient_altar_broken",
		"ancient_altar",
	}
}

func isAllowedPoi(poi string) bool {
	for _, allowed := range PoiWhitelist() {
		if poi == allowed {
			return true
		}
	}
	return false
}

func highRiskConfirm(id string) (bool, string) {
	return true, id
}

// Catalog returns a copy of the registered action metadata.
func Catalog() []ActionMeta {
	items := allActions()
	for i := range items {
		if items[i].Params == nil {
			items[i].Params = []ParamMeta{}
		}
	}
	return items
}

// Lookup finds an action by ID.
func Lookup(id string) (ActionMeta, bool) {
	for _, item := range allActions() {
		if item.ID == id {
			if item.Params == nil {
				item.Params = []ParamMeta{}
			}
			return item, true
		}
	}
	return ActionMeta{}, false
}

func allActions() []ActionMeta {
	return []ActionMeta{
		{
			ID:             "set_health",
			Group:          GroupVitals,
			LabelKey:       "player.action.setHealth",
			DescriptionKey: "player.action.setHealth.desc",
			Params: []ParamMeta{{
				Name: "value", Type: "number", Min: new(0.0), Max: new(1.0),
				Required: true, Description: "生命比例（0-1）",
			}},
			Risk: RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "set_hunger",
			Group:          GroupVitals,
			LabelKey:       "player.action.setHunger",
			DescriptionKey: "player.action.setHunger.desc",
			Params: []ParamMeta{{
				Name: "value", Type: "number", Min: new(0.0), Max: new(1.0),
				Required: true, Description: "饥饿比例（0-1）",
			}},
			Risk: RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "set_sanity",
			Group:          GroupVitals,
			LabelKey:       "player.action.setSanity",
			DescriptionKey: "player.action.setSanity.desc",
			Params: []ParamMeta{{
				Name: "value", Type: "number", Min: new(0.0), Max: new(1.0),
				Required: true, Description: "理智比例（0-1）",
			}},
			Risk: RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "set_temperature",
			Group:          GroupVitals,
			LabelKey:       "player.action.setTemperature",
			DescriptionKey: "player.action.setTemperature.desc",
			Params: []ParamMeta{{
				Name: "value", Type: "number", Min: new(-100.0), Max: new(200.0),
				Required: true, Description: "体温（摄氏度）",
			}},
			Risk: RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "restore_vitals",
			Group:          GroupVitals,
			LabelKey:       "player.action.restoreVitals",
			DescriptionKey: "player.action.restoreVitals.desc",
			Params:         []ParamMeta{},
			Risk:           RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "set_godmode",
			Group:          GroupVitals,
			LabelKey:       "player.action.setGodmode",
			DescriptionKey: "player.action.setGodmode.desc",
			Params: []ParamMeta{{
				Name: "enabled", Type: "bool", Required: true, Description: "是否开启无敌",
			}},
			Risk: RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "kill",
			Group:          GroupLifecycle,
			LabelKey:       "player.action.kill",
			DescriptionKey: "player.action.kill.desc",
			Params:         []ParamMeta{},
			Risk:           RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "kill",
			OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "respawn",
			Group:          GroupLifecycle,
			LabelKey:       "player.action.respawn",
			DescriptionKey: "player.action.respawn.desc",
			Params:         []ParamMeta{},
			Risk:           RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "despawn",
			Group:          GroupLifecycle,
			LabelKey:       "player.action.despawn",
			DescriptionKey: "player.action.despawn.desc",
			Params:         []ParamMeta{},
			Risk:           RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "despawn",
			OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "kick",
			Group:          GroupLifecycle,
			LabelKey:       "player.action.kick",
			DescriptionKey: "player.action.kick.desc",
			Params:         []ParamMeta{},
			Risk:           RiskMedium, RequiresConfirm: false, OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifyMarker, Enabled: true,
		},
		{
			ID:             "teleport_to_player",
			Group:          GroupMovement,
			LabelKey:       "player.action.teleportToPlayer",
			DescriptionKey: "player.action.teleportToPlayer.desc",
			Params: []ParamMeta{{
				Name: "targetKuId", Type: "string", Required: true,
				Pattern: `^KU_[A-Za-z0-9_]{1,61}$`, Description: "目标玩家 KuId（同世界在线且非自身）",
			}},
			Risk: RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: false, Idempotent: true,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "goto_poi",
			Group:          GroupMovement,
			LabelKey:       "player.action.gotoPoi",
			DescriptionKey: "player.action.gotoPoi.desc",
			Params: []ParamMeta{{
				Name: "poi", Type: "string", Required: true,
				Enum: PoiWhitelist(), Description: "预设地点白名单",
			}},
			Risk: RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "give_item",
			Group:          GroupInventory,
			LabelKey:       "player.action.giveItem",
			DescriptionKey: "player.action.giveItem.desc",
			Params: []ParamMeta{
				{
					Name: "prefab", Type: "string", Required: true,
					Pattern: `^[a-z0-9_]{1,64}$`, Description: "物品 prefab",
				},
				{
					Name: "amount", Type: "number", Min: new(1.0), Max: new(100.0),
					Required: false, Default: 1, Description: "数量（1-100 整数）",
				},
			},
			Risk: RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "give_items",
			Group:          GroupInventory,
			LabelKey:       "player.action.giveItems",
			DescriptionKey: "player.action.giveItems.desc",
			Params: []ParamMeta{{
				Name: "items", Type: "array", Required: true,
				Description: "最多 10 项 {prefab, amount}",
			}},
			Risk: RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "drop_all",
			Group:          GroupInventory,
			LabelKey:       "player.action.dropAll",
			DescriptionKey: "player.action.dropAll.desc",
			Params:         []ParamMeta{},
			Risk:           RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "drop_all",
			OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifySnapshot, Enabled: true,
		},
		{
			ID:             "grant_skill_xp",
			Group:          GroupCharacter,
			LabelKey:       "player.action.grantSkillXP",
			DescriptionKey: "player.action.grantSkillXP.desc",
			Params:         []ParamMeta{},
			Risk:           RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "grant_skill_xp",
			OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifyMarker, Enabled: true,
		},
		{
			ID:             "reset_skill_tree",
			Group:          GroupCharacter,
			LabelKey:       "player.action.resetSkillTree",
			DescriptionKey: "player.action.resetSkillTree.desc",
			Params:         []ParamMeta{},
			Risk:           RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "reset_skill_tree",
			OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifyMarker, Enabled: true,
		},
		{
			ID:             "repair_skill_sync",
			Group:          GroupCharacter,
			LabelKey:       "player.action.repairSkillSync",
			DescriptionKey: "player.action.repairSkillSync.desc",
			Params:         []ParamMeta{},
			Risk:           RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "repair_skill_sync",
			OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifyMarker, Enabled: true,
		},
		{
			ID:             "set_wanda_age",
			Group:          GroupCharacter,
			LabelKey:       "player.action.setWandaAge",
			DescriptionKey: "player.action.setWandaAge.desc",
			Params: []ParamMeta{{
				Name: "age", Type: "string", Required: true,
				Enum: []string{"young", "normal", "old"}, Description: "旺达年龄：young/normal/old",
			}},
			Risk: RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "set_wanda_age",
			OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifyMarker, Enabled: true,
		},
		{
			ID:             "restore_woodie_human",
			Group:          GroupCharacter,
			LabelKey:       "player.action.restoreWoodieHuman",
			DescriptionKey: "player.action.restoreWoodieHuman.desc",
			Params:         []ParamMeta{},
			Risk:           RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "restore_woodie_human",
			OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifyMarker, Enabled: true,
		},
		{
			ID:             "set_wurt_form",
			Group:          GroupCharacter,
			LabelKey:       "player.action.setWurtForm",
			DescriptionKey: "player.action.setWurtForm.desc",
			Params: []ParamMeta{{
				Name: "form", Type: "string", Required: true,
				Enum: []string{"normal", "royal"}, Description: "沃特形态：normal/royal",
			}},
			Risk: RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "set_wurt_form",
			OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifyMarker, Enabled: true,
		},
		{
			ID:             "set_player_hunger_rate",
			Group:          GroupCharacter,
			LabelKey:       "player.action.setPlayerHungerRate",
			DescriptionKey: "player.action.setPlayerHungerRate.desc",
			Params: []ParamMeta{
				{
					Name: "mode", Type: "string", Required: true,
					Enum: []string{"set", "remove"}, Description: "set 设置面板独立倍率，remove 仅移除面板设置",
				},
				{
					Name: "multiplier", Type: "number", Min: new(0.0), Max: new(5.0),
					Required: false, Default: 1.0, Description: "饥饿消耗倍率（0-5）",
				},
			},
			Risk: RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "set_player_hunger_rate",
			OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifyMarker, Enabled: true,
		},
		{
			ID:             "give_character_supplies",
			Group:          GroupCharacter,
			LabelKey:       "player.action.giveCharacterSupplies",
			DescriptionKey: "player.action.giveCharacterSupplies.desc",
			Params: []ParamMeta{
				{
					Name: "character", Type: "string", Required: true,
					Enum: characterSupplyCharacters(), Description: "角色 prefab，玩家必须是该角色",
				},
				{
					Name: "prefab", Type: "string", Required: true,
					Enum: characterSupplyPrefabs(), Description: "角色用品代码（需与角色匹配）",
				},
				{
					Name: "count", Type: "number", Min: new(1.0), Max: new(40.0),
					Required: false, Default: 1, Description: "数量（1-40 整数）",
				},
			},
			Risk: RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "give_character_supplies",
			OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifyMarker, Enabled: true,
		},
		{
			ID:             "set_character_power",
			Group:          GroupCharacter,
			LabelKey:       "player.action.setCharacterPower",
			DescriptionKey: "player.action.setCharacterPower.desc",
			Params: []ParamMeta{{
				Name: "action", Type: "string", Required: true,
				Enum: characterPowerOptions, Description: "角色专属能力白名单动作",
			}},
			Risk: RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "set_character_power",
			OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifyMarker, Enabled: true,
		},
		{
			ID:             "admin_add",
			Group:          GroupModeration,
			LabelKey:       "player.action.adminAdd",
			DescriptionKey: "player.action.adminAdd.desc",
			Params:         []ParamMeta{},
			Risk:           RiskMedium, RequiresConfirm: true, OnlineOnly: false, Batchable: true, Idempotent: true,
			Verify: VerifyNone, Enabled: true,
		},
		{
			ID:             "admin_remove",
			Group:          GroupModeration,
			LabelKey:       "player.action.adminRemove",
			DescriptionKey: "player.action.adminRemove.desc",
			Params:         []ParamMeta{},
			Risk:           RiskMedium, RequiresConfirm: true, OnlineOnly: false, Batchable: true, Idempotent: true,
			Verify: VerifyNone, Enabled: true,
		},
		{
			ID:             "whitelist_add",
			Group:          GroupModeration,
			LabelKey:       "player.action.whitelistAdd",
			DescriptionKey: "player.action.whitelistAdd.desc",
			Params:         []ParamMeta{},
			Risk:           RiskMedium, RequiresConfirm: true, OnlineOnly: false, Batchable: true, Idempotent: true,
			Verify: VerifyNone, Enabled: true,
		},
		{
			ID:             "whitelist_remove",
			Group:          GroupModeration,
			LabelKey:       "player.action.whitelistRemove",
			DescriptionKey: "player.action.whitelistRemove.desc",
			Params:         []ParamMeta{},
			Risk:           RiskMedium, RequiresConfirm: true, OnlineOnly: false, Batchable: true, Idempotent: true,
			Verify: VerifyNone, Enabled: true,
		},
		{
			ID:             "ban",
			Group:          GroupModeration,
			LabelKey:       "player.action.ban",
			DescriptionKey: "player.action.ban.desc",
			Params:         []ParamMeta{},
			Risk:           RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "ban",
			RequiresReason: true, OnlineOnly: false, Batchable: true, Idempotent: true,
			Verify: VerifyNone, Enabled: true,
		},
		{
			ID:             "unban",
			Group:          GroupModeration,
			LabelKey:       "player.action.unban",
			DescriptionKey: "player.action.unban.desc",
			Params:         []ParamMeta{},
			Risk:           RiskMedium, RequiresConfirm: true, OnlineOnly: false, Batchable: true, Idempotent: true,
			Verify: VerifyNone, Enabled: true,
		},
		{
			ID:             "set_moisture",
			Group:          GroupVitals,
			LabelKey:       "player.action.setMoisture",
			DescriptionKey: "player.action.setMoisture.desc",
			Params: []ParamMeta{{
				Name: "value", Type: "number", Min: new(0.0), Max: new(1.0),
				Required: true, Description: "潮湿值（0-1）",
			}},
			Risk: RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifySnapshot, Enabled: false,
			VerificationNote: "湿度参数语义需在目标 DST 版本验证后开放",
		},
		{
			ID:             "teleport_to_coordinates",
			Group:          GroupMovement,
			LabelKey:       "player.action.teleportToCoordinates",
			DescriptionKey: "player.action.teleportToCoordinates.desc",
			Params: []ParamMeta{
				{Name: "x", Type: "number", Min: new(-10000.0), Max: new(10000.0), Required: true, Description: "X 坐标"},
				{Name: "z", Type: "number", Min: new(-10000.0), Max: new(10000.0), Required: true, Description: "Z 坐标"},
			},
			Risk: RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: true,
			Verify: VerifySnapshot, Enabled: false,
			VerificationNote: "传送 API 与边界处理需在目标 DST 版本验证后开放",
		},
		{
			ID:             "remove_item",
			Group:          GroupInventory,
			LabelKey:       "player.action.removeItem",
			DescriptionKey: "player.action.removeItem.desc",
			Params: []ParamMeta{
				{Name: "slot", Type: "number", Min: new(1.0), Max: new(15.0), Required: true, Description: "物品栏槽位"},
				{Name: "container", Type: "string", Required: false, Enum: []string{"inventory", "backpack"}, Description: "容器"},
			},
			Risk: RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "remove_item",
			OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifySnapshot, Enabled: false,
			VerificationNote: "物品栏接口需在目标 DST 版本验证后开放",
		},
		{
			ID:             "message_player",
			Group:          GroupModeration,
			LabelKey:       "player.action.messagePlayer",
			DescriptionKey: "player.action.messagePlayer.desc",
			Params: []ParamMeta{{
				Name: "message", Type: "string", Required: true, Description: "提示消息（长度与字符集受限）",
			}},
			Risk: RiskMedium, RequiresConfirm: true, OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifyMarker, Enabled: false,
			VerificationNote: "定向消息实现需在目标 DST 版本验证后开放",
		},
		{
			ID:             "reset_player_save",
			Group:          GroupCharacter,
			LabelKey:       "player.action.resetPlayerSave",
			DescriptionKey: "player.action.resetPlayerSave.desc",
			Params:         []ParamMeta{},
			Risk:           RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "reset_player_save",
			RequiresReason: true, OnlineOnly: false, Batchable: false, Idempotent: false,
			Verify: VerifyNone, Enabled: false,
			VerificationNote: "文件级操作需停服与强制备份，产品确认后开放",
		},
		{
			ID:             "teleport_entity",
			Group:          GroupMovement,
			LabelKey:       "player.action.teleportEntity",
			DescriptionKey: "player.action.teleportEntity.desc",
			Params: []ParamMeta{
				{Name: "prefab", Type: "string", Required: true, Pattern: `^[a-z0-9_]{1,64}$`, Description: "实体 prefab"},
				{Name: "offsetX", Type: "number", Min: new(-50.0), Max: new(50.0), Required: false, Default: 0, Description: "X 偏移"},
				{Name: "offsetZ", Type: "number", Min: new(-50.0), Max: new(50.0), Required: false, Default: 0, Description: "Z 偏移"},
			},
			Risk: RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "teleport_entity",
			OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifySnapshot, Enabled: false,
			VerificationNote: "需验证并限制实体白名单后开放",
		},
		{
			ID:             "spawn_entity",
			Group:          GroupMovement,
			LabelKey:       "player.action.spawnEntity",
			DescriptionKey: "player.action.spawnEntity.desc",
			Params: []ParamMeta{
				{Name: "prefab", Type: "string", Required: true, Pattern: `^[a-z0-9_]{1,64}$`, Description: "实体 prefab"},
				{Name: "amount", Type: "number", Min: new(1.0), Max: new(20.0), Required: false, Default: 1, Description: "数量"},
			},
			Risk: RiskHigh, RequiresConfirm: true, RequiresConfirmText: true, ConfirmText: "spawn_entity",
			OnlineOnly: true, Batchable: true, Idempotent: false,
			Verify: VerifySnapshot, Enabled: false,
			VerificationNote: "需验证并限制实体白名单后开放",
		},
	}
}
