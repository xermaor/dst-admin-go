package playerops

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var characterSupplyOrder = []string{
	"wilson", "willow", "wolfgang", "wendy", "wx78", "wickerbottom", "woodie", "wes",
	"waxwell", "wathgrithr", "webber", "winona", "warly", "wortox", "wormwood", "wurt", "walter", "wanda",
}

var characterSupplies = map[string]map[string]bool{
	"wilson":       {"beardhair": true},
	"willow":       {"willow_ember": true, "lighter": true, "bernie_inactive": true},
	"wolfgang":     {"dumbbell": true},
	"wendy":        {"abigail_flower": true},
	"wx78":         {"gears": true},
	"wickerbottom": {"papyrus": true},
	"woodie":       {"monstermeat": true, "log": true},
	"wes":          {"balloon": true, "balloonspeed": true, "balloonparty": true},
	"waxwell":      {"nightmarefuel": true},
	"wathgrithr":   {"wathgrithrhat": true, "spear_wathgrithr": true},
	"webber":       {"silk": true, "spidereggsack": true, "monstermeat": true},
	"winona":       {"winona_catapult_item": true, "winona_spotlight_item": true, "winona_battery_high_item": true, "bluegem": true, "sewing_tape": true, "purebrilliance": true, "horrorfuel": true},
	"warly":        {"portablecookpot_item": true, "voltgoatjelly": true, "glowberrymousse": true, "spice_sugar": true, "spice_salt": true, "spice_chili": true, "spice_garlic": true},
	"wortox":       {"wortox_soul": true, "bee": true, "panflute": true, "wortox_souljar": true, "killerbee": true, "wortox_nabbag": true},
	"wormwood":     {"livinglog": true},
	"wurt":         {"merm": true, "mermguard": true, "mermking": true},
	"walter":       {"slingshot": true, "slingshotammo_rock": true},
	"wanda":        {"nightmarefuel": true, "pocketwatch_heal": true},
}

func characterSupplyCharacters() []string {
	out := make([]string, len(characterSupplyOrder))
	copy(out, characterSupplyOrder)
	return out
}

func characterSupplyPrefabs() []string {
	seen := map[string]struct{}{}
	for _, prefabs := range characterSupplies {
		for prefab := range prefabs {
			seen[prefab] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for prefab := range seen {
		out = append(out, prefab)
	}
	sort.Strings(out)
	return out
}

func isCharacterSupplyAllowed(character, prefab string) bool {
	prefabs, ok := characterSupplies[character]
	return ok && prefabs[prefab]
}

var characterPowerOptions = []string{
	"beard_none", "beard_short", "beard_medium", "beard_long",
	"woby_empty", "woby_half", "woby_full",
	"abigail_bond_1", "abigail_bond_2", "abigail_bond_3",
	"abigail_health_0", "abigail_health_5", "abigail_health_50", "abigail_health_100",
	"abigail_shadow", "abigail_lunar_toggle",
	"inspiration_0", "inspiration_50", "inspiration_100",
	"fitness_0", "fitness_50", "fitness_100",
	"woody_beaver", "woody_goose", "woody_moose",
	"wx_charge_add", "wx_charge_remove",
	"wormwood_bloom_0", "wormwood_bloom_1", "wormwood_bloom_2", "wormwood_bloom_3",
	"wormwood_bloom_progress_start", "wormwood_bloom_progress_half", "wormwood_bloom_progress_end",
	"wormwood_bloom_grow", "wormwood_bloom_decay",
	"merm_king_hunger_0", "merm_king_hunger_50", "merm_king_hunger_100",
	"merm_king_health_5", "merm_king_health_50", "merm_king_health_100",
	"merm_king_trident", "merm_king_crown", "merm_king_shoulder",
}

func characterPowerAllowed(action string) bool {
	for _, option := range characterPowerOptions {
		if option == action {
			return true
		}
	}
	return false
}

func characterPowerCharacter(action string) string {
	switch {
	case strings.HasPrefix(action, "beard_"):
		return "wilson|webber"
	case strings.HasPrefix(action, "woby_"):
		return "walter"
	case strings.HasPrefix(action, "abigail_"):
		return "wendy"
	case strings.HasPrefix(action, "inspiration_"):
		return "wathgrithr"
	case strings.HasPrefix(action, "fitness_"):
		return "wolfgang"
	case strings.HasPrefix(action, "woody_"):
		return "woodie"
	case strings.HasPrefix(action, "wx_"):
		return "wx78"
	case strings.HasPrefix(action, "wormwood_"):
		return "wormwood"
	case strings.HasPrefix(action, "merm_king_"):
		return "wurt"
	default:
		return ""
	}
}

func percentComponentScript(component string, percent float64) string {
	return fmt.Sprintf("local c=%s;if c then c:SetPercent(%s) end", component, formatLuaNumberMust(percent))
}

func formatLuaNumberMust(v float64) string {
	out, err := formatLuaNumber(v)
	if err != nil {
		return "0"
	}
	return out
}

func characterPowerBody(action string) (string, error) {
	if !characterPowerAllowed(action) {
		return "", errors.New("character power action not allowed")
	}
	switch action {
	case "beard_none":
		return `local c=p.components and p.components.beard;if c and c.isgrowing and type(c.Reset)=="function" then c:Reset() end`, nil
	case "beard_short", "beard_medium", "beard_long":
		level := map[string]int{"beard_short": 1, "beard_medium": 2, "beard_long": 3}[action]
		return fmt.Sprintf(`local c=p.components and p.components.beard;local days=(p.prefab=="webber" and {3,6,9} or {4,8,16})[%d];if c and c.isgrowing and type(c.SetSkin)=="function" and type(c.UpdateBeardInventory)=="function" and type(c.callbacks)=="table" and type(c.callbacks[days])=="function" then c.daysgrowth=days;c.daysgrowthaccumulator=0;c:SetSkin(c.skinname);c:UpdateBeardInventory() end`, level), nil
	case "woby_empty", "woby_half", "woby_full":
		percent := map[string]float64{"woby_empty": 0, "woby_half": 0.5, "woby_full": 1}[action]
		return percentComponentScript("p.woby and p.woby.components.hunger", percent), nil
	case "abigail_bond_1", "abigail_bond_2", "abigail_bond_3":
		level := map[string]int{"abigail_bond_1": 1, "abigail_bond_2": 2, "abigail_bond_3": 3}[action]
		return fmt.Sprintf(`local c=p.components and p.components.ghostlybond;if c then c:SetBondLevel(%d) end`, level), nil
	case "abigail_health_0", "abigail_health_5", "abigail_health_50", "abigail_health_100":
		percent := map[string]float64{"abigail_health_0": 0, "abigail_health_5": 0.05, "abigail_health_50": 0.5, "abigail_health_100": 1}[action]
		return percentComponentScript("p.components and p.components.ghostlybond and p.components.ghostlybond.ghost and p.components.ghostlybond.ghost.components.health", percent), nil
	case "abigail_shadow":
		return `local c=p.components and p.components.ghostlybond;if c and c.ghost and c.ghost.DoShadowBurstBuff then c.ghost:DoShadowBurstBuff(20) end`, nil
	case "abigail_lunar_toggle":
		return `local c=p.components and p.components.ghostlybond;if c and c.ghost then c.ghost:PushEvent("gestalt_mutate",{gestalt=not c.ghost:HasTag("gestalt")}) end`, nil
	case "inspiration_0", "inspiration_50", "inspiration_100":
		percent := map[string]float64{"inspiration_0": 0, "inspiration_50": 0.5, "inspiration_100": 1}[action]
		return percentComponentScript("p.components and p.components.singinginspiration", percent), nil
	case "fitness_0", "fitness_50":
		percent := map[string]float64{"fitness_0": 0, "fitness_50": 0.5}[action]
		return percentComponentScript("p.components and p.components.mightiness", percent), nil
	case "fitness_100":
		return `local c=p.components and p.components.mightiness;if c then c:DoDelta(c:GetMax()+c:GetOverMax()-c:GetCurrent(),nil,nil,nil,true) end`, nil
	case "woody_beaver", "woody_goose", "woody_moose":
		mode := map[string]string{"woody_beaver": "beaver", "woody_goose": "goose", "woody_moose": "moose"}[action]
		return fmt.Sprintf(`local c=p.components and p.components.wereness;if c then c:SetWereMode(%q);c:SetPercent(1) end`, mode), nil
	case "wx_charge_add":
		return `local c=p.components and p.components.upgrademoduleowner;if c then c:AddCharge(1) end`, nil
	case "wx_charge_remove":
		return `local c=p.components and p.components.upgrademoduleowner;if c then c:AddCharge(-1) end`, nil
	case "wormwood_bloom_0":
		return `local c=p.components and p.components.bloomness;if c then c.level=0;c.timer=0;c.is_blooming=false;c:UpdateRate();if p.StopUpdatingComponent then p:StopUpdatingComponent(c) end;if c.onlevelchangedfn then c.onlevelchangedfn(p,0) end end`, nil
	case "wormwood_bloom_1", "wormwood_bloom_2", "wormwood_bloom_3":
		level := map[string]int{"wormwood_bloom_1": 1, "wormwood_bloom_2": 2, "wormwood_bloom_3": 3}[action]
		blooming := "true"
		if level >= 3 {
			blooming = "false"
		}
		return fmt.Sprintf(`local c=p.components and p.components.bloomness;if c then local waszero=(c.level or 0)==0;c.fertilizer=0;c.level=%d;c.is_blooming=%s;local duration=c.level<c.max and c.stage_duration or (TUNING.WORMWOOD_BLOOM_FULL_MAX_DURATION or c.full_bloom_duration);c.timer=duration or 0;c:UpdateRate();if waszero and p.StartUpdatingComponent then p:StartUpdatingComponent(c) end;if c.onlevelchangedfn then c.onlevelchangedfn(p,%d) end end`, level, blooming, level), nil
	case "wormwood_bloom_progress_start", "wormwood_bloom_progress_half", "wormwood_bloom_progress_end":
		percent := map[string]float64{"wormwood_bloom_progress_start": 0.001, "wormwood_bloom_progress_half": 0.5, "wormwood_bloom_progress_end": 0.999}[action]
		return fmt.Sprintf(`local c=p.components and p.components.bloomness;if c and (c.level or 0)>0 then local duration=c.level<c.max and c.stage_duration or (TUNING.WORMWOOD_BLOOM_FULL_MAX_DURATION or c.full_bloom_duration);if duration and duration>0 then c.fertilizer=0;local pct=%s;c.timer=c.is_blooming and (duration*(1-pct)) or (duration*pct);c:UpdateRate() end end`, formatLuaNumberMust(percent)), nil
	case "wormwood_bloom_grow", "wormwood_bloom_decay":
		blooming := "true"
		if action == "wormwood_bloom_decay" {
			blooming = "false"
		}
		return fmt.Sprintf(`local c=p.components and p.components.bloomness;if c and (c.level or 0)>0 and c.level<c.max then c.is_blooming=%s;c:UpdateRate() end`, blooming), nil
	case "merm_king_hunger_0", "merm_king_hunger_50", "merm_king_hunger_100", "merm_king_health_5", "merm_king_health_50", "merm_king_health_100":
		component := "hunger"
		if strings.Contains(action, "_health_") {
			component = "health"
		}
		percent := map[string]float64{
			"merm_king_hunger_0": 0, "merm_king_hunger_50": 0.5, "merm_king_hunger_100": 1,
			"merm_king_health_5": 0.05, "merm_king_health_50": 0.5, "merm_king_health_100": 1,
		}[action]
		prefix := ""
		if component == "hunger" {
			prefix = "if king and king.RefreshHungerParameters then king:RefreshHungerParameters(p) end;"
		}
		return fmt.Sprintf(`local m=TheWorld.components and TheWorld.components.mermkingmanager;local king=m and m.GetKing and m:GetKing();%slocal c=king and king.components and king.components.%s;if c and (not king.components.health or not king.components.health:IsDead()) then c:SetPercent(%s) end`, prefix, component, formatLuaNumberMust(percent)), nil
	case "merm_king_trident":
		return mermKingGearBody("trident", "trident", "trident", "onmermkingtridentadded", "onmermkingtridentremoved"), nil
	case "merm_king_crown":
		return mermKingGearBody("ruinshat", "crown", "crown", "onmermkingcrownadded", "onmermkingcrownremoved"), nil
	case "merm_king_shoulder":
		return mermKingGearBody("armormarble", "shoulder_lilly", "shoulder_lilly", "onmermkingpauldronadded", "onmermkingpauldronremoved"), nil
	}
	return "", errors.New("character power action not allowed")
}

func mermKingGearBody(prefab, symbol, override, addEvent, removeEvent string) string {
	return fmt.Sprintf(`local m=TheWorld.components and TheWorld.components.mermkingmanager;local king=m and m.GetKing and m:GetKing();local inv=king and king.components and king.components.inventory;if king and inv and king.components.health and not king.components.health:IsDead() then local item=inv:FindItem(function(v) return v.prefab==%q end);if item then inv:RemoveItem(item,true);if item:IsValid() then item:Remove() end;if king.AnimState then king.AnimState:ClearOverrideSymbol(%q) end;TheWorld:PushEvent(%q) else item=SpawnPrefab(%q);if item then inv:GiveItem(item);if king.AnimState then king.AnimState:OverrideSymbol(%q,"mermkingswaps",%q) end;TheWorld:PushEvent(%q) end end`, prefab, symbol, removeEvent, prefab, symbol, override, addEvent)
}
