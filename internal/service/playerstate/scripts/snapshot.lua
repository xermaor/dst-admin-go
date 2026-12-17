local rid="__REQUEST_ID__"

local function esc(s)
    local o = {}
    s = tostring(s)
    for i = 1, #s do
        local b = string.byte(s, i)
        local c = string.char(b)
        if c == '"' then
            o[#o + 1] = '\\"'
        elseif c == '\\' then
            o[#o + 1] = '\\\\'
        elseif b == 10 then
            o[#o + 1] = '\\n'
        elseif b == 13 then
            o[#o + 1] = '\\r'
        elseif b == 9 then
            o[#o + 1] = '\\t'
        elseif b < 32 then
            o[#o + 1] = string.format('\\u%04x', b)
        else
            o[#o + 1] = c
        end
    end
    return '"' .. table.concat(o) .. '"'
end

local function jstr(v)
    if v == nil then
        return 'null'
    end
    return esc(v)
end

local function jnum(v, d)
    if v == nil then
        v = d
    end
    if type(v) == 'number' and v == v and v ~= math.huge and v ~= -math.huge then
        return tostring(v)
    end
    return 'null'
end

local function jbool(v)
    if v == true then
        return 'true'
    end
    return 'false'
end

local function pair(k, v)
    return '"' .. k .. '":' .. v
end

local function arr(t)
    return '[' .. table.concat(t, ',') .. ']'
end

local function obj(t)
    return '{' .. table.concat(t, ',') .. '}'
end

local function safe(fn, d)
    local ok, v = pcall(fn)
    if ok and v ~= nil then
        return v
    end
    return d
end

local function component(p, name)
    return safe(function()
        return p.components[name]
    end, nil)
end

local function field_state(fields, name, availability, reason)
    fields[name] = { availability = availability, reason = reason }
end

local function fields_json(fields)
    local keys = {}
    for k in pairs(fields) do
        keys[#keys + 1] = k
    end
    table.sort(keys)
    local parts = {}
    for _, k in ipairs(keys) do
        local state = fields[k]
        local state_parts = { pair('availability', jstr(state.availability)) }
        if state.reason ~= nil then
            state_parts[#state_parts + 1] = pair('reason', jstr(state.reason))
        end
        parts[#parts + 1] = pair(k, obj(state_parts))
    end
    return obj(parts)
end

local function null_vital()
    return obj({
        pair('current', 'null'),
        pair('max', 'null'),
        pair('percent', 'null'),
    })
end

local function vital_json(fields, name, comp, cur_key, max_key)
    if type(comp) ~= 'table' then
        field_state(fields, name, 'unavailable', 'COMPONENT_NOT_FOUND')
        return null_vital(), nil, nil
    end
    local cur = safe(function()
        local v = comp[cur_key]
        if type(v) == 'number' then
            return v
        end
    end, nil)
    local max = safe(function()
        local v = comp[max_key]
        if type(v) == 'number' then
            return v
        end
    end, nil)
    if cur == nil or max == nil then
        field_state(fields, name, 'unavailable', 'FIELD_UNAVAILABLE')
        return null_vital(), nil, nil
    end
    local percent = nil
    if max > 0 then
        percent = math.floor(cur / max * 100 + 0.5)
        field_state(fields, name, 'known', nil)
    else
        field_state(fields, name, 'value_only', 'MAX_UNAVAILABLE')
    end
    return obj({
        pair('current', jnum(cur)),
        pair('max', jnum(max)),
        pair('percent', jnum(percent)),
    }), cur, max
end

local function numeric_field(comp, reader)
    if type(comp) ~= 'table' then
        return nil, 'COMPONENT_NOT_FOUND'
    end
    local ok, v = pcall(reader)
    if ok and type(v) == 'number' and v == v and v ~= math.huge and v ~= -math.huge then
        return v, nil
    end
    return nil, 'FIELD_UNAVAILABLE'
end

local function equip(p, slot, comp)
    if type(comp) ~= 'table' then
        return ''
    end
    return safe(function()
        local it = comp:GetEquippedItem(slot)
        if it and it.prefab then
            return tostring(it.prefab)
        end
        return ''
    end, '')
end

local function payload()
    local SLOT_HANDS = (EQUIPSLOTS and EQUIPSLOTS.HANDS) or 'hands'
    local SLOT_HEAD = (EQUIPSLOTS and EQUIPSLOTS.HEAD) or 'head'
    local SLOT_BODY = (EQUIPSLOTS and EQUIPSLOTS.BODY) or 'body'

    local steam = {}
    pcall(function()
        if TheNet and TheNet.GetClientTable then
            for _, c in ipairs(TheNet:GetClientTable()) do
                if c.name and c.userid then
                    local sid = tostring(c.userid)
                    if sid:sub(1, 3) == 'OU_' then
                        sid = sid:sub(4)
                    end
                    steam[c.name] = sid
                end
            end
        end
    end)

    local ws = (TheWorld and TheWorld.state) or {}
    local isCave = safe(function()
        return TheWorld:HasTag('cave')
    end, false)
    local worldDay = 1
    pcall(function()
        if type(ws.cycles) == 'number' then
            worldDay = math.floor(ws.cycles) + 1
        end
    end)

    local players = {}
    for _, p in ipairs(AllPlayers) do
        local ku = safe(function() return p.userid end, '')
        local name = safe(function() return p.name end, '')
        if name == '' then
            name = ku
        end
        local prefab = safe(function() return p.prefab end, '')
        local fields = {}

        local h = component(p, 'health')
        local health_json, hc, hm = vital_json(fields, 'health', h, 'currenthealth', 'maxhealth')
        local hu = component(p, 'hunger')
        local hunger_json, uc, um = vital_json(fields, 'hunger', hu, 'current', 'max')
        local sa = component(p, 'sanity')
        local sanity_json, sc, sm = vital_json(fields, 'sanity', sa, 'current', 'max')
        local _ = hm

        local day = worldDay
        local pd = safe(function()
            return math.floor(p.components.age:GetAgeInDays()) + 1
        end, nil)
        if pd and pd > 0 then
            day = pd
        end

        local temp = nil
        local temp_comp = component(p, 'temperature')
        local temp_value, temp_reason = numeric_field(temp_comp, function()
            return temp_comp.current
        end)
        if temp_reason == nil then
            temp = temp_value
            field_state(fields, 'temperature', 'known', nil)
        else
            field_state(fields, 'temperature', 'unavailable', temp_reason)
        end

        local moisture = nil
        local moisture_comp = component(p, 'moisture')
        local moisture_value, moisture_reason = numeric_field(moisture_comp, function()
            return moisture_comp:GetMoisture()
        end)
        if moisture_reason == nil then
            moisture = moisture_value
            field_state(fields, 'moisture', 'known', nil)
        else
            field_state(fields, 'moisture', 'unavailable', moisture_reason)
        end

        local ghost = safe(function() return p:HasTag('playerghost') end, false)
        local invinc = type(h) == 'table' and safe(function() return h.invincible == true end, false) or false

        local x, z = 0, 0
        local pos = safe(function()
            local a, _, c = p.Transform:GetWorldPosition()
            if type(a) == 'number' and type(c) == 'number' then
                return { a, c }
            end
            return nil
        end, nil)
        if pos then
            x = pos[1] or 0
            z = pos[2] or 0
            field_state(fields, 'position', 'known', nil)
        else
            field_state(fields, 'position', 'unavailable', 'TRANSFORM_UNAVAILABLE')
        end

        local inv = component(p, 'inventory')
        local items = 0
        local bp = 0
        if type(inv) == 'table' then
            field_state(fields, 'inventory', 'known', nil)
            field_state(fields, 'equipment', 'known', nil)
            safe(function()
                if inv.itemslots then
                    for i = 1, #inv.itemslots do
                        if inv.itemslots[i] then
                            items = items + 1
                        end
                    end
                end
                local body = inv:GetEquippedItem(SLOT_BODY)
                if body and body.components and body.components.container then
                    local c = body.components.container
                    if c.slots then
                        for i = 1, #c.slots do
                            if c.slots[i] then
                                bp = bp + 1
                            end
                        end
                    end
                end
            end)
        else
            field_state(fields, 'inventory', 'unavailable', 'COMPONENT_NOT_FOUND')
            field_state(fields, 'equipment', 'unavailable', 'COMPONENT_NOT_FOUND')
        end

        local hand = equip(p, SLOT_HANDS, inv)
        local head = equip(p, SLOT_HEAD, inv)
        local body = equip(p, SLOT_BODY, inv)
        local sid = steam[name] or ''

        local gameplay_state = 'unknown'
        if ghost then
            gameplay_state = 'ghost'
        elseif hc ~= nil and hc <= 0 then
            gameplay_state = 'dead'
        elseif hc ~= nil then
            gameplay_state = 'active'
        end

        local player_fields = {
            pair('kuId', jstr(ku)),
            pair('steamId', jstr(sid)),
            pair('name', jstr(name)),
            pair('prefab', jstr(prefab)),
            pair('day', jnum(day, 1)),
            pair('health', health_json),
            pair('hunger', hunger_json),
            pair('sanity', sanity_json),
            pair('temperature', jnum(temp)),
            pair('moisture', jnum(moisture)),
            pair('isGhost', jbool(ghost)),
            pair('isInvincible', jbool(invinc)),
            pair('gameplayState', jstr(gameplay_state)),
            pair('fields', fields_json(fields)),
            pair('position', obj({
                pair('x', jnum(x, 0)),
                pair('z', jnum(z, 0)),
            })),
            pair('equipment', obj({
                pair('hand', jstr(hand)),
                pair('head', jstr(head)),
                pair('body', jstr(body)),
            })),
            pair('inventorySummary', obj({
                pair('items', jnum(items, 0)),
                pair('backpackItems', jnum(bp, 0)),
            })),
            pair('roles', '[]'),
            pair('sessionStartedAt', 'null'),
        }
        players[#players + 1] = obj(player_fields)
    end

    local world = obj({
        pair('day', jnum(worldDay, 0)),
        pair('time', jnum(ws.time, 0)),
        pair('timeInPhase', jnum(ws.timeinphase, 0)),
        pair('phase', jstr(isCave and ws.cavephase or ws.phase)),
        pair('isCave', jbool(isCave)),
        pair('season', jstr(ws.season)),
        pair('elapsedDaysInSeason', jnum(ws.elapseddaysinseason, 0)),
        pair('remainingDaysInSeason', jnum(ws.remainingdaysinseason, 0)),
        pair('seasonProgress', jnum(ws.seasonprogress, 0)),
        pair('moonPhase', jstr(isCave and ws.cavemoonphase or ws.moonphase)),
        pair('isWaxingMoon', jbool(ws.iswaxingmoon)),
        pair('isFullMoon', jbool(ws.isfullmoon)),
        pair('isNewMoon', jbool(ws.isnewmoon)),
        pair('temperature', jnum(ws.temperature, 0)),
        pair('moisture', jnum(ws.moisture, 0)),
        pair('wetness', jnum(ws.wetness, 0)),
        pair('precipitation', jstr(ws.precipitation)),
        pair('isRaining', jbool(ws.israining)),
        pair('isSnowing', jbool(ws.issnowing)),
        pair('isLunarHailing', jbool(ws.islunarhailing)),
        pair('isAcidRaining', jbool(ws.isacidraining)),
        pair('snowLevel', jnum(ws.snowlevel, 0)),
        pair('isSnowCovered', jbool(ws.issnowcovered)),
        pair('isAlterAwake', jbool(ws.isalterawake)),
        pair('nightmarePhase', jstr(ws.nightmarephase)),
    })

    return obj({
        pair('schemaVersion', '1'),
        pair('world', world),
        pair('players', arr(players)),
    })
end

local ok, res = pcall(payload)
if not ok then
    res = obj({
        pair('schemaVersion', '1'),
        pair('error', esc(tostring(res))),
    })
end
print('@@DSTADMIN@@' .. rid .. '@@' .. res .. '@@END@@')
