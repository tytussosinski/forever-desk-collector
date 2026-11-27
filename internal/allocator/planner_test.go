package allocator

import (
	"testing"

	"foreverdesk/internal/config"
	"foreverdesk/internal/graph"
	"foreverdesk/internal/storage"
)

func TestPassiveModeFiltersCancelWarsAndRespectsCaps(t *testing.T) {
	cfg := *config.DefaultConfig()
	cfg.RiskMaxItemPctPassive = 15
	cfg.PassiveSessionMinutes = 15

	opps := []graph.Opportunity{
		// Cancel-war market (LIFO half-life 8 min) -> MUST be rejected in passive_15m!
		{
			ID: "war:1", Strategy: graph.StratPassiveSwing, PrimaryItemID: 100, PrimaryItemKey: "100",
			Title: "Cancel-War Herb", RiskTier: "LOW", Units: 20, CapitalCopper: 100000,
			NetProfitCopper: 40000, ROIPct: 40, ActiveMinutes: 2, RAGPM: 2.0, ROCD: 80,
			LIFOHalfLifeMin: 8, SellThroughRate: 0.8, RealizedVol24h: 200,
			SellLegs: []graph.SellLeg{{ItemID: 100, ItemKey: "100", Qty: 20, UnitPrice: 7000, Channel: "AH", DurationCode: 1}},
		},
		// Micro-reset (ActiveOnly=true) -> MUST be rejected in passive_15m, allowed in active_session!
		{
			ID: "reset:2", Strategy: graph.StratMicroReset, PrimaryItemID: 200, PrimaryItemKey: "200",
			Title: "Micro-Reset Ore", RiskTier: "HIGH", ActiveOnly: true, Units: 10, CapitalCopper: 100000,
			NetProfitCopper: 35000, ROIPct: 35, ActiveMinutes: 2.5, RAGPM: 1.5, ROCD: 90,
			LIFOHalfLifeMin: 50, SellThroughRate: 0.8, RealizedVol24h: 50,
			SellLegs: []graph.SellLeg{{ItemID: 200, ItemKey: "200", Qty: 10, UnitPrice: 14000, Channel: "AH", DurationCode: 1}},
		},
		// Clean low-competition craft -> MUST be picked in passive_15m!
		{
			ID: "craft:3", Strategy: graph.StratCraftAH, PrimaryItemID: 300, PrimaryItemKey: "300",
			Title: "Calm Craft", RiskTier: "LOW", Units: 10, CapitalCopper: 120000,
			NetProfitCopper: 36000, ROIPct: 30, ActiveMinutes: 3, RAGPM: 1.2, ROCD: 60,
			LIFOHalfLifeMin: 75, SellThroughRate: 0.85, RealizedVol24h: 40,
			SellLegs: []graph.SellLeg{{ItemID: 300, ItemKey: "300", Qty: 10, UnitPrice: 16500, Channel: "AH", DurationCode: 1}},
		},
	}

	passivePlan := BuildSessionPlan(opps, PlanRequest{Mode: ModePassive15m, BudgetGold: 100, MaxMinutes: 15}, nil, nil, map[string]*storage.ItemSummary{}, cfg)
	if len(passivePlan.Selected) != 1 || passivePlan.Selected[0].PrimaryItemID != 300 {
		t.Fatalf("passive plan should select ONLY item 300, got %+v", passivePlan.Selected)
	}
	if passivePlan.Selected[0].SellLegs[0].DurationCode != 2 {
		t.Errorf("passive mode should upgrade 2h auction duration to 8h (code 2), got %d", passivePlan.Selected[0].SellLegs[0].DurationCode)
	}

	activePlan := BuildSessionPlan(opps, PlanRequest{Mode: ModeActiveSession, BudgetGold: 100, MaxMinutes: 60}, nil, nil, map[string]*storage.ItemSummary{}, cfg)
	if len(activePlan.Selected) < 2 {
		t.Fatalf("active plan should accept both calm craft and micro-reset, got %d items", len(activePlan.Selected))
	}
}
