package graph

import (
	"fmt"
	"math"
	"sort"
	"strconv"

	"foreverdesk/internal/catalog"
	"foreverdesk/internal/diffengine"
	"foreverdesk/internal/storage"
)

const (
	AHFeeMult        = 0.95
	NeutralAHFeeMult = 0.85
	DEPriorWeight    = 15.0
)

type StrategyKind string

const (
	StratCooldown        StrategyKind = "COOLDOWN"
	StratStructuralSnipe StrategyKind = "STRUCTURAL_SNIPE"
	StratCraftAH         StrategyKind = "CRAFT_AH"
	StratDEShuffle       StrategyKind = "DE_SHUFFLE"
	StratVendorFloor     StrategyKind = "VENDOR_FLOOR"
	StratPassiveSwing    StrategyKind = "PASSIVE_SWING"
	StratMicroReset      StrategyKind = "MICRO_RESET"
	StratCrossFaction    StrategyKind = "CROSS_FACTION"
)

type BuyLeg struct {
	ItemID       int    `json:"item_id"`
	ItemKey      string `json:"item_key"`
	Name         string `json:"name"`
	Qty          int    `json:"qty"`
	TotalCost    int64  `json:"total_cost"`
	MaxUnitPrice int64  `json:"max_unit_price"`
	Source       string `json:"source"` // "AH" | "NPC"
}

type TransformLeg struct {
	Kind        string  `json:"kind"` // "CRAFT" | "DE" | "VENDOR"
	SpellID     int     `json:"spell_id,omitempty"`
	ItemID      int     `json:"item_id"`
	Name        string  `json:"name"`
	Qty         int     `json:"qty"`
	Station     string  `json:"station,omitempty"`
	CastSecEach float64 `json:"cast_sec_each"`
}

type SellLeg struct {
	ItemID        int    `json:"item_id"`
	ItemKey       string `json:"item_key"`
	Name          string `json:"name"`
	Qty           int    `json:"qty"`
	UnitPrice     int64  `json:"unit_price"`
	MinUnitPrice  int64  `json:"min_unit_price"`
	Channel       string `json:"channel"` // "AH" | "VENDOR" | "NEUTRAL_AH"
	DurationCode  int    `json:"duration_code"`
	StackSize     int    `json:"stack_size"`
	WindowHint    string `json:"window_hint"`
}

type HardFloorInfo struct {
	FloorCopper int64  `json:"floor_copper"`
	Source      string `json:"source"` // "VENDOR" | "DE" | "CRAFT_FLOOR" | "VWAP7D"
	VendorVal   int64  `json:"vendor_val"`
	DEVal       int64  `json:"de_val"`
	CraftFloor  int64  `json:"craft_floor"`
	VWAPFloor   int64  `json:"vwap_floor"`
}

type Opportunity struct {
	ID                  string         `json:"id"`
	Strategy            StrategyKind   `json:"strategy"`
	DemandTag           string         `json:"demand_tag,omitempty"` // "WAYLAID_CRATE" | "CRAFTSMAN_WRIT" | ""
	PrimaryItemID       int            `json:"primary_item_id"`
	PrimaryItemKey      string         `json:"primary_item_key"`
	Title               string         `json:"title"`
	RiskTier            string         `json:"risk_tier"` // "LOW" | "MED" | "HIGH"
	ActiveOnly          bool           `json:"active_only"`
	RequiresChar        string         `json:"requires_char,omitempty"`
	RequiresSpellID     int            `json:"requires_spell_id,omitempty"`
	IsKnownByUser       bool           `json:"is_known_by_user"`
	Units               int            `json:"units"`
	MaxMarketUnits      int            `json:"max_market_units"`
	CapitalCopper       int64          `json:"capital_copper"`
	GrossRevenueCopper  int64          `json:"gross_revenue_copper"`
	NetProfitCopper     int64          `json:"net_profit_copper"`
	ExpectedDepositLoss int64          `json:"expected_deposit_loss"`
	ROIPct              float64        `json:"roi_pct"`
	ActiveMinutes       float64        `json:"active_minutes"`
	EstHoldDays         float64        `json:"est_hold_days"`
	RAGPM               float64        `json:"ragpm"` // Risk-Adjusted Gold per Active Minute (gold/min)
	ROCD                float64        `json:"rocd"`  // Return on Capital per Day (%)
	Confidence          float64        `json:"confidence"`
	PersonalFriction    float64        `json:"personal_friction"`
	LIFOHalfLifeMin     float64        `json:"lifo_half_life_min"`
	SellThroughRate     float64        `json:"sell_through_rate"`
	RealizedVol24h      float64        `json:"realized_vol_24h"`
	HardFloor           HardFloorInfo  `json:"hard_floor"`
	Reason              string         `json:"reason"`
	BuyLegs             []BuyLeg       `json:"buy_legs"`
	TransformLegs       []TransformLeg `json:"transform_legs"`
	SellLegs            []SellLeg      `json:"sell_legs"`
}

type Input struct {
	Catalog            *catalog.Catalog
	Summaries          map[string]*storage.ItemSummary
	LiveOrderbook      map[string][]storage.RawAuction
	DEObservations     map[string][]storage.DEObservation
	Chars              []storage.CharSnapshot
	PersonalFriction   map[int]float64
	AllianceSummaries  map[string]*storage.ItemSummary // optional for cross-faction radar
	EnableCrossFaction bool
	KnownRecipesOnly   bool
	NowUnix            int64
}

type Engine struct {
	in             Input
	knownBySpell   map[int]string // spellID -> charKey
	readyCDBySpell map[int]string // spellID -> charKey with ready CD
	hasEnchanting  bool
	enchanterChar  string
	summaryByID    map[int]*storage.ItemSummary
	deValueCache   map[string]deEval
}

type deEval struct {
	evNetCopper int64
	confidence  float64
	topMats     []struct {
		itemID      int
		expectedQty float64
		unitPrice   int64
	}
}

func Evaluate(in Input) []Opportunity {
	e := &Engine{
		in:             in,
		knownBySpell:   make(map[int]string),
		readyCDBySpell: make(map[int]string),
		summaryByID:    make(map[int]*storage.ItemSummary),
		deValueCache:   make(map[string]deEval),
	}

	for _, ch := range in.Chars {
		for sl, spells := range ch.Recipes {
			if sl == 333 && len(spells) > 0 {
				e.hasEnchanting = true
				if e.enchanterChar == "" {
					e.enchanterChar = ch.CharKey
				}
			}
			for _, sid := range spells {
				if sid == 13262 { // Disenchant spell
					e.hasEnchanting = true
					if e.enchanterChar == "" {
						e.enchanterChar = ch.CharKey
					}
				}
				if _, ok := e.knownBySpell[sid]; !ok {
					e.knownBySpell[sid] = ch.CharKey
				}
				readyAt := ch.Cooldowns[sid]
				if readyAt <= in.NowUnix {
					e.readyCDBySpell[sid] = ch.CharKey
				}
			}
		}
	}

	for k, sm := range in.Summaries {
		// Prefer exact base item key ("12345") over random-suffix variant when indexing by itemID
		if k == strconv.Itoa(sm.ItemID) {
			e.summaryByID[sm.ItemID] = sm
		} else if _, exists := e.summaryByID[sm.ItemID]; !exists {
			e.summaryByID[sm.ItemID] = sm
		}
	}

	var opps []Opportunity
	opps = append(opps, e.evalRecipes()...)
	opps = append(opps, e.evalBoEDisenchants()...)
	opps = append(opps, e.evalStructuralSnipesAndSwings()...)
	if in.EnableCrossFaction && len(in.AllianceSummaries) > 0 {
		opps = append(opps, e.evalCrossFaction()...)
	}

	sort.Slice(opps, func(i, j int) bool {
		if opps[i].RAGPM != opps[j].RAGPM {
			return opps[i].RAGPM > opps[j].RAGPM
		}
		return opps[i].NetProfitCopper > opps[j].NetProfitCopper
	})
	return opps
}

// ComputeHardFloor exposes transparent downside floor calculation for any item (used by both Graph and UI Radar).
func ComputeHardFloor(in Input, itemKey string, itemID int) HardFloorInfo {
	e := &Engine{
		in:           in,
		summaryByID:  make(map[int]*storage.ItemSummary),
		deValueCache: make(map[string]deEval),
	}
	for k, sm := range in.Summaries {
		if k == strconv.Itoa(sm.ItemID) {
			e.summaryByID[sm.ItemID] = sm
		} else if _, exists := e.summaryByID[sm.ItemID]; !exists {
			e.summaryByID[sm.ItemID] = sm
		}
	}
	return e.hardFloor(itemKey, itemID)
}

func (e *Engine) clearingPrice(itemID int) int64 {
	sm := e.summaryByID[itemID]
	if sm == nil {
		return 0
	}
	if sm.VWAP7d > 0 && sm.FloorPrice > 0 {
		// Conservative clearing estimate: never exceed 1.15x live floor when book is deeper
		capP := int64(float64(sm.FloorPrice) * 1.25)
		if sm.DepthP10Price > capP {
			capP = sm.DepthP10Price
		}
		if sm.VWAP7d < capP {
			return sm.VWAP7d
		}
		return capP
	}
	if sm.VWAP7d > 0 {
		return sm.VWAP7d
	}
	return sm.FloorPrice
}

func (e *Engine) buyFromMarket(itemKey string, itemID int, qty int) (totalCost int64, maxUnit int64, avail int, source string) {
	if qty <= 0 {
		return 0, 0, 0, "AH"
	}
	// Check verified unlimited NPC vendor supply first
	npcPrice, isNPC := e.in.Catalog.VendorBuy[itemID]
	ahBook := e.in.LiveOrderbook[itemKey]
	if len(ahBook) > 0 {
		cost, maxU, got := diffengine.OrderbookBuyCost(ahBook, qty)
		if isNPC && (got < qty || npcPrice*int64(qty) <= cost) {
			return npcPrice * int64(qty), npcPrice, qty, "NPC"
		}
		if got > 0 {
			return cost, maxU, got, "AH"
		}
	}

	// Fallback to summary floor price (bootstrap or missing raw book)
	if sm := e.in.Summaries[itemKey]; sm != nil && sm.FloorPrice > 0 {
		if isNPC && npcPrice <= sm.FloorPrice {
			return npcPrice * int64(qty), npcPrice, qty, "NPC"
		}
		av := sm.TotalQtyNow
		if av <= 0 {
			av = qty
		}
		got := minInt(qty, av)
		return sm.FloorPrice * int64(got), sm.FloorPrice, got, "AH"
	}
	if isNPC {
		return npcPrice * int64(qty), npcPrice, qty, "NPC"
	}
	return 0, 0, 0, "NONE"
}

func (e *Engine) evalDEBracket(bracket string) deEval {
	if cached, ok := e.deValueCache[bracket]; ok {
		return cached
	}
	priors := e.in.Catalog.DEPriors[bracket]
	obsList := e.in.DEObservations[bracket]

	obsMap := make(map[int]storage.DEObservation, len(obsList))
	sampleN := 0
	for _, o := range obsList {
		obsMap[o.MatItemID] = o
		if o.SampleN > sampleN {
			sampleN = o.SampleN
		}
	}

	matSet := make(map[int]float64)
	for _, p := range priors {
		matSet[p.MatItemID] = p.ExpectedQty
	}
	for mid := range obsMap {
		if _, exists := matSet[mid]; !exists {
			matSet[mid] = 0
		}
	}

	var ev float64
	var res deEval
	for mid, priorQty := range matSet {
		obsQty := 0.0
		if o, ok := obsMap[mid]; ok {
			obsQty = float64(o.TotalQty)
		}
		postQty := (priorQty*DEPriorWeight + obsQty) / (DEPriorWeight + float64(sampleN))
		p := e.clearingPrice(mid)
		if p <= 0 {
			continue
		}
		ev += postQty * float64(p) * AHFeeMult
		res.topMats = append(res.topMats, struct {
			itemID      int
			expectedQty float64
			unitPrice   int64
		}{itemID: mid, expectedQty: postQty, unitPrice: p})
	}
	res.evNetCopper = int64(math.Round(ev))
	// Confidence rises from 0.78 (prior only) up to 0.96 with empirical samples
	res.confidence = math.Min(0.96, 0.78+0.18*(float64(sampleN)/(float64(sampleN)+25.0)))
	e.deValueCache[bracket] = res
	return res
}

func (e *Engine) acquirePlan(itemID int, qty int, depth int, visiting map[int]bool) (cost int64, buys []BuyLeg, crafts []TransformLeg, ok bool) {
	itemKey := strconv.Itoa(itemID)
	ahCost, maxU, got, src := e.buyFromMarket(itemKey, itemID, qty)
	bestOK := (got == qty && ahCost > 0)
	bestCost := ahCost
	var bestBuys []BuyLeg
	var bestCrafts []TransformLeg
	if bestOK {
		bestBuys = []BuyLeg{{
			ItemID:       itemID,
			ItemKey:      itemKey,
			Name:         e.in.Catalog.ItemName(itemID),
			Qty:          qty,
			TotalCost:    ahCost,
			MaxUnitPrice: maxU,
			Source:       src,
		}}
	}

	// Only recurse into intermediate crafts up to depth 2 (e.g. Ore -> Bar -> Bolt -> Item)
	if depth >= 2 || visiting[itemID] {
		return bestCost, bestBuys, bestCrafts, bestOK
	}

	recs := e.in.Catalog.RecipesByOutput[itemID]
	if len(recs) == 0 {
		return bestCost, bestBuys, bestCrafts, bestOK
	}

	visiting[itemID] = true
	defer delete(visiting, itemID)

	for _, rec := range recs {
		if rec.CooldownSec >= 3600 {
			continue // Never consume daily cooldowns as cheap intermediate crafting path
		}
		if e.in.KnownRecipesOnly && len(e.in.Chars) > 0 {
			if _, known := e.knownBySpell[rec.SpellID]; !known {
				continue
			}
		}
		craftsNeeded := int(math.Ceil(float64(qty) / float64(maxInt(1, rec.CraftedQty))))
		var cCost int64
		var cBuys []BuyLeg
		var cCrafts []TransformLeg
		recOK := true
		for _, rg := range rec.Reagents {
			subCost, subBuys, subCrafts, okSub := e.acquirePlan(rg[0], rg[1]*craftsNeeded, depth+1, visiting)
			if !okSub {
				recOK = false
				break
			}
			cCost += subCost
			cBuys = append(cBuys, subBuys...)
			cCrafts = append(cCrafts, subCrafts...)
		}
		if !recOK || cCost <= 0 {
			continue
		}
		// Add small opportunity cost for cast time so we only craft intermediate if genuinely cheaper
		timeTax := int64(rec.CastSec * float64(craftsNeeded) * 15.0)
		if !bestOK || cCost+timeTax < bestCost {
			bestOK = true
			bestCost = cCost
			bestBuys = mergeBuyLegs(cBuys)
			bestCrafts = append(cCrafts, TransformLeg{
				Kind:        "CRAFT",
				SpellID:     rec.SpellID,
				ItemID:      rec.CraftedID,
				Name:        rec.Name,
				Qty:         craftsNeeded,
				Station:     rec.Station,
				CastSecEach: rec.CastSec,
			})
		}
	}

	return bestCost, bestBuys, bestCrafts, bestOK
}

func (e *Engine) hardFloor(itemKey string, itemID int) HardFloorInfo {
	var hf HardFloorInfo
	if it, ok := e.in.Catalog.Items[itemID]; ok && it.SellPrice > 0 {
		hf.VendorVal = it.SellPrice
		hf.FloorCopper = hf.VendorVal
		hf.Source = "VENDOR"
	}
	if br, ok := e.in.Catalog.DEBracket(itemID); ok {
		de := e.evalDEBracket(br)
		if de.evNetCopper > 0 {
			hf.DEVal = de.evNetCopper
			if hf.DEVal > hf.FloorCopper {
				hf.FloorCopper = hf.DEVal
				hf.Source = "DE"
			}
		}
	}
	if recs := e.in.Catalog.RecipesByOutput[itemID]; len(recs) > 0 {
		var minCraft int64
		for _, r := range recs {
			if r.CooldownSec >= 3600 {
				continue
			}
			var rc int64
			ok := true
			for _, rg := range r.Reagents {
				c, _, got, _ := e.buyFromMarket(strconv.Itoa(rg[0]), rg[0], rg[1])
				if got < rg[1] || c <= 0 {
					ok = false
					break
				}
				rc += c
			}
			if ok && rc > 0 {
				unitC := rc / int64(maxInt(1, r.CraftedQty))
				if minCraft == 0 || unitC < minCraft {
					minCraft = unitC
				}
			}
		}
		if minCraft > 0 {
			hf.CraftFloor = int64(float64(minCraft) * 0.80)
			// Only trust CraftFloor as an AH price floor when actual 7d clearing VWAP confirms
			// players pay near craft cost (protects against profession-leveling dumps like Mithril Spurs).
			sm := e.in.Summaries[itemKey]
			if sm != nil && sm.VWAP7d > 0 && hf.CraftFloor <= int64(float64(sm.VWAP7d)*0.85) && hf.CraftFloor > hf.FloorCopper {
				hf.FloorCopper = hf.CraftFloor
				hf.Source = "CRAFT_FLOOR"
			}
		}
	}
	if sm := e.in.Summaries[itemKey]; sm != nil && sm.VWAP7d > 0 && sm.RealizedVol24h >= 2 {
		hf.VWAPFloor = int64(float64(sm.VWAP7d) * 0.72)
		if hf.VWAPFloor > hf.FloorCopper {
			hf.FloorCopper = hf.VWAPFloor
			hf.Source = "VWAP7D"
		}
	}
	return hf
}

func (e *Engine) personalFriction(itemID int) float64 {
	if f, ok := e.in.PersonalFriction[itemID]; ok && f > 0 {
		return f
	}
	return 1.0
}

func (e *Engine) evalRecipes() []Opportunity {
	var out []Opportunity
	strictKnown := e.in.KnownRecipesOnly && len(e.in.Chars) > 0
	for _, rec := range e.in.Catalog.Recipes {
		_, isKnown := e.knownBySpell[rec.SpellID]
		if strictKnown && !isKnown {
			continue
		}
		outMeta, hasMeta := e.in.Catalog.Items[rec.CraftedID]
		if !hasMeta {
			continue
		}
		cqty := maxInt(1, rec.CraftedQty)
		isCD := rec.CooldownSec >= 3600

		// Determine practical batch size based on strategy channel
		visiting := map[int]bool{rec.CraftedID: true}
		var oneCost int64
		var oneBuys []BuyLeg
		var oneCrafts []TransformLeg
		ok1 := true
		for _, rg := range rec.Reagents {
			c, b, cr, ok := e.acquirePlan(rg[0], rg[1], 0, visiting)
			if !ok {
				ok1 = false
				break
			}
			oneCost += c
			oneBuys = append(oneBuys, b...)
			oneCrafts = append(oneCrafts, cr...)
		}
		if !ok1 || oneCost <= 0 {
			continue
		}

		// 1. VENDOR FLOOR SHUFFLE (zero market risk!)
		vendorRev1 := outMeta.SellPrice * int64(cqty)
		if !isCD && vendorRev1 > oneCost {
			// Try a practical batch of up to 40 crafts (or max orderbook depth available)
			batchCrafts := e.findProfitableBatch(rec, 40, func(n int, cost int64) int64 {
				return vendorRev1*int64(n) - cost
			})
			if batchCrafts > 0 {
				bCost, bBuys, bCrafts, okB := e.buildBatchPlan(rec, batchCrafts)
				if okB && vendorRev1*int64(batchCrafts) > bCost+200 && float64(vendorRev1*int64(batchCrafts)-bCost)/float64(bCost)*100.0 >= 15.0 {
					net := vendorRev1*int64(batchCrafts) - bCost
					activeMin := math.Max(1.0, (totalCastSec(bCrafts)+float64(len(bBuys))*12.0+15.0)/60.0)
					ragpm := (float64(net) / 10000.0) / activeMin * 0.98
					out = append(out, Opportunity{
						ID:                 fmt.Sprintf("vendor:%d", rec.SpellID),
						Strategy:           StratVendorFloor,
						PrimaryItemID:      rec.CraftedID,
						PrimaryItemKey:     strconv.Itoa(rec.CraftedID),
						Title:              fmt.Sprintf("%s → Vendor (%dx)", rec.Name, batchCrafts*cqty),
						RiskTier:           "LOW",
						RequiresSpellID:    rec.SpellID,
						RequiresChar:       e.knownBySpell[rec.SpellID],
						IsKnownByUser:      isKnown,
						Units:              batchCrafts * cqty,
						MaxMarketUnits:     batchCrafts * cqty,
						CapitalCopper:      bCost,
						GrossRevenueCopper: vendorRev1 * int64(batchCrafts),
						NetProfitCopper:    net,
						ROIPct:             (float64(net) / float64(bCost)) * 100.0,
						ActiveMinutes:      activeMin,
						EstHoldDays:        0.02,
						RAGPM:              ragpm,
						ROCD:               (float64(net) / float64(bCost)) * 100.0 * 10.0,
						Confidence:         0.98,
						PersonalFriction:   1.0,
						LIFOHalfLifeMin:    999,
						SellThroughRate:    1.0,
						RealizedVol24h:     999,
						HardFloor:          HardFloorInfo{FloorCopper: outMeta.SellPrice, Source: "VENDOR", VendorVal: outMeta.SellPrice},
						Reason:             fmt.Sprintf("0%% ryzyka AH — pewny zysk u kupca %s na %d craftach (%.1f min).", formatGold(net), batchCrafts, activeMin),
						BuyLegs:            bBuys,
						TransformLegs: append(bCrafts, TransformLeg{
							Kind: "VENDOR", ItemID: rec.CraftedID, Name: outMeta.Name, Qty: batchCrafts * cqty, CastSecEach: 0.2,
						}),
						SellLegs: []SellLeg{{
							ItemID: rec.CraftedID, ItemKey: strconv.Itoa(rec.CraftedID), Name: outMeta.Name,
							Qty: batchCrafts * cqty, UnitPrice: outMeta.SellPrice, MinUnitPrice: outMeta.SellPrice,
							Channel: "VENDOR", WindowHint: "Instant NPC",
						}},
					})
				}
			}
		}

		// 2. CRAFT -> DISENCHANT -> SELL MATS SHUFFLE (requires Enchanting when filtering by user characters)
		if !isCD && outMeta.Bonding != 1 && (!strictKnown || e.hasEnchanting) {
			if br, okDE := e.in.Catalog.DEBracket(rec.CraftedID); okDE {
				de := e.evalDEBracket(br)
				if de.evNetCopper*int64(cqty) > int64(float64(oneCost)*1.08) {
					batchCrafts := e.findProfitableBatch(rec, 25, func(n int, cost int64) int64 {
						return de.evNetCopper*int64(n*cqty) - cost
					})
					if batchCrafts > 0 {
						bCost, bBuys, bCrafts, okB := e.buildBatchPlan(rec, batchCrafts)
						if okB {
							expRev := de.evNetCopper * int64(batchCrafts*cqty)
							net := expRev - bCost
							if net >= 1500 && float64(net)/float64(bCost) >= 0.15 {
								// Compute blended LIFO half-life of resulting DE mats
								minHL := 120.0
								minVol := 999.0
								var sellLegs []SellLeg
								for _, tm := range de.topMats {
									estQty := int(math.Round(tm.expectedQty * float64(batchCrafts*cqty)))
									if estQty <= 0 {
										continue
									}
									if sm := e.summaryByID[tm.itemID]; sm != nil {
										if sm.LIFOHalfLifeMin < minHL {
											minHL = sm.LIFOHalfLifeMin
										}
										if sm.RealizedVol24h < minVol {
											minVol = sm.RealizedVol24h
										}
									}
									sellLegs = append(sellLegs, SellLeg{
										ItemID: tm.itemID, ItemKey: strconv.Itoa(tm.itemID), Name: e.in.Catalog.ItemName(tm.itemID),
										Qty: estQty, UnitPrice: tm.unitPrice, MinUnitPrice: int64(float64(tm.unitPrice) * 0.90),
										Channel: "AH", DurationCode: 2, StackSize: 10, WindowHint: "Enchanting mats (0 depozytu)",
									})
								}
								activeMin := math.Max(1.5, (totalCastSec(bCrafts)+float64(batchCrafts*cqty)*2.0+float64(len(bBuys))*12.0)/60.0)
								pf := e.personalFriction(rec.CraftedID)
								ragpm := (float64(net) / 10000.0) / activeMin * de.confidence * pf
								out = append(out, Opportunity{
									ID:                 fmt.Sprintf("de_craft:%d", rec.SpellID),
									Strategy:           StratDEShuffle,
									PrimaryItemID:      rec.CraftedID,
									PrimaryItemKey:     strconv.Itoa(rec.CraftedID),
									Title:              fmt.Sprintf("%s → Disenchant (%dx)", rec.Name, batchCrafts*cqty),
									RiskTier:           "LOW",
									RequiresSpellID:    rec.SpellID,
									RequiresChar:       e.knownBySpell[rec.SpellID],
									IsKnownByUser:      isKnown,
									Units:              batchCrafts * cqty,
									MaxMarketUnits:     maxInt(batchCrafts*cqty, int(minVol*0.4)),
									CapitalCopper:      bCost,
									GrossRevenueCopper: expRev,
									NetProfitCopper:    net,
									ROIPct:             (float64(net) / float64(bCost)) * 100.0,
									ActiveMinutes:      activeMin,
									EstHoldDays:        0.35,
									RAGPM:              ragpm,
									ROCD:               (float64(net) / float64(bCost)) * 100.0 / 0.35,
									Confidence:         de.confidence,
									PersonalFriction:   pf,
									LIFOHalfLifeMin:    minHL,
									SellThroughRate:    0.85,
									RealizedVol24h:     minVol,
									HardFloor:          HardFloorInfo{FloorCopper: de.evNetCopper, Source: "DE", DEVal: de.evNetCopper},
									Reason:             fmt.Sprintf("DE Shuffle (bracket %s): EV %s/szt. vs koszt craftu %s/szt., 0 depozytu na matsy ench.", br, formatGold(de.evNetCopper), formatGold(bCost/int64(batchCrafts*cqty))),
									BuyLegs:            bBuys,
									TransformLegs: append(bCrafts, TransformLeg{
										Kind: "DE", ItemID: rec.CraftedID, Name: outMeta.Name, Qty: batchCrafts * cqty, CastSecEach: 2.0,
									}),
									SellLegs: sellLegs,
								})
							}
						}
					}
				}
			}
		}

		// 3. COOLDOWN PRINTERS & CRAFT -> AH
		if outMeta.Bonding == 1 {
			continue // BoP cannot be sold on AH
		}
		sm := e.summaryByID[rec.CraftedID]
		if sm == nil || sm.FloorPrice <= 0 {
			continue
		}
		sellUnit := e.clearingPrice(rec.CraftedID)
		if sellUnit <= 0 {
			continue
		}

		demandTag := ""
		demandMult := 1.0
		if e.in.Catalog.WaylaidTargetSet[rec.CraftedID] {
			demandTag = "WAYLAID_CRATE"
			demandMult = 1.15
		} else if e.in.Catalog.WritTargetSet[rec.CraftedID] {
			demandTag = "CRAFTSMAN_WRIT"
			demandMult = 1.15
		}

		if isCD {
			net1 := int64(float64(sellUnit*int64(cqty))*AHFeeMult) - oneCost
			if net1 >= 5000 { // >= 50s for cooldown
				activeMin := 1.0
				cdChar := e.readyCDBySpell[rec.SpellID]
				if cdChar == "" {
					cdChar = e.knownBySpell[rec.SpellID]
				}
				out = append(out, Opportunity{
					ID:                 fmt.Sprintf("cd:%d", rec.SpellID),
					Strategy:           StratCooldown,
					DemandTag:          demandTag,
					PrimaryItemID:      rec.CraftedID,
					PrimaryItemKey:     strconv.Itoa(rec.CraftedID),
					Title:              fmt.Sprintf("CD: %s", rec.Name),
					RiskTier:           "LOW",
					RequiresSpellID:    rec.SpellID,
					RequiresChar:       cdChar,
					IsKnownByUser:      isKnown,
					Units:              cqty,
					MaxMarketUnits:     cqty,
					CapitalCopper:      oneCost,
					GrossRevenueCopper: sellUnit * int64(cqty),
					NetProfitCopper:    net1,
					ROIPct:             (float64(net1) / float64(oneCost)) * 100.0,
					ActiveMinutes:      activeMin,
					EstHoldDays:        0.25,
					RAGPM:              (float64(net1) / 10000.0) / activeMin * 0.95,
					ROCD:               (float64(net1) / float64(oneCost)) * 100.0 * 4.0,
					Confidence:         0.95,
					PersonalFriction:   1.0,
					LIFOHalfLifeMin:    math.Max(45, sm.LIFOHalfLifeMin),
					SellThroughRate:    math.Max(0.80, sm.SellThroughRate),
					RealizedVol24h:     sm.RealizedVol24h,
					HardFloor:          e.hardFloor(sm.ItemKey, rec.CraftedID),
					Reason:             fmt.Sprintf("Dzienny cooldown: zysk netto %s w 1 kliknięcie (popyt ~%.0f/d).", formatGold(net1), sm.RealizedVol24h),
					BuyLegs:            mergeBuyLegs(oneBuys),
					TransformLegs: append(oneCrafts, TransformLeg{
						Kind: "CRAFT", SpellID: rec.SpellID, ItemID: rec.CraftedID, Name: rec.Name, Qty: 1, Station: rec.Station, CastSecEach: rec.CastSec,
					}),
					SellLegs: []SellLeg{{
						ItemID: rec.CraftedID, ItemKey: sm.ItemKey, Name: outMeta.Name,
						Qty: cqty, UnitPrice: sellUnit, MinUnitPrice: int64(float64(oneCost)/AHFeeMult/float64(cqty)) + 100,
						Channel: "AH", DurationCode: 2, StackSize: 1, WindowHint: fmt.Sprintf("Szczyt ~%02d:00", sm.PeakHour),
					}},
				})
			}
			continue
		}

		// Standard CRAFT -> AH (require real liquidity & meaningful daily gold turnover!)
		minVol := 2.0
		if sellUnit >= 200000 { // >= 20g gear/consumable
			minVol = 1.0
		}
		if sm.RealizedVol24h < minVol || sellUnit < 500 || sm.RealizedVol24h*float64(sellUnit) < 30000 {
			continue
		}

		// Target batch: at most 25% of daily realized volume, capped at 30 crafts
		maxCrafts := maxInt(1, minInt(30, int(math.Floor((sm.RealizedVol24h*0.25)/float64(cqty)))))
		depPerCraft := e.in.Catalog.EstimateDeposit(rec.CraftedID, cqty, 2)
		expRelists := 1.0 / math.Max(0.25, sm.SellThroughRate)
		expDepLoss1 := int64(float64(depPerCraft) * math.Max(0, expRelists-1.0))

		batchCrafts := e.findProfitableBatch(rec, maxCrafts, func(n int, cost int64) int64 {
			rev := int64(float64(sellUnit*int64(n*cqty)) * AHFeeMult)
			return rev - cost - expDepLoss1*int64(n)
		})
		if batchCrafts <= 0 {
			continue
		}
		bCost, bBuys, bCrafts, okB := e.buildBatchPlan(rec, batchCrafts)
		if !okB || bCost <= 0 {
			continue
		}
		grossRev := sellUnit * int64(batchCrafts*cqty)
		depLoss := expDepLoss1 * int64(batchCrafts)
		net := int64(float64(grossRev)*AHFeeMult) - bCost - depLoss
		roi := (float64(net) / float64(bCost)) * 100.0
		if net < 1000 || roi < 15.0 {
			continue
		}

		activeMin := math.Max(1.0, (totalCastSec(bCrafts)+float64(len(bBuys))*12.0+25.0)/60.0)
		holdDays := math.Max(0.15, float64(batchCrafts*cqty)/math.Max(1.0, sm.RealizedVol24h)*1.5)
		conf := confidenceFromSummary(sm)
		pf := e.personalFriction(rec.CraftedID)
		liqPenalty := 1.0 / (1.0 + holdDays*0.35)
		ragpm := (float64(net) / 10000.0) / activeMin * conf * pf * liqPenalty * demandMult

		risk := "LOW"
		if sm.LIFOHalfLifeMin < 20 || sm.SellThroughRate < 0.50 || holdDays > 1.5 {
			risk = "MED"
		}
		durCode := 2 // 8h default
		if sm.LIFOHalfLifeMin < 25 {
			durCode = 1 // 2h on competitive markets
		}
		stackSz := suggestStack(outMeta.StackSize, sm.RealizedVol24h, batchCrafts*cqty)

		out = append(out, Opportunity{
			ID:                  fmt.Sprintf("craft_ah:%d", rec.SpellID),
			Strategy:            StratCraftAH,
			DemandTag:           demandTag,
			PrimaryItemID:       rec.CraftedID,
			PrimaryItemKey:      sm.ItemKey,
			Title:               fmt.Sprintf("Craft: %s (%dx)", rec.Name, batchCrafts*cqty),
			RiskTier:            risk,
			RequiresSpellID:     rec.SpellID,
			RequiresChar:        e.knownBySpell[rec.SpellID],
			IsKnownByUser:       isKnown,
			Units:               batchCrafts * cqty,
			MaxMarketUnits:      maxInt(batchCrafts*cqty, int(sm.RealizedVol24h*0.4)),
			CapitalCopper:       bCost,
			GrossRevenueCopper:  grossRev,
			NetProfitCopper:     net,
			ExpectedDepositLoss: depLoss,
			ROIPct:              roi,
			ActiveMinutes:       activeMin,
			EstHoldDays:         holdDays,
			RAGPM:               ragpm,
			ROCD:                roi / holdDays,
			Confidence:          conf,
			PersonalFriction:    pf,
			LIFOHalfLifeMin:     sm.LIFOHalfLifeMin,
			SellThroughRate:     sm.SellThroughRate,
			RealizedVol24h:      sm.RealizedVol24h,
			HardFloor:           e.hardFloor(sm.ItemKey, rec.CraftedID),
			Reason: fmt.Sprintf(
				"Sprzedaż ~%.0f/d, LIFO half-life %.0f min, marża netto +%.0f%% (%s)%s.",
				sm.RealizedVol24h, sm.LIFOHalfLifeMin, roi, formatGold(net),
				demandTagNote(demandTag),
			),
			BuyLegs:       bBuys,
			TransformLegs: bCrafts,
			SellLegs: []SellLeg{{
				ItemID: rec.CraftedID, ItemKey: sm.ItemKey, Name: outMeta.Name,
				Qty: batchCrafts * cqty, UnitPrice: sellUnit,
				MinUnitPrice: int64(math.Ceil(float64(bCost)/float64(batchCrafts*cqty)/AHFeeMult)) + 50,
				Channel: "AH", DurationCode: durCode, StackSize: stackSz,
				WindowHint: fmt.Sprintf("Szczyt ~%02d:00", sm.PeakHour),
			}},
		})
	}
	return out
}

// evalBoEDisenchants scans live AH for cheap BoE green/blue gear whose price sits below expected Disenchant EV.
func (e *Engine) evalBoEDisenchants() []Opportunity {
	if e.in.KnownRecipesOnly && len(e.in.Chars) > 0 && !e.hasEnchanting {
		return nil
	}
	var out []Opportunity
	for itemKey, sm := range e.in.Summaries {
		if sm.FloorPrice <= 0 {
			continue
		}
		br, okDE := e.in.Catalog.DEBracket(sm.ItemID)
		if !okDE {
			continue
		}
		de := e.evalDEBracket(br)
		if de.evNetCopper <= int64(float64(sm.FloorPrice)*1.18) {
			continue
		}
		// Count how many cheap units exist below 85% of EV_DE
		maxUnit := int64(float64(de.evNetCopper) * 0.85)
		qty := 1
		cost := sm.FloorPrice
		if book := e.in.LiveOrderbook[itemKey]; len(book) > 0 {
			qty = 0
			cost = 0
			for _, a := range book {
				if a.UnitPrice <= maxUnit && qty < 15 {
					take := minInt(a.Quantity, 15-qty)
					qty += take
					cost += int64(take) * a.UnitPrice
				}
			}
		}
		if qty <= 0 || cost <= 0 {
			continue
		}
		expRev := de.evNetCopper * int64(qty)
		net := expRev - cost
		if net < 1500 {
			continue
		}
		nm := e.in.Catalog.ItemName(sm.ItemID)
		activeMin := math.Max(1.0, (float64(qty)*3.5+20.0)/60.0)
		ragpm := (float64(net) / 10000.0) / activeMin * de.confidence
		var sellLegs []SellLeg
		for _, tm := range de.topMats {
			estQ := maxInt(1, int(math.Round(tm.expectedQty*float64(qty))))
			sellLegs = append(sellLegs, SellLeg{
				ItemID: tm.itemID, ItemKey: strconv.Itoa(tm.itemID), Name: e.in.Catalog.ItemName(tm.itemID),
				Qty: estQ, UnitPrice: tm.unitPrice, MinUnitPrice: int64(float64(tm.unitPrice) * 0.90),
				Channel: "AH", DurationCode: 2, StackSize: 10, WindowHint: "Enchanting mats",
			})
		}
		out = append(out, Opportunity{
			ID:                 "de_boe:" + itemKey,
			Strategy:           StratDEShuffle,
			PrimaryItemID:      sm.ItemID,
			PrimaryItemKey:     itemKey,
			Title:              fmt.Sprintf("BoE → DE: %s (%dx)", nm, qty),
			RiskTier:           "LOW",
			RequiresChar:       e.enchanterChar,
			IsKnownByUser:      e.hasEnchanting,
			Units:              qty,
			MaxMarketUnits:     qty,
			CapitalCopper:      cost,
			GrossRevenueCopper: expRev,
			NetProfitCopper:    net,
			ROIPct:             (float64(net) / float64(cost)) * 100.0,
			ActiveMinutes:      activeMin,
			EstHoldDays:        0.30,
			RAGPM:              ragpm,
			ROCD:               (float64(net) / float64(cost)) * 100.0 / 0.30,
			Confidence:         de.confidence,
			PersonalFriction:   1.0,
			LIFOHalfLifeMin:    60,
			SellThroughRate:    0.85,
			RealizedVol24h:     40,
			HardFloor:          HardFloorInfo{FloorCopper: de.evNetCopper, Source: "DE", DEVal: de.evNetCopper},
			Reason:             fmt.Sprintf("BoE poniżej EV disenchantu (%s vs EV %s, bracket %s).", formatGold(cost/int64(qty)), formatGold(de.evNetCopper), br),
			BuyLegs: []BuyLeg{{
				ItemID: sm.ItemID, ItemKey: itemKey, Name: nm, Qty: qty, TotalCost: cost, MaxUnitPrice: maxUnit, Source: "AH",
			}},
			TransformLegs: []TransformLeg{{
				Kind: "DE", ItemID: sm.ItemID, Name: nm, Qty: qty, CastSecEach: 2.0,
			}},
			SellLegs: sellLegs,
		})
	}
	return out
}

func (e *Engine) evalStructuralSnipesAndSwings() []Opportunity {
	var out []Opportunity
	for itemKey, sm := range e.in.Summaries {
		if sm.FloorPrice <= 0 {
			continue
		}
		meta, hasMeta := e.in.Catalog.Items[sm.ItemID]
		if !hasMeta || meta.Bonding == 1 {
			continue
		}
		hf := e.hardFloor(itemKey, sm.ItemID)
		pf := e.personalFriction(sm.ItemID)
		conf := confidenceFromSummary(sm)
		nm := meta.Name

		// A. STRUCTURAL SNIPE: listed below HardFloor (Vendor / DE / CraftFloor / deep VWAP7d)
		// Filter out 1c-99c trash/writ dumps and illiquid sub-2g/day markets when exiting on AH.
		dailyTurnover := sm.RealizedVol24h * float64(maxInt64(sm.VWAP7d, sm.FloorPrice))
		canUseDEFloor := !(e.in.KnownRecipesOnly && len(e.in.Chars) > 0 && !e.hasEnchanting)
		if hf.FloorCopper >= 500 && sm.FloorPrice >= 100 && sm.FloorPrice < int64(float64(hf.FloorCopper)*0.90) && (hf.Source != "DE" || canUseDEFloor) {
			// Require actual market velocity & turnover if exit is via AH
			if hf.Source == "VENDOR" || hf.Source == "DE" || (sm.RealizedVol24h >= 2.0 && dailyTurnover >= 25000 && sm.SellThroughRate >= 0.45) {
				targetSell := hf.FloorCopper
				if sm.VWAP7d > targetSell && sm.RealizedVol24h >= 2 {
					targetSell = sm.VWAP7d
				}
				maxBuy := int64(float64(hf.FloorCopper) * 0.90)
				qty, cost := e.countUnitsBelow(itemKey, sm, maxBuy, maxInt(1, minInt(40, int(math.Ceil(sm.RealizedVol24h*0.30)))))
				if qty > 0 && cost > 0 {
					var net int64
					channel := "AH"
					if hf.Source == "VENDOR" && meta.SellPrice > cost/int64(qty) {
						channel = "VENDOR"
						net = meta.SellPrice*int64(qty) - cost
						targetSell = meta.SellPrice
					} else {
						net = int64(float64(targetSell*int64(qty))*AHFeeMult) - cost
					}
					roi := (float64(net) / float64(cost)) * 100.0
					if net >= 2000 && roi >= 15.0 {
						activeMin := 1.5
						holdDays := 0.1
						if channel == "AH" {
							holdDays = math.Max(0.25, float64(qty)/math.Max(1.0, sm.RealizedVol24h)*1.5)
						}
						risk := "LOW"
						if channel == "AH" && (sm.WallRatio > 2.5 || sm.RealizedVol24h < 5) {
							risk = "MED"
						}
						out = append(out, Opportunity{
							ID:                 "snipe:" + itemKey,
							Strategy:           StratStructuralSnipe,
							PrimaryItemID:      sm.ItemID,
							PrimaryItemKey:     itemKey,
							Title:              fmt.Sprintf("Snipe (%s): %s (%dx)", hf.Source, nm, qty),
							RiskTier:           risk,
							IsKnownByUser:      true,
							Units:              qty,
							MaxMarketUnits:     maxInt(qty, int(sm.RealizedVol24h*0.4)),
							CapitalCopper:      cost,
							GrossRevenueCopper: targetSell * int64(qty),
							NetProfitCopper:    net,
							ROIPct:             roi,
							ActiveMinutes:      activeMin,
							EstHoldDays:        holdDays,
							RAGPM:              (float64(net) / 10000.0) / activeMin * conf * pf / (1.0 + holdDays*0.3),
							ROCD:               roi / holdDays,
							Confidence:         conf,
							PersonalFriction:   pf,
							LIFOHalfLifeMin:    sm.LIFOHalfLifeMin,
							SellThroughRate:    sm.SellThroughRate,
							RealizedVol24h:     sm.RealizedVol24h,
							HardFloor:          hf,
							Reason:             fmt.Sprintf("Cena %s poniżej Twardej Podłogi %s (%s). Szac. zysk netto +%s (+%.0f%%).", formatGold(cost/int64(qty)), formatGold(hf.FloorCopper), hf.Source, formatGold(net), roi),
							BuyLegs: []BuyLeg{{
								ItemID: sm.ItemID, ItemKey: itemKey, Name: nm, Qty: qty, TotalCost: cost, MaxUnitPrice: maxBuy, Source: "AH",
							}},
							SellLegs: []SellLeg{{
								ItemID: sm.ItemID, ItemKey: itemKey, Name: nm, Qty: qty, UnitPrice: targetSell,
								MinUnitPrice: int64(math.Ceil(float64(cost)/float64(qty)/AHFeeMult)) + 50,
								Channel: channel, DurationCode: 2, StackSize: suggestStack(meta.StackSize, sm.RealizedVol24h, qty),
								WindowHint: fmt.Sprintf("Szczyt ~%02d:00", sm.PeakHour),
							}},
						})
						continue // Avoid double-counting as passive swing
					}
				}
			}
		}

		// B. PASSIVE SWING (low-competition cyclical trade, no walls, ignore 1c-99c trash dumps!)
		if sm.FloorPrice >= 100 && sm.RealizedVol24h >= 8 && sm.WallRatio <= 2.5 && sm.SellThroughRate >= 0.55 {
			targetSell := sm.VWAP7d
			if sm.PeakPrice > targetSell && sm.HourlySamples >= 24 {
				// Blend 7d VWAP and observed intraday peak conservatively
				targetSell = int64(math.Round(float64(sm.VWAP7d)*0.55 + float64(sm.PeakPrice)*0.45))
			}
			maxBuy := int64(float64(targetSell) * AHFeeMult / 1.15)
			if sm.FloorPrice <= maxBuy && maxBuy > 0 {
				capQty := maxInt(1, minInt(120, int(math.Floor(sm.RealizedVol24h*0.30))))
				qty, cost := e.countUnitsBelow(itemKey, sm, maxBuy, capQty)
				if qty > 0 && cost > 0 {
					dep := e.in.Catalog.EstimateDeposit(sm.ItemID, qty, 2)
					expRelists := 1.0 / math.Max(0.30, sm.SellThroughRate)
					depLoss := int64(float64(dep) * math.Max(0, expRelists-1.0))
					gross := targetSell * int64(qty)
					net := int64(float64(gross)*AHFeeMult) - cost - depLoss
					roi := (float64(net) / float64(cost)) * 100.0
					if net >= 2000 && roi >= 15.0 {
						activeMin := 1.8
						holdDays := math.Max(0.30, float64(qty)/math.Max(1.0, sm.RealizedVol24h)*1.6)
						risk := "LOW"
						if sm.LIFOHalfLifeMin < 30 || sm.WallRatio > 1.8 {
							risk = "MED"
						}
						dur := 2
						if sm.LIFOHalfLifeMin >= 90 {
							dur = 3 // 24h passive
						} else if sm.LIFOHalfLifeMin < 25 {
							dur = 1
						}
						demandTag := ""
						if e.in.Catalog.WaylaidTargetSet[sm.ItemID] {
							demandTag = "WAYLAID_CRATE"
						}
						out = append(out, Opportunity{
							ID:                  "swing:" + itemKey,
							Strategy:            StratPassiveSwing,
							DemandTag:           demandTag,
							PrimaryItemID:       sm.ItemID,
							PrimaryItemKey:      itemKey,
							Title:               fmt.Sprintf("Swing: %s (%dx)", nm, qty),
							RiskTier:            risk,
							IsKnownByUser:       true,
							Units:               qty,
							MaxMarketUnits:      maxInt(qty, int(sm.RealizedVol24h*0.4)),
							CapitalCopper:       cost,
							GrossRevenueCopper:  gross,
							NetProfitCopper:     net,
							ExpectedDepositLoss: depLoss,
							ROIPct:              roi,
							ActiveMinutes:       activeMin,
							EstHoldDays:         holdDays,
							RAGPM:               (float64(net) / 10000.0) / activeMin * conf * pf / (1.0 + holdDays*0.4),
							ROCD:                roi / holdDays,
							Confidence:          conf,
							PersonalFriction:    pf,
							LIFOHalfLifeMin:     sm.LIFOHalfLifeMin,
							SellThroughRate:     sm.SellThroughRate,
							RealizedVol24h:      sm.RealizedVol24h,
							HardFloor:           hf,
							Reason: fmt.Sprintf(
								"Płynność %.0f/d, LIFO half-life %.0f min, kupno ≤%s → sprzedaż ~%s (szczyt ~%02d:00).",
								sm.RealizedVol24h, sm.LIFOHalfLifeMin, formatGold(maxBuy), formatGold(targetSell), sm.PeakHour,
							),
							BuyLegs: []BuyLeg{{
								ItemID: sm.ItemID, ItemKey: itemKey, Name: nm, Qty: qty, TotalCost: cost, MaxUnitPrice: maxBuy, Source: "AH",
							}},
							SellLegs: []SellLeg{{
								ItemID: sm.ItemID, ItemKey: itemKey, Name: nm, Qty: qty, UnitPrice: targetSell,
								MinUnitPrice: int64(math.Ceil(float64(cost)/float64(qty)/AHFeeMult)) + 50,
								Channel: "AH", DurationCode: dur, StackSize: suggestStack(meta.StackSize, sm.RealizedVol24h, qty),
								WindowHint: fmt.Sprintf("Okno szczytu ~%02d:00", sm.PeakHour),
							}},
						})
					}
				}
			}
		}

		// C. MICRO-RESET (Active session only — clean discontinuity gap in live orderbook)
		if !sm.IsBootstrappedOnly && sm.GapJumpPct >= 25.0 && sm.GapBuyoutCost > 0 && sm.GapBuyoutQty > 0 &&
			sm.RealizedVol24h >= 12 && float64(sm.GapBuyoutQty) <= sm.RealizedVol24h*0.45 && sm.WallRatio <= 2.2 {
			avgCost := float64(sm.GapBuyoutCost) / float64(sm.GapBuyoutQty)
			postGapPrice := int64(math.Round(avgCost * (1.0 + sm.GapJumpPct/100.0)))
			// Cap realistic exit at min(postGapPrice*0.97, max(VWAP7d*1.15, PeakPrice))
			ceilSell := sm.VWAP7d
			if sm.PeakPrice > ceilSell {
				ceilSell = sm.PeakPrice
			}
			ceilSell = int64(float64(ceilSell) * 1.15)
			sellTarget := int64(float64(postGapPrice) * 0.97)
			if ceilSell > 0 && sellTarget > ceilSell {
				sellTarget = ceilSell
			}
			net := int64(float64(sellTarget*int64(sm.GapBuyoutQty))*AHFeeMult) - sm.GapBuyoutCost
			roi := (float64(net) / float64(sm.GapBuyoutCost)) * 100.0
			if net >= 3000 && roi >= 18.0 {
				activeMin := 2.5
				out = append(out, Opportunity{
					ID:                 "reset:" + itemKey,
					Strategy:           StratMicroReset,
					PrimaryItemID:      sm.ItemID,
					PrimaryItemKey:     itemKey,
					Title:              fmt.Sprintf("Micro-Reset: %s (%dx)", nm, sm.GapBuyoutQty),
					RiskTier:           "HIGH",
					ActiveOnly:         true,
					IsKnownByUser:      true,
					Units:              sm.GapBuyoutQty,
					MaxMarketUnits:     sm.GapBuyoutQty,
					CapitalCopper:      sm.GapBuyoutCost,
					GrossRevenueCopper: sellTarget * int64(sm.GapBuyoutQty),
					NetProfitCopper:    net,
					ROIPct:             roi,
					ActiveMinutes:      activeMin,
					EstHoldDays:        0.25,
					RAGPM:              (float64(net) / 10000.0) / activeMin * conf * pf * 0.80,
					ROCD:               roi / 0.25,
					Confidence:         conf * 0.80,
					PersonalFriction:   pf,
					LIFOHalfLifeMin:    sm.LIFOHalfLifeMin,
					SellThroughRate:    sm.SellThroughRate,
					RealizedVol24h:     sm.RealizedVol24h,
					HardFloor:          hf,
					Reason:             fmt.Sprintf("Dziura w orderbooku +%.0f%%: zdjęcie %d szt. za %s podnosi podłogę do %s.", sm.GapJumpPct, sm.GapBuyoutQty, formatGold(sm.GapBuyoutCost), formatGold(postGapPrice)),
					BuyLegs: []BuyLeg{{
						ItemID: sm.ItemID, ItemKey: itemKey, Name: nm, Qty: sm.GapBuyoutQty,
						TotalCost: sm.GapBuyoutCost, MaxUnitPrice: postGapPrice - 1, Source: "AH",
					}},
					SellLegs: []SellLeg{{
						ItemID: sm.ItemID, ItemKey: itemKey, Name: nm, Qty: sm.GapBuyoutQty,
						UnitPrice: sellTarget, MinUnitPrice: int64(math.Ceil(avgCost/AHFeeMult)) + 50,
						Channel: "AH", DurationCode: 1, StackSize: suggestStack(meta.StackSize, sm.RealizedVol24h, sm.GapBuyoutQty),
						WindowHint: "Wystaw od razu na 2h po zdjęciu dziury",
					}},
				})
			}
		}
	}
	return out
}

func (e *Engine) evalCrossFaction() []Opportunity {
	var out []Opportunity
	for itemKey, hSm := range e.in.Summaries {
		aSm, ok := e.in.AllianceSummaries[itemKey]
		if !ok || hSm.FloorPrice <= 0 || aSm.FloorPrice <= 0 {
			continue
		}
		if hSm.RealizedVol24h < 2 && aSm.RealizedVol24h < 2 {
			continue
		}
		// Check Horde -> Alliance (via 15% Neutral AH transfer cut + 5% target sell cut)
		netH2A := int64(float64(aSm.FloorPrice)*NeutralAHFeeMult*AHFeeMult) - hSm.FloorPrice
		roiH2A := (float64(netH2A) / float64(hSm.FloorPrice)) * 100.0
		if netH2A >= 10000 && roiH2A >= 35.0 {
			nm := e.in.Catalog.ItemName(hSm.ItemID)
			out = append(out, Opportunity{
				ID:                 "xfac_h2a:" + itemKey,
				Strategy:           StratCrossFaction,
				PrimaryItemID:      hSm.ItemID,
				PrimaryItemKey:     itemKey,
				Title:              fmt.Sprintf("H→A Arb: %s", nm),
				RiskTier:           "HIGH",
				ActiveOnly:         true,
				IsKnownByUser:      true,
				Units:              1,
				MaxMarketUnits:     5,
				CapitalCopper:      hSm.FloorPrice,
				GrossRevenueCopper: aSm.FloorPrice,
				NetProfitCopper:    netH2A,
				ROIPct:             roiH2A,
				ActiveMinutes:      5.0,
				EstHoldDays:        1.0,
				RAGPM:              (float64(netH2A) / 10000.0) / 5.0 * 0.70,
				ROCD:               roiH2A,
				Confidence:         0.70,
				PersonalFriction:   1.0,
				LIFOHalfLifeMin:    60,
				SellThroughRate:    0.70,
				RealizedVol24h:     aSm.RealizedVol24h,
				Reason:             fmt.Sprintf("Horde %s vs Alliance %s (po 15%% Neutral + 5%% AH: +%s / +%.0f%%).", formatGold(hSm.FloorPrice), formatGold(aSm.FloorPrice), formatGold(netH2A), roiH2A),
			})
		}
	}
	return out
}

func (e *Engine) countUnitsBelow(itemKey string, sm *storage.ItemSummary, maxUnit int64, capQty int) (int, int64) {
	if capQty <= 0 {
		return 0, 0
	}
	if book := e.in.LiveOrderbook[itemKey]; len(book) > 0 {
		qty := 0
		var cost int64
		for _, a := range book {
			if a.UnitPrice > maxUnit || qty >= capQty {
				break
			}
			take := minInt(a.Quantity, capQty-qty)
			qty += take
			cost += int64(take) * a.UnitPrice
		}
		return qty, cost
	}
	if sm.FloorPrice <= maxUnit {
		q := minInt(capQty, maxInt(1, sm.TotalQtyNow))
		return q, sm.FloorPrice * int64(q)
	}
	return 0, 0
}

func (e *Engine) findProfitableBatch(rec catalog.Recipe, maxN int, profitFn func(n int, cost int64) int64) int {
	bestN := 0
	var bestProfit int64
	// Test geometrically spaced batch sizes to quickly respect marginal orderbook cost slope
	candidates := []int{1, 2, 3, 5, 8, 12, 18, 25, 35, 50}
	for _, n := range candidates {
		if n > maxN {
			n = maxN
		}
		cost, _, _, ok := e.buildBatchPlan(rec, n)
		if !ok || cost <= 0 {
			break
		}
		p := profitFn(n, cost)
		if p > bestProfit {
			bestProfit = p
			bestN = n
		}
		if n == maxN {
			break
		}
	}
	return bestN
}

func (e *Engine) buildBatchPlan(rec catalog.Recipe, n int) (int64, []BuyLeg, []TransformLeg, bool) {
	visiting := map[int]bool{rec.CraftedID: true}
	var totalCost int64
	var buys []BuyLeg
	var crafts []TransformLeg
	for _, rg := range rec.Reagents {
		c, b, cr, ok := e.acquirePlan(rg[0], rg[1]*n, 0, visiting)
		if !ok {
			return 0, nil, nil, false
		}
		totalCost += c
		buys = append(buys, b...)
		crafts = append(crafts, cr...)
	}
	crafts = append(crafts, TransformLeg{
		Kind:        "CRAFT",
		SpellID:     rec.SpellID,
		ItemID:      rec.CraftedID,
		Name:        rec.Name,
		Qty:         n,
		Station:     rec.Station,
		CastSecEach: rec.CastSec,
	})
	return totalCost, mergeBuyLegs(buys), mergeTransformLegs(crafts), true
}

func mergeBuyLegs(in []BuyLeg) []BuyLeg {
	byKey := make(map[string]*BuyLeg)
	var order []string
	for _, b := range in {
		k := b.Source + ":" + b.ItemKey
		if cur, ok := byKey[k]; ok {
			cur.Qty += b.Qty
			cur.TotalCost += b.TotalCost
			if b.MaxUnitPrice > cur.MaxUnitPrice {
				cur.MaxUnitPrice = b.MaxUnitPrice
			}
		} else {
			cp := b
			byKey[k] = &cp
			order = append(order, k)
		}
	}
	out := make([]BuyLeg, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out
}

func mergeTransformLegs(in []TransformLeg) []TransformLeg {
	byKey := make(map[string]*TransformLeg)
	var order []string
	for _, t := range in {
		k := fmt.Sprintf("%s:%d:%d", t.Kind, t.SpellID, t.ItemID)
		if cur, ok := byKey[k]; ok {
			cur.Qty += t.Qty
		} else {
			cp := t
			byKey[k] = &cp
			order = append(order, k)
		}
	}
	out := make([]TransformLeg, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out
}

func totalCastSec(legs []TransformLeg) float64 {
	s := 0.0
	for _, l := range legs {
		s += l.CastSecEach * float64(l.Qty)
	}
	return s
}

func confidenceFromSummary(sm *storage.ItemSummary) float64 {
	if sm == nil {
		return 0.50
	}
	if sm.IsBootstrappedOnly {
		return 0.65
	}
	// Rises smoothly from 0.72 (first few API hours) to 0.96 (>=48 hourly snapshots with confirmed sells)
	base := 0.72 + 0.20*math.Min(1.0, float64(sm.HourlySamples)/48.0)
	if sm.ConfirmedVol24h >= 5 {
		base += 0.04
	}
	return math.Min(0.96, base)
}

func suggestStack(maxStack int, dailyVol float64, totalQty int) int {
	if maxStack <= 1 {
		return 1
	}
	base := 5
	if dailyVol >= 200 {
		base = 20
	} else if dailyVol >= 60 {
		base = 10
	}
	if base > maxStack {
		base = maxStack
	}
	return maxInt(1, minInt(base, totalQty))
}

func demandTagNote(tag string) string {
	switch tag {
	case "WAYLAID_CRATE":
		return " [Popyt: Waylaid Crate]"
	case "CRAFTSMAN_WRIT":
		return " [Popyt: Craftsman's Writ]"
	default:
		return ""
	}
}

func formatGold(copper int64) string {
	neg := ""
	if copper < 0 {
		neg = "-"
		copper = -copper
	}
	g := copper / 10000
	s := (copper % 10000) / 100
	c := copper % 100
	if g > 0 {
		return fmt.Sprintf("%s%dg %02ds", neg, g, s)
	}
	if s > 0 {
		return fmt.Sprintf("%s%ds %02dc", neg, s, c)
	}
	return fmt.Sprintf("%s%dc", neg, c)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
