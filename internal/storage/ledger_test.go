package storage

import (
	"testing"
	"time"
)

func TestFIFOLedgerAndPersonalFriction(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer st.Close()

	now := time.Now().Unix()
	events := []LedgerEvent{
		{EventUID: "b1", TS: now - 7200, CharKey: "Yart-Dowcip", EventType: "BUY", ItemID: 12360, ItemKey: "12360", Qty: 2, UnitCopper: 300000, StrategyTag: "PASSIVE_SWING", MetaJSON: "{}"},
		{EventUID: "b2", TS: now - 3600, CharKey: "Yart-Dowcip", EventType: "BUY", ItemID: 12360, ItemKey: "12360", Qty: 2, UnitCopper: 350000, StrategyTag: "PASSIVE_SWING", MetaJSON: "{}"},
		// Sell 3 units @ 420000 gross each, 5% fee = 63000 -> FIFO cost = 2*300000 + 1*350000 = 950000; rev = 1260000; net = 1260000 - 63000 - 950000 = 247000
		{EventUID: "s1", TS: now - 1800, CharKey: "Yart-Dowcip", EventType: "SELL", ItemID: 12360, ItemKey: "12360", Qty: 3, UnitCopper: 420000, FeeCopper: 63000, StrategyTag: "PASSIVE_SWING", MetaJSON: "{}"},
		// Expired auction for noisy item 9999 -> burns deposit and lowers PersonalFriction
		{EventUID: "e1", TS: now - 1000, CharKey: "Yart-Dowcip", EventType: "EXPIRED", ItemID: 9999, ItemKey: "9999", Qty: 10, DepositCopper: 5000, StrategyTag: "PASSIVE_SWING", MetaJSON: "{}"},
	}

	n, err := st.RecordLedgerEvents(events)
	if err != nil || n != 4 {
		t.Fatalf("RecordLedgerEvents = (%d, %v), want (4, nil)", n, err)
	}
	// Re-inserting same UIDs must be idempotent
	n2, err := st.RecordLedgerEvents(events)
	if err != nil || n2 != 0 {
		t.Fatalf("duplicate insert = (%d, %v), want (0, nil)", n2, err)
	}

	lots, err := st.LoadOpenLots()
	if err != nil || len(lots) != 1 || lots[0].QtyRemaining != 1 || lots[0].UnitCost != 350000 {
		t.Fatalf("unexpected open FIFO lots: %+v (err=%v)", lots, err)
	}

	trades, err := st.LoadRealizedTrades(7)
	if err != nil || len(trades) != 2 {
		t.Fatalf("expected 2 realized trades (1 sell + 1 expired deposit), got %d (err=%v)", len(trades), err)
	}
	if trades[0].NetCopper != 247000 {
		t.Errorf("FIFO sell net = %d, want 247000", trades[0].NetCopper)
	}
	if trades[1].NetCopper != -5000 {
		t.Errorf("expired deposit net = %d, want -5000", trades[1].NetCopper)
	}

	pf, err := st.ComputePersonalFriction()
	if err != nil {
		t.Fatalf("ComputePersonalFriction: %v", err)
	}
	if pf[9999] >= 0.70 {
		t.Errorf("expected heavy friction penalty (<0.70) for 100%% expired item 9999, got %.3f", pf[9999])
	}
}
