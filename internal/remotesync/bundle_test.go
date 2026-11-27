package remotesync

import (
	"path/filepath"
	"testing"
	"time"

	"foreverdesk/internal/storage"
)

func TestBundleRoundTripAndMerge(t *testing.T) {
	now := (time.Now().Unix() / 3600) * 3600
	b := &SyncBundle{
		Version:       1,
		GeneratedAt:   now,
		Region:        "eu",
		RulesetID:     1,
		HouseID:       113,
		CommLastModTS: now,
		LatestComm:    []storage.RawAuction{{AuctionID: 10, ItemKey: "12360", ItemID: 12360, UnitPrice: 350000, Quantity: 5, TimeLeft: "LONG"}},
	}
	MergeIntoBundle(b,
		[]storage.HourlyMetric{{TSHour: now, HouseID: 113, ItemKey: "12360", ItemID: 12360, FloorPrice: 350000, RealizedVol: 12}},
		[]storage.SeasonalitySlot{{HouseID: 113, ItemKey: "12360", DOW: 2, Hour: 20, EMAFloor: 350000}},
		21,
	)
	MergeIntoBundle(b,
		[]storage.HourlyMetric{{TSHour: now, HouseID: 113, ItemKey: "12360", ItemID: 12360, FloorPrice: 360000, RealizedVol: 15}},
		[]storage.SeasonalitySlot{{HouseID: 113, ItemKey: "12360", DOW: 2, Hour: 20, EMAFloor: 450000}},
		21,
	)

	if len(b.HourlyMetrics) != 1 || b.HourlyMetrics[0].FloorPrice != 360000 {
		t.Fatalf("expected deduplicated hourly metric with updated floor 360000, got %+v", b.HourlyMetrics)
	}
	if len(b.Seasonality) != 1 || b.Seasonality[0].Samples != 2 || b.Seasonality[0].EMAFloor != 380000 {
		t.Fatalf("expected EMA seasonality samples=2 floor=380000, got %+v", b.Seasonality)
	}

	p := filepath.Join(t.TempDir(), "sync_bundle.json.gz")
	if err := WriteFile(p, b); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := ReadFile(p)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if got.HouseID != 113 || len(got.LatestComm) != 1 || len(got.HourlyMetrics) != 1 {
		t.Fatalf("round-trip mismatch: %+v", got)
	}

	// Verify SQLite ImportRemoteSync
	st, err := storage.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer st.Close()
	n, err := st.ImportRemoteSync(got.HouseID, got.CommLastModTS, got.AucLastModTS, got.HourlyMetrics, got.Seasonality, got.LatestComm, got.LatestAuc)
	if err != nil || n != 1 {
		t.Fatalf("ImportRemoteSync = (%d, %v), want (1, nil)", n, err)
	}
	sums, err := st.BuildItemSummaries(113)
	if err != nil || sums["12360"] == nil || sums["12360"].FloorPrice != 360000 {
		t.Fatalf("unexpected imported summary: %+v (err=%v)", sums["12360"], err)
	}
}
