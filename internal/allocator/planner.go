package allocator

import (
	"fmt"
	"math"
	"sort"
	"time"

	"foreverdesk/internal/config"
	"foreverdesk/internal/graph"
	"foreverdesk/internal/storage"
)

const (
	ModePassive15m       = "passive_15m"
	ModeActiveSession    = "active_session"
	MinHoursForAHFlips   = 48 // Wait for 48 distinct hourly API snapshots before enabling PASSIVE_SWING & AH STRUCTURAL_SNIPE by default
)

type PlanRequest struct {
	Mode              string   `json:"mode"` // "passive_15m" | "active_session"
	BudgetGold        float64  `json:"budget_gold"`
	MaxMinutes        float64  `json:"max_minutes"`
	MinROIPct         float64  `json:"min_roi_pct"`
	ActiveChars       []string `json:"active_chars,omitempty"`
	KnownRecipesOnly  bool     `json:"known_recipes_only"`
	APIHoursCollected int      `json:"api_hours_collected,omitempty"`
	AllowEarlyFlips   bool     `json:"allow_early_flips"`
}

type SessionPlan struct {
	PlanID            string               `json:"plan_id"`
	GeneratedAt       int64                `json:"generated_at"`
	Mode              string               `json:"mode"`
	BudgetCopper      int64                `json:"budget_copper"`
	AllocatedCopper   int64                `json:"allocated_copper"`
	ExpectedNetCopper int64                `json:"expected_net_copper"`
	ExpectedROIPct    float64              `json:"expected_roi_pct"`
	EstActiveMinutes  float64              `json:"est_active_minutes"`
	MaxCancelsPerHour int                  `json:"max_cancels_per_hour"`
	Selected          []graph.Opportunity  `json:"selected"`
	BuyTasks          []graph.BuyLeg       `json:"buy_tasks"`
	TransformTasks    []graph.TransformLeg `json:"transform_tasks"`
	PostTasks         []graph.SellLeg      `json:"post_tasks"`
	StrategyBreakdown map[string]int64     `json:"strategy_breakdown"`
	Warnings          []string             `json:"warnings,omitempty"`
}

// BuildSessionPlan allocates limited player gold & active minutes across all Value Graph opportunities
// subject to mode constraints (LIFO half-life, cancel-war avoidance, per-item exposure cap, diversification).
func BuildSessionPlan(
	opps []graph.Opportunity,
	req PlanRequest,
	chars []storage.CharSnapshot,
	openLots []storage.InventoryLot,
	summaries map[string]*storage.ItemSummary,
	cfg config.Config,
) SessionPlan {
	mode := req.Mode
	if mode != ModeActiveSession {
		mode = ModePassive15m
	}
	budgetCopper := int64(math.Round(math.Max(1.0, req.BudgetGold) * 10000.0))
	maxMinutes := req.MaxMinutes
	if maxMinutes <= 0 {
		if mode == ModePassive15m {
			maxMinutes = float64(cfg.PassiveSessionMinutes)
		} else {
			maxMinutes = float64(cfg.MinActiveMinutes)
		}
	}

	// Calculate current capital exposure per itemID across bags + bank + active AH + open lots
	exposureByItem := make(map[int]int64)
	ownedQtyByItem := make(map[int]int)
	for _, ch := range chars {
		for id, q := range ch.Bags {
			ownedQtyByItem[id] += q
		}
		for id, q := range ch.Bank {
			ownedQtyByItem[id] += q
		}
		for id, q := range ch.Auctions {
			ownedQtyByItem[id] += q
		}
	}
	for _, lot := range openLots {
		exposureByItem[lot.ItemID] += int64(lot.QtyRemaining) * lot.UnitCost
	}
	for id, q := range ownedQtyByItem {
		if q <= 0 {
			continue
		}
		if sm, ok := summaries[fmt.Sprintf("%d", id)]; ok && sm.FloorPrice > 0 {
			val := int64(q) * sm.FloorPrice
			if val > exposureByItem[id] {
				exposureByItem[id] = val
			}
		}
	}

	maxItemPct := cfg.RiskMaxItemPctPassive
	minHalfLife := 45.0
	if mode == ModeActiveSession {
		maxItemPct = cfg.RiskMaxItemPctActive
		minHalfLife = 10.0
	}
	// Relax single-item cap slightly for micro-bankrolls (<50g) so at least 1 meaningful unit fits
	if budgetCopper < 500000 && maxItemPct < 25 {
		maxItemPct = 25
	}
	maxItemCopper := int64(float64(budgetCopper) * (maxItemPct / 100.0))
	if maxItemCopper < 5000 {
		maxItemCopper = budgetCopper
	}

	plan := SessionPlan{
		PlanID:            fmt.Sprintf("FD-%d", time.Now().Unix()),
		GeneratedAt:       time.Now().Unix(),
		Mode:              mode,
		BudgetCopper:      budgetCopper,
		MaxCancelsPerHour: cfg.MaxCancelsPerHour,
		StrategyBreakdown: make(map[string]int64),
	}

	// Filter candidates according to mode guardrails & 48h warm-up protection
	warmupBlockFlips := !req.AllowEarlyFlips && req.APIHoursCollected < MinHoursForAHFlips
	if warmupBlockFlips {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf(
			"Rozruch 24/7 (%d/%dh danych API): strategie PASSIVE_SWING, STRUCTURAL_SNIPE (AH) i MICRO_RESET są automatycznie wstrzymane przez pierwsze %dh — włączą się same po zebraniu 2 dób historii.",
			req.APIHoursCollected, MinHoursForAHFlips, MinHoursForAHFlips,
		))
	}

	minROI := req.MinROIPct
	if minROI <= 0 {
		minROI = cfg.MinROIPct
	}
	if minROI <= 0 {
		minROI = 15.0
	}

	type scoredCand struct {
		opp   graph.Opportunity
		score float64
	}
	var pool []scoredCand
	for _, o := range opps {
		if o.CapitalCopper <= 0 || o.NetProfitCopper <= 0 || o.ROIPct < minROI {
			continue
		}
		if warmupBlockFlips {
			if o.Strategy == graph.StratPassiveSwing || o.Strategy == graph.StratMicroReset {
				continue
			}
			if o.Strategy == graph.StratStructuralSnipe {
				// Allow risk-free Snipe -> NPC Vendor, block AH-dependent snipes during 48h warm-up
				vendorExit := len(o.SellLegs) > 0 && o.SellLegs[0].Channel == "VENDOR"
				if !vendorExit {
					continue
				}
			}
		}
		if mode == ModePassive15m {
			if o.ActiveOnly {
				continue
			}
			// Reject cancel-war AH markets in passive mode
			hasAHSell := false
			for _, sl := range o.SellLegs {
				if sl.Channel == "AH" {
					hasAHSell = true
					break
				}
			}
			if hasAHSell && o.Strategy != graph.StratCooldown && o.LIFOHalfLifeMin < minHalfLife {
				continue
			}
			if o.RiskTier == "HIGH" {
				continue
			}
		} else {
			if o.LIFOHalfLifeMin < minHalfLife && o.Strategy != graph.StratVendorFloor && o.Strategy != graph.StratCooldown {
				continue
			}
		}
		// Base objective prioritizes real Risk-Adjusted Gold/Min, with capped ROCD bonus so 1-silver items cannot dominate high-gold plays
		cappedROCD := math.Min(150.0, math.Max(0.0, o.ROCD))
		score := o.RAGPM*1.0 + (cappedROCD/100.0)*0.35
		if o.Strategy == graph.StratCooldown {
			score *= 2.0 // Always prioritize daily cooldown printers first
		}
		if o.Strategy == graph.StratVendorFloor || o.Strategy == graph.StratDEShuffle {
			if mode == ModePassive15m {
				score *= 1.25
			}
		}
		pool = append(pool, scoredCand{opp: o, score: score})
	}

	// Greedy diversified knapsack allocation
	usedItem := make(map[int]bool)
	strategySpend := make(map[graph.StrategyKind]int64)
	strategyCount := make(map[graph.StrategyKind]int)
	remBudget := budgetCopper
	remMinutes := maxMinutes

	maxTasks := 10
	if mode == ModeActiveSession {
		maxTasks = 16
	}
	maxPerStrat := maxInt(3, maxTasks/3)

	for len(plan.Selected) < maxTasks && remBudget > 500 && remMinutes > 0.5 && len(pool) > 0 {
		bestIdx := -1
		bestEff := -1.0
		var bestScaled graph.Opportunity

		for i, c := range pool {
			o := c.opp
			if usedItem[o.PrimaryItemID] {
				continue
			}
			// Enforce slot diversification across strategy families (except cooldowns)
			if o.Strategy != graph.StratCooldown && strategyCount[o.Strategy] >= maxPerStrat {
				continue
			}
			// Exposure budget remaining for this item
			remItemCap := maxItemCopper - exposureByItem[o.PrimaryItemID]
			if o.Strategy == graph.StratCooldown {
				remItemCap = remBudget // Cooldowns bypass normal exposure cap
			}
			if remItemCap <= 500 {
				continue
			}
			allowedCap := minInt64(remBudget, remItemCap)

			// In passive mode, prevent pure swings from exceeding 45% of total budget
			if mode == ModePassive15m && o.Strategy == graph.StratPassiveSwing {
				swingCap := int64(float64(budgetCopper)*0.45) - strategySpend[graph.StratPassiveSwing]
				if swingCap <= 500 {
					continue
				}
				allowedCap = minInt64(allowedCap, swingCap)
			}

			scaled, ok := scaleOpportunity(o, allowedCap, remMinutes)
			if !ok {
				continue
			}

			// Adjust auction duration to fit mode
			if mode == ModePassive15m {
				for j := range scaled.SellLegs {
					if scaled.SellLegs[j].Channel == "AH" && scaled.SellLegs[j].DurationCode == 1 {
						scaled.SellLegs[j].DurationCode = 2 // 8h in passive mode
					}
				}
			}

			// Diversification factor: slight preference for strategies not yet heavily funded
			divMult := 1.0
			if spent := strategySpend[o.Strategy]; spent > 0 {
				share := float64(spent) / math.Max(1.0, float64(budgetCopper))
				divMult = math.Max(0.55, 1.0-share*0.7)
			}
			eff := c.score * divMult
			if eff > bestEff {
				bestEff = eff
				bestIdx = i
				bestScaled = scaled
			}
		}

		if bestIdx < 0 {
			break
		}

		plan.Selected = append(plan.Selected, bestScaled)
		usedItem[bestScaled.PrimaryItemID] = true
		remBudget -= bestScaled.CapitalCopper
		remMinutes -= bestScaled.ActiveMinutes
		plan.AllocatedCopper += bestScaled.CapitalCopper
		plan.ExpectedNetCopper += bestScaled.NetProfitCopper
		plan.EstActiveMinutes += bestScaled.ActiveMinutes
		strategySpend[bestScaled.Strategy] += bestScaled.CapitalCopper
		strategyCount[bestScaled.Strategy]++
		plan.StrategyBreakdown[string(bestScaled.Strategy)] += bestScaled.CapitalCopper

		// Remove picked item from pool
		pool = append(pool[:bestIdx], pool[bestIdx+1:]...)
	}

	if plan.AllocatedCopper > 0 {
		plan.ExpectedROIPct = (float64(plan.ExpectedNetCopper) / float64(plan.AllocatedCopper)) * 100.0
	}

	// Consolidate execution legs into unified Buy -> Transform (station-ordered) -> Post lists
	plan.BuyTasks, plan.TransformTasks, plan.PostTasks = consolidateExecutionLists(plan.Selected)

	if len(plan.Selected) == 0 {
		plan.Warnings = append(plan.Warnings, "Brak okazji spełniających kryteria budżetu i trybu — sprawdź konfigurację API lub zwiększ budżet.")
	}

	return plan
}

func scaleOpportunity(o graph.Opportunity, maxCap int64, maxMin float64) (graph.Opportunity, bool) {
	if o.CapitalCopper <= maxCap && o.ActiveMinutes <= maxMin {
		return o, true
	}
	if o.Units <= 1 || o.Strategy == graph.StratMicroReset || o.Strategy == graph.StratCooldown {
		return graph.Opportunity{}, false
	}
	ratioCap := float64(maxCap) / float64(o.CapitalCopper)
	ratioMin := maxMin / math.Max(0.5, o.ActiveMinutes)
	scale := math.Min(ratioCap, ratioMin)
	if scale < 0.20 {
		return graph.Opportunity{}, false
	}
	newUnits := int(math.Floor(float64(o.Units) * scale))
	if newUnits < 1 {
		return graph.Opportunity{}, false
	}
	f := float64(newUnits) / float64(o.Units)
	cp := o
	cp.Units = newUnits
	cp.CapitalCopper = int64(math.Round(float64(o.CapitalCopper) * f))
	cp.GrossRevenueCopper = int64(math.Round(float64(o.GrossRevenueCopper) * f))
	cp.NetProfitCopper = int64(math.Round(float64(o.NetProfitCopper) * f))
	cp.ExpectedDepositLoss = int64(math.Round(float64(o.ExpectedDepositLoss) * f))
	cp.ActiveMinutes = math.Max(0.8, o.ActiveMinutes*f)

	cp.BuyLegs = make([]graph.BuyLeg, len(o.BuyLegs))
	for i, b := range o.BuyLegs {
		b.Qty = maxInt(1, int(math.Round(float64(b.Qty)*f)))
		b.TotalCost = int64(math.Round(float64(b.TotalCost) * f))
		cp.BuyLegs[i] = b
	}
	cp.TransformLegs = make([]graph.TransformLeg, len(o.TransformLegs))
	for i, t := range o.TransformLegs {
		t.Qty = maxInt(1, int(math.Round(float64(t.Qty)*f)))
		cp.TransformLegs[i] = t
	}
	cp.SellLegs = make([]graph.SellLeg, len(o.SellLegs))
	for i, s := range o.SellLegs {
		s.Qty = maxInt(1, int(math.Round(float64(s.Qty)*f)))
		if s.StackSize > s.Qty {
			s.StackSize = s.Qty
		}
		cp.SellLegs[i] = s
	}
	if cp.NetProfitCopper < 500 {
		return graph.Opportunity{}, false
	}
	return cp, true
}

func consolidateExecutionLists(selected []graph.Opportunity) ([]graph.BuyLeg, []graph.TransformLeg, []graph.SellLeg) {
	buyMap := make(map[string]*graph.BuyLeg)
	var buyOrder []string
	trMap := make(map[string]*graph.TransformLeg)
	var trOrder []string
	postMap := make(map[string]*graph.SellLeg)
	var postOrder []string

	for _, o := range selected {
		for _, b := range o.BuyLegs {
			k := b.Source + ":" + b.ItemKey
			if cur, ok := buyMap[k]; ok {
				cur.Qty += b.Qty
				cur.TotalCost += b.TotalCost
				if b.MaxUnitPrice > cur.MaxUnitPrice {
					cur.MaxUnitPrice = b.MaxUnitPrice
				}
			} else {
				cp := b
				buyMap[k] = &cp
				buyOrder = append(buyOrder, k)
			}
		}
		for _, t := range o.TransformLegs {
			k := fmt.Sprintf("%s:%d:%d", t.Kind, t.SpellID, t.ItemID)
			if cur, ok := trMap[k]; ok {
				cur.Qty += t.Qty
			} else {
				cp := t
				trMap[k] = &cp
				trOrder = append(trOrder, k)
			}
		}
		for _, s := range o.SellLegs {
			if s.Channel == "VENDOR" {
				continue // Handled in Transform queue as VENDOR action
			}
			k := s.Channel + ":" + s.ItemKey
			if cur, ok := postMap[k]; ok {
				cur.Qty += s.Qty
				if s.UnitPrice > cur.UnitPrice {
					cur.UnitPrice = s.UnitPrice
				}
			} else {
				cp := s
				postMap[k] = &cp
				postOrder = append(postOrder, k)
			}
		}
	}

	transforms := make([]graph.TransformLeg, 0, len(trOrder))
	for _, k := range trOrder {
		transforms = append(transforms, *trMap[k])
	}

	buys := make([]graph.BuyLeg, 0, len(buyOrder))
	for _, k := range buyOrder {
		buys = append(buys, *buyMap[k])
	}
	sort.Slice(buys, func(i, j int) bool {
		if buys[i].Source != buys[j].Source {
			return buys[i].Source == "NPC" // NPC supplies first, then AH buys
		}
		return buys[i].TotalCost > buys[j].TotalCost
	})

	// Order transforms: Station crafts grouped by station -> Freehand crafts -> DE -> Vendor
	kindRank := func(t graph.TransformLeg) int {
		switch t.Kind {
		case "CRAFT":
			if t.Station != "" {
				return 1
			}
			return 2
		case "DE":
			return 3
		case "VENDOR":
			return 4
		default:
			return 5
		}
	}
	sort.SliceStable(transforms, func(i, j int) bool {
		ri, rj := kindRank(transforms[i]), kindRank(transforms[j])
		if ri != rj {
			return ri < rj
		}
		if transforms[i].Station != transforms[j].Station {
			return transforms[i].Station < transforms[j].Station
		}
		return transforms[i].Name < transforms[j].Name
	})

	posts := make([]graph.SellLeg, 0, len(postOrder))
	for _, k := range postOrder {
		posts = append(posts, *postMap[k])
	}
	sort.Slice(posts, func(i, j int) bool {
		return posts[i].UnitPrice*int64(posts[i].Qty) > posts[j].UnitPrice*int64(posts[j].Qty)
	})

	return buys, transforms, posts
}

func minInt64(a, b int64) int64 {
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
