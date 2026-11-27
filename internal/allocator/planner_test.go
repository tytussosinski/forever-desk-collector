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

	passivePlan := BuildSessionPlan(opps, PlanRequest{Mode: ModePassive15m, BudgetGold: 100, MaxMinutes: 15, APIHoursCollected: 48}, nil, nil, map[string]*storage.ItemSummary{}, cfg)
	if len(passivePlan.Selected) != 1 || passivePlan.Selected[0].PrimaryItemID != 300 {
		t.Fatalf("passive plan should select ONLY item 300, got %+v", passivePlan.Selected)
	}
	if passivePlan.Selected[0].SellLegs[0].DurationCode != 2 {
		t.Errorf("passive mode should upgrade 2h auction duration to 8h (code 2), got %d", passivePlan.Selected[0].SellLegs[0].DurationCode)
	}

	activePlan := BuildSessionPlan(opps, PlanRequest{Mode: ModeActiveSession, BudgetGold: 100, MaxMinutes: 60, APIHoursCollected: 48}, nil, nil, map[string]*storage.ItemSummary{}, cfg)
	if len(activePlan.Selected) < 2 {
		t.Fatalf("active plan should accept both calm craft and micro-reset, got %d items", len(activePlan.Selected))
	}

	// Verify 48h warm-up guard blocks PASSIVE_SWING & AH STRUCTURAL_SNIPE while keeping CRAFT_AH active
	warmupOpps := append(opps,
		graph.Opportunity{
			ID: "swing:400", Strategy: graph.StratPassiveSwing, PrimaryItemID: 400, PrimaryItemKey: "400",
			Title: "Calm Swing", RiskTier: "LOW", Units: 20, CapitalCopper: 100000,
			NetProfitCopper: 50000, ROIPct: 50, ActiveMinutes: 2, RAGPM: 2.5, ROCD: 80,
			LIFOHalfLifeMin: 90, SellThroughRate: 0.9, RealizedVol24h: 100,
			SellLegs: []graph.SellLeg{{ItemID: 400, ItemKey: "400", Qty: 20, UnitPrice: 8000, Channel: "AH", DurationCode: 2}},
		},
		graph.Opportunity{
			ID: "snipe:500", Strategy: graph.StratStructuralSnipe, PrimaryItemID: 500, PrimaryItemKey: "500",
			Title: "AH Snipe", RiskTier: "LOW", Units: 5, CapitalCopper: 100000,
			NetProfitCopper: 60000, ROIPct: 60, ActiveMinutes: 1.5, RAGPM: 4.0, ROCD: 90,
			LIFOHalfLifeMin: 90, SellThroughRate: 0.9, RealizedVol24h: 30,
			SellLegs: []graph.SellLeg{{ItemID: 500, ItemKey: "500", Qty: 5, UnitPrice: 34000, Channel: "AH", DurationCode: 2}},
		},
	)
	warmupPlan := BuildSessionPlan(warmupOpps, PlanRequest{Mode: ModePassive15m, BudgetGold: 100, MaxMinutes: 15, APIHoursCollected: 12}, nil, nil, map[string]*storage.ItemSummary{}, cfg)
	for _, s := range warmupPlan.Selected {
		if s.Strategy == graph.StratPassiveSwing || s.Strategy == graph.StratStructuralSnipe || s.Strategy == graph.StratMicroReset {
			t.Errorf("48h warm-up guard should block %s during first 48h, got %s", s.Strategy, s.Title)
		}
	}
	if len(warmupPlan.Selected) != 1 || warmupPlan.Selected[0].PrimaryItemID != 300 {
		t.Errorf("expected only CRAFT_AH item 300 during 48h warm-up, got %+v", warmupPlan.Selected)
	}

	// Verify MinROIPct = 15% strictly filters out sub-15% opportunities
	lowROIOpps := []graph.Opportunity{
		{
			ID: "low:600", Strategy: graph.StratCraftAH, PrimaryItemID: 600, PrimaryItemKey: "600",
			Title: "Thin Margin Craft", RiskTier: "LOW", Units: 10, CapitalCopper: 100000,
			NetProfitCopper: 12000, ROIPct: 12.0, ActiveMinutes: 2, RAGPM: 0.6, ROCD: 40,
			LIFOHalfLifeMin: 90, SellThroughRate: 0.9, RealizedVol24h: 50,
			SellLegs: []graph.SellLeg{{ItemID: 600, ItemKey: "600", Qty: 10, UnitPrice: 12000, Channel: "AH", DurationCode: 2}},
		},
	}
	roiPlan := BuildSessionPlan(lowROIOpps, PlanRequest{Mode: ModePassive15m, BudgetGold: 100, MaxMinutes: 15, MinROIPct: 15, APIHoursCollected: 48}, nil, nil, map[string]*storage.ItemSummary{}, cfg)
	if len(roiPlan.Selected) != 0 {
		t.Errorf("expected 12%% ROI opportunity to be rejected under 15%% MinROIPct, got %+v", roiPlan.Selected)
	}
}
