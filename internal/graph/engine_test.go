package graph

import (
	"testing"

	"foreverdesk/internal/catalog"
	"foreverdesk/internal/storage"
)

func TestUnifiedValueGraph(t *testing.T) {
	cat := &catalog.Catalog{
		Items: map[int]catalog.ItemMeta{
			1: {ID: 1, Name: "Raw Ore", SellPrice: 10, ClassID: 7, StackSize: 20},
			2: {ID: 2, Name: "Smelted Bar", SellPrice: 50, ClassID: 7, StackSize: 20},
			3: {ID: 3, Name: "Green Armor", SellPrice: 1500, ItemLevel: 22, Quality: 2, ClassID: 4, InvType: 5, Bonding: 2, StackSize: 1},
			4: {ID: 4, Name: "Strange Dust", SellPrice: 0, ClassID: 7, StackSize: 20},
		},
		VendorBuy:        map[int]int64{},
		RecipesByOutput:  map[int][]catalog.Recipe{},
		RecipesBySpell:   map[int]catalog.Recipe{},
		WaylaidTargetSet: map[int]bool{},
		WritTargetSet:    map[int]bool{},
		DEPriors: map[string][]catalog.DEPriorEntry{
			"2:a:3": {{MatItemID: 4, ExpectedQty: 3.0}},
		},
	}
	recBar := catalog.Recipe{SpellID: 101, SkillLine: 186, Name: "Smelt Bar", CraftedID: 2, CraftedQty: 1, CastSec: 2.0, Station: "Forge", Reagents: [][2]int{{1, 2}}}
	recArmor := catalog.Recipe{SpellID: 102, SkillLine: 164, Name: "Craft Green Armor", CraftedID: 3, CraftedQty: 1, CastSec: 3.0, Station: "Anvil", Reagents: [][2]int{{2, 1}}}
	cat.Recipes = []catalog.Recipe{recBar, recArmor}
	cat.RecipesByOutput[2] = []catalog.Recipe{recBar}
	cat.RecipesByOutput[3] = []catalog.Recipe{recArmor}

	summaries := map[string]*storage.ItemSummary{
		"1": {ItemKey: "1", ItemID: 1, FloorPrice: 400, VWAP7d: 400, RealizedVol24h: 200, SellThroughRate: 0.9, LIFOHalfLifeMin: 60, TotalQtyNow: 500},
		// Bar is overpriced on AH (2000), so graph MUST choose recursive craft from 2x Ore (800)!
		"2": {ItemKey: "2", ItemID: 2, FloorPrice: 2000, VWAP7d: 2000, RealizedVol24h: 50, SellThroughRate: 0.85, LIFOHalfLifeMin: 60, TotalQtyNow: 100},
		// Green armor on AH listed at 1000c, BELOW vendor sell (1500c) AND below DE EV (3 * 1200 * 0.95 = 3420c)!
		"3": {ItemKey: "3", ItemID: 3, FloorPrice: 1000, VWAP7d: 2800, RealizedVol24h: 10, SellThroughRate: 0.80, LIFOHalfLifeMin: 90, TotalQtyNow: 5},
		"4": {ItemKey: "4", ItemID: 4, FloorPrice: 1200, VWAP7d: 1200, RealizedVol24h: 300, SellThroughRate: 0.95, LIFOHalfLifeMin: 60, TotalQtyNow: 800},
	}

	in := Input{
		Catalog:   cat,
		Summaries: summaries,
		LiveOrderbook: map[string][]storage.RawAuction{
			"1": {{AuctionID: 1, ItemKey: "1", ItemID: 1, UnitPrice: 400, Quantity: 200, TimeLeft: "LONG"}},
			"2": {{AuctionID: 2, ItemKey: "2", ItemID: 2, UnitPrice: 2000, Quantity: 50, TimeLeft: "LONG"}},
			"3": {{AuctionID: 3, ItemKey: "3", ItemID: 3, UnitPrice: 1000, Quantity: 3, TimeLeft: "LONG"}},
			"4": {{AuctionID: 4, ItemKey: "4", ItemID: 4, UnitPrice: 1200, Quantity: 300, TimeLeft: "LONG"}},
		},
		DEObservations:   map[string][]storage.DEObservation{},
		PersonalFriction: map[int]float64{},
	}

	hf := ComputeHardFloor(in, "3", 3)
	if hf.Source != "DE" || hf.DEVal < 3000 {
		t.Errorf("HardFloor(3) = %+v, want DE >= 3000", hf)
	}

	opps := Evaluate(in)
	foundVendor := false
	foundDE := false
	foundSnipe := false
	for _, o := range opps {
		if o.Strategy == StratVendorFloor && o.PrimaryItemID == 3 {
			foundVendor = true
			// Verify recursive craft bought Ore (id=1), NOT overpriced Bar (id=2)!
			if len(o.BuyLegs) != 1 || o.BuyLegs[0].ItemID != 1 {
				t.Errorf("expected recursive craft to buy Ore (id=1), got %+v", o.BuyLegs)
			}
		}
		if o.Strategy == StratDEShuffle && o.PrimaryItemID == 3 {
			foundDE = true
		}
		if o.Strategy == StratStructuralSnipe && o.PrimaryItemID == 3 {
			foundSnipe = true
		}
	}
	if !foundVendor || !foundDE || !foundSnipe {
		t.Errorf("missing expected strategies: vendor=%v de=%v snipe=%v (total opps=%d)", foundVendor, foundDE, foundSnipe, len(opps))
	}

	// Verify a character with ZERO professions (e.g. bank alt Flippin) gets NO crafts and NO DE shuffles!
	inNoProf := in
	inNoProf.KnownRecipesOnly = true
	inNoProf.Chars = []storage.CharSnapshot{{CharKey: "Flippin", Recipes: map[int][]int{}}}
	noProfOpps := Evaluate(inNoProf)
	for _, o := range noProfOpps {
		if o.Strategy == StratDEShuffle || o.Strategy == StratCraftAH || o.Strategy == StratVendorFloor || o.Strategy == StratCooldown {
			t.Errorf("character with no professions should NOT get strategy %s (%s)", o.Strategy, o.Title)
		}
		if o.Strategy == StratStructuralSnipe && o.HardFloor.Source == "DE" {
			t.Errorf("character without Enchanting should NOT get DE-backed snipe (%s)", o.Title)
		}
	}
}
