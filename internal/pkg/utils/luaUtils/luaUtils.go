package luaUtils

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	lua "github.com/yuin/gopher-lua"
)

const MaxScriptSize = 2 << 20 // 2 MiB

type Clock struct {
	TotalTimeInPhase     int     `lua:"totaltimeinphase"`
	Cycles               int     `lua:"cycles"`
	Phase                string  `lua:"phase"`
	RemainingTimeInPhase float64 `lua:"remainingtimeinphase"`
	MooomPhaseCycle      int     `lua:"mooomphasecycle"`
	Segs                 Segs    `lua:"segs"`
}

type Segs struct {
	Night int `lua:"night"`
	Day   int `lua:"day"`
	Dusk  int `lua:"dusk"`
}

type IsRandom struct {
	Summer bool `lua:"summer"`
	Autumn bool `lua:"autumn"`
	Spring bool `lua:"spring"`
	Winter bool `lua:"winter"`
}

type Lengths struct {
	Summer int `lua:"summer"`
	Autumn int `lua:"autumn"`
	Spring int `lua:"spring"`
	Winter int `lua:"winter"`
}

type Seasons struct {
	Premode               bool                   `lua:"premode"`
	Season                string                 `lua:"season"`
	ElapsedDaysInSeason   int                    `lua:"elapseddaysinseason"`
	IsRandom              IsRandom               `lua:"israndom"`
	Lengths               Lengths                `lua:"lengths"`
	RemainingDaysInSeason int                    `lua:"remainingdaysinseason"`
	Mode                  string                 `lua:"mode"`
	TotalDaysInSeason     int                    `lua:"totaldaysinseason"`
	Segs                  map[string]interface{} `lua:"segs"`
}

type Data struct {
	Clock   Clock   `lua:"clock"`
	Seasons Seasons `lua:"seasons"`
}

// NewSandboxedState creates a Lua state that does not load os/io/package/debug
// libraries and removes code-loading helpers from the base library. The state
// is bounded by timeout and stack size, so untrusted modinfo.lua or save meta
// scripts cannot execute host commands or loop forever.
func NewSandboxedState(timeout time.Duration) (*lua.LState, context.CancelFunc) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	L := lua.NewState(lua.Options{
		SkipOpenLibs:  true,
		CallStackSize: 120,
		RegistrySize:  1024 * 20,
	})
	libs := []struct {
		name string
		fn   lua.LGFunction
	}{
		{name: "base", fn: lua.OpenBase},
		{name: "table", fn: lua.OpenTable},
		{name: "string", fn: lua.OpenString},
		{name: "math", fn: lua.OpenMath},
	}
	for _, lib := range libs {
		L.Push(L.NewFunction(lib.fn))
		L.Push(lua.LString(lib.name))
		L.Call(1, 0)
	}
	for _, name := range []string{"dofile", "loadfile", "load", "loadstring", "require", "collectgarbage", "print", "module"} {
		L.SetGlobal(name, lua.LNil)
	}
	L.SetContext(ctx)
	return L, cancel
}

func checkScriptSize(script string) error {
	if len(script) > MaxScriptSize {
		return errors.New("Lua 脚本超过大小限制")
	}
	return nil
}

func mapTableToStruct(table *lua.LTable, v reflect.Value) error {
	t := v.Type()
	for i := range t.NumField() {
		fieldType := t.Field(i)
		tag := fieldType.Tag.Get("lua")
		if tag == "" {
			continue
		}
		if !v.Field(i).CanSet() {
			continue
		}
		value := table.RawGetString(tag)
		if value == lua.LNil {
			continue
		}
		fieldValue := v.Field(i)
		switch fieldValue.Kind() {
		case reflect.Struct:
			sub, ok := value.(*lua.LTable)
			if !ok {
				return fmt.Errorf("字段 %s 需要 Lua table", tag)
			}
			if err := mapTableToStruct(sub, fieldValue); err != nil {
				return err
			}
		default:
			if err := luaValueToValue(value, fieldValue); err != nil {
				return err
			}
		}
	}
	return nil
}

func luaValueToValue(lv lua.LValue, v reflect.Value) error {
	if v.Kind() == reflect.Interface {
		value, ok := luaToAny(lv)
		if !ok {
			return fmt.Errorf("不支持的 Lua 值类型: %s", lv.Type().String())
		}
		if value == nil {
			v.Set(reflect.Zero(v.Type()))
		} else {
			v.Set(reflect.ValueOf(value))
		}
		return nil
	}
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if lv.Type() != lua.LTNumber {
			return fmt.Errorf("需要数字，实际为 %s", lv.Type().String())
		}
		v.SetInt(int64(lv.(lua.LNumber)))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if lv.Type() != lua.LTNumber {
			return fmt.Errorf("需要数字，实际为 %s", lv.Type().String())
		}
		v.SetUint(uint64(lv.(lua.LNumber)))
	case reflect.Float32, reflect.Float64:
		if lv.Type() != lua.LTNumber {
			return fmt.Errorf("需要数字，实际为 %s", lv.Type().String())
		}
		v.SetFloat(float64(lv.(lua.LNumber)))
	case reflect.Bool:
		if lv.Type() != lua.LTBool {
			return fmt.Errorf("需要布尔值，实际为 %s", lv.Type().String())
		}
		v.SetBool(bool(lv.(lua.LBool)))
	case reflect.String:
		if lv.Type() != lua.LTString {
			return fmt.Errorf("需要字符串，实际为 %s", lv.Type().String())
		}
		v.SetString(string(lv.(lua.LString)))
	case reflect.Map:
		if lv.Type() != lua.LTTable {
			return fmt.Errorf("需要 Lua table，实际为 %s", lv.Type().String())
		}
		table := lv.(*lua.LTable)
		mapType := v.Type()
		if v.IsNil() {
			v.Set(reflect.MakeMap(mapType))
		}
		var firstErr error
		table.ForEach(func(key, value lua.LValue) {
			if firstErr != nil {
				return
			}
			mapKey := reflect.New(mapType.Key()).Elem()
			if err := luaValueToValue(key, mapKey); err != nil {
				firstErr = err
				return
			}
			mapValue := reflect.New(mapType.Elem()).Elem()
			if err := luaValueToValue(value, mapValue); err != nil {
				firstErr = err
				return
			}
			v.SetMapIndex(mapKey, mapValue)
		})
		return firstErr
	default:
		return fmt.Errorf("不支持的字段类型: %v", v.Kind())
	}
	return nil
}

func luaToAny(lv lua.LValue) (interface{}, bool) {
	switch lv.Type() {
	case lua.LTNil:
		return nil, true
	case lua.LTBool:
		return bool(lv.(lua.LBool)), true
	case lua.LTNumber:
		return float64(lv.(lua.LNumber)), true
	case lua.LTString:
		return string(lv.(lua.LString)), true
	case lua.LTTable:
		return luaTableToMap(lv.(*lua.LTable)), true
	default:
		return nil, false
	}
}

func luaTableToMap(table *lua.LTable) map[string]interface{} {
	m := make(map[string]interface{})
	table.ForEach(func(key, value lua.LValue) {
		m[key.String()] = luaTableToMapValue(value)
	})
	return m
}

func luaTableToMapValue(value lua.LValue) interface{} {
	switch value.Type() {
	case lua.LTTable:
		return luaTableToMap(value.(*lua.LTable))
	case lua.LTNumber:
		return float64(value.(lua.LNumber))
	case lua.LTString:
		return string(value.(lua.LString))
	case lua.LTBool:
		return bool(value.(lua.LBool))
	case lua.LTNil:
		return nil
	default:
		return value.String()
	}
}

func LuaTable2Map(script string) (map[string]interface{}, error) {
	if err := checkScriptSize(script); err != nil {
		return nil, err
	}
	L, cancel := NewSandboxedState(2 * time.Second)
	defer cancel()
	defer L.Close()

	if err := L.DoString(script); err != nil {
		return nil, err
	}
	value := L.Get(-1)
	L.Pop(1)
	table, ok := value.(*lua.LTable)
	if !ok {
		return nil, errors.New("Lua 脚本返回值不是 table")
	}
	return luaTableToMap(table), nil
}

func LuaTable2Struct(script string, v reflect.Value) error {
	if err := checkScriptSize(script); err != nil {
		return err
	}
	if !v.IsValid() || v.Kind() != reflect.Ptr || v.IsNil() {
		return errors.New("目标必须是非空结构体指针")
	}
	L, cancel := NewSandboxedState(2 * time.Second)
	defer cancel()
	defer L.Close()

	if err := L.DoString(script); err != nil {
		return err
	}
	value := L.Get(-1)
	L.Pop(1)
	table, ok := value.(*lua.LTable)
	if !ok {
		return errors.New("Lua 脚本返回值不是 table")
	}
	return mapTableToStruct(table, v.Elem())
}
