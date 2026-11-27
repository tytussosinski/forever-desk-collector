package wowbridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foreverdesk/internal/allocator"
	"foreverdesk/internal/catalog"
	"foreverdesk/internal/graph"
	"foreverdesk/internal/storage"
)

func TestPlanExportAndSavedVariablesImport(t *testing.T) {
	dir := t.TempDir()
	cat := &catalog.Catalog{
		Items: map[int]catalog.ItemMeta{
			12360: {ID: 12360, Name: "Arcanite Bar"},
		},
	}
	plan := allocator.SessionPlan{
		PlanID:            "FD-TEST-1",
		GeneratedAt:       1795800000,
		Mode:              allocator.ModePassive15m,
		BudgetCopper:      1000000,
		AllocatedCopper:   400000,
		ExpectedNetCopper: 120000,
		EstActiveMinutes:  4.5,
		MaxCancelsPerHour: 20,
		BuyTasks: []graph.BuyLeg{
			{ItemID: 12360, ItemKey: "12360", Name: "Arcanite Bar", Qty: 1, TotalCost: 380000, MaxUnitPrice: 390000, Source: "AH"},
		},
		PostTasks: []graph.SellLeg{
			{ItemID: 12360, ItemKey: "12360", Name: "Arcanite Bar", Qty: 1, UnitPrice: 480000, MinUnitPrice: 410000, DurationCode: 2, StackSize: 1, WindowHint: "Szczyt ~20:00"},
		},
	}

	outPath, err := WritePlanLua(dir, plan, map[string]*storage.ItemSummary{}, nil, cat, 12)
	if err != nil {
		t.Fatalf("WritePlanLua: %v", err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read PlanData.lua: %v", err)
	}
	if !strings.Contains(string(raw), `FOREVERDESK_PLAN = {`) || !strings.Contains(string(raw), `Arcanite Bar`) {
		t.Fatalf("unexpected PlanData.lua content:\n%s", string(raw))
	}

	// Test SavedVariables import round-trip
	svFile := filepath.Join(dir, "ForeverDesk.lua")
	svContent := `
ForeverDeskDB = {
	["charExport"] = {
		["Yart-Dowcip"] = "1795800100|2500000|12360:2,2589:40|14047:20|12360:1|197:2402,2397|17187:1795900000",
	},
	["ledgerLog"] = {
		"buyc:Yart:1|1795800010|Yart-Dowcip|BUY|12360|2|350000|0|0|PASSIVE_SWING",
		"sell:Yart:1|1795800090|Yart-Dowcip|SELL|12360|1|450000|22500|1000|PASSIVE_SWING",
	},
	["deLog"] = {
		"obs1|1795800050|2:a:5|11083|3",
	},
}
`
	if err := os.WriteFile(svFile, []byte(svContent), 0o644); err != nil {
		t.Fatalf("write sv: %v", err)
	}

	st, err := storage.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer st.Close()

	cN, eN, dN, err := ImportSavedVariables(svFile, st)
	if err != nil || cN != 1 || eN != 2 || dN != 1 {
		t.Fatalf("ImportSavedVariables = (%d,%d,%d,%v), want (1,2,1,nil)", cN, eN, dN, err)
	}
	chars, _ := st.LoadCharSnapshots()
	if len(chars) != 1 || chars[0].GoldCopper != 2500000 || chars[0].Bags[12360] != 2 || chars[0].Cooldowns[17187] != 1795900000 {
		t.Fatalf("unexpected imported char snapshot: %+v", chars)
	}
	deObs, _ := st.LoadDEObservations()
	if len(deObs["2:a:5"]) != 1 || deObs["2:a:5"][0].TotalQty != 3 {
		t.Fatalf("unexpected DE observations: %+v", deObs)
	}
}
