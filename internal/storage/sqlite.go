package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

type RawAuction struct {
	AuctionID int64  `json:"auction_id"`
	ItemKey   string `json:"item_key"`
	ItemID    int    `json:"item_id"`
	UnitPrice int64  `json:"unit_price"`
	Quantity  int    `json:"quantity"`
	TimeLeft  string `json:"time_left"`
}

type SnapshotRun struct {
	RunID      int64  `json:"run_id"`
	HouseID    int    `json:"house_id"`
	Kind       string `json:"kind"` // "commodities" | "auctions"
	LastModTS  int64  `json:"last_mod_ts"`
	FetchedAt  int64  `json:"fetched_at"`
	AuctionCnt int    `json:"auction_cnt"`
}

type HourlyMetric struct {
	TSHour          int64   `json:"ts_hour"`
	HouseID         int     `json:"house_id"`
	ItemKey         string  `json:"item_key"`
	ItemID          int     `json:"item_id"`
	FloorPrice      int64   `json:"floor_price"`
	DepthP10Price   int64   `json:"depth_p10_price"`
	DepthP25Price   int64   `json:"depth_p25_price"`
	VWAPClearing    int64   `json:"vwap_clearing"`
	RealizedVol     float64 `json:"realized_vol"`
	ConfirmedVol    int     `json:"confirmed_vol"`
	ExpiredVol      int     `json:"expired_vol"`
	CancelVol       int     `json:"cancel_vol"`
	NewLIFOEntrants int     `json:"new_lifo_entrants"`
	NewFloorSupply  int     `json:"new_floor_supply"`
	TotalQty        int     `json:"total_qty"`
	AuctionCount    int     `json:"auction_count"`
	GapJumpPct      float64 `json:"gap_jump_pct"`
	GapBuyoutCost   int64   `json:"gap_buyout_cost"`
	GapBuyoutQty    int     `json:"gap_buyout_qty"`
}

type SeasonalitySlot struct {
	HouseID  int     `json:"house_id"`
	ItemKey  string  `json:"item_key"`
	DOW      int     `json:"dow"`
	Hour     int     `json:"hour"`
	Samples  int     `json:"samples"`
	EMAFloor float64 `json:"ema_floor"`
	EMAVWAP  float64 `json:"ema_vwap"`
	EMAVol   float64 `json:"ema_vol"`
	EMALCI   float64 `json:"ema_lci"`
}

type BootstrapPrior struct {
	ItemKey       string  `json:"item_key"`
	ItemID        int     `json:"item_id"`
	CurPrice      int64   `json:"cur_price"`
	MedLow        int64   `json:"med_low"`
	MedHigh       int64   `json:"med_high"`
	EstDailyVol   float64 `json:"est_daily_vol"`
	DaysCount     int     `json:"days_count"`
	LatestAvail   int     `json:"latest_avail"`
	ImportedAt    int64   `json:"imported_at"`
}

type LedgerEvent struct {
	EventUID      string `json:"event_uid"`
	TS            int64  `json:"ts"`
	CharKey       string `json:"char_key"`
	EventType     string `json:"event_type"` // BUY | SELL | EXPIRED | CRAFT | DE | VENDOR | DEPOSIT
	ItemID        int    `json:"item_id"`
	ItemKey       string `json:"item_key"`
	Qty           int    `json:"qty"`
	UnitCopper    int64  `json:"unit_copper"`
	FeeCopper     int64  `json:"fee_copper"`
	DepositCopper int64  `json:"deposit_copper"`
	StrategyTag   string `json:"strategy_tag"`
	MetaJSON      string `json:"meta_json"`
}

type InventoryLot struct {
	LotID        int64  `json:"lot_id"`
	CharKey      string `json:"char_key"`
	ItemID       int    `json:"item_id"`
	QtyRemaining int    `json:"qty_remaining"`
	UnitCost     int64  `json:"unit_cost"`
	AcquiredAt   int64  `json:"acquired_at"`
	StrategyTag  string `json:"strategy_tag"`
}

type RealizedTrade struct {
	TradeID       int64  `json:"trade_id"`
	TS            int64  `json:"ts"`
	CharKey       string `json:"char_key"`
	ItemID        int    `json:"item_id"`
	Qty           int    `json:"qty"`
	RevenueCopper int64  `json:"revenue_copper"`
	CostCopper    int64  `json:"cost_copper"`
	FeeCopper     int64  `json:"fee_copper"`
	NetCopper     int64  `json:"net_copper"`
	HoldHours     float64 `json:"hold_hours"`
	StrategyTag   string `json:"strategy_tag"`
}

type DEObservation struct {
	BracketKey string `json:"bracket_key"`
	MatItemID  int    `json:"mat_item_id"`
	TotalQty   int    `json:"total_qty"`
	Hits       int    `json:"hits"`
	SampleN    int    `json:"sample_n"`
}

type CharSnapshot struct {
	CharKey      string         `json:"char_key"`
	UpdatedAt    int64          `json:"updated_at"`
	GoldCopper   int64          `json:"gold_copper"`
	Bags         map[int]int    `json:"bags"`
	Bank         map[int]int    `json:"bank"`
	Auctions     map[int]int    `json:"auctions"`
	Recipes      map[int][]int  `json:"recipes"`      // skillLine -> []spellID
	Cooldowns    map[int]int64  `json:"cooldowns"`    // spellID -> readyAt unix ts
}

type ItemSummary struct {
	ItemKey             string
	ItemID              int
	FloorPrice          int64
	DepthP10Price       int64
	DepthP25Price       int64
	VWAP7d              int64
	VWAP24h             int64
	RealizedVol24h      float64
	RealizedVol7dAvg    float64
	ConfirmedVol24h     int
	ExpiredVol24h       int
	CancelVol24h        int
	SellThroughRate     float64 // 0..1
	LIFOEntrantsPerHour float64
	LIFOHalfLifeMin     float64
	QueueClearRatio     float64
	TotalQtyNow         int
	WallRatio           float64
	GapJumpPct          float64
	GapBuyoutCost       int64
	GapBuyoutQty        int
	HourlySamples       int
	PeakHour            int
	PeakPrice           int64
	TroughHour          int
	TroughPrice         int64
	IsBootstrappedOnly  bool
}

func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	// Single writer pool prevents SQLITE_BUSY under concurrent HTTP + collector
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout = 5000; PRAGMA temp_store = MEMORY;`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(`PRAGMA journal_mode = WAL; PRAGMA synchronous = NORMAL;`); err != nil {
		// Fallback gracefully on filesystems that don't support WAL shared-memory locking
		_, _ = db.Exec(`PRAGMA journal_mode = DELETE; PRAGMA synchronous = NORMAL;`)
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS snapshot_runs (
    run_id       INTEGER PRIMARY KEY AUTOINCREMENT,
    house_id     INTEGER NOT NULL,
    kind         TEXT NOT NULL,
    last_mod_ts  INTEGER NOT NULL,
    fetched_at   INTEGER NOT NULL,
    auction_cnt  INTEGER NOT NULL,
    UNIQUE(house_id, kind, last_mod_ts)
);

CREATE TABLE IF NOT EXISTS raw_auctions_buffer (
    run_id       INTEGER NOT NULL,
    house_id     INTEGER NOT NULL,
    auction_id   INTEGER NOT NULL,
    item_key     TEXT NOT NULL,
    item_id      INTEGER NOT NULL,
    unit_price   INTEGER NOT NULL,
    quantity     INTEGER NOT NULL,
    time_left    TEXT NOT NULL,
    PRIMARY KEY (run_id, auction_id)
);
CREATE INDEX IF NOT EXISTS idx_raw_run_item ON raw_auctions_buffer(run_id, item_key);

CREATE TABLE IF NOT EXISTS hourly_metrics (
    ts_hour           INTEGER NOT NULL,
    house_id          INTEGER NOT NULL,
    item_key          TEXT NOT NULL,
    item_id           INTEGER NOT NULL,
    floor_price       INTEGER NOT NULL,
    depth_p10_price   INTEGER NOT NULL,
    depth_p25_price   INTEGER NOT NULL,
    vwap_clearing     INTEGER NOT NULL,
    realized_vol      REAL NOT NULL,
    confirmed_vol     INTEGER NOT NULL,
    expired_vol       INTEGER NOT NULL,
    cancel_vol        INTEGER NOT NULL,
    new_lifo_entrants INTEGER NOT NULL,
    new_floor_supply  INTEGER NOT NULL,
    total_qty         INTEGER NOT NULL,
    auction_count     INTEGER NOT NULL,
    gap_jump_pct      REAL NOT NULL,
    gap_buyout_cost   INTEGER NOT NULL,
    gap_buyout_qty    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (ts_hour, house_id, item_key)
);
CREATE INDEX IF NOT EXISTS idx_hourly_house_ts ON hourly_metrics(house_id, ts_hour);
CREATE INDEX IF NOT EXISTS idx_hourly_item ON hourly_metrics(house_id, item_key, ts_hour);

CREATE TABLE IF NOT EXISTS seasonality_24x7 (
    house_id    INTEGER NOT NULL,
    item_key    TEXT NOT NULL,
    dow         INTEGER NOT NULL,
    hour        INTEGER NOT NULL,
    samples     INTEGER NOT NULL,
    ema_floor   REAL NOT NULL,
    ema_vwap    REAL NOT NULL,
    ema_vol     REAL NOT NULL,
    ema_lci     REAL NOT NULL,
    PRIMARY KEY (house_id, item_key, dow, hour)
);

CREATE TABLE IF NOT EXISTS bootstrap_priors (
    item_key      TEXT PRIMARY KEY,
    item_id       INTEGER NOT NULL,
    cur_price     INTEGER NOT NULL,
    med_low       INTEGER NOT NULL,
    med_high      INTEGER NOT NULL,
    est_daily_vol REAL NOT NULL,
    days_count    INTEGER NOT NULL,
    latest_avail  INTEGER NOT NULL,
    imported_at   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS ledger_events (
    event_uid      TEXT PRIMARY KEY,
    ts             INTEGER NOT NULL,
    char_key       TEXT NOT NULL,
    event_type     TEXT NOT NULL,
    item_id        INTEGER NOT NULL,
    item_key       TEXT NOT NULL,
    qty            INTEGER NOT NULL,
    unit_copper    INTEGER NOT NULL,
    fee_copper     INTEGER NOT NULL DEFAULT 0,
    deposit_copper INTEGER NOT NULL DEFAULT 0,
    strategy_tag   TEXT NOT NULL DEFAULT '',
    meta_json      TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS idx_ledger_ts ON ledger_events(ts);

CREATE TABLE IF NOT EXISTS inventory_lots (
    lot_id        INTEGER PRIMARY KEY AUTOINCREMENT,
    char_key      TEXT NOT NULL,
    item_id       INTEGER NOT NULL,
    qty_remaining INTEGER NOT NULL,
    unit_cost     INTEGER NOT NULL,
    acquired_at   INTEGER NOT NULL,
    strategy_tag  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_lots_item ON inventory_lots(item_id, acquired_at);

CREATE TABLE IF NOT EXISTS realized_trades (
    trade_id       INTEGER PRIMARY KEY AUTOINCREMENT,
    ts             INTEGER NOT NULL,
    char_key       TEXT NOT NULL,
    item_id        INTEGER NOT NULL,
    qty            INTEGER NOT NULL,
    revenue_copper INTEGER NOT NULL,
    cost_copper    INTEGER NOT NULL,
    fee_copper     INTEGER NOT NULL,
    net_copper     INTEGER NOT NULL,
    hold_hours     REAL NOT NULL,
    strategy_tag   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_trades_ts ON realized_trades(ts);

CREATE TABLE IF NOT EXISTS de_observations (
    bracket_key   TEXT NOT NULL,
    mat_item_id   INTEGER NOT NULL,
    total_qty     INTEGER NOT NULL,
    hits          INTEGER NOT NULL,
    sample_n      INTEGER NOT NULL,
    PRIMARY KEY (bracket_key, mat_item_id)
);

CREATE TABLE IF NOT EXISTS char_snapshots (
    char_key       TEXT PRIMARY KEY,
    updated_at     INTEGER NOT NULL,
    gold_copper    INTEGER NOT NULL,
    bags_json      TEXT NOT NULL,
    bank_json      TEXT NOT NULL,
    auctions_json  TEXT NOT NULL,
    recipes_json   TEXT NOT NULL,
    cooldowns_json TEXT NOT NULL
);
`
	_, err := s.db.Exec(schema)
	if err != nil {
		return err
	}
	// Clean up legacy trailing-hyphen char_keys (e.g. "Flippin-" vs "Flippin") keeping the newest snapshot
	_, _ = s.db.Exec(`
		DELETE FROM char_snapshots
		WHERE char_key LIKE '%-'
		  AND EXISTS (
			SELECT 1 FROM char_snapshots c2
			WHERE c2.char_key = RTRIM(char_snapshots.char_key, '-')
			  AND c2.updated_at >= char_snapshots.updated_at
		  );
		UPDATE OR REPLACE char_snapshots
		SET char_key = RTRIM(char_key, '-')
		WHERE char_key LIKE '%-';
	`)
	return nil
}

func (s *Store) GetLatestSnapshotRun(houseID int, kind string) (*SnapshotRun, error) {
	row := s.db.QueryRow(`
		SELECT run_id, house_id, kind, last_mod_ts, fetched_at, auction_cnt
		FROM snapshot_runs
		WHERE house_id = ? AND kind = ?
		ORDER BY last_mod_ts DESC, run_id DESC
		LIMIT 1
	`, houseID, kind)
	var r SnapshotRun
	if err := row.Scan(&r.RunID, &r.HouseID, &r.Kind, &r.LastModTS, &r.FetchedAt, &r.AuctionCnt); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &r, nil
}

func (s *Store) LoadRawAuctions(runID int64) ([]RawAuction, error) {
	rows, err := s.db.Query(`
		SELECT auction_id, item_key, item_id, unit_price, quantity, time_left
		FROM raw_auctions_buffer
		WHERE run_id = ?
	`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []RawAuction
	for rows.Next() {
		var a RawAuction
		if err := rows.Scan(&a.AuctionID, &a.ItemKey, &a.ItemID, &a.UnitPrice, &a.Quantity, &a.TimeLeft); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SaveSnapshotAndMetrics atomically stores the new raw snapshot, writes hourly diff metrics & seasonality,
// and prunes raw auction buffers older than the latest 2 runs for (houseID, kind).
func (s *Store) SaveSnapshotAndMetrics(
	houseID int,
	kind string,
	lastModTS int64,
	auctions []RawAuction,
	metrics []HourlyMetric,
	seasonality []SeasonalitySlot,
) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`
		INSERT OR IGNORE INTO snapshot_runs(house_id, kind, last_mod_ts, fetched_at, auction_cnt)
		VALUES (?, ?, ?, ?, ?)
	`, houseID, kind, lastModTS, time.Now().Unix(), len(auctions))
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		// Already processed this Last-Modified snapshot
		return 0, nil
	}
	runID, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}

	stmtRaw, err := tx.Prepare(`
		INSERT OR REPLACE INTO raw_auctions_buffer(run_id, house_id, auction_id, item_key, item_id, unit_price, quantity, time_left)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return 0, err
	}
	for _, a := range auctions {
		if _, err := stmtRaw.Exec(runID, houseID, a.AuctionID, a.ItemKey, a.ItemID, a.UnitPrice, a.Quantity, a.TimeLeft); err != nil {
			stmtRaw.Close()
			return 0, err
		}
	}
	stmtRaw.Close()

	if len(metrics) > 0 {
		stmtM, err := tx.Prepare(`
			INSERT OR REPLACE INTO hourly_metrics(
				ts_hour, house_id, item_key, item_id,
				floor_price, depth_p10_price, depth_p25_price, vwap_clearing,
				realized_vol, confirmed_vol, expired_vol, cancel_vol,
				new_lifo_entrants, new_floor_supply, total_qty, auction_count,
				gap_jump_pct, gap_buyout_cost, gap_buyout_qty
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`)
		if err != nil {
			return 0, err
		}
		for _, m := range metrics {
			if _, err := stmtM.Exec(
				m.TSHour, m.HouseID, m.ItemKey, m.ItemID,
				m.FloorPrice, m.DepthP10Price, m.DepthP25Price, m.VWAPClearing,
				m.RealizedVol, m.ConfirmedVol, m.ExpiredVol, m.CancelVol,
				m.NewLIFOEntrants, m.NewFloorSupply, m.TotalQty, m.AuctionCount,
				m.GapJumpPct, m.GapBuyoutCost, m.GapBuyoutQty,
			); err != nil {
				stmtM.Close()
				return 0, err
			}
		}
		stmtM.Close()
	}

	if len(seasonality) > 0 {
		stmtS, err := tx.Prepare(`
			INSERT INTO seasonality_24x7(house_id, item_key, dow, hour, samples, ema_floor, ema_vwap, ema_vol, ema_lci)
			VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?)
			ON CONFLICT(house_id, item_key, dow, hour) DO UPDATE SET
				samples   = samples + 1,
				ema_floor = ema_floor * 0.70 + excluded.ema_floor * 0.30,
				ema_vwap  = CASE WHEN excluded.ema_vwap > 0 THEN (CASE WHEN ema_vwap > 0 THEN ema_vwap * 0.70 + excluded.ema_vwap * 0.30 ELSE excluded.ema_vwap END) ELSE ema_vwap END,
				ema_vol   = ema_vol * 0.70 + excluded.ema_vol * 0.30,
				ema_lci   = ema_lci * 0.70 + excluded.ema_lci * 0.30
		`)
		if err != nil {
			return 0, err
		}
		for _, sl := range seasonality {
			if _, err := stmtS.Exec(sl.HouseID, sl.ItemKey, sl.DOW, sl.Hour, sl.EMAFloor, sl.EMAVWAP, sl.EMAVol, sl.EMALCI); err != nil {
				stmtS.Close()
				return 0, err
			}
		}
		stmtS.Close()
	}

	// Keep only the 2 most recent raw buffers per (house_id, kind)
	if _, err := tx.Exec(`
		DELETE FROM raw_auctions_buffer
		WHERE run_id IN (
			SELECT run_id FROM snapshot_runs
			WHERE house_id = ? AND kind = ?
			ORDER BY last_mod_ts DESC, run_id DESC
			LIMIT -1 OFFSET 2
		)
	`, houseID, kind); err != nil {
		return 0, err
	}

	// Retain 35 days of hourly metrics
	cutoff := time.Now().Add(-35 * 24 * time.Hour).Unix()
	if _, err := tx.Exec(`DELETE FROM hourly_metrics WHERE ts_hour < ?`, cutoff); err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return runID, nil
}

func (s *Store) SaveBootstrapPriors(priors []BootstrapPrior) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT OR REPLACE INTO bootstrap_priors(
			item_key, item_id, cur_price, med_low, med_high, est_daily_vol, days_count, latest_avail, imported_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, p := range priors {
		if _, err := stmt.Exec(p.ItemKey, p.ItemID, p.CurPrice, p.MedLow, p.MedHigh, p.EstDailyVol, p.DaysCount, p.LatestAvail, p.ImportedAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) LoadBootstrapPriors() (map[string]BootstrapPrior, error) {
	rows, err := s.db.Query(`
		SELECT item_key, item_id, cur_price, med_low, med_high, est_daily_vol, days_count, latest_avail, imported_at
		FROM bootstrap_priors
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]BootstrapPrior)
	for rows.Next() {
		var p BootstrapPrior
		if err := rows.Scan(&p.ItemKey, &p.ItemID, &p.CurPrice, &p.MedLow, &p.MedHigh, &p.EstDailyVol, &p.DaysCount, &p.LatestAvail, &p.ImportedAt); err != nil {
			return nil, err
		}
		out[p.ItemKey] = p
	}
	return out, rows.Err()
}

func (s *Store) UpsertDEObservations(obs []DEObservation) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`
		INSERT INTO de_observations(bracket_key, mat_item_id, total_qty, hits, sample_n)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(bracket_key, mat_item_id) DO UPDATE SET
			total_qty = MAX(total_qty, excluded.total_qty),
			hits      = MAX(hits, excluded.hits),
			sample_n  = MAX(sample_n, excluded.sample_n)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, o := range obs {
		if _, err := stmt.Exec(o.BracketKey, o.MatItemID, o.TotalQty, o.Hits, o.SampleN); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) AddDEObservationIncrement(bracketKey string, matItemID int, qty int) error {
	_, err := s.db.Exec(`
		INSERT INTO de_observations(bracket_key, mat_item_id, total_qty, hits, sample_n)
		VALUES (?, ?, ?, 1, 1)
		ON CONFLICT(bracket_key, mat_item_id) DO UPDATE SET
			total_qty = total_qty + excluded.total_qty,
			hits      = hits + 1,
			sample_n  = sample_n + 1
	`, bracketKey, matItemID, qty)
	return err
}

func (s *Store) LoadDEObservations() (map[string][]DEObservation, error) {
	rows, err := s.db.Query(`SELECT bracket_key, mat_item_id, total_qty, hits, sample_n FROM de_observations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]DEObservation)
	for rows.Next() {
		var o DEObservation
		if err := rows.Scan(&o.BracketKey, &o.MatItemID, &o.TotalQty, &o.Hits, &o.SampleN); err != nil {
			return nil, err
		}
		out[o.BracketKey] = append(out[o.BracketKey], o)
	}
	return out, rows.Err()
}

// RecordLedgerEvents inserts deduplicated events and updates FIFO inventory_lots & realized_trades.
func (s *Store) RecordLedgerEvents(events []LedgerEvent) (int, error) {
	if len(events) == 0 {
		return 0, nil
	}
	sort.Slice(events, func(i, j int) bool { return events[i].TS < events[j].TS })

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	inserted := 0
	for _, ev := range events {
		res, err := tx.Exec(`
			INSERT OR IGNORE INTO ledger_events(
				event_uid, ts, char_key, event_type, item_id, item_key,
				qty, unit_copper, fee_copper, deposit_copper, strategy_tag, meta_json
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, ev.EventUID, ev.TS, ev.CharKey, ev.EventType, ev.ItemID, ev.ItemKey,
			ev.Qty, ev.UnitCopper, ev.FeeCopper, ev.DepositCopper, ev.StrategyTag, ev.MetaJSON)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			continue
		}
		inserted++

		switch ev.EventType {
		case "BUY", "CRAFT":
			if ev.Qty > 0 && ev.UnitCopper >= 0 {
				if _, err := tx.Exec(`
					INSERT INTO inventory_lots(char_key, item_id, qty_remaining, unit_cost, acquired_at, strategy_tag)
					VALUES (?, ?, ?, ?, ?, ?)
				`, ev.CharKey, ev.ItemID, ev.Qty, ev.UnitCopper, ev.TS, ev.StrategyTag); err != nil {
					return 0, err
				}
			}
		case "SELL", "VENDOR":
			if ev.Qty > 0 {
				if err := consumeFIFOLotsTx(tx, ev); err != nil {
					return 0, err
				}
			}
		case "EXPIRED":
			// Record deposit loss as a negative realized trade entry so P&L reflects real friction
			if ev.DepositCopper > 0 {
				if _, err := tx.Exec(`
					INSERT INTO realized_trades(ts, char_key, item_id, qty, revenue_copper, cost_copper, fee_copper, net_copper, hold_hours, strategy_tag)
					VALUES (?, ?, ?, ?, 0, 0, ?, ?, 0, ?)
				`, ev.TS, ev.CharKey, ev.ItemID, ev.Qty, ev.DepositCopper, -ev.DepositCopper, ev.StrategyTag); err != nil {
					return 0, err
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return inserted, nil
}

func consumeFIFOLotsTx(tx *sql.Tx, ev LedgerEvent) error {
	rows, err := tx.Query(`
		SELECT lot_id, qty_remaining, unit_cost, acquired_at, strategy_tag
		FROM inventory_lots
		WHERE item_id = ? AND qty_remaining > 0
		ORDER BY acquired_at ASC, lot_id ASC
	`, ev.ItemID)
	if err != nil {
		return err
	}
	var lots []InventoryLot
	for rows.Next() {
		var l InventoryLot
		if err := rows.Scan(&l.LotID, &l.QtyRemaining, &l.UnitCost, &l.AcquiredAt, &l.StrategyTag); err != nil {
			rows.Close()
			return err
		}
		lots = append(lots, l)
	}
	rows.Close()

	rem := ev.Qty
	var totalCost int64
	var weightedHold float64
	matchedQty := 0
	strat := ev.StrategyTag

	for _, l := range lots {
		if rem <= 0 {
			break
		}
		take := rem
		if l.QtyRemaining < take {
			take = l.QtyRemaining
		}
		rem -= take
		matchedQty += take
		totalCost += int64(take) * l.UnitCost
		holdH := math.Max(0, float64(ev.TS-l.AcquiredAt)/3600.0)
		weightedHold += holdH * float64(take)
		if strat == "" && l.StrategyTag != "" {
			strat = l.StrategyTag
		}
		newRem := l.QtyRemaining - take
		if _, err := tx.Exec(`UPDATE inventory_lots SET qty_remaining = ? WHERE lot_id = ?`, newRem, l.LotID); err != nil {
			return err
		}
	}

	grossRev := ev.UnitCopper * int64(ev.Qty)
	// For unmatched legacy inventory (sold items acquired before ForeverDesk), assume cost = 0 only if explicitly unknown ->
	// better: attribute matched cost proportionally so P&L isn't artificially inflated when unmatched.
	if matchedQty == 0 {
		// Unmatched item sold: track revenue with 0 cost_basis and tag "EXTERNAL_INV"
		if strat == "" {
			strat = "EXTERNAL_INV"
		}
	} else if matchedQty < ev.Qty {
		avgMatched := totalCost / int64(matchedQty)
		totalCost += avgMatched * int64(ev.Qty-matchedQty)
	}
	avgHold := 0.0
	if matchedQty > 0 {
		avgHold = weightedHold / float64(matchedQty)
	}
	net := grossRev - ev.FeeCopper - totalCost
	_, err = tx.Exec(`
		INSERT INTO realized_trades(ts, char_key, item_id, qty, revenue_copper, cost_copper, fee_copper, net_copper, hold_hours, strategy_tag)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, ev.TS, ev.CharKey, ev.ItemID, ev.Qty, grossRev, totalCost, ev.FeeCopper, net, avgHold, strat)
	return err
}

func (s *Store) SaveCharSnapshot(cs CharSnapshot) error {
	bagsB, _ := json.Marshal(cs.Bags)
	bankB, _ := json.Marshal(cs.Bank)
	aucB, _ := json.Marshal(cs.Auctions)
	recB, _ := json.Marshal(cs.Recipes)
	cdB, _ := json.Marshal(cs.Cooldowns)
	_, err := s.db.Exec(`
		INSERT OR REPLACE INTO char_snapshots(char_key, updated_at, gold_copper, bags_json, bank_json, auctions_json, recipes_json, cooldowns_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, cs.CharKey, cs.UpdatedAt, cs.GoldCopper, string(bagsB), string(bankB), string(aucB), string(recB), string(cdB))
	return err
}

func (s *Store) LoadCharSnapshots() ([]CharSnapshot, error) {
	rows, err := s.db.Query(`
		SELECT char_key, updated_at, gold_copper, bags_json, bank_json, auctions_json, recipes_json, cooldowns_json
		FROM char_snapshots
		ORDER BY updated_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CharSnapshot
	for rows.Next() {
		var cs CharSnapshot
		var bagsS, bankS, aucS, recS, cdS string
		if err := rows.Scan(&cs.CharKey, &cs.UpdatedAt, &cs.GoldCopper, &bagsS, &bankS, &aucS, &recS, &cdS); err != nil {
			return nil, err
		}
		cs.Bags = make(map[int]int)
		cs.Bank = make(map[int]int)
		cs.Auctions = make(map[int]int)
		cs.Recipes = make(map[int][]int)
		cs.Cooldowns = make(map[int]int64)
		_ = json.Unmarshal([]byte(bagsS), &cs.Bags)
		_ = json.Unmarshal([]byte(bankS), &cs.Bank)
		_ = json.Unmarshal([]byte(aucS), &cs.Auctions)
		_ = json.Unmarshal([]byte(recS), &cs.Recipes)
		_ = json.Unmarshal([]byte(cdS), &cs.Cooldowns)
		out = append(out, cs)
	}
	return out, rows.Err()
}

// BuildItemSummaries computes rich per-item market microstructure metrics across the last 7d + 24h + seasonality + bootstrap priors.
func (s *Store) BuildItemSummaries(houseID int) (map[string]*ItemSummary, error) {
	now := time.Now().Unix()
	cut7d := now - 7*86400
	cut24h := now - 86400

	priors, err := s.LoadBootstrapPriors()
	if err != nil {
		return nil, err
	}

	summaries := make(map[string]*ItemSummary)

	// 1. Aggregate 7d and 24h hourly metrics from SQLite
	rows, err := s.db.Query(`
		SELECT
			item_key, item_id, ts_hour,
			floor_price, depth_p10_price, depth_p25_price, vwap_clearing,
			realized_vol, confirmed_vol, expired_vol, cancel_vol,
			new_lifo_entrants, new_floor_supply, total_qty,
			gap_jump_pct, gap_buyout_cost, gap_buyout_qty
		FROM hourly_metrics
		WHERE house_id = ? AND ts_hour >= ?
		ORDER BY item_key, ts_hour ASC
	`, houseID, cut7d)
	if err != nil {
		return nil, err
	}

	type accum struct {
		id              int
		samples         int
		samples24h      int
		latestTS        int64
		floorNow        int64
		p10Now          int64
		p25Now          int64
		qtyNow          int
		gapJumpNow      float64
		gapCostNow      int64
		gapQtyNow       int
		vwapNum7d       float64
		vwapDen7d       float64
		vwapNum24h      float64
		vwapDen24h      float64
		floors7d        []int64
		realVol7d       float64
		realVol24h      float64
		confVol24h      int
		expVol24h       int
		canVol24h       int
		lciSum          float64
		newSupSum       float64
		volSumForRatio  float64
	}
	accMap := make(map[string]*accum)

	for rows.Next() {
		var itemKey string
		var itemID int
		var ts, floorP, p10, p25, vwap, gapCost int64
		var realVol, gapJump float64
		var confV, expV, canV, newLCI, newSup, totQty, gapQty int
		if err := rows.Scan(
			&itemKey, &itemID, &ts,
			&floorP, &p10, &p25, &vwap,
			&realVol, &confV, &expV, &canV,
			&newLCI, &newSup, &totQty,
			&gapJump, &gapCost, &gapQty,
		); err != nil {
			rows.Close()
			return nil, err
		}
		a := accMap[itemKey]
		if a == nil {
			a = &accum{id: itemID}
			accMap[itemKey] = a
		}
		a.samples++
		if ts >= a.latestTS {
			a.latestTS = ts
			a.floorNow = floorP
			a.p10Now = p10
			a.p25Now = p25
			a.qtyNow = totQty
			a.gapJumpNow = gapJump
			a.gapCostNow = gapCost
			a.gapQtyNow = gapQty
		}
		if floorP > 0 {
			a.floors7d = append(a.floors7d, floorP)
		}
		if vwap > 0 && realVol > 0 {
			a.vwapNum7d += float64(vwap) * realVol
			a.vwapDen7d += realVol
		}
		a.realVol7d += realVol
		if ts >= cut24h {
			a.samples24h++
			a.realVol24h += realVol
			a.confVol24h += confV
			a.expVol24h += expV
			a.canVol24h += canV
			a.lciSum += float64(newLCI)
			a.newSupSum += float64(newSup)
			a.volSumForRatio += realVol
			if vwap > 0 && realVol > 0 {
				a.vwapNum24h += float64(vwap) * realVol
				a.vwapDen24h += realVol
			}
		}
	}
	rows.Close()

	// 2. Load seasonality peak/trough hours
	sRows, err := s.db.Query(`
		SELECT item_key, hour, AVG(ema_floor), SUM(samples)
		FROM seasonality_24x7
		WHERE house_id = ?
		GROUP BY item_key, hour
	`, houseID)
	if err != nil {
		return nil, err
	}
	type hourStat struct {
		peakH, troughH int
		peakP, troughP int64
	}
	seasonMap := make(map[string]*hourStat)
	for sRows.Next() {
		var ik string
		var hr, smp int
		var avgP float64
		if err := sRows.Scan(&ik, &hr, &avgP, &smp); err != nil {
			sRows.Close()
			return nil, err
		}
		if avgP <= 0 {
			continue
		}
		p := int64(math.Round(avgP))
		hs := seasonMap[ik]
		if hs == nil {
			seasonMap[ik] = &hourStat{peakH: hr, troughH: hr, peakP: p, troughP: p}
		} else {
			if p > hs.peakP {
				hs.peakP = p
				hs.peakH = hr
			}
			if p < hs.troughP {
				hs.troughP = p
				hs.troughH = hr
			}
		}
	}
	sRows.Close()

	// 3. Build unified ItemSummary combining live API hourly metrics + decaying bootstrap prior
	for ik, a := range accMap {
		vwap7 := int64(0)
		if a.vwapDen7d > 0 {
			vwap7 = int64(math.Round(a.vwapNum7d / a.vwapDen7d))
		} else if len(a.floors7d) > 0 {
			vwap7 = medianInt64(a.floors7d)
		}
		vwap24 := vwap7
		if a.vwapDen24h > 0 {
			vwap24 = int64(math.Round(a.vwapNum24h / a.vwapDen24h))
		}

		// Scale partial 24h window smoothly to 24h equivalent if we have >=2 hours
		scale24 := 1.0
		if a.samples24h > 0 && a.samples24h < 24 {
			scale24 = 24.0 / float64(a.samples24h)
		}
		realVol24 := a.realVol24h * scale24
		avgDaily7d := a.realVol7d / math.Max(1.0, float64(a.samples)/24.0)

		// Blend with bootstrap prior while < 72 hourly samples (exponential decay)
		if bp, ok := priors[ik]; ok && a.samples < 72 {
			wPrior := math.Exp(-float64(a.samples) / 18.0)
			if bp.MedLow > 0 {
				if vwap7 == 0 {
					vwap7 = bp.MedLow
				} else {
					vwap7 = int64(math.Round(float64(vwap7)*(1-wPrior) + float64(bp.MedLow)*wPrior))
				}
			}
			if bp.EstDailyVol > 0 {
				if a.samples < 2 {
					realVol24 = bp.EstDailyVol
					avgDaily7d = bp.EstDailyVol
				} else {
					realVol24 = realVol24*(1-wPrior) + bp.EstDailyVol*wPrior
					avgDaily7d = avgDaily7d*(1-wPrior) + bp.EstDailyVol*wPrior
				}
			}
		}

		lciPerH := 0.5
		if a.samples24h > 0 {
			lciPerH = a.lciSum / float64(a.samples24h)
		}
		halfLife := 60.0 / math.Max(0.1, lciPerH)
		qClear := 1.0
		if a.newSupSum > 0 {
			qClear = a.volSumForRatio / a.newSupSum
		}
		sellThrough := 0.70
		if a.realVol24h+float64(a.expVol24h) >= 2 {
			sellThrough = a.realVol24h / (a.realVol24h + float64(a.expVol24h))
		}
		wallRatio := 0.0
		if realVol24 > 0 {
			wallRatio = float64(a.qtyNow) / realVol24
		}

		sm := &ItemSummary{
			ItemKey:             ik,
			ItemID:              a.id,
			FloorPrice:          a.floorNow,
			DepthP10Price:       a.p10Now,
			DepthP25Price:       a.p25Now,
			VWAP7d:              vwap7,
			VWAP24h:             vwap24,
			RealizedVol24h:      realVol24,
			RealizedVol7dAvg:    avgDaily7d,
			ConfirmedVol24h:     a.confVol24h,
			ExpiredVol24h:       a.expVol24h,
			CancelVol24h:        a.canVol24h,
			SellThroughRate:     sellThrough,
			LIFOEntrantsPerHour: lciPerH,
			LIFOHalfLifeMin:     halfLife,
			QueueClearRatio:     qClear,
			TotalQtyNow:         a.qtyNow,
			WallRatio:           wallRatio,
			GapJumpPct:          a.gapJumpNow,
			GapBuyoutCost:       a.gapCostNow,
			GapBuyoutQty:        a.gapQtyNow,
			HourlySamples:       a.samples,
		}
		if hs := seasonMap[ik]; hs != nil {
			sm.PeakHour = hs.peakH
			sm.PeakPrice = hs.peakP
			sm.TroughHour = hs.troughH
			sm.TroughPrice = hs.troughP
		}
		summaries[ik] = sm
	}

	// 4. Include bootstrap-only items ONLY before the first live API snapshot arrives (Day-0 fallback).
	// Once live API metrics exist for this house, items absent from API must not appear as phantom listings.
	if len(accMap) == 0 {
		for ik, bp := range priors {
			if _, exists := summaries[ik]; exists {
				continue
			}
			if bp.CurPrice <= 0 {
				continue
			}
			vwap := bp.MedLow
			if vwap <= 0 {
				vwap = bp.CurPrice
			}
			peakP := bp.MedHigh
			if peakP < vwap {
				peakP = vwap
			}
			summaries[ik] = &ItemSummary{
				ItemKey:             ik,
				ItemID:              bp.ItemID,
				FloorPrice:          bp.CurPrice,
				DepthP10Price:       bp.CurPrice,
				DepthP25Price:       bp.CurPrice,
				VWAP7d:              vwap,
				VWAP24h:             vwap,
				RealizedVol24h:      bp.EstDailyVol,
				RealizedVol7dAvg:    bp.EstDailyVol,
				SellThroughRate:     0.65,
				LIFOEntrantsPerHour: 1.0, // neutral prior until live diffs arrive
				LIFOHalfLifeMin:     60.0,
				QueueClearRatio:     0.90,
				TotalQtyNow:         bp.LatestAvail,
				WallRatio:           float64(bp.LatestAvail) / math.Max(1.0, bp.EstDailyVol),
				PeakHour:            20,
				PeakPrice:           peakP,
				TroughHour:          9,
				TroughPrice:         bp.MedLow,
				IsBootstrappedOnly:  true,
			}
		}
	}

	return summaries, nil
}

// ImportRemoteSync merges an aggregated 24/7 sync bundle (hourly metrics, seasonality, latest live orderbooks)
// atomically into local SQLite without touching player characters, ledger, or local DE observations.
func (s *Store) ImportRemoteSync(
	houseID int,
	commLastMod int64,
	aucLastMod int64,
	metrics []HourlyMetric,
	seasons []SeasonalitySlot,
	latestComm []RawAuction,
	latestAuc []RawAuction,
) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	if len(metrics) > 0 {
		stmtM, err := tx.Prepare(`
			INSERT OR REPLACE INTO hourly_metrics(
				ts_hour, house_id, item_key, item_id,
				floor_price, depth_p10_price, depth_p25_price, vwap_clearing,
				realized_vol, confirmed_vol, expired_vol, cancel_vol,
				new_lifo_entrants, new_floor_supply, total_qty, auction_count,
				gap_jump_pct, gap_buyout_cost, gap_buyout_qty
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`)
		if err != nil {
			return 0, err
		}
		for _, m := range metrics {
			if _, err := stmtM.Exec(
				m.TSHour, m.HouseID, m.ItemKey, m.ItemID,
				m.FloorPrice, m.DepthP10Price, m.DepthP25Price, m.VWAPClearing,
				m.RealizedVol, m.ConfirmedVol, m.ExpiredVol, m.CancelVol,
				m.NewLIFOEntrants, m.NewFloorSupply, m.TotalQty, m.AuctionCount,
				m.GapJumpPct, m.GapBuyoutCost, m.GapBuyoutQty,
			); err != nil {
				stmtM.Close()
				return 0, err
			}
		}
		stmtM.Close()
	}

	if len(seasons) > 0 {
		stmtS, err := tx.Prepare(`
			INSERT INTO seasonality_24x7(house_id, item_key, dow, hour, samples, ema_floor, ema_vwap, ema_vol, ema_lci)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(house_id, item_key, dow, hour) DO UPDATE SET
				samples   = MAX(samples, excluded.samples),
				ema_floor = CASE WHEN excluded.samples >= samples THEN excluded.ema_floor ELSE ema_floor END,
				ema_vwap  = CASE WHEN excluded.samples >= samples THEN excluded.ema_vwap ELSE ema_vwap END,
				ema_vol   = CASE WHEN excluded.samples >= samples THEN excluded.ema_vol ELSE ema_vol END,
				ema_lci   = CASE WHEN excluded.samples >= samples THEN excluded.ema_lci ELSE ema_lci END
		`)
		if err != nil {
			return 0, err
		}
		for _, sl := range seasons {
			if _, err := stmtS.Exec(sl.HouseID, sl.ItemKey, sl.DOW, sl.Hour, sl.Samples, sl.EMAFloor, sl.EMAVWAP, sl.EMAVol, sl.EMALCI); err != nil {
				stmtS.Close()
				return 0, err
			}
		}
		stmtS.Close()
	}

	saveLiveStream := func(kind string, lmTS int64, aucs []RawAuction) error {
		if lmTS <= 0 || len(aucs) == 0 {
			return nil
		}
		res, err := tx.Exec(`
			INSERT OR IGNORE INTO snapshot_runs(house_id, kind, last_mod_ts, fetched_at, auction_cnt)
			VALUES (?, ?, ?, ?, ?)
		`, houseID, kind, lmTS, time.Now().Unix(), len(aucs))
		if err != nil {
			return err
		}
		aff, _ := res.RowsAffected()
		if aff == 0 {
			return nil // Already have this snapshot
		}
		runID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		stmtRaw, err := tx.Prepare(`
			INSERT OR REPLACE INTO raw_auctions_buffer(run_id, house_id, auction_id, item_key, item_id, unit_price, quantity, time_left)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`)
		if err != nil {
			return err
		}
		for _, a := range aucs {
			if _, err := stmtRaw.Exec(runID, houseID, a.AuctionID, a.ItemKey, a.ItemID, a.UnitPrice, a.Quantity, a.TimeLeft); err != nil {
				stmtRaw.Close()
				return err
			}
		}
		stmtRaw.Close()
		_, err = tx.Exec(`
			DELETE FROM raw_auctions_buffer
			WHERE run_id IN (
				SELECT run_id FROM snapshot_runs
				WHERE house_id = ? AND kind = ?
				ORDER BY last_mod_ts DESC, run_id DESC
				LIMIT -1 OFFSET 2
			)
		`, houseID, kind)
		return err
	}

	if err := saveLiveStream("commodities", commLastMod, latestComm); err != nil {
		return 0, err
	}
	if err := saveLiveStream("auctions", aucLastMod, latestAuc); err != nil {
		return 0, err
	}

	cutoff := time.Now().Add(-35 * 24 * time.Hour).Unix()
	if _, err := tx.Exec(`DELETE FROM hourly_metrics WHERE ts_hour < ?`, cutoff); err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(metrics), nil
}

// ComputePersonalFriction returns a multiplier in [0.30, 1.15] per itemID based on the player's actual realized sells vs expirations over last 21 days.
func (s *Store) ComputePersonalFriction() (map[int]float64, error) {
	cutoff := time.Now().Add(-21 * 24 * time.Hour).Unix()
	rows, err := s.db.Query(`
		SELECT item_id,
			SUM(CASE WHEN event_type = 'SELL' THEN qty ELSE 0 END) AS sold_qty,
			SUM(CASE WHEN event_type = 'EXPIRED' THEN qty ELSE 0 END) AS exp_qty
		FROM ledger_events
		WHERE ts >= ? AND event_type IN ('SELL', 'EXPIRED')
		GROUP BY item_id
	`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int]float64)
	for rows.Next() {
		var id, sold, exp int
		if err := rows.Scan(&id, &sold, &exp); err != nil {
			return nil, err
		}
		tot := sold + exp
		if tot < 3 {
			continue
		}
		rate := float64(sold) / float64(tot)
		// Smooth Bayesian shrinkage toward 0.75 baseline
		post := (float64(sold) + 3.0*0.75) / (float64(tot) + 3.0)
		// Map [0..1] to [0.30..1.15]
		mult := 0.30 + post*0.85
		if rate >= 0.85 && sold >= 10 {
			mult = 1.15
		}
		out[id] = mult
	}
	return out, rows.Err()
}

func (s *Store) LoadItemHistory(houseID int, itemKey string, days int) ([]HourlyMetric, error) {
	cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
	rows, err := s.db.Query(`
		SELECT ts_hour, house_id, item_key, item_id,
			floor_price, depth_p10_price, depth_p25_price, vwap_clearing,
			realized_vol, confirmed_vol, expired_vol, cancel_vol,
			new_lifo_entrants, new_floor_supply, total_qty, auction_count,
			gap_jump_pct, gap_buyout_cost, gap_buyout_qty
		FROM hourly_metrics
		WHERE house_id = ? AND item_key = ? AND ts_hour >= ?
		ORDER BY ts_hour ASC
	`, houseID, itemKey, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HourlyMetric
	for rows.Next() {
		var m HourlyMetric
		if err := rows.Scan(
			&m.TSHour, &m.HouseID, &m.ItemKey, &m.ItemID,
			&m.FloorPrice, &m.DepthP10Price, &m.DepthP25Price, &m.VWAPClearing,
			&m.RealizedVol, &m.ConfirmedVol, &m.ExpiredVol, &m.CancelVol,
			&m.NewLIFOEntrants, &m.NewFloorSupply, &m.TotalQty, &m.AuctionCount,
			&m.GapJumpPct, &m.GapBuyoutCost, &m.GapBuyoutQty,
		); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) LoadItemSeasonality(houseID int, itemKey string) ([]SeasonalitySlot, error) {
	rows, err := s.db.Query(`
		SELECT house_id, item_key, dow, hour, samples, ema_floor, ema_vwap, ema_vol, ema_lci
		FROM seasonality_24x7
		WHERE house_id = ? AND item_key = ?
		ORDER BY dow ASC, hour ASC
	`, houseID, itemKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SeasonalitySlot
	for rows.Next() {
		var sl SeasonalitySlot
		if err := rows.Scan(&sl.HouseID, &sl.ItemKey, &sl.DOW, &sl.Hour, &sl.Samples, &sl.EMAFloor, &sl.EMAVWAP, &sl.EMAVol, &sl.EMALCI); err != nil {
			return nil, err
		}
		out = append(out, sl)
	}
	return out, rows.Err()
}

func (s *Store) LoadOpenLots() ([]InventoryLot, error) {
	rows, err := s.db.Query(`
		SELECT lot_id, char_key, item_id, qty_remaining, unit_cost, acquired_at, strategy_tag
		FROM inventory_lots
		WHERE qty_remaining > 0
		ORDER BY acquired_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InventoryLot
	for rows.Next() {
		var l InventoryLot
		if err := rows.Scan(&l.LotID, &l.CharKey, &l.ItemID, &l.QtyRemaining, &l.UnitCost, &l.AcquiredAt, &l.StrategyTag); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) LoadRealizedTrades(days int) ([]RealizedTrade, error) {
	cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
	rows, err := s.db.Query(`
		SELECT trade_id, ts, char_key, item_id, qty, revenue_copper, cost_copper, fee_copper, net_copper, hold_hours, strategy_tag
		FROM realized_trades
		WHERE ts >= ?
		ORDER BY ts ASC
	`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RealizedTrade
	for rows.Next() {
		var t RealizedTrade
		if err := rows.Scan(&t.TradeID, &t.TS, &t.CharKey, &t.ItemID, &t.Qty, &t.RevenueCopper, &t.CostCopper, &t.FeeCopper, &t.NetCopper, &t.HoldHours, &t.StrategyTag); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) LoadLatestLiveOrderbook(houseID int) (map[string][]RawAuction, error) {
	out := make(map[string][]RawAuction)
	for _, kind := range []string{"commodities", "auctions"} {
		run, err := s.GetLatestSnapshotRun(houseID, kind)
		if err != nil || run == nil {
			continue
		}
		aucs, err := s.LoadRawAuctions(run.RunID)
		if err != nil {
			return nil, err
		}
		for _, a := range aucs {
			out[a.ItemKey] = append(out[a.ItemKey], a)
		}
	}
	for k := range out {
		sort.Slice(out[k], func(i, j int) bool {
			return out[k][i].UnitPrice < out[k][j].UnitPrice
		})
	}
	return out, nil
}

func (s *Store) CountCollectedHours(houseID int) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(DISTINCT ts_hour) FROM hourly_metrics WHERE house_id = ?`, houseID).Scan(&n)
	return n
}

func (s *Store) GetDBStatus(houseID int) map[string]any {
	commRun, _ := s.GetLatestSnapshotRun(houseID, "commodities")
	aucRun, _ := s.GetLatestSnapshotRun(houseID, "auctions")
	var hourlyCount, priorCount, ledgerCount, deCount int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM hourly_metrics WHERE house_id = ?`, houseID).Scan(&hourlyCount)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM bootstrap_priors`).Scan(&priorCount)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM ledger_events`).Scan(&ledgerCount)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM de_observations`).Scan(&deCount)
	return map[string]any{
		"commodities_run": commRun,
		"auctions_run":    aucRun,
		"hourly_rows":     hourlyCount,
		"collected_hours": s.CountCollectedHours(houseID),
		"bootstrap_items": priorCount,
		"ledger_events":   ledgerCount,
		"de_brackets":     deCount,
	}
}

func medianInt64(arr []int64) int64 {
	if len(arr) == 0 {
		return 0
	}
	cp := make([]int64, len(arr))
	copy(cp, arr)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	m := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[m]
	}
	return (cp[m-1] + cp[m]) / 2
}

func FormatDebugErr(ctx string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", ctx, err)
}
