local ADDON_NAME = "ForeverDesk"
local DISENCHANT_SPELL_ID = 13262

-- =========================================================================
-- DB & CHARACTER KEY
-- =========================================================================
local function GetCharKey()
    local name = UnitName and UnitName("player") or "Unknown"
    local realm = (GetNormalizedRealmName and GetNormalizedRealmName()) or (GetRealmName and GetRealmName()) or ""
    realm = tostring(realm or ""):gsub("%s+", "")
    if realm == "" then
        return tostring(name)
    end
    return tostring(name) .. "-" .. realm
end

local function EnsureDB()
    if type(ForeverDeskDB) ~= "table" then ForeverDeskDB = {} end
    if type(ForeverDeskDB.charExport) ~= "table" then ForeverDeskDB.charExport = {} end
    if type(ForeverDeskDB.charState) ~= "table" then ForeverDeskDB.charState = {} end
    if type(ForeverDeskDB.ledgerLog) ~= "table" then ForeverDeskDB.ledgerLog = {} end
    if type(ForeverDeskDB.ledgerSeen) ~= "table" then ForeverDeskDB.ledgerSeen = {} end
    if type(ForeverDeskDB.deLog) ~= "table" then ForeverDeskDB.deLog = {} end
    if type(ForeverDeskDB.charBlacklists) ~= "table" then ForeverDeskDB.charBlacklists = {} end
    if type(ForeverDeskDB.cancelTimes) ~= "table" then ForeverDeskDB.cancelTimes = {} end
    if type(ForeverDeskDB.planProgress) ~= "table" then ForeverDeskDB.planProgress = {} end
    if type(ForeverDeskDB.minimapAngle) ~= "number" then ForeverDeskDB.minimapAngle = 215 end
    if type(ForeverDeskDB.tab) ~= "string" then ForeverDeskDB.tab = "buy" end

    local ck = GetCharKey()
    -- Migrate & remove legacy trailing-hyphen keys (e.g. "Flippin-" -> "Flippin")
    local legacyKey = ck .. "-"
    if ForeverDeskDB.charExport[legacyKey] then
        if not ForeverDeskDB.charExport[ck] then
            ForeverDeskDB.charExport[ck] = ForeverDeskDB.charExport[legacyKey]
        end
        ForeverDeskDB.charExport[legacyKey] = nil
    end
    if ForeverDeskDB.charState[legacyKey] then
        if not ForeverDeskDB.charState[ck] then
            ForeverDeskDB.charState[ck] = ForeverDeskDB.charState[legacyKey]
        end
        ForeverDeskDB.charState[legacyKey] = nil
    end
    if ForeverDeskDB.charBlacklists[legacyKey] then
        if not ForeverDeskDB.charBlacklists[ck] then
            ForeverDeskDB.charBlacklists[ck] = ForeverDeskDB.charBlacklists[legacyKey]
        end
        ForeverDeskDB.charBlacklists[legacyKey] = nil
    end
    if ForeverDeskDB.cancelTimes[legacyKey] then
        if not ForeverDeskDB.cancelTimes[ck] then
            ForeverDeskDB.cancelTimes[ck] = ForeverDeskDB.cancelTimes[legacyKey]
        end
        ForeverDeskDB.cancelTimes[legacyKey] = nil
    end

    if type(ForeverDeskDB.charState[ck]) ~= "table" then
        ForeverDeskDB.charState[ck] = { bags = {}, bank = {}, auctions = {}, recipes = {}, cooldowns = {} }
    end
    if type(ForeverDeskDB.charBlacklists[ck]) ~= "table" then
        ForeverDeskDB.charBlacklists[ck] = {}
    end
    if type(ForeverDeskDB.cancelTimes[ck]) ~= "table" then
        ForeverDeskDB.cancelTimes[ck] = {}
    end
end

local function GetPlan()
    if type(FOREVERDESK_PLAN) == "table" then
        return FOREVERDESK_PLAN
    end
    return { planId = "NONE", buys = {}, transforms = {}, posts = {}, openLots = {}, refs = {}, maxCancelsPerHour = 20 }
end

local function PrintMsg(msg)
    DEFAULT_CHAT_FRAME:AddMessage("|cff22d3ee[ForeverDesk]|r " .. tostring(msg))
end

local function FormatMoney(copper)
    copper = math.floor((tonumber(copper) or 0) + 0.5)
    local neg = copper < 0
    copper = math.abs(copper)
    local g = math.floor(copper / 10000)
    local s = math.floor((copper % 10000) / 100)
    local c = copper % 100
    local pfx = neg and "-" or ""
    if g > 0 then
        return string.format("%s|cfff3c969%dg|r |cffcbd5e1%02ds|r", pfx, g, s)
    elseif s > 0 then
        return string.format("%s|cffcbd5e1%ds|r |cffd98a5f%02dc|r", pfx, s, c)
    end
    return string.format("%s|cffd98a5f%dc|r", pfx, c)
end

-- =========================================================================
-- CONTAINER & ITEM HELPERS (includes WoW Forever Reagent Bag = bag 5)
-- =========================================================================
local function GetMaxBagIndex()
    local n = NUM_TOTAL_EQUIPPED_BAG_SLOTS or NUM_BAG_SLOTS or 4
    if Enum and Enum.BagIndex and Enum.BagIndex.ReagentBag and Enum.BagIndex.ReagentBag > n then
        n = Enum.BagIndex.ReagentBag
    end
    return n
end

local function GetBagSlots(bag)
    if C_Container and C_Container.GetContainerNumSlots then
        return C_Container.GetContainerNumSlots(bag) or 0
    elseif GetContainerNumSlots then
        return GetContainerNumSlots(bag) or 0
    end
    return 0
end

local function GetSlotInfo(bag, slot)
    if C_Container and C_Container.GetContainerItemInfo then
        local info = C_Container.GetContainerItemInfo(bag, slot)
        if info then
            return info.itemID, info.stackCount or 1, info.isLocked and true or false, info.hyperlink
        end
        return nil, 0, false, nil
    end
    local id = GetContainerItemID and GetContainerItemID(bag, slot)
    if not id then return nil, 0, false, nil end
    local _, cnt, locked, _, _, _, link = GetContainerItemInfo(bag, slot)
    return id, cnt or 1, locked and true or false, link
end

local function GetBagItemCount(itemID)
    if C_Item and C_Item.GetItemCount then
        return C_Item.GetItemCount(itemID, false) or 0
    elseif GetItemCount then
        return GetItemCount(itemID, false) or 0
    end
    return 0
end

local function FindUnboundBagSlot(itemID)
    local bestBag, bestSlot, bestStack = nil, nil, 0
    for bag = 0, GetMaxBagIndex() do
        for slot = 1, GetBagSlots(bag) do
            local id, cnt, locked = GetSlotInfo(bag, slot)
            if id == itemID and not locked then
                local bound = false
                if ItemLocation and C_Item and C_Item.IsBound then
                    local loc = ItemLocation:CreateFromBagAndSlot(bag, slot)
                    local ok, b = pcall(C_Item.IsBound, loc)
                    if ok and b then bound = true end
                end
                if not bound and cnt > bestStack then
                    bestBag, bestSlot, bestStack = bag, slot, cnt
                end
            end
        end
    end
    return bestBag, bestSlot, bestStack
end

local function IsCommodityItem(itemID, loc)
    if C_AuctionHouse and C_AuctionHouse.GetItemCommodityStatus and loc then
        local ok, st = pcall(C_AuctionHouse.GetItemCommodityStatus, loc)
        if ok and st then
            local cVal = (Enum and Enum.ItemCommodityStatus and Enum.ItemCommodityStatus.Commodity) or 2
            local iVal = (Enum and Enum.ItemCommodityStatus and Enum.ItemCommodityStatus.Item) or 1
            if st == cVal then return true end
            if st == iVal then return false end
        end
    end
    if C_Item and C_Item.GetItemMaxStackSizeByID then
        local ok, ms = pcall(C_Item.GetItemMaxStackSizeByID, itemID)
        if ok and ms then return ms > 1 end
    end
    return true
end

local function GetDEBracketForItem(itemID)
    local _, _, quality, ilvl, _, _, _, _, invType, _, _, classID = GetItemInfo(itemID)
    if not quality or (quality ~= 2 and quality ~= 3) then return nil end
    local kind = nil
    if classID == 2 then
        kind = "w"
    elseif classID == 4 and invType ~= "INVTYPE_BODY" and invType ~= "INVTYPE_TABARD" and invType ~= "INVTYPE_BAG" then
        kind = "a"
    end
    if not kind or not ilvl or ilvl < 5 then return nil end
    local tier = 11
    if ilvl <= 15 then tier = 1
    elseif ilvl <= 20 then tier = 2
    elseif ilvl <= 25 then tier = 3
    elseif ilvl <= 30 then tier = 4
    elseif ilvl <= 35 then tier = 5
    elseif ilvl <= 40 then tier = 6
    elseif ilvl <= 45 then tier = 7
    elseif ilvl <= 50 then tier = 8
    elseif ilvl <= 55 then tier = 9
    elseif ilvl <= 60 then tier = 10
    end
    return string.format("%d:%s:%d", quality, kind, tier)
end

-- =========================================================================
-- CLOSED-LOOP LEDGER & STATE EXPORTER (for ForeverDesk.exe)
-- =========================================================================
local function AppendLedgerEvent(uid, evType, itemID, qty, unitCopper, feeCopper, depCopper, stratTag)
    EnsureDB()
    if not uid or uid == "" or not itemID or itemID <= 0 or not qty or qty <= 0 then return end
    if ForeverDeskDB.ledgerSeen[uid] then return end
    ForeverDeskDB.ledgerSeen[uid] = true
    local line = string.format(
        "%s|%d|%s|%s|%d|%d|%d|%d|%d|%s",
        tostring(uid):gsub("|", "_"),
        time(),
        GetCharKey():gsub("|", "_"),
        tostring(evType),
        math.floor(itemID),
        math.floor(qty),
        math.floor(unitCopper or 0),
        math.floor(feeCopper or 0),
        math.floor(depCopper or 0),
        tostring(stratTag or ""):gsub("|", "_")
    )
    table.insert(ForeverDeskDB.ledgerLog, line)
    -- Ring buffer cap at 4000 events (SQLite persists everything older)
    if #ForeverDeskDB.ledgerLog > 4000 then
        table.remove(ForeverDeskDB.ledgerLog, 1)
    end
end

local function AppendDEObservation(bracket, matItemID, qty)
    EnsureDB()
    if not bracket or not matItemID or matItemID <= 0 or not qty or qty <= 0 then return end
    local uid = string.format("%d_%d_%d_%d", time(), matItemID, qty, math.random(1000, 9999))
    local line = string.format("%s|%d|%s|%d|%d", uid, time(), bracket, matItemID, qty)
    table.insert(ForeverDeskDB.deLog, line)
    if #ForeverDeskDB.deLog > 2000 then
        table.remove(ForeverDeskDB.deLog, 1)
    end
end

local function EncodePairs(tbl)
    local out = {}
    for k, v in pairs(tbl or {}) do
        if type(k) == "number" and type(v) == "number" and v > 0 then
            table.insert(out, tostring(k) .. ":" .. tostring(math.floor(v)))
        end
    end
    return table.concat(out, ",")
end

local function EncodeRecipes(tbl)
    local groups = {}
    for sl, spells in pairs(tbl or {}) do
        local list = {}
        for sid, ok in pairs(spells) do
            if ok and type(sid) == "number" and sid > 0 then
                table.insert(list, tostring(sid))
            end
        end
        if #list > 0 then
            table.insert(groups, tostring(sl) .. ":" .. table.concat(list, ","))
        end
    end
    return table.concat(groups, ";")
end

local playerWorldReady = false

local function FlushCharExport()
    if not playerWorldReady then return end
    EnsureDB()
    local ck = GetCharKey()
    local st = ForeverDeskDB.charState[ck]
    local bags = {}
    for bag = 0, GetMaxBagIndex() do
        for slot = 1, GetBagSlots(bag) do
            local id, cnt = GetSlotInfo(bag, slot)
            if id and cnt > 0 then
                bags[id] = (bags[id] or 0) + cnt
            end
        end
    end
    st.bags = bags

    -- Explicitly detect Disenchant (Enchanting skillLine 333) so chars without Enchanting never get DE shuffles
    if IsSpellKnown then
        if IsSpellKnown(DISENCHANT_SPELL_ID) then
            st.recipes[333] = st.recipes[333] or {}
            st.recipes[333][DISENCHANT_SPELL_ID] = true
        elseif st.recipes[333] then
            st.recipes[333][DISENCHANT_SPELL_ID] = nil
        end
    end

    local gold = (GetMoney and GetMoney()) or 0
    ForeverDeskDB.charExport[ck] = table.concat({
        tostring(time()),
        tostring(gold),
        EncodePairs(st.bags),
        EncodePairs(st.bank),
        EncodePairs(st.auctions),
        EncodeRecipes(st.recipes),
        EncodePairs(st.cooldowns),
    }, "|")
end

local function ScanBankForExport()
    EnsureDB()
    local st = ForeverDeskDB.charState[GetCharKey()]
    local bank = {}
    local bankBags = { -1 }
    local firstBag = (NUM_TOTAL_EQUIPPED_BAG_SLOTS or 4) + 1
    local numBank = NUM_BANKBAGSLOTS or 6
    for i = 0, numBank - 1 do
        table.insert(bankBags, firstBag + i)
    end
    for _, bag in ipairs(bankBags) do
        for slot = 1, GetBagSlots(bag) do
            local id, cnt = GetSlotInfo(bag, slot)
            if id and cnt > 0 then
                bank[id] = (bank[id] or 0) + cnt
            end
        end
    end
    st.bank = bank
    FlushCharExport()
end

local function ScanTradeSkillForExport()
    EnsureDB()
    local st = ForeverDeskDB.charState[GetCharKey()]
    if C_TradeSkillUI and C_TradeSkillUI.GetAllRecipeIDs and C_TradeSkillUI.GetBaseProfessionInfo then
        local info = C_TradeSkillUI.GetBaseProfessionInfo()
        local sl = info and info.professionID or 0
        if sl and sl > 0 then
            st.recipes[sl] = st.recipes[sl] or {}
            local ids = C_TradeSkillUI.GetAllRecipeIDs() or {}
            for _, rid in ipairs(ids) do
                local rInfo = C_TradeSkillUI.GetRecipeInfo(rid)
                if rInfo and rInfo.learned then
                    st.recipes[sl][rid] = true
                    if GetSpellCooldown then
                        local start, dur = GetSpellCooldown(rid)
                        if start and dur and dur >= 3600 then
                            local rem = math.floor((start + dur) - GetTime())
                            if rem > 0 then
                                st.cooldowns[rid] = time() + rem
                            end
                        end
                    end
                end
            end
        end
    elseif GetNumTradeSkills and GetTradeSkillRecipeLink then
        local profName = GetTradeSkillLine and GetTradeSkillLine()
        local slMap = {
            ["First Aid"] = 129, ["Blacksmithing"] = 164, ["Leatherworking"] = 165,
            ["Alchemy"] = 171, ["Cooking"] = 185, ["Mining"] = 186,
            ["Tailoring"] = 197, ["Engineering"] = 202, ["Enchanting"] = 333,
        }
        local sl = slMap[profName or ""]
        if sl then
            st.recipes[sl] = st.recipes[sl] or {}
            for i = 1, GetNumTradeSkills() do
                local _, kind = GetTradeSkillInfo(i)
                if kind ~= "header" then
                    local link = GetTradeSkillRecipeLink(i)
                    local sid = link and tonumber(link:match("enchant:(%d+)") or link:match("spell:(%d+)"))
                    if sid and sid > 0 then
                        st.recipes[sl][sid] = true
                        local cd = GetTradeSkillCooldown and GetTradeSkillCooldown(i)
                        if cd and cd >= 3600 then
                            st.cooldowns[sid] = time() + math.floor(cd)
                        end
                    end
                end
            end
        end
    end
    FlushCharExport()
end

-- =========================================================================
-- ANTI-ECONOMY-HOLD CANCEL GUARD
-- =========================================================================
local function GetCancelsLastHour()
    EnsureDB()
    local ck = GetCharKey()
    local list = ForeverDeskDB.cancelTimes[ck]
    local cutoff = time() - 3600
    local kept = {}
    for _, ts in ipairs(list) do
        if ts >= cutoff then table.insert(kept, ts) end
    end
    ForeverDeskDB.cancelTimes[ck] = kept
    return #kept
end

local function RecordCancelTimestamp()
    EnsureDB()
    table.insert(ForeverDeskDB.cancelTimes[GetCharKey()], time())
end

local function CanSafelyCancel()
    local maxH = GetPlan().maxCancelsPerHour or 20
    return GetCancelsLastHour() < maxH, GetCancelsLastHour(), maxH
end

-- =========================================================================
-- RUNTIME STATE (Live Orderbook Guard, Buy Hooks, Cancel Scanner, DE Logger)
-- =========================================================================
local mainFrame, mailFrame
local RefreshMainUI, RefreshMailUI

local liveGuard = {} -- [itemID] = { status="SAFE"|"MOVED"|"WAIT", availUnderMax=N, lowest=P, checkedAt=str }
local pendingGuardID = nil
local pendingGuardMaxPrice = nil
local pendingGuardTargetQty = nil
local pendingBuyAutoQty = nil
local lastOpenedAHItem = nil
local lastCommodityConfirm = nil
local lastItemBid = nil
local pendingDEBracket = nil
local pendingDETime = 0

local cancelState = {
    scanning = false,
    queue = {},
    current = nil,
    results = {}, -- { auctionID, itemID, name, myPrice, lowPrice, aheadQty, qty }
}

local function ApplyCommodityQty(itemID, qty)
    local ah = AuctionHouseFrame
    local frame = ah and ah.CommoditiesBuyFrame
    local display = frame and frame.BuyDisplay
    if not display then return false end
    if type(display.GetItemID) == "function" then
        local ok, cur = pcall(display.GetItemID, display)
        if ok and cur and cur ~= itemID then return false end
    end
    local ev = AuctionHouseFrameMixin and AuctionHouseFrameMixin.Event and AuctionHouseFrameMixin.Event.CommoditiesQuantitySelectionChanged
    if ev and type(ah.TriggerEvent) == "function" then
        return (pcall(ah.TriggerEvent, ah, ev, qty))
    end
    if type(display.SetQuantitySelected) == "function" then
        return (pcall(display.SetQuantitySelected, display, qty))
    end
    return false
end

local function OpenAHItemWithGuard(itemID, wantQty, maxPrice, itemName)
    if not (AuctionHouseFrame and AuctionHouseFrame:IsShown()) then
        PrintMsg("Open the Auction House first.")
        return
    end
    lastOpenedAHItem = { itemID = itemID, name = itemName, t = GetTime() }
    pendingGuardID = itemID
    pendingGuardMaxPrice = maxPrice
    pendingGuardTargetQty = wantQty
    liveGuard[itemID] = { status = "WAIT", availUnderMax = 0, lowest = 0, checkedAt = date("%H:%M:%S") }

    local ah = AuctionHouseFrame
    if type(ah.SelectBrowseResult) == "function" and C_AuctionHouse and C_AuctionHouse.MakeItemKey then
        pcall(function()
            local modes = AuctionHouseFrameDisplayMode
            if modes and ah.displayMode ~= nil and modes.Buy and type(ah.SetDisplayMode) == "function"
                and (ah.displayMode == modes.ItemBuy or ah.displayMode == modes.CommoditiesBuy) then
                ah:SetDisplayMode(modes.Buy)
            end
            local key = C_AuctionHouse.MakeItemKey(itemID)
            ah:SelectBrowseResult({ itemKey = key, minPrice = maxPrice or 0, totalQuantity = wantQty or 1 })
        end)
        pendingBuyAutoQty = { itemID = itemID, qty = wantQty, t = GetTime() }
    end
    if RefreshMainUI then RefreshMainUI() end
end

local function ProcessCommodityGuard(itemID)
    if not itemID or pendingGuardID ~= itemID then return end
    if not (C_AuctionHouse and C_AuctionHouse.GetNumCommoditySearchResults) then return end
    local n = C_AuctionHouse.GetNumCommoditySearchResults(itemID) or 0
    if n == 0 then
        -- SelectBrowseResult fires an initial empty update before server results arrive; wait for real rows
        return
    end
    pendingGuardID = nil
    local maxP = pendingGuardMaxPrice or 0
    local wantQ = pendingGuardTargetQty or 1
    local availUnder = 0
    local lowest = nil
    for i = 1, n do
        local info = C_AuctionHouse.GetCommoditySearchResultInfo(itemID, i)
        if info and info.unitPrice and info.unitPrice > 0 then
            if not lowest then lowest = info.unitPrice end
            if maxP <= 0 or info.unitPrice <= maxP then
                availUnder = availUnder + (info.quantity or 1)
            end
        end
    end
    local safeQty = math.min(wantQ, availUnder)
    if safeQty > 0 then
        liveGuard[itemID] = { status = "SAFE", availUnderMax = availUnder, safeQty = safeQty, lowest = lowest or 0, checkedAt = date("%H:%M:%S") }
        C_Timer.After(0.05, function() ApplyCommodityQty(itemID, safeQty) end)
        C_Timer.After(0.25, function() ApplyCommodityQty(itemID, safeQty) end)
    else
        liveGuard[itemID] = { status = "MOVED", availUnderMax = 0, safeQty = 0, lowest = lowest or 0, checkedAt = date("%H:%M:%S") }
        PrintMsg(string.format("|cffff6b6bLIVE GUARD:|r Price moved above max (%s > %s) — SKIP this buy!", FormatMoney(lowest or 0), FormatMoney(maxP)))
    end
    if RefreshMainUI then RefreshMainUI() end
end

local function ProcessItemBuyGuard(itemKey)
    if not itemKey or not itemKey.itemID or pendingGuardID ~= itemKey.itemID then return end
    if not (C_AuctionHouse and C_AuctionHouse.GetNumItemSearchResults) then return end
    local n = C_AuctionHouse.GetNumItemSearchResults(itemKey) or 0
    if n == 0 then return end
    local itemID = itemKey.itemID
    pendingGuardID = nil
    local maxP = pendingGuardMaxPrice or 0
    local availUnder = 0
    local lowest = nil
    for i = 1, n do
        local info = C_AuctionHouse.GetItemSearchResultInfo(itemKey, i)
        if info and info.buyoutAmount and info.buyoutAmount > 0 then
            local q = info.quantity or 1
            local up = math.floor(info.buyoutAmount / math.max(1, q))
            if not lowest or up < lowest then lowest = up end
            if maxP <= 0 or up <= maxP then
                availUnder = availUnder + q
            end
        end
    end
    if availUnder > 0 then
        liveGuard[itemID] = { status = "SAFE", availUnderMax = availUnder, safeQty = math.min(pendingGuardTargetQty or 1, availUnder), lowest = lowest or 0, checkedAt = date("%H:%M:%S") }
    else
        liveGuard[itemID] = { status = "MOVED", availUnderMax = 0, safeQty = 0, lowest = lowest or 0, checkedAt = date("%H:%M:%S") }
        PrintMsg(string.format("|cffff6b6bLIVE GUARD:|r Item price moved above max (%s > %s) — SKIP!", FormatMoney(lowest or 0), FormatMoney(maxP)))
    end
    if RefreshMainUI then RefreshMainUI() end
end

-- =========================================================================
-- SAFE CANCEL SCANNER (separateOwnerItems = true, LIFO aware, per-char blacklist)
-- =========================================================================
local function AdvanceCancelScan()
    if not cancelState.scanning then return end
    if #cancelState.queue == 0 then
        cancelState.scanning = false
        cancelState.current = nil
        PrintMsg(string.format("Owned auction scan done: %d undercut item(s).", #cancelState.results))
        if RefreshMainUI then RefreshMainUI() end
        return
    end
    local nxt = table.remove(cancelState.queue, 1)
    cancelState.current = nxt
    local key = C_AuctionHouse.MakeItemKey(nxt.itemID)
    local sortOrder = (Enum and Enum.AuctionHouseSortOrder and Enum.AuctionHouseSortOrder.Price) or 0
    pcall(C_AuctionHouse.SendSearchQuery, key, { { sortOrder = sortOrder, reverseSort = false } }, true)
end

local function StartSafeCancelScan()
    if not (AuctionHouseFrame and AuctionHouseFrame:IsShown()) then
        PrintMsg("Open the Auction House first.")
        return
    end
    if not (C_AuctionHouse and C_AuctionHouse.QueryOwnedAuctions) then return end
    cancelState.scanning = true
    cancelState.queue = {}
    cancelState.results = {}
    cancelState.current = nil
    local sorts = { { sortOrder = (Enum and Enum.AuctionHouseSortOrder and Enum.AuctionHouseSortOrder.Price) or 0, reverseSort = false } }
    pcall(C_AuctionHouse.QueryOwnedAuctions, sorts)
    if RefreshMainUI then RefreshMainUI() end
end

local function OnOwnedAuctionsUpdated()
    EnsureDB()
    local st = ForeverDeskDB.charState[GetCharKey()]
    local bl = ForeverDeskDB.charBlacklists[GetCharKey()]
    local aucMap = {}
    local seenQueue = {}

    local num = (C_AuctionHouse and C_AuctionHouse.GetNumOwnedAuctions and C_AuctionHouse.GetNumOwnedAuctions()) or 0
    for i = 1, num do
        local info = C_AuctionHouse.GetOwnedAuctionInfo(i)
        if info and info.status == 0 and info.itemKey and info.itemKey.itemID then
            local id = info.itemKey.itemID
            local qty = info.quantity or 1
            aucMap[id] = (aucMap[id] or 0) + qty
            if cancelState.scanning and not bl[id] and not seenQueue[id] then
                seenQueue[id] = true
                local unitP = info.buyoutAmount and info.buyoutAmount > 0 and math.floor(info.buyoutAmount / math.max(1, qty)) or 0
                table.insert(cancelState.queue, {
                    auctionID = info.auctionID,
                    itemID = id,
                    name = (C_Item and C_Item.GetItemNameByID and C_Item.GetItemNameByID(id)) or ("Item #" .. id),
                    myPrice = unitP,
                    qty = qty,
                })
            end
        end
    end
    st.auctions = aucMap
    FlushCharExport()

    if cancelState.scanning then
        AdvanceCancelScan()
    end
end

local function ProcessCancelCheckCommodity(itemID)
    if not cancelState.scanning or not cancelState.current or cancelState.current.itemID ~= itemID then return end
    local n = C_AuctionHouse.GetNumCommoditySearchResults(itemID) or 0
    if n == 0 then return end
    local cur = cancelState.current
    cancelState.current = nil
    local aheadQty = 0
    local lowPrice = nil
    local foundMine = false
    for i = 1, n do
        local info = C_AuctionHouse.GetCommoditySearchResultInfo(itemID, i)
        if info and info.unitPrice and info.unitPrice > 0 then
            if not lowPrice then lowPrice = info.unitPrice end
            if info.containsOwnerItem then
                foundMine = true
                break
            else
                aheadQty = aheadQty + (info.quantity or 1)
            end
        end
    end
    if foundMine and aheadQty > 0 then
        table.insert(cancelState.results, {
            auctionID = cur.auctionID,
            itemID = cur.itemID,
            name = cur.name,
            myPrice = cur.myPrice,
            lowPrice = lowPrice or cur.myPrice,
            aheadQty = aheadQty,
            qty = cur.qty,
        })
    end
    C_Timer.After(0.25, AdvanceCancelScan)
end

local function ProcessCancelCheckItem(itemKey)
    if not cancelState.scanning or not cancelState.current or not itemKey or cancelState.current.itemID ~= itemKey.itemID then return end
    local n = C_AuctionHouse.GetNumItemSearchResults(itemKey) or 0
    if n == 0 then return end
    local cur = cancelState.current
    cancelState.current = nil
    local aheadQty = 0
    local lowPrice = nil
    for i = 1, n do
        local info = C_AuctionHouse.GetItemSearchResultInfo(itemKey, i)
        if info and info.buyoutAmount and info.buyoutAmount > 0 then
            local p = math.floor(info.buyoutAmount / math.max(1, info.quantity or 1))
            if not lowPrice then lowPrice = p end
            local isMine = (info.owners and info.owners[1] == "player") or info.containsOwnerItem
            if isMine then
                break
            else
                aheadQty = aheadQty + (info.quantity or 1)
            end
        end
    end
    if aheadQty > 0 then
        table.insert(cancelState.results, {
            auctionID = cur.auctionID,
            itemID = cur.itemID,
            name = cur.name,
            myPrice = cur.myPrice,
            lowPrice = lowPrice or cur.myPrice,
            aheadQty = aheadQty,
            qty = cur.qty,
        })
    end
    C_Timer.After(0.25, AdvanceCancelScan)
end

-- =========================================================================
-- QUICK MAIL LOOT + AH INVOICE ACCOUNTING (GetInboxInvoiceInfo)
-- =========================================================================
local mailLootQueue = {}
local mailLootRunning = false

local function RecordMailInvoices()
    local numItems = GetInboxNumItems and GetInboxNumItems() or 0
    local expiredPattern = type(AUCTION_EXPIRED_MAIL_SUBJECT) == "string"
        and ("^" .. AUCTION_EXPIRED_MAIL_SUBJECT:gsub("([%(%)%.%%%+%-%*%?%[%]%^%$])", "%%%1"):gsub("%%%%s", "(.+)") .. "$")
        or "Auction expired: (.+)"

    for idx = 1, numItems do
        local _, _, sender, subject, money, _, daysLeft, hasItem, _, _, _, _, isGM = GetInboxHeaderInfo(idx)
        if not isGM then
            local invType, itemName, playerName, bid, _, deposit, consignment, _, _, _, count = GetInboxInvoiceInfo(idx)
            if invType == "seller" and money and money > 0 then
                local itemID = 0
                if itemName and C_Item and C_Item.GetItemIDForItemInfo then
                    itemID = C_Item.GetItemIDForItemInfo(itemName) or 0
                end
                if itemID == 0 and itemName and GetItemInfoInstant then
                    itemID = GetItemInfoInstant(itemName) or 0
                end
                if itemID == 0 then
                    -- Fallback: search openLots / plan posts by name
                    local pl = GetPlan()
                    for id, lot in pairs(pl.openLots or {}) do
                        if lot.name == itemName then itemID = id; break end
                    end
                    if itemID == 0 then
                        for _, p in ipairs(pl.posts or {}) do
                            if p.name == itemName then itemID = p.id; break end
                        end
                    end
                end
                if itemID > 0 then
                    local qty = math.max(1, tonumber(count) or 1)
                    local gross = tonumber(bid) or (money + (tonumber(consignment) or 0) - (tonumber(deposit) or 0))
                    local unitP = math.floor(gross / qty)
                    local uid = string.format("sell:%s:%d:%d:%d:%.2f", GetCharKey(), itemID, qty, gross, daysLeft or 0)
                    AppendLedgerEvent(uid, "SELL", itemID, qty, unitP, tonumber(consignment) or 0, tonumber(deposit) or 0, "")
                end
            elseif hasItem and hasItem > 0 and type(subject) == "string" and subject:match(expiredPattern) then
                for att = 1, ATTACHMENTS_MAX_RECEIVE or 12 do
                    local _, itemID, _, qty = GetInboxItem(idx, att)
                    if itemID and itemID > 0 then
                        local _, _, _, _, _, _, _, _, _, _, sellP = GetItemInfo(itemID)
                        local estDep = sellP and sellP > 0 and math.max(100, math.floor(sellP * (qty or 1) * 0.15)) or 0
                        local uid = string.format("exp:%s:%d:%d:%d:%.2f", GetCharKey(), itemID, qty or 1, att, daysLeft or 0)
                        AppendLedgerEvent(uid, "EXPIRED", itemID, qty or 1, 0, 0, estDep, "")
                    end
                end
            end
        end
    end
end

local function ProcessMailLootStep()
    if not mailLootRunning then return end
    if not (MailFrame and MailFrame:IsShown()) then
        mailLootRunning = false
        mailLootQueue = {}
        return
    end
    local task = table.remove(mailLootQueue, 1)
    if not task then
        mailLootRunning = false
        if RefreshMailUI then RefreshMailUI() end
        FlushCharExport()
        return
    end
    if task.kind == "gold" then
        TakeInboxMoney(task.idx)
    elseif task.kind == "item" then
        TakeInboxItem(task.idx, task.att)
    end
    C_Timer.After(0.22, ProcessMailLootStep)
end

local function QueueLootMailItem(targetItemID)
    if mailLootRunning then return end
    RecordMailInvoices()
    mailLootQueue = {}
    local num = GetInboxNumItems and GetInboxNumItems() or 0
    for idx = num, 1, -1 do
        for att = (ATTACHMENTS_MAX_RECEIVE or 12), 1, -1 do
            local _, itemID = GetInboxItem(idx, att)
            if itemID == targetItemID then
                table.insert(mailLootQueue, { kind = "item", idx = idx, att = att })
            end
        end
    end
    if #mailLootQueue > 0 then
        mailLootRunning = true
        ProcessMailLootStep()
    end
end

local function QueueLootMailGold()
    if mailLootRunning then return end
    RecordMailInvoices()
    mailLootQueue = {}
    local num = GetInboxNumItems and GetInboxNumItems() or 0
    for idx = num, 1, -1 do
        local _, _, _, _, money = GetInboxHeaderInfo(idx)
        if money and money > 0 then
            table.insert(mailLootQueue, { kind = "gold", idx = idx })
        end
    end
    if #mailLootQueue > 0 then
        mailLootRunning = true
        ProcessMailLootStep()
    end
end

-- =========================================================================
-- UI HELPERS
-- =========================================================================
local function CreateDarkFrame(name, parent, w, h, titleText)
    local f = CreateFrame("Frame", name, parent or UIParent, "BackdropTemplate")
    f:SetSize(w, h)
    f:SetBackdrop({
        bgFile = "Interface\\Buttons\\WHITE8x8",
        edgeFile = "Interface\\Tooltips\\UI-Tooltip-Border",
        edgeSize = 14,
        insets = { left = 3, right = 3, top = 3, bottom = 3 },
    })
    f:SetBackdropColor(0.05, 0.08, 0.12, 0.96)
    f:SetBackdropBorderColor(0.18, 0.45, 0.58, 1)
    f:SetMovable(true)
    f:EnableMouse(true)
    f:RegisterForDrag("LeftButton")
    f:SetScript("OnDragStart", f.StartMoving)
    f:SetScript("OnDragStop", f.StopMovingOrSizing)
    f:SetClampedToScreen(true)
    f:SetFrameStrata("HIGH")

    local title = f:CreateFontString(nil, "OVERLAY", "GameFontNormalLarge")
    title:SetPoint("TOPLEFT", 14, -12)
    title:SetText("|cff22d3ee" .. titleText .. "|r")
    f.titleText = title

    local closeBtn = CreateFrame("Button", nil, f, "UIPanelCloseButton")
    closeBtn:SetPoint("TOPRIGHT", -4, -4)
    return f
end

-- =========================================================================
-- MAIL FRAME UI (auto-opens & auto-closes with MailFrame)
-- =========================================================================
local function BuildMailFrame()
    mailFrame = CreateDarkFrame("ForeverDeskMailFrame", UIParent, 320, 390, "ForeverDesk — Mail & Ledger")
    mailFrame:Hide()
    mailFrame.rows = {}

    local goldBtn = CreateFrame("Button", nil, mailFrame, "UIPanelButtonTemplate")
    goldBtn:SetSize(132, 22)
    goldBtn:SetPoint("TOPLEFT", 12, -38)
    goldBtn:SetText("Loot All Gold")
    goldBtn:SetScript("OnClick", QueueLootMailGold)
    mailFrame.goldBtn = goldBtn

    local statusFS = mailFrame:CreateFontString(nil, "OVERLAY", "GameFontDisableSmall")
    statusFS:SetPoint("LEFT", goldBtn, "RIGHT", 8, 0)
    statusFS:SetText("Invoices auto-logged")
    mailFrame.statusFS = statusFS

    local scroll = CreateFrame("ScrollFrame", "FDMailScroll", mailFrame, "UIPanelScrollFrameTemplate")
    scroll:SetPoint("TOPLEFT", 10, -68)
    scroll:SetPoint("BOTTOMRIGHT", -28, 12)
    local content = CreateFrame("Frame", nil, scroll)
    content:SetSize(276, 1)
    scroll:SetScrollChild(content)
    mailFrame.content = content
end

RefreshMailUI = function()
    if not mailFrame or not mailFrame:IsShown() then return end
    RecordMailInvoices()
    local counts = {}
    local icons = {}
    local names = {}
    local totalGold = 0
    local num = GetInboxNumItems and GetInboxNumItems() or 0
    for idx = 1, num do
        local _, _, _, _, money = GetInboxHeaderInfo(idx)
        totalGold = totalGold + (money or 0)
        for att = 1, ATTACHMENTS_MAX_RECEIVE or 12 do
            local nm, itemID, tex, qty = GetInboxItem(idx, att)
            if itemID and itemID > 0 then
                counts[itemID] = (counts[itemID] or 0) + (qty or 1)
                icons[itemID] = tex
                names[itemID] = nm or ("Item #" .. itemID)
            end
        end
    end
    mailFrame.goldBtn:SetText(totalGold > 0 and ("Gold: " .. FormatMoney(totalGold)) or "No Gold")
    if totalGold > 0 then mailFrame.goldBtn:Enable() else mailFrame.goldBtn:Disable() end

    local list = {}
    for id, q in pairs(counts) do
        table.insert(list, { id = id, qty = q, icon = icons[id], name = names[id] })
    end
    table.sort(list, function(a, b) return a.qty > b.qty end)

    for _, r in ipairs(mailFrame.rows) do r:Hide() end
    local y = 0
    for i, item in ipairs(list) do
        local row = mailFrame.rows[i]
        if not row then
            row = CreateFrame("Button", nil, mailFrame.content)
            row:SetSize(274, 30)
            row.bg = row:CreateTexture(nil, "BACKGROUND")
            row.bg:SetAllPoints()
            row.hl = row:CreateTexture(nil, "HIGHLIGHT")
            row.hl:SetAllPoints()
            row.hl:SetColorTexture(0.13, 0.83, 0.93, 0.16)
            row.ico = row:CreateTexture(nil, "ARTWORK")
            row.ico:SetSize(24, 24)
            row.ico:SetPoint("LEFT", 4, 0)
            row.nm = row:CreateFontString(nil, "OVERLAY", "GameFontHighlightSmall")
            row.nm:SetPoint("LEFT", 34, 0)
            row.nm:SetWidth(185)
            row.nm:SetJustifyH("LEFT")
            row.qt = row:CreateFontString(nil, "OVERLAY", "GameFontNormalSmall")
            row.qt:SetPoint("RIGHT", -6, 0)
            mailFrame.rows[i] = row
        end
        row:SetPoint("TOPLEFT", 0, -y)
        row.bg:SetColorTexture(i % 2 == 0 and 0.08 or 0.06, 0.11, 0.16, 0.85)
        row.ico:SetTexture(item.icon or "Interface\\Icons\\INV_Misc_QuestionMark")
        row.nm:SetText(item.name)
        row.qt:SetText("|cff34d399x" .. item.qty .. "|r")
        row:SetScript("OnClick", function() QueueLootMailItem(item.id) end)
        row:Show()
        y = y + 32
    end
    mailFrame.content:SetHeight(math.max(1, y))
end

-- =========================================================================
-- MAIN TERMINAL UI (1. Buy | 2. Transform | 3. Post & Safe Cancel)
-- =========================================================================
local function PostItemFromBags(itemID, itemName, unitPrice, durationCode, stackSize)
    if not (AuctionHouseFrame and AuctionHouseFrame:IsShown()) then
        PrintMsg("Open the Auction House first.")
        return
    end
    local bag, slot = FindUnboundBagSlot(itemID)
    if not bag or not slot then
        PrintMsg("No unbound " .. tostring(itemName) .. " in bags.")
        return
    end
    local loc = ItemLocation:CreateFromBagAndSlot(bag, slot)
    local isComm = IsCommodityItem(itemID, loc)
    local bagCnt = GetBagItemCount(itemID)
    local qty = isComm and math.max(1, math.min(stackSize or 10, bagCnt)) or 1
    local dur = durationCode or 2
    local ok, err
    if isComm then
        ok, err = pcall(C_AuctionHouse.PostCommodity, loc, dur, qty, math.floor(unitPrice))
    else
        ok, err = pcall(C_AuctionHouse.PostItem, loc, dur, 1, nil, math.floor(unitPrice))
    end
    if ok then
        PrintMsg(string.format("Posted %dx %s @ %s.", qty, itemName, FormatMoney(unitPrice)))
        C_Timer.After(0.4, function()
            FlushCharExport()
            if RefreshMainUI then RefreshMainUI() end
        end)
    else
        PrintMsg("Post failed: " .. tostring(err))
    end
end

local function TryCraftSpell(spellID, recipeName, qty)
    if C_TradeSkillUI and C_TradeSkillUI.CraftRecipe then
        local ok = pcall(C_TradeSkillUI.CraftRecipe, spellID, qty or 1)
        if ok then return true end
    end
    if GetNumTradeSkills and DoTradeSkill then
        for i = 1, GetNumTradeSkills() do
            local nm, kind = GetTradeSkillInfo(i)
            local link = GetTradeSkillRecipeLink and GetTradeSkillRecipeLink(i)
            local sid = link and tonumber(link:match("enchant:(%d+)") or link:match("spell:(%d+)"))
            if kind ~= "header" and ((sid and sid == spellID) or nm == recipeName) then
                DoTradeSkill(i, qty or 1)
                return true
            end
        end
    end
    PrintMsg("Open the matching profession window first to craft: " .. tostring(recipeName))
    return false
end

local function BuyNPCItem(itemID, wantQty)
    if not (MerchantFrame and MerchantFrame:IsShown()) then
        PrintMsg("Open an NPC vendor selling this reagent first.")
        return
    end
    local n = (GetMerchantNumItems and GetMerchantNumItems()) or 0
    for i = 1, n do
        local id = (GetMerchantItemID and GetMerchantItemID(i)) or nil
        if not id and GetMerchantItemLink then
            local link = GetMerchantItemLink(i)
            id = link and tonumber(link:match("item:(%d+)"))
        end
        if id == itemID then
            local stack, unitPrice = 1, 0
            if C_MerchantFrame and C_MerchantFrame.GetItemInfo then
                local info = C_MerchantFrame.GetItemInfo(i)
                if info then
                    stack = info.stackCount or info.quantity or 1
                    unitPrice = math.floor((info.price or 0) / math.max(1, stack))
                end
            elseif GetMerchantItemInfo then
                local _, _, p, q = GetMerchantItemInfo(i)
                stack = q or 1
                unitPrice = math.floor((p or 0) / math.max(1, stack))
            end
            stack = math.max(1, stack)
            local buys = math.ceil((wantQty or 1) / stack)
            local maxStack = (GetMerchantItemMaxStack and GetMerchantItemMaxStack(i)) or 20
            if maxStack < 1 then maxStack = 20 end

            local chunks = {}
            local totalBoughtUnits = 0
            while buys > 0 do
                local chunk = math.min(buys, maxStack)
                table.insert(chunks, chunk)
                totalBoughtUnits = totalBoughtUnits + (chunk * stack)
                buys = buys - chunk
            end

            local function BuyNextChunk()
                if not (MerchantFrame and MerchantFrame:IsShown()) then return end
                local ch = table.remove(chunks, 1)
                if not ch then
                    FlushCharExport()
                    if RefreshMainUI then RefreshMainUI() end
                    return
                end
                local ok, err = pcall(BuyMerchantItem, i, ch)
                if not ok then
                    PrintMsg("NPC buy failed: " .. tostring(err))
                    return
                end
                if #chunks > 0 then
                    C_Timer.After(0.18, BuyNextChunk)
                else
                    C_Timer.After(0.35, function()
                        FlushCharExport()
                        if RefreshMainUI then RefreshMainUI() end
                    end)
                end
            end

            BuyNextChunk()
            if unitPrice > 0 and totalBoughtUnits > 0 then
                AppendLedgerEvent(
                    string.format("buynpc:%s:%d:%d:%d", GetCharKey(), itemID, totalBoughtUnits, time()),
                    "BUY", itemID, totalBoughtUnits, unitPrice, 0, 0, "NPC_REAGENT"
                )
            end
            PrintMsg(string.format("Buying %dx from vendor...", totalBoughtUnits))
            return
        end
    end
    PrintMsg("This vendor does not sell item #" .. tostring(itemID))
end

local function SellPlannedToVendor(itemID, maxQty)
    if not (MerchantFrame and MerchantFrame:IsShown()) then
        PrintMsg("Open any vendor window first.")
        return
    end
    local rem = maxQty or 1
    local sold = 0
    for bag = 0, GetMaxBagIndex() do
        for slot = 1, GetBagSlots(bag) do
            if rem <= 0 then break end
            local id, cnt, locked = GetSlotInfo(bag, slot)
            if id == itemID and not locked then
                if C_Container and C_Container.UseContainerItem then
                    C_Container.UseContainerItem(bag, slot)
                elseif UseContainerItem then
                    UseContainerItem(bag, slot)
                end
                local _, _, _, _, _, _, _, _, _, _, sellP = GetItemInfo(itemID)
                AppendLedgerEvent(
                    string.format("vend:%s:%d:%d:%d", GetCharKey(), itemID, cnt, time()),
                    "VENDOR", itemID, cnt, sellP or 0, 0, 0, "VENDOR_FLOOR"
                )
                rem = rem - cnt
                sold = sold + cnt
            end
        end
    end
    if sold > 0 then
        PrintMsg(string.format("Sold %dx to vendor.", sold))
        C_Timer.After(0.3, function() FlushCharExport(); if RefreshMainUI then RefreshMainUI() end end)
    end
end

local function BuildMainFrame()
    mainFrame = CreateDarkFrame("ForeverDeskMainFrame", UIParent, 700, 500, "ForeverDesk — Execution Terminal")
    mainFrame:SetPoint("CENTER", 0, 20)
    mainFrame:Hide()
    mainFrame.rows = {}

    local function MakeTab(xOff, w, key, label)
        local b = CreateFrame("Button", nil, mainFrame, "UIPanelButtonTemplate")
        b:SetSize(w, 22)
        b:SetPoint("TOPLEFT", xOff, -38)
        b:SetText(label)
        b:SetScript("OnClick", function()
            EnsureDB()
            ForeverDeskDB.tab = key
            RefreshMainUI()
        end)
        return b
    end

    mainFrame.tabBuy = MakeTab(12, 130, "buy", "1. Buy Queue")
    mainFrame.tabTr = MakeTab(146, 135, "transform", "2. Transform")
    mainFrame.tabPost = MakeTab(285, 145, "post", "3. Post & Cancel")

    local scanCancelBtn = CreateFrame("Button", nil, mainFrame, "UIPanelButtonTemplate")
    scanCancelBtn:SetSize(130, 22)
    scanCancelBtn:SetPoint("TOPRIGHT", -14, -38)
    scanCancelBtn:SetText("Scan My Auctions")
    scanCancelBtn:SetScript("OnClick", StartSafeCancelScan)
    mainFrame.scanCancelBtn = scanCancelBtn

    local headerInfo = mainFrame:CreateFontString(nil, "OVERLAY", "GameFontDisableSmall")
    headerInfo:SetPoint("TOPLEFT", 14, -68)
    headerInfo:SetWidth(670)
    headerInfo:SetJustifyH("LEFT")
    mainFrame.headerInfo = headerInfo

    local scroll = CreateFrame("ScrollFrame", "FDMainScroll", mainFrame, "UIPanelScrollFrameTemplate")
    scroll:SetPoint("TOPLEFT", 12, -92)
    scroll:SetPoint("BOTTOMRIGHT", -30, 44)
    local content = CreateFrame("Frame", nil, scroll)
    content:SetSize(656, 1)
    scroll:SetScrollChild(content)
    mainFrame.content = content

    local emptyFS = mainFrame:CreateFontString(nil, "OVERLAY", "GameFontDisable")
    emptyFS:SetPoint("CENTER", scroll, "CENTER", 0, 0)
    mainFrame.emptyFS = emptyFS

    -- Secure 1-click Disenchant button docked at bottom (only visible on Transform tab when DE tasks exist)
    local deBtn = CreateFrame("Button", "ForeverDeskDEButton", mainFrame, "SecureActionButtonTemplate,UIPanelButtonTemplate")
    deBtn:SetSize(220, 26)
    deBtn:SetPoint("BOTTOMLEFT", 14, 10)
    deBtn:SetAttribute("type", "macro")
    deBtn:SetText("1-Click Disenchant Next")
    deBtn:Hide()
    mainFrame.deBtn = deBtn

    local guardFS = mainFrame:CreateFontString(nil, "OVERLAY", "GameFontDisableSmall")
    guardFS:SetPoint("BOTTOMRIGHT", -16, 16)
    guardFS:SetJustifyH("RIGHT")
    mainFrame.guardFS = guardFS

    mainFrame:SetScript("OnShow", function() RefreshMainUI() end)
end

local function EnsureRow(idx)
    local row = mainFrame.rows[idx]
    if not row then
        row = CreateFrame("Button", nil, mainFrame.content)
        row:SetSize(656, 36)
        row.bg = row:CreateTexture(nil, "BACKGROUND")
        row.bg:SetAllPoints()
        row.hl = row:CreateTexture(nil, "HIGHLIGHT")
        row.hl:SetAllPoints()
        row.hl:SetColorTexture(0.13, 0.83, 0.93, 0.14)

        row.t1 = row:CreateFontString(nil, "OVERLAY", "GameFontHighlightSmall")
        row.t1:SetPoint("TOPLEFT", 8, -4)
        row.t1:SetWidth(290)
        row.t1:SetJustifyH("LEFT")

        row.sub = row:CreateFontString(nil, "OVERLAY", "GameFontDisableSmall")
        row.sub:SetPoint("BOTTOMLEFT", 8, 4)
        row.sub:SetWidth(330)
        row.sub:SetJustifyH("LEFT")

        row.mid = row:CreateFontString(nil, "OVERLAY", "GameFontNormalSmall")
        row.mid:SetPoint("LEFT", 320, 0)
        row.mid:SetWidth(185)
        row.mid:SetJustifyH("RIGHT")

        row.btn = CreateFrame("Button", nil, row, "UIPanelButtonTemplate")
        row.btn:SetSize(130, 22)
        row.btn:SetPoint("RIGHT", -8, 0)

        mainFrame.rows[idx] = row
    end
    return row
end

RefreshMainUI = function()
    if not mainFrame then return end
    EnsureDB()
    local plan = GetPlan()
    local tab = ForeverDeskDB.tab or "buy"

    mainFrame.tabBuy:SetText(tab == "buy" and "|cff22d3ee1. Buy Queue|r" or "1. Buy Queue")
    mainFrame.tabTr:SetText(tab == "transform" and "|cff34d3992. Transform|r" or "2. Transform")
    mainFrame.tabPost:SetText(tab == "post" and "|cfff3c9693. Post & Cancel|r" or "3. Post & Cancel")

    local ageTxt = (plan.snapshotAgeMin and plan.snapshotAgeMin >= 0) and (plan.snapshotAgeMin .. "m old") or "bootstrap"
    mainFrame.headerInfo:SetText(string.format(
        "Plan: |cff22d3ee%s|r (%s) • Expected Net: |cff34d399+%s|r • Snapshot: %s",
        tostring(plan.planId or "NONE"), tostring(plan.mode or "-"),
        FormatMoney(plan.expectedNetCopper or 0), ageTxt
    ))

    local canCan, usedC, maxC = CanSafelyCancel()
    local cCol = canCan and "|cff34d399" or "|cffff6b6b"
    mainFrame.guardFS:SetText(string.format("Anti-Hold Guard: %s%d / %d|r cancels (last 60m)", cCol, usedC, maxC))

    for _, r in ipairs(mainFrame.rows) do r:Hide() end
    mainFrame.deBtn:Hide()

    local y = 0
    local shown = 0

    if tab == "buy" then
        for _, b in ipairs(plan.buys or {}) do
            local have = GetBagItemCount(b.id)
            local rem = math.max(0, (b.qty or 1) - have)
            shown = shown + 1
            local row = EnsureRow(shown)
            row:SetPoint("TOPLEFT", 0, -y)
            local g = liveGuard[b.id]
            if rem == 0 then
                row.bg:SetColorTexture(0.06, 0.16, 0.11, 0.90)
            elseif g and g.status == "MOVED" then
                row.bg:SetColorTexture(0.22, 0.08, 0.08, 0.90)
            else
                row.bg:SetColorTexture(shown % 2 == 0 and 0.08 or 0.06, 0.10, 0.15, 0.88)
            end

            local badge = ""
            if rem == 0 then
                badge = " |cff34d399[DONE]|r"
            elseif g and g.status == "SAFE" then
                badge = string.format(" |cff34d399[SAFE %dx]|r", g.availUnderMax)
            elseif g and g.status == "MOVED" then
                badge = " |cffff6b6b[MOVED - SKIP]|r"
            elseif g and g.status == "WAIT" then
                badge = " |cfff59e0b[CHECKING...]|r"
            end
            row.t1:SetText(string.format("|cff94a3b8[%s]|r %s%s", b.source or "AH", b.name or ("#" .. b.id), badge))
            row.sub:SetText(string.format("Need: %d (in bags: %d) • Max unit: %s", rem, have, FormatMoney(b.maxPrice or 0)))
            row.mid:SetText("Est: " .. FormatMoney(b.estCost or 0))

            if rem == 0 then
                row.btn:Disable()
                row.btn:SetText("In Bags")
            elseif b.source == "NPC" then
                row.btn:Enable()
                row.btn:SetText("Buy NPC (" .. rem .. ")")
                row.btn:SetScript("OnClick", function() BuyNPCItem(b.id, rem) end)
            else
                row.btn:Enable()
                row.btn:SetText(g and g.status == "MOVED" and "Re-Check AH" or ("Open AH (" .. rem .. ")"))
                row.btn:SetScript("OnClick", function() OpenAHItemWithGuard(b.id, rem, b.maxPrice, b.name) end)
            end
            row:SetScript("OnClick", function()
                if rem <= 0 then return end
                if b.source == "NPC" then
                    BuyNPCItem(b.id, rem)
                else
                    OpenAHItemWithGuard(b.id, rem, b.maxPrice, b.name)
                end
            end)
            row:Show()
            y = y + 38
        end

    elseif tab == "transform" then
        local firstDEBag, firstDESlot, firstDEItemID, firstDEName
        for _, tr in ipairs(plan.transforms or {}) do
            shown = shown + 1
            local row = EnsureRow(shown)
            row:SetPoint("TOPLEFT", 0, -y)
            row.bg:SetColorTexture(shown % 2 == 0 and 0.08 or 0.06, 0.10, 0.15, 0.88)

            local stTxt = (tr.station and tr.station ~= "") and (" • Station: |cfff3c969" .. tr.station .. "|r") or ""
            row.t1:SetText(string.format("|cff22d3ee[%s]|r %s x%d", tr.kind, tr.name, tr.qty))
            local inBags = GetBagItemCount(tr.id)
            row.sub:SetText(string.format("In bags: %d%s", inBags, stTxt))
            row.mid:SetText("")

            if tr.kind == "CRAFT" then
                row.btn:Enable()
                row.btn:SetText("Craft (" .. tr.qty .. ")")
                row.btn:SetScript("OnClick", function() TryCraftSpell(tr.spellID, tr.name, tr.qty) end)
            elseif tr.kind == "VENDOR" then
                if inBags > 0 then row.btn:Enable() else row.btn:Disable() end
                row.btn:SetText("Sell Vendor")
                row.btn:SetScript("OnClick", function() SellPlannedToVendor(tr.id, tr.qty) end)
            elseif tr.kind == "DE" then
                row.btn:Disable()
                row.btn:SetText("Use DE Button ↓")
                if not firstDEBag and inBags > 0 then
                    local b, s = FindUnboundBagSlot(tr.id)
                    if b and s then
                        firstDEBag, firstDESlot, firstDEItemID, firstDEName = b, s, tr.id, tr.name
                    end
                end
            end
            row:SetScript("OnClick", nil)
            row:Show()
            y = y + 38
        end
        if firstDEBag and not InCombatLockdown() then
            mainFrame.deBtn:SetAttribute("macrotext", string.format("/cast Disenchant\n/use %d %d", firstDEBag, firstDESlot))
            mainFrame.deBtn:SetText("DE: " .. tostring(firstDEName):sub(1, 22))
            mainFrame.deBtn:SetScript("PreClick", function()
                pendingDEBracket = GetDEBracketForItem(firstDEItemID)
                pendingDETime = GetTime()
            end)
            mainFrame.deBtn:Show()
        end

    else -- Tab 3: Post & Safe Cancel
        -- A. Planned Posts from bags
        for _, p in ipairs(plan.posts or {}) do
            local have = GetBagItemCount(p.id)
            shown = shown + 1
            local row = EnsureRow(shown)
            row:SetPoint("TOPLEFT", 0, -y)
            row.bg:SetColorTexture(have > 0 and 0.07 or 0.05, have > 0 and 0.14 or 0.08, 0.14, 0.88)

            local durStr = p.duration == 1 and "2h" or (p.duration == 3 and "24h" or "8h")
            row.t1:SetText(string.format("|cff34d399[POST %s]|r %s (bags: %d)", durStr, p.name, have))
            row.sub:SetText(string.format("Stack x%d • Min: %s • %s", p.stackSize or 1, FormatMoney(p.minPrice or 0), p.hint or ""))
            row.mid:SetText("Target: " .. FormatMoney(p.targetPrice or 0))
            if have > 0 then
                row.btn:Enable()
                row.btn:SetText(string.format("Post x%d (%s)", math.min(have, p.stackSize or 1), durStr))
                row.btn:SetScript("OnClick", function() PostItemFromBags(p.id, p.name, p.targetPrice, p.duration, p.stackSize) end)
            else
                row.btn:Disable()
                row.btn:SetText("None in Bags")
            end
            row:SetScript("OnClick", nil)
            row:Show()
            y = y + 38
        end

        -- B. Undercut Auctions from Safe Cancel Scan
        for _, c in ipairs(cancelState.results) do
            shown = shown + 1
            local row = EnsureRow(shown)
            row:SetPoint("TOPLEFT", 0, -y)
            row.bg:SetColorTexture(0.20, 0.10, 0.09, 0.90)
            row.t1:SetText(string.format("|cffff6b6b[UNDERCUT]|r %s (x%d)", c.name, c.qty))
            row.sub:SetText(string.format("%d units ahead in LIFO • Right-Click to blacklist on this char", c.aheadQty))
            row.mid:SetText(string.format("You: %s / Low: %s", FormatMoney(c.myPrice), FormatMoney(c.lowPrice)))
            if canCan then
                row.btn:Enable()
                row.btn:SetText("Safe Cancel")
                row.btn:SetScript("OnClick", function()
                    local okCan = CanSafelyCancel()
                    if not okCan then
                        PrintMsg("Anti-Hold Guard limit reached for this hour.")
                        RefreshMainUI()
                        return
                    end
                    if C_AuctionHouse and C_AuctionHouse.CancelAuction then
                        pcall(C_AuctionHouse.CancelAuction, c.auctionID)
                        RecordCancelTimestamp()
                        for idx, r in ipairs(cancelState.results) do
                            if r.auctionID == c.auctionID then table.remove(cancelState.results, idx); break end
                        end
                        RefreshMainUI()
                    end
                end)
            else
                row.btn:Disable()
                row.btn:SetText("Guard Limit")
            end
            row:RegisterForClicks("LeftButtonUp", "RightButtonUp")
            row:SetScript("OnClick", function(_, btn)
                if btn == "RightButton" then
                    EnsureDB()
                    ForeverDeskDB.charBlacklists[GetCharKey()][c.itemID] = true
                    PrintMsg("Blacklisted " .. c.name .. " for " .. GetCharKey())
                    for idx, r in ipairs(cancelState.results) do
                        if r.itemID == c.itemID then table.remove(cancelState.results, idx); break end
                    end
                    RefreshMainUI()
                end
            end)
            row:Show()
            y = y + 38
        end
    end

    mainFrame.content:SetHeight(math.max(1, y))
    if shown == 0 then
        mainFrame.emptyFS:SetText("No tasks in this tab.\nGenerate a plan in ForeverDesk.exe, click 'Zapisz Plan do WoW', then /reload.")
        mainFrame.emptyFS:Show()
    else
        mainFrame.emptyFS:Hide()
    end
end

-- =========================================================================
-- MINIMAP BUTTON
-- =========================================================================
local function BuildMinimapButton()
    local btn = CreateFrame("Button", "ForeverDeskMinimapBtn", Minimap)
    btn:SetSize(31, 31)
    btn:SetFrameStrata("MEDIUM")
    btn:SetFrameLevel(8)
    btn:SetHighlightTexture("Interface\\Minimap\\UI-Minimap-ZoomButton-Highlight")

    local bg = btn:CreateTexture(nil, "BACKGROUND")
    bg:SetSize(20, 20)
    bg:SetPoint("CENTER", 0, 0)
    bg:SetColorTexture(0.05, 0.08, 0.12, 1)

    local icon = btn:CreateTexture(nil, "ARTWORK")
    icon:SetSize(18, 18)
    icon:SetPoint("CENTER", 0, 1)
    icon:SetTexture("Interface\\Icons\\INV_Misc_Coin_02")
    icon:SetTexCoord(0.08, 0.92, 0.08, 0.92)

    local border = btn:CreateTexture(nil, "OVERLAY")
    border:SetSize(53, 53)
    border:SetPoint("TOPLEFT", 0, 0)
    border:SetTexture("Interface\\Minimap\\MiniMap-TrackingBorder")

    local function UpdatePos()
        EnsureDB()
        local rad = math.rad(ForeverDeskDB.minimapAngle or 215)
        local rx = ((Minimap:GetWidth() or 190) / 2) + 10
        local ry = ((Minimap:GetHeight() or 190) / 2) + 10
        btn:ClearAllPoints()
        btn:SetPoint("CENTER", Minimap, "CENTER", math.cos(rad) * rx, math.sin(rad) * ry)
    end
    UpdatePos()
    C_Timer.After(1.0, UpdatePos)

    btn:RegisterForClicks("LeftButtonUp", "RightButtonUp")
    btn:RegisterForDrag("LeftButton")
    btn:SetScript("OnDragStart", function(self)
        self:SetScript("OnUpdate", function()
            local mx, my = Minimap:GetCenter()
            local cx, cy = GetCursorPosition()
            local sc = Minimap:GetEffectiveScale()
            ForeverDeskDB.minimapAngle = math.deg(math.atan2(cy / sc - my, cx / sc - mx))
            UpdatePos()
        end)
    end)
    btn:SetScript("OnDragStop", function(self) self:SetScript("OnUpdate", nil) end)
    btn:SetScript("OnClick", function()
        if mainFrame:IsShown() then mainFrame:Hide() else mainFrame:Show() end
    end)
    btn:SetScript("OnEnter", function(self)
        GameTooltip:SetOwner(self, "ANCHOR_LEFT")
        GameTooltip:AddLine("|cff22d3eeForeverDesk|r")
        GameTooltip:AddLine("Click: Open Execution Terminal (/fd)", 0.6, 0.9, 1)
        GameTooltip:AddLine("Drag: Move around minimap", 0.6, 0.6, 0.6)
        GameTooltip:Show()
    end)
    btn:SetScript("OnLeave", function() GameTooltip:Hide() end)
end

-- =========================================================================
-- EVENTS & HOOKS
-- =========================================================================
local evFrame = CreateFrame("Frame")
evFrame:RegisterEvent("ADDON_LOADED")
evFrame:RegisterEvent("PLAYER_ENTERING_WORLD")
evFrame:RegisterEvent("PLAYER_MONEY")
evFrame:RegisterEvent("PLAYER_LOGOUT")
evFrame:RegisterEvent("BAG_UPDATE_DELAYED")
evFrame:RegisterEvent("BANKFRAME_OPENED")
evFrame:RegisterEvent("TRADE_SKILL_SHOW")
evFrame:RegisterEvent("AUCTION_HOUSE_SHOW")
evFrame:RegisterEvent("AUCTION_HOUSE_CLOSED")
evFrame:RegisterEvent("OWNED_AUCTIONS_UPDATED")
evFrame:RegisterEvent("COMMODITY_SEARCH_RESULTS_UPDATED")
evFrame:RegisterEvent("ITEM_SEARCH_RESULTS_UPDATED")
evFrame:RegisterEvent("COMMODITY_PURCHASE_SUCCEEDED")
evFrame:RegisterEvent("COMMODITY_PURCHASE_FAILED")
evFrame:RegisterEvent("MAIL_SHOW")
evFrame:RegisterEvent("MAIL_INBOX_UPDATE")
evFrame:RegisterEvent("MAIL_CLOSED")
evFrame:RegisterEvent("CHAT_MSG_SYSTEM")
evFrame:RegisterEvent("CHAT_MSG_LOOT")
evFrame:RegisterEvent("UNIT_SPELLCAST_SUCCEEDED")

local AUCTION_WON_PAT = type(ERR_AUCTION_WON_S) == "string"
    and ("^" .. ERR_AUCTION_WON_S:gsub("([%(%)%.%%%+%-%*%?%[%]%^%$])", "%%%1"):gsub("%%%%s", "(.+)") .. "$")
    or nil

evFrame:SetScript("OnEvent", function(_, event, arg1, arg2, arg3)
    if event == "ADDON_LOADED" and arg1 == ADDON_NAME then
        EnsureDB()
        BuildMainFrame()
        BuildMailFrame()
        BuildMinimapButton()

        if MailFrame then
            MailFrame:HookScript("OnHide", function()
                mailLootRunning = false
                mailLootQueue = {}
                if mailFrame and mailFrame:IsShown() then mailFrame:Hide() end
            end)
        end

        if C_AuctionHouse and C_AuctionHouse.ConfirmCommoditiesPurchase then
            hooksecurefunc(C_AuctionHouse, "ConfirmCommoditiesPurchase", function(itemID, qty)
                if itemID and qty and qty > 0 then
                    local up = 0
                    if C_AuctionHouse.GetCommoditySearchResultInfo then
                        local info = C_AuctionHouse.GetCommoditySearchResultInfo(itemID, 1)
                        if info and info.unitPrice and info.unitPrice > 0 then up = info.unitPrice end
                    end
                    lastCommodityConfirm = { itemID = itemID, qty = qty, unitPrice = up, t = GetTime() }
                end
            end)
        end

        if C_AuctionHouse and C_AuctionHouse.PlaceBid then
            hooksecurefunc(C_AuctionHouse, "PlaceBid", function(_, bidAmount)
                local itemID = nil
                local ib = AuctionHouseFrame and AuctionHouseFrame.ItemBuyFrame
                if ib and ib.itemKey and ib.itemKey.itemID then itemID = ib.itemKey.itemID end
                if not itemID and lastOpenedAHItem and (GetTime() - lastOpenedAHItem.t) <= 60 then
                    itemID = lastOpenedAHItem.itemID
                end
                local price = tonumber(bidAmount) or 0
                if itemID and price > 0 then
                    lastItemBid = { itemID = itemID, price = price, t = GetTime() }
                end
            end)
        end

        PrintMsg("Loaded. Type /fd or click the coin icon on your minimap.")

    elseif event == "PLAYER_ENTERING_WORLD" then
        playerWorldReady = true
        C_Timer.After(1.0, FlushCharExport)

    elseif event == "PLAYER_MONEY" then
        FlushCharExport()

    elseif event == "PLAYER_LOGOUT" then
        playerWorldReady = true
        FlushCharExport()

    elseif event == "BAG_UPDATE_DELAYED" then
        FlushCharExport()
        if mainFrame and mainFrame:IsShown() then RefreshMainUI() end

    elseif event == "BANKFRAME_OPENED" then
        ScanBankForExport()

    elseif event == "TRADE_SKILL_SHOW" then
        C_Timer.After(0.2, ScanTradeSkillForExport)

    elseif event == "AUCTION_HOUSE_SHOW" then
        if C_AuctionHouse and C_AuctionHouse.QueryOwnedAuctions then
            pcall(C_AuctionHouse.QueryOwnedAuctions, {})
        end

    elseif event == "AUCTION_HOUSE_CLOSED" then
        pendingGuardID = nil
        pendingBuyAutoQty = nil
        cancelState.scanning = false
        FlushCharExport()

    elseif event == "OWNED_AUCTIONS_UPDATED" then
        OnOwnedAuctionsUpdated()

    elseif event == "COMMODITY_SEARCH_RESULTS_UPDATED" then
        ProcessCommodityGuard(arg1)
        ProcessCancelCheckCommodity(arg1)

    elseif event == "ITEM_SEARCH_RESULTS_UPDATED" then
        ProcessItemBuyGuard(arg1)
        ProcessCancelCheckItem(arg1)

    elseif event == "COMMODITY_PURCHASE_SUCCEEDED" then
        if lastCommodityConfirm and (GetTime() - lastCommodityConfirm.t) <= 15 then
            local c = lastCommodityConfirm
            local uid = string.format("buyc:%s:%d:%d:%d:%d", GetCharKey(), c.itemID, c.qty, c.unitPrice, time())
            AppendLedgerEvent(uid, "BUY", c.itemID, c.qty, c.unitPrice, 0, 0, "")
            lastCommodityConfirm = nil
            FlushCharExport()
            if mainFrame and mainFrame:IsShown() then RefreshMainUI() end
        end

    elseif event == "COMMODITY_PURCHASE_FAILED" then
        lastCommodityConfirm = nil

    elseif event == "MAIL_SHOW" then
        if mailFrame and MailFrame then
            mailFrame:ClearAllPoints()
            mailFrame:SetPoint("TOPLEFT", MailFrame, "TOPRIGHT", 8, 0)
            mailFrame:Show()
            C_Timer.After(0.25, RefreshMailUI)
        end

    elseif event == "MAIL_INBOX_UPDATE" then
        if mailFrame and mailFrame:IsShown() then RefreshMailUI() end

    elseif event == "MAIL_CLOSED" then
        mailLootRunning = false
        mailLootQueue = {}
        if mailFrame then mailFrame:Hide() end
        FlushCharExport()

    elseif event == "CHAT_MSG_SYSTEM" and type(arg1) == "string" then
        local won = (AUCTION_WON_PAT and arg1:match(AUCTION_WON_PAT)) or arg1:match("won an auction for (.+)%.?$")
        if won and lastItemBid and (GetTime() - lastItemBid.t) <= 20 then
            local b = lastItemBid
            local uid = string.format("buyi:%s:%d:%d:%d", GetCharKey(), b.itemID, b.price, time())
            AppendLedgerEvent(uid, "BUY", b.itemID, 1, b.price, 0, 0, "")
            lastItemBid = nil
            FlushCharExport()
        end

    elseif event == "UNIT_SPELLCAST_SUCCEEDED" and arg1 == "player" and arg3 == DISENCHANT_SPELL_ID then
        pendingDETime = GetTime()

    elseif event == "CHAT_MSG_LOOT" and type(arg1) == "string" then
        if pendingDEBracket and (GetTime() - pendingDETime) <= 4.0 then
            local matID = tonumber(arg1:match("|Hitem:(%d+):"))
            local qty = tonumber(arg1:match("x(%d+)")) or 1
            if matID and matID > 0 then
                AppendDEObservation(pendingDEBracket, matID, qty)
                pendingDEBracket = nil
            end
        end
    end
end)

SLASH_FOREVERDESK1 = "/fd"
SLASH_FOREVERDESK2 = "/foreverdesk"
SlashCmdList["FOREVERDESK"] = function(msg)
    msg = (msg or ""):lower():match("^%s*(.-)%s*$")
    EnsureDB()
    if msg == "buy" then ForeverDeskDB.tab = "buy"
    elseif msg == "transform" or msg == "craft" then ForeverDeskDB.tab = "transform"
    elseif msg == "post" or msg == "cancel" then ForeverDeskDB.tab = "post"
    elseif msg == "export" then FlushCharExport(); PrintMsg("State exported to SavedVariables.") ; return
    end
    RefreshMainUI()
    mainFrame:Show()
end
