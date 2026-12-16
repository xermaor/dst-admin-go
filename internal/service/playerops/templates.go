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
	maxCommandRunes = 1024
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
	case "reset_skill_tree":
		body = `ThePlayer=__p require("debugcommands") d_resetskilltree() ThePlayer=nil`
	default:
		return "", fmt.Errorf("no lua template for action: %s", action)
	}
	return wrapTarget(kuID, marker, body)
}
