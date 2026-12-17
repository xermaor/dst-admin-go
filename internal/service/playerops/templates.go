package playerops

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dst-admin-go/internal/platform/validate"
)

const (
	maxCommandRunes = 8192
	markerPrefix    = "@@DSTADMIN_OP@@"
)

// escapeLuaString rejects control characters and escapes backslashes and
// quotes so the result is a safe Lua string literal.
func escapeLuaString(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", errors.New("invalid utf8 string")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("control characters are not allowed")
		}
	}
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String(), nil
}

func luaFixedString(s string) string {
	return strconv.Quote(s)
}

func isLowerHex(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
		case c >= 'a' && c <= 'f':
		case c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

// markerID returns a marker-safe hex token for the request id.
func markerID(requestID string) string {
	if len(requestID) <= 64 && isLowerHex(requestID) {
		return requestID
	}
	if requestID == "" {
		buf := make([]byte, 8)
		if _, err := rand.Read(buf); err == nil {
			return hex.EncodeToString(buf)
		}
		requestID = time.Now().UTC().Format("20060102150405.000000000")
	}
	sum := sha256.Sum256([]byte(requestID))
	return hex.EncodeToString(sum[:16])
}

func formatLuaNumber(v float64) (string, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "", errors.New("invalid number")
	}
	return strconv.FormatFloat(v, 'f', -1, 64), nil
}

func paramNumber(params map[string]any, name string) (float64, bool) {
	v, ok := params[name]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	}
	return 0, false
}

func paramBool(params map[string]any, name string) (bool, bool) {
	v, ok := params[name]
	if !ok || v == nil {
		return false, false
	}
	b, ok := v.(bool)
	return b, ok
}

func paramString(params map[string]any, name string) (string, bool) {
	v, ok := params[name]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func paramItems(params map[string]any) ([]GiveItem, error) {
	raw, ok := params["items"]
	if !ok || raw == nil {
		return nil, errors.New("missing items")
	}
	var out []GiveItem
	switch items := raw.(type) {
	case []GiveItem:
		out = append(out, items...)
	case []map[string]any:
		for _, item := range items {
			g, err := parseGiveItem(item)
			if err != nil {
				return nil, err
			}
			out = append(out, g)
		}
	case []any:
		for _, entry := range items {
			item, ok := entry.(map[string]any)
			if !ok {
				return nil, errors.New("invalid item entry")
			}
			g, err := parseGiveItem(item)
			if err != nil {
				return nil, err
			}
			out = append(out, g)
		}
	default:
		return nil, errors.New("invalid items")
	}
	if len(out) == 0 || len(out) > 10 {
		return nil, errors.New("items must contain 1..10 entries")
	}
	return out, nil
}

func parseGiveItem(item map[string]any) (GiveItem, error) {
	for key := range item {
		if key != "prefab" && key != "amount" {
			return GiveItem{}, errors.New("unknown item field")
		}
	}
	prefab, ok := item["prefab"].(string)
	if !ok || !validate.Prefab(prefab) {
		return GiveItem{}, errors.New("invalid item prefab")
	}
	amount := 1
	if raw, exists := item["amount"]; exists && raw != nil {
		n, ok := raw.(float64)
		if !ok {
			switch v := raw.(type) {
			case int:
				n = float64(v)
			case int64:
				n = float64(v)
			default:
				return GiveItem{}, errors.New("invalid item amount")
			}
		}
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < 1 || n > 100 {
			return GiveItem{}, errors.New("invalid item amount")
		}
		amount = int(n)
	}
	return GiveItem{Prefab: prefab, Amount: amount}, nil
}

func wrapTarget(kuID, marker, body string) (string, error) {
	quoted, err := escapeLuaString(kuID)
	if err != nil {
		return "", err
	}
	cmd := fmt.Sprintf(
		`local __p=nil for _,__v in ipairs(AllPlayers) do if __v.userid==%s then __p=__v break end end if __p==nil then print("%s%s@@notfound@@") else %s print("%s%s@@done@@") end`,
		quoted, markerPrefix, marker, body, markerPrefix, marker,
	)
	if utf8.RuneCountInString(cmd) > maxCommandRunes {
		return "", errors.New("command too long")
	}
	return cmd, nil
}

// BuildCommand renders the Lua console command for one online action target.
// All user supplied values are validated and escaped server-side; no raw Lua
// is ever accepted from request parameters.
func BuildCommand(action, kuID string, params map[string]any, requestID string) (string, error) {
	meta, ok := Lookup(action)
	if !ok {
		return "", fmt.Errorf("unknown action: %s", action)
	}
	if !meta.Enabled {
		return "", fmt.Errorf("action disabled: %s", action)
	}
	if meta.Group == GroupModeration {
		return "", fmt.Errorf("moderation action does not generate lua: %s", action)
	}
	if !validate.KuID(kuID) {
		return "", errors.New("invalid kuId")
	}
	marker := markerID(requestID)
	var body string
	switch action {
	case "set_health", "set_hunger", "set_sanity", "set_temperature":
		value, ok := paramNumber(params, "value")
		if !ok {
			return "", errors.New("missing value")
		}
		formatted, err := formatLuaNumber(value)
		if err != nil {
			return "", err
		}
		// Validate range again at template time as defense in depth.
		switch action {
		case "set_health", "set_hunger", "set_sanity":
			if value < 0 || value > 1 {
				return "", errors.New("value out of range")
			}
		case "set_temperature":
			if value < -100 || value > 200 {
				return "", errors.New("temperature out of range")
			}
		}
		fn := map[string]string{
			"set_health":      "c_sethealth",
			"set_hunger":      "c_sethunger",
			"set_sanity":      "c_setsanity",
			"set_temperature": "c_settemperature",
		}[action]
		body = fmt.Sprintf("ThePlayer=__p %s(%s) ThePlayer=nil", fn, formatted)
	case "restore_vitals":
		body = "ThePlayer=__p c_sethealth(1) c_sethunger(1) c_setsanity(1) c_settemperature(25) c_setmoisture(0) ThePlayer=nil"
	case "set_godmode":
		enabled, ok := paramBool(params, "enabled")
		if !ok {
			return "", errors.New("missing enabled")
		}
		want := "false"
		if enabled {
			want = "true"
		}
		body = fmt.Sprintf(
			"if __p.components ~= nil and __p.components.health ~= nil and __p.components.health.invincible ~= %s then __p.components.health:SetInvincible(%s) end",
			want, want,
		)
	case "kill":
		body = `__p:PushEvent("death")`
	case "respawn":
		body = `__p:PushEvent("respawnfromghost")`
	case "despawn":
		quoted, err := escapeLuaString(kuID)
		if err != nil {
			return "", err
		}
		body = fmt.Sprintf("c_despawn(%s)", quoted)
	case "kick":
		quoted, err := escapeLuaString(kuID)
		if err != nil {
			return "", err
		}
		body = fmt.Sprintf("TheNet:Kick(%s)", quoted)
	case "teleport_to_player":
		target, ok := paramString(params, "targetKuId")
		if !ok || !validate.KuID(target) || strings.EqualFold(target, kuID) {
			return "", errors.New("invalid targetKuId")
		}
		quoted, err := escapeLuaString(target)
		if err != nil {
			return "", err
		}
		body = fmt.Sprintf("ThePlayer=__p c_goto(%s) ThePlayer=nil", quoted)
	case "goto_poi":
		poi, ok := paramString(params, "poi")
		if !ok || !isAllowedPoi(poi) {
			return "", errors.New("poi not allowed")
		}
		quoted, err := escapeLuaString(poi)
		if err != nil {
			return "", err
		}
		body = fmt.Sprintf("ThePlayer=__p c_gonext(%s) ThePlayer=nil", quoted)
	case "give_item":
		prefab, ok := paramString(params, "prefab")
		if !ok || !validate.Prefab(prefab) {
			return "", errors.New("invalid prefab")
		}
		amount := 1
		if raw, exists := params["amount"]; exists && raw != nil {
			value, ok := paramNumber(params, "amount")
			if !ok || math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) != value || value < 1 || value > 100 {
				return "", errors.New("invalid amount")
			}
			amount = int(value)
		}
		quoted, err := escapeLuaString(prefab)
		if err != nil {
			return "", err
		}
		body = fmt.Sprintf("ThePlayer=__p c_give(%s, %d) ThePlayer=nil", quoted, amount)
	case "give_items":
		items, err := paramItems(params)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		b.WriteString("ThePlayer=__p")
		for _, item := range items {
			quoted, err := escapeLuaString(item.Prefab)
			if err != nil {
				return "", err
			}
			if item.Amount < 1 || item.Amount > 100 {
				return "", errors.New("invalid amount")
			}
			fmt.Fprintf(&b, " c_give(%s, %d)", quoted, item.Amount)
		}
		b.WriteString(" ThePlayer=nil")
		body = b.String()
	case "drop_all":
		body = "if __p.components ~= nil and __p.components.inventory ~= nil then __p.components.inventory:DropEverything() end"
	case "grant_skill_xp":
		body = `local p=__p;local u=p.components and p.components.skilltreeupdater;if u then local defs=require("prefabs/skilltree_defs").SKILLTREE_DEFS[p.prefab];if defs then u:AddSkillXP(9999999) end end`
	case "reset_skill_tree":
		body = `local p=__p;local u=p.components and p.components.skilltreeupdater;if u then local defs=require("prefabs/skilltree_defs").SKILLTREE_DEFS[p.prefab];if defs then local attempts=50;while attempts>0 do local changed=false;for skill,data in pairs(defs) do if data.rpc_id and u:IsActivated(skill) then u:DeactivateSkill(skill);changed=true end end;if not changed then break end;attempts=attempts-1 end end end`
	case "repair_skill_sync":
		body = `local p=__p;local c=p.components and p.components.skilltreeupdater;if c and type(c.SendFromSkillTreeBlob)=="function" then c:SendFromSkillTreeBlob(p) end`
	case "set_wanda_age":
		age, ok := paramString(params, "age")
		if !ok || (age != "young" && age != "normal" && age != "old") {
			return "", errors.New("invalid age")
		}
		body = fmt.Sprintf(`local p=__p;local a=%s;local target=({young=.9,normal=.5,old=.1})[a];local c=p.components or {};local h,o=c.health,c.oldager;if p.prefab=="wanda" and not p:HasTag("playerghost") and h and o and p.sg and type(h.IsDead)=="function" and not h:IsDead() and type(o.StopDamageOverTime)=="function" and type(h.SetPercent)=="function" and type(h.GetMaxWithPenalty)=="function" and not o._taking_time_damage and ({young=true,normal=true,old=true})[p.age_state] and not p.sg:HasStateTag("nomorph") and not p.sg:HasStateTag("busy") and (o.damage_remaining or 0)==0 then local youngest,oldest=TUNING.WANDA_MIN_YEARS_OLD,TUNING.WANDA_MAX_YEARS_OLD;if target and type(youngest)=="number" and type(oldest)=="number" and h.maxhealth==oldest-youngest and h.maxhealth==TUNING.WANDA_OLDAGER and h:GetMaxWithPenalty()==h.maxhealth and ((target==.9 and target>=TUNING.WANDA_AGE_THRESHOLD_YOUNG) or (target==.5 and target>TUNING.WANDA_AGE_THRESHOLD_OLD and target<TUNING.WANDA_AGE_THRESHOLD_YOUNG) or (target==.1 and target<=TUNING.WANDA_AGE_THRESHOLD_OLD)) then h:SetPercent(target,false,"debug_key");local prev=o._taking_time_damage;local ok,e=pcall(o.StopDamageOverTime,o);o._taking_time_damage=prev end end`, luaFixedString(age))
	case "restore_woodie_human":
		body = `local p=__p;local c=p.components or {};local w=c.wereness;if p.prefab=="woodie" and not p:HasTag("playerghost") and w and type(w.SetPercent)=="function" and p:HasTag("wereplayer") and p.sg and not p.sg:HasStateTag("busy") and not p.sg:HasStateTag("nomorph") and not p.sg:HasStateTag("silentmorph") and not (c.rider and c.rider:IsRiding()) and not (p.GetCurrentPlatform and p:GetCurrentPlatform()) then w:SetPercent(0) end`
	case "set_wurt_form":
		form, ok := paramString(params, "form")
		if !ok || (form != "normal" && form != "royal") {
			return "", errors.New("invalid form")
		}
		royal := "false"
		if form == "royal" {
			royal = "true"
		}
		body = fmt.Sprintf(`local p=__p;local c=p.components or {};if p.prefab=="wurt" and not p:HasTag("playerghost") and c.health and c.hunger and c.sanity and c.skinner then local h,u,s=c.health,c.hunger,c.sanity;local hp,up,sp=h:GetPercent(),u:GetPercent(),s:GetPercent();local royal=%s;p.royal=royal and true or nil;p.overrideskinmode=royal and "powerup" or nil;p.overrideskinmodebuild=royal and "wurt_stage2" or nil;h:SetMaxHealth(royal and TUNING.WURT_HEALTH_KINGBONUS or TUNING.WURT_HEALTH);u:SetMax(royal and TUNING.WURT_HUNGER_KINGBONUS or TUNING.WURT_HUNGER);s:SetMax(royal and TUNING.WURT_SANITY_KINGBONUS or TUNING.WURT_SANITY);h:SetPercent(hp);u:SetPercent(up);s:SetPercent(sp);c.skinner:SetSkinMode(royal and "powerup" or "normal_skin",royal and "wurt_stage2" or "wurt") end`, royal)
	case "set_player_hunger_rate":
		mode, ok := paramString(params, "mode")
		if !ok || (mode != "set" && mode != "remove") {
			return "", errors.New("invalid mode")
		}
		multiplier := 1.0
		if raw, exists := params["multiplier"]; exists && raw != nil {
			value, ok := paramNumber(params, "multiplier")
			if !ok || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 5 {
				return "", errors.New("invalid multiplier")
			}
			multiplier = value
		}
		formatted, err := formatLuaNumber(multiplier)
		if err != nil {
			return "", err
		}
		body = fmt.Sprintf(`local p=__p;if not p:HasTag("playerghost") and p.components and p.components.health and not p.components.health:IsDead() then local h=p.components.hunger;local m=h and h.burnratemodifiers;local mods=require("util/sourcemodifierlist");if m and m._base==1 and m._fn==mods.multiply and m.SetModifier==mods.SetModifier and m.RemoveModifier==mods.RemoveModifier and m.Get==mods.Get then local src="dst-admin-go";local mode=%s;if mode=="remove" then m:RemoveModifier(src,"hunger");if p._dst_admin_hunger_owner then p:RemoveEventCallback("onremove",p._dst_admin_hunger_owner.onremove);p._dst_admin_hunger_owner=nil end else local val=%s;if not p._dst_admin_hunger_owner then local onremove=function()local entry=p._dst_admin_hunger_owner;if entry then entry.modifiers:RemoveModifier(src,"hunger");p._dst_admin_hunger_owner=nil end end;p:ListenForEvent("onremove",onremove);p._dst_admin_hunger_owner={modifiers=m,onremove=onremove} end;m:SetModifier(src,val,"hunger");p._dst_admin_hunger_owner.value=val end end end`, luaFixedString(mode), formatted)
	case "give_character_supplies":
		character, ok := paramString(params, "character")
		if !ok {
			return "", errors.New("missing character")
		}
		prefab, ok := paramString(params, "prefab")
		if !ok || !validate.Prefab(prefab) || !isCharacterSupplyAllowed(character, prefab) {
			return "", errors.New("invalid character supply")
		}
		count := 1
		if raw, exists := params["count"]; exists && raw != nil {
			value, ok := paramNumber(params, "count")
			if !ok || math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) != value || value < 1 || value > 40 {
				return "", errors.New("invalid count")
			}
			count = int(value)
		}
		body = fmt.Sprintf(`local p=__p;if p.prefab==%s and not p:HasTag("playerghost") and p.components and p.components.inventory then ThePlayer=p c_give(%s,%d) ThePlayer=nil end`, luaFixedString(character), luaFixedString(prefab), count)
	case "set_character_power":
		actionValue, ok := paramString(params, "action")
		if !ok || !characterPowerAllowed(actionValue) {
			return "", errors.New("invalid character power action")
		}
		powerBody, err := characterPowerBody(actionValue)
		if err != nil {
			return "", err
		}
		targetCharacter := characterPowerCharacter(actionValue)
		characterCheck := fmt.Sprintf("p.prefab==%s", luaFixedString(targetCharacter))
		if targetCharacter == "wilson|webber" {
			characterCheck = `(p.prefab=="wilson" or p.prefab=="webber")`
		}
		body = fmt.Sprintf(`local p=__p;if %s and not p:HasTag("playerghost") then %s end`, characterCheck, powerBody)
	default:
		return "", fmt.Errorf("no lua template for action: %s", action)
	}
	return wrapTarget(kuID, marker, body)
}
