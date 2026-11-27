package diffengine

import (
	"math"
	"testing"

	"foreverdesk/internal/storage"
)

func TestComputeDiffAndOrderbook(t *testing.T) {
	prev := []storage.RawAuction{
		// Floor auction partially bought (20 -> 8 => 12 confirmed sold @ 1000)
		{AuctionID: 1, ItemKey: "12360", ItemID: 12360, UnitPrice: 1000, Quantity: 20, TimeLeft: "LONG"},
		// Floor auction fully gone with LONG => probable sale (10 * 0.9 = 9 @ 1000)
		{AuctionID: 2, ItemKey: "12360", ItemID: 12360, UnitPrice: 1000, Quantity: 10, TimeLeft: "LONG"},
		// Expiring auction with SHORT => expired, NOT sale!
		{AuctionID: 3, ItemKey: "12360", ItemID: 12360, UnitPrice: 1050, Quantity: 15, TimeLeft: "SHORT"},
		// Deep expensive auction gone with VERY_LONG => manual cancel
		{AuctionID: 4, ItemKey: "12360", ItemID: 12360, UnitPrice: 1800, Quantity: 50, TimeLeft: "VERY_LONG"},
		// Existing untouched deep wall
		{AuctionID: 5, ItemKey: "12360", ItemID: 12360, UnitPrice: 1500, Quantity: 100, TimeLeft: "LONG"},
	}

	curr := []storage.RawAuction{
		{AuctionID: 1, ItemKey: "12360", ItemID: 12360, UnitPrice: 1000, Quantity: 8, TimeLeft: "LONG"},
		// Two brand-new LIFO entrants at/near floor (<= 1020)
		{AuctionID: 6, ItemKey: "12360", ItemID: 12360, UnitPrice: 1000, Quantity: 5, TimeLeft: "LONG"},
		{AuctionID: 7, ItemKey: "12360", ItemID: 12360, UnitPrice: 1010, Quantity: 4, TimeLeft: "LONG"},
		// Gap jump to 1500 (+49% above cheap pile!)
		{AuctionID: 5, ItemKey: "12360", ItemID: 12360, UnitPrice: 1500, Quantity: 100, TimeLeft: "LONG"},
	}

	metrics, seasons := ComputeDiff(113, 1795800000, 1795800000-3600, prev, curr, true)
	if len(metrics) != 1 || len(seasons) != 1 {
		t.Fatalf("expected 1 metric & 1 season slot, got %d / %d", len(metrics), len(seasons))
	}
	m := metrics[0]
	if m.ConfirmedVol != 12 {
		t.Errorf("ConfirmedVol = %d, want 12", m.ConfirmedVol)
	}
	if math.Abs(m.RealizedVol-21.0) > 0.01 {
		t.Errorf("RealizedVol = %.2f, want 21.0 (12 confirmed + 10*0.9 floor)", m.RealizedVol)
	}
	if m.ExpiredVol != 15 {
		t.Errorf("ExpiredVol = %d, want 15", m.ExpiredVol)
	}
	if m.CancelVol != 50 {
		t.Errorf("CancelVol = %d, want 50", m.CancelVol)
	}
	if m.NewLIFOEntrants != 2 {
		t.Errorf("NewLIFOEntrants = %d, want 2", m.NewLIFOEntrants)
	}
	if m.NewFloorSupply != 9 {
		t.Errorf("NewFloorSupply = %d, want 9", m.NewFloorSupply)
	}
	if m.VWAPClearing != 1000 {
		t.Errorf("VWAPClearing = %d, want 1000", m.VWAPClearing)
	}
	if m.GapJumpPct < 45.0 || m.GapBuyoutQty != 17 {
		t.Errorf("expected gap jump >=45%% with 17 buyout qty, got %.1f%% / %d", m.GapJumpPct, m.GapBuyoutQty)
	}

	// Test exact marginal cost integration across sorted book
	sorted := []storage.RawAuction{
		{UnitPrice: 1000, Quantity: 5},
		{UnitPrice: 1200, Quantity: 10},
		{UnitPrice: 2000, Quantity: 50},
	}
	cost, maxU, got := OrderbookBuyCost(sorted, 18)
	wantCost := int64(5*1000 + 10*1200 + 3*2000)
	if got != 18 || cost != wantCost || maxU != 2000 {
		t.Errorf("OrderbookBuyCost(18) = (%d,%d,%d), want (%d,2000,18)", cost, maxU, got, wantCost)
	}

	// Verify >2h outage gap guard suppresses inflated hourly volume/LIFO diff while preserving current floor
	gapMetrics, _ := ComputeDiff(113, 1795800000, 1795800000-8*3600, prev, curr, true)
	if len(gapMetrics) != 1 || gapMetrics[0].FloorPrice != 1000 || gapMetrics[0].RealizedVol != 0 || gapMetrics[0].NewLIFOEntrants != 0 {
		t.Errorf("expected >2h gap guard to skip volume/LIFO diff while preserving floor, got %+v", gapMetrics)
	}
}
