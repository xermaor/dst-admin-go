local rid="__REQUEST_ID__"
local target_uid=__USER_ID__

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

local function jnum(v)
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

local function field(o, k)
    if type(o) ~= 'table' then
        return nil
    end
    local v = rawget(o, k)
    if v ~= nil then
        return v
    end
    local props = rawget(o, '_')
    local prop = type(props) == 'table' and rawget(props, k) or nil
    if type(prop) == 'table' then
        return rawget(prop, 1)
    end
    return nil
end

local function num(v)
    if type(v) == 'number' and v == v and v ~= math.huge and v ~= -math.huge then
        return v
    end
    return nil
end

local function truncate(s, limit)
    if type(s) ~= 'string' then
        return s
    end
    if #s <= limit then
        return s
    end
    local cut = limit
    while cut > 0 do
        local b = string.byte(s, cut)
        if b < 128 or b >= 192 then
            break
        end
        cut = cut - 1
    end
    if cut <= 0 then
        cut = limit
    end
    return string.sub(s, 1, cut)
end

local function metric_json(value, maximum, unit)
    local cur = num(value)
    local max = num(maximum)
    local ratio = nil
    local availability = 'unknown'
    local reason = nil
    if cur ~= nil and max ~= nil and max > 0 then
        local r = cur / max
        if r >= 0 and r <= 1 then
            ratio = r
            availability = 'known'
        else
            reason = 'OUT_OF_RANGE'
        end
    elseif cur ~= nil then
        availability = 'value_only'
    end
    local parts = {
        pair('value', jnum(cur)),
        pair('maximum', jnum(max)),
        pair('ratio', jnum(ratio)),
        pair('unit', jstr(unit)),
        pair('availability', jstr(availability)),
    }
    if reason ~= nil then
        parts[#parts + 1] = pair('reason', jstr(reason))
    end
    return obj(parts)
end

local function payload()
    local players = rawget(_G, 'AllPlayers')
    if type(players) ~= 'table' then
        return obj({
            pair('schemaVersion', '1'),
            pair('error', jstr('PLAYERS_UNAVAILABLE')),
        })
    end
    local player = nil
    for i = 1, 256 do
        local p = rawget(players, i)
        if p == nil then
            break
        end
        if field(p, 'userid') == target_uid then
            player = p
            break
        end
    end
    if player == nil then
        return obj({
            pair('schemaVersion', '1'),
            pair('error', jstr('PLAYER_NOT_FOUND')),
        })
    end
    if field(player, 'migration') ~= nil then
        return obj({
            pair('schemaVersion', '1'),
            pair('error', jstr('PLAYER_LOCATION_UNCERTAIN')),
        })
    end
    local components = field(player, 'components')
    local inventory = field(components, 'inventory')
    if type(inventory) ~= 'table' then
        return obj({
            pair('schemaVersion', '1'),
            pair('error', jstr('PLAYER_NOT_READY')),
        })
    end

    local limits = {}
    local seen_limit = {}
    local output_status = 'complete'
    local function partial(reason)
        output_status = 'partial'
        if not seen_limit[reason] then
            seen_limit[reason] = true
            limits[#limits + 1] = reason
        end
    end

    local seen = {}
    local nodes = 0
    local checks = 0
    local bytes = 0
    local deadline = os.clock() + 0.005
    local function budget(force)
        checks = checks + 1
        if checks > 4096 then
            partial('WORK_LIMIT')
            return false
        end
        if (force or checks % 32 == 0) and os.clock() >= deadline then
            partial('TIME_LIMIT')
            return false
        end
        return true
    end

    local item_json

    local function metric_parts(data)
        local parts = {}
        local specs = {
            { 'perishable', 'perishable', 'perishremainingtime', 'perishtime', 'seconds' },
            { 'fuel', 'fueled', 'fuel', 'fueltotal', 'fuel' },
            { 'condition', 'armor', 'condition', 'condition', 'condition' },
            { 'uses', 'finiteuses', 'uses', 'maxuses', 'uses' },
        }
        for _, spec in ipairs(specs) do
            local tbl = field(data, spec[2])
            if type(tbl) == 'table' then
                local cur = num(field(tbl, spec[3]))
                local max = num(field(tbl, spec[4]))
                if cur ~= nil then
                    parts[#parts + 1] = pair(spec[1], metric_json(cur, max, spec[5]))
                end
            end
        end
        table.sort(parts)
        return parts
    end

    local function contains_ref(tbl, target, depth)
        if depth > 4 or type(tbl) ~= 'table' then
            return false
        end
        for k, v in next, tbl do
            if v == target then
                return true
            end
            if type(v) == 'table' and (type(k) == 'string') and contains_ref(v, target, depth + 1) then
                return true
            end
        end
        return false
    end

    local function slots(values, path, depth)
        local list = {}
        if type(values) ~= 'table' then
            return list
        end
        local keys = {}
        for key in next, values do
            if not budget() then
                break
            end
            if #keys >= 512 then
                partial('SLOT_LIMIT')
                break
            end
            if (type(key) == 'number' and num(key) ~= nil) or (type(key) == 'string' and #key <= 64) then
                keys[#keys + 1] = key
            else
                partial('INVALID_SLOT')
            end
        end
        table.sort(keys, function(a, b)
            if type(a) == 'number' and type(b) == 'number' then
                return a < b
            end
            return tostring(a) < tostring(b)
        end)
        for _, key in ipairs(keys) do
            if not budget() then
                break
            end
            local node = item_json(rawget(values, key), path .. '/' .. tostring(key), depth)
            if node ~= nil then
                node.slot = tostring(key)
                list[#list + 1] = node
            end
        end
        return list
    end

    local function item_name(prefab)
        local strings = rawget(_G, 'STRINGS')
        local names = type(strings) == 'table' and rawget(strings, 'NAMES') or nil
        if type(names) == 'table' then
            local candidate = rawget(names, string.upper(prefab))
            if type(candidate) == 'string' and candidate ~= '' then
                return candidate, 'game_strings'
            end
        end
        return prefab, 'prefab'
    end

    local function item_build(value, path, depth)
        if not budget(checks == 0) then
            return nil
        end
        if depth > 6 then
            partial('DEPTH_LIMIT')
            return nil
        end
        if nodes >= 512 then
            partial('ITEM_LIMIT')
            return nil
        end
        if type(value) ~= 'table' then
            partial('INVALID_ITEM')
            return nil
        end
        if seen[value] then
            partial('REPEATED_REFERENCE')
            return nil
        end
        local prefab = field(value, 'prefab')
        if type(prefab) ~= 'string' or prefab == '' or #prefab > 128 then
            partial('INVALID_PREFAB')
            return nil
        end
        seen[value] = true
        nodes = nodes + 1
        bytes = bytes + #prefab + #path + 64
        if bytes > 160 * 1024 then
            partial('BYTE_LIMIT')
            return nil
        end
        local data = field(value, 'components')
        local name, name_source = item_name(prefab)
        local node = {
            nodeId = path,
            prefab = prefab,
            name = truncate(name, 256),
            nameSource = name_source,
            count = 1,
            metrics = {},
            contents = {},
            warnings = {},
        }
        local stack = field(data, 'stackable')
        if type(stack) ~= 'table' then
            stack = field(value, 'stackable')
        end
        if type(stack) == 'table' then
            local count = num(field(stack, 'stacksize'))
            if count ~= nil and count >= 1 then
                node.count = count
            else
                node.count = nil
                node.warnings[#node.warnings + 1] = 'INVALID_COUNT'
                partial('INVALID_COUNT')
            end
        end
        node.metrics = metric_parts(data)

        local container = field(data, 'container')
        if type(container) ~= 'table' then
            container = field(value, 'container')
        end
        if type(container) == 'table' then
            node.containerKind = 'container'
            local count_slots = num(field(container, 'numslots'))
            if count_slots ~= nil and count_slots >= 0 and count_slots <= 4096 and count_slots == math.floor(count_slots) then
                node.slotCount = count_slots
            end
            local container_slots = field(container, 'slots')
            if type(container_slots) == 'table' then
                node.contents = slots(container_slots, path .. '/container', depth + 1)
            else
                node.warnings[#node.warnings + 1] = 'CONTAINER_SLOTS_UNAVAILABLE'
                partial('CONTENTS_UNREAD')
            end
        end
        local bundle = field(data, 'unwrappable')
        if type(bundle) == 'table' then
            if node.containerKind == nil then
                node.containerKind = 'bundle'
            end
            local bundle_slots = field(bundle, 'items')
            if type(bundle_slots) ~= 'table' then
                bundle_slots = field(bundle, 'slots')
            end
            if type(bundle_slots) == 'table' then
                local more = slots(bundle_slots, path .. '/bundle', depth + 1)
                for _, child in ipairs(more) do
                    node.contents[#node.contents + 1] = child
                end
            else
                node.warnings[#node.warnings + 1] = 'BUNDLE_ITEMS_UNAVAILABLE'
                partial('CONTENTS_UNREAD')
            end
        end
        local holder = field(data, 'inventoryitemholder')
        if type(holder) == 'table' then
            if node.containerKind == nil then
                node.containerKind = 'holder'
            end
            local held = field(holder, 'item')
            if type(held) == 'table' and not contains_ref(holder, value, 0) then
                local child = item_build(held, path .. '/holder', depth + 1)
                if child ~= nil then
                    child.slot = 'holder'
                    node.contents[#node.contents + 1] = child
                end
            else
                node.warnings[#node.warnings + 1] = 'HOLDER_ITEM_UNAVAILABLE'
                partial('CONTENTS_UNREAD')
            end
        end
        return node
    end

    item_json = item_build

    local node_json

    local function list_json(list)
        local out = {}
        for _, node in ipairs(list) do
            out[#out + 1] = node_json(node)
        end
        return arr(out)
    end

    node_json = function(node)
        local parts = {
            pair('nodeId', jstr(node.nodeId)),
            pair('slot', jstr(node.slot or '')),
            pair('prefab', jstr(node.prefab)),
            pair('name', jstr(node.name)),
            pair('nameSource', jstr(node.nameSource)),
            pair('count', jnum(node.count)),
            pair('recordSource', jstr('live')),
        }
        if node.metrics and #node.metrics > 0 then
            parts[#parts + 1] = pair('metrics', obj(node.metrics))
        end
        if node.containerKind ~= nil then
            parts[#parts + 1] = pair('containerKind', jstr(node.containerKind))
        end
        if node.slotCount ~= nil then
            parts[#parts + 1] = pair('slotCount', jnum(node.slotCount))
        end
        if node.contents and #node.contents > 0 then
            local contents = {}
            for _, child in ipairs(node.contents) do
                contents[#contents + 1] = node_json(child)
            end
            parts[#parts + 1] = pair('contents', arr(contents))
        end
        if node.warnings and #node.warnings > 0 then
            local warnings = {}
            for _, warning in ipairs(node.warnings) do
                warnings[#warnings + 1] = jstr(warning)
            end
            parts[#parts + 1] = pair('warnings', arr(warnings))
        end
        return obj(parts)
    end

    local equipment = slots(field(inventory, 'equipslots'), 'equipment', 0)
    local items = slots(field(inventory, 'itemslots'), 'inventory', 0)
    local active = nil
    local active_raw = field(inventory, 'activeitem')
    if active_raw ~= nil then
        active = item_build(active_raw, 'active', 0)
        if active ~= nil then
            active.slot = 'active'
        end
    end
    if type(field(inventory, 'equipslots')) ~= 'table' or type(field(inventory, 'itemslots')) ~= 'table' then
        partial('ROOT_SECTION_UNAVAILABLE')
    end
    local slot_count = num(field(inventory, 'maxslots'))
    if slot_count ~= nil and (slot_count < 0 or slot_count > 4096 or slot_count ~= math.floor(slot_count)) then
        slot_count = nil
    end
    local session = ''
    pcall(function()
        if TheNet and TheNet.GetSessionIdentifier then
            session = TheNet.GetSessionIdentifier(TheNet) or ''
        end
    end)
    local prefab = field(player, 'prefab')
    if type(prefab) ~= 'string' then
        prefab = nil
    end
    local empty = output_status == 'complete' and #equipment == 0 and #items == 0 and active == nil
    local limit_parts = {}
    for _, limit in ipairs(limits) do
        limit_parts[#limit_parts + 1] = jstr(limit)
    end
    return obj({
        pair('schemaVersion', '1'),
        pair('playerId', jstr(target_uid)),
        pair('source', jstr('live')),
        pair('status', jstr(output_status)),
        pair('coverage', jstr('standard_components')),
        pair('empty', jbool(empty)),
        pair('character', jstr(prefab)),
        pair('sessionId', jstr(session)),
        pair('slotCount', jnum(slot_count)),
        pair('equipment', list_json(equipment)),
        pair('inventory', list_json(items)),
        pair('activeItem', active ~= nil and node_json(active) or 'null'),
        pair('warnings', '[]'),
        pair('limitsReached', arr(limit_parts)),
    })
end

local ok, res = pcall(payload)
if not ok then
    res = obj({
        pair('schemaVersion', '1'),
        pair('error', jstr('LUA_ERROR')),
        pair('message', jstr(tostring(res))),
    })
end
print('@@DSTADMIN@@' .. rid .. '@@' .. res .. '@@END@@')
