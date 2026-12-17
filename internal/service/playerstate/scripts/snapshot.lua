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

local function pct(cur, max)
    if type(cur) == 'number' and type(max) == 'number' and max > 0 then
        return math.floor(cur / max * 100 + 0.5)
    end
    return 0
end

local function equip(p, slot)
    return safe(function()
        local inv = p.components.inventory
        if not inv then
            return ''
        end
        local it = inv:GetEquippedItem(slot)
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

        local h = p.components and p.components.health
        local hc = h and safe(function() return h.currenthealth end, 0) or 0
        local hm = h and safe(function() return h.maxhealth end, 0) or 0
        local hu = p.components and p.components.hunger
        local uc = hu and safe(function() return hu.current end, 0) or 0
        local um = hu and safe(function() return hu.max end, 0) or 0
        local sa = p.components and p.components.sanity
        local sc = sa and safe(function() return sa.current end, 0) or 0
        local sm = sa and safe(function() return sa.max end, 0) or 0

        local day = worldDay
        local pd = safe(function()
            return math.floor(p.components.age:GetAgeInDays()) + 1
        end, nil)
        if pd and pd > 0 then
            day = pd
        end

        local temp = safe(function() return p.components.temperature.current end, 0)
        local moist = safe(function() return p.components.moisture:GetMoisture() end, 0)
        local ghost = safe(function() return p:HasTag('playerghost') end, false)
        local invinc = h and safe(function() return h.invincible == true end, false) or false

        local x, z = 0, 0
        local pos = safe(function()
            local a, _, c = p.Transform:GetWorldPosition()
            return { a, c }
        end, nil)
        if pos then
            x = pos[1] or 0
            z = pos[2] or 0
        end

        local items = 0
        local bp = 0
        safe(function()
            local inv = p.components.inventory
            if not inv then
                return
            end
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

        local hand = equip(p, SLOT_HANDS)
        local head = equip(p, SLOT_HEAD)
        local body = equip(p, SLOT_BODY)
        local sid = steam[name] or ''

        local fields = {
            pair('kuId', jstr(ku)),
            pair('steamId', jstr(sid)),
            pair('name', jstr(name)),
            pair('prefab', jstr(prefab)),
            pair('day', jnum(day, 1)),
            pair('health', obj({
                pair('current', jnum(hc, 0)),
                pair('max', jnum(hm, 0)),
                pair('percent', jnum(pct(hc, hm), 0)),
            })),
            pair('hunger', obj({
                pair('current', jnum(uc, 0)),
                pair('max', jnum(um, 0)),
                pair('percent', jnum(pct(uc, um), 0)),
            })),
            pair('sanity', obj({
                pair('current', jnum(sc, 0)),
                pair('max', jnum(sm, 0)),
                pair('percent', jnum(pct(sc, sm), 0)),
            })),
            pair('temperature', jnum(temp, 0)),
            pair('moisture', jnum(moist, 0)),
            pair('isGhost', jbool(ghost)),
            pair('isInvincible', jbool(invinc)),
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
        players[#players + 1] = obj(fields)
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
