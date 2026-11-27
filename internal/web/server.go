package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"foreverdesk/internal/allocator"
	"foreverdesk/internal/blizzapi"
	"foreverdesk/internal/bootstrap"
	"foreverdesk/internal/catalog"
	"foreverdesk/internal/config"
	"foreverdesk/internal/diffengine"
	"foreverdesk/internal/graph"
	"foreverdesk/internal/remotesync"
	"foreverdesk/internal/storage"
	"foreverdesk/internal/wowbridge"
)

type App struct {
	CfgMgr *config.Manager
	Cat    *catalog.Catalog
	Store  *storage.Store
	UIFS   fs.FS

	mu            sync.RWMutex
	lastSyncAt    int64
	lastSyncErr   string
	lastSyncNote  string
	remoteETag    string
	syncInFlight  bool
	lastSVModTime time.Time
	lastPlan      *allocator.SessionPlan
	cachedOpps    []graph.Opportunity
	cachedAt      int64
	refPrices     map[int]int64
}

func NewApp(cfgMgr *config.Manager, cat *catalog.Catalog, store *storage.Store, uiFS fs.FS) *App {
	return &App{
		CfgMgr:    cfgMgr,
		Cat:       cat,
		Store:     store,
		UIFS:      uiFS,
		refPrices: make(map[int]int64),
	}
}

func (a *App) StartBackgroundLoops(ctx context.Context) {
	// 1. Initial bootstrap from Auctionator.lua & CraftShuffle.lua if available
	a.RunBootstrap(false)
	// 2. Initial import of ForeverDesk.lua SavedVariables if present
	a.CheckAndImportSV()

	// 3. File watcher loop for SavedVariables/ForeverDesk.lua (every 5s)
	go func() {
		tk := time.NewTicker(5 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
				a.CheckAndImportSV()
			}
		}
	}()

	// 4. 24/7 Remote Sync + Blizzard API hourly snapshot collector
	go func() {
		runCycle := func() {
			c := a.CfgMgr.Get()
			if strings.TrimSpace(c.RemoteSyncURL) != "" {
				if err := a.SyncRemoteNow(ctx, false); err == nil {
					return
				}
			}
			if c.ClientID != "" && c.ClientSecret != "" && c.HouseID > 0 {
				_ = a.SyncBlizzardNow(ctx, false)
			}
		}
		runCycle()
		for {
			cfg := a.CfgMgr.Get()
			iv := time.Duration(maxInt(5, cfg.PollIntervalMinutes)) * time.Minute
			timer := time.NewTimer(iv)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				runCycle()
			}
		}
	}()
}

func (a *App) RunBootstrap(force bool) map[string]any {
	cfg := a.CfgMgr.Get()
	res := map[string]any{"auctionator_imported": 0, "de_brackets_imported": 0}

	if aucPath := cfg.AuctionatorSVPath(); aucPath != "" {
		if _, err := os.Stat(aucPath); err == nil {
			if force || !cfg.BootstrapDone {
				realmKey := fmt.Sprintf("PvP %s", cfg.Faction)
				priors, refs, err := bootstrap.ImportAuctionatorCBOR(aucPath, realmKey)
				if err == nil && len(priors) > 0 {
					if err := a.Store.SaveBootstrapPriors(priors); err == nil {
						res["auctionator_imported"] = len(priors)
						a.mu.Lock()
						a.refPrices = refs
						a.cachedAt = 0
						a.mu.Unlock()
					}
				} else if err != nil {
					res["auctionator_error"] = err.Error()
				}
			} else {
				// Even if already bootstrapped, keep refPrices in memory for houseId auto-detection
				if _, refs, err := bootstrap.ImportAuctionatorCBOR(aucPath, fmt.Sprintf("PvP %s", cfg.Faction)); err == nil {
					a.mu.Lock()
					a.refPrices = refs
					a.mu.Unlock()
				}
			}
		}
	}

	if csPath := cfg.CraftShuffleSVPath(); csPath != "" {
		if _, err := os.Stat(csPath); err == nil {
			obs, err := bootstrap.ImportCraftShuffleDE(csPath)
			if err == nil && len(obs) > 0 {
				if err := a.Store.UpsertDEObservations(obs); err == nil {
					res["de_brackets_imported"] = len(obs)
				}
			}
		}
	}

	if !cfg.BootstrapDone {
		_ = a.CfgMgr.Update(func(c *config.Config) { c.BootstrapDone = true })
	}
	return res
}

func (a *App) CheckAndImportSV() {
	cfg := a.CfgMgr.Get()
	svPath := cfg.ForeverDeskSVPath()
	if svPath == "" {
		return
	}
	st, err := os.Stat(svPath)
	if err != nil {
		return
	}
	a.mu.RLock()
	prevMod := a.lastSVModTime
	a.mu.RUnlock()
	if !st.ModTime().After(prevMod) {
		return
	}
	charsN, evN, deN, err := wowbridge.ImportSavedVariables(svPath, a.Store)
	if err != nil {
		return
	}
	a.mu.Lock()
	a.lastSVModTime = st.ModTime()
	if charsN > 0 || evN > 0 || deN > 0 {
		a.cachedAt = 0
	}
	a.mu.Unlock()
	if charsN > 0 || evN > 0 || deN > 0 {
		log.Printf("[WoWBridge] Imported ForeverDesk.lua: chars=%d, ledger_events=%d, de_obs=%d", charsN, evN, deN)
	}
}

func (a *App) SyncRemoteNow(ctx context.Context, force bool) error {
	a.mu.Lock()
	if a.syncInFlight {
		a.mu.Unlock()
		return errors.New("synchronizacja już trwa")
	}
	a.syncInFlight = true
	prevETag := a.remoteETag
	if force {
		prevETag = ""
	}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.syncInFlight = false
		a.mu.Unlock()
	}()

	cfg := a.CfgMgr.Get()
	if strings.TrimSpace(cfg.RemoteSyncURL) == "" {
		return errors.New("brak Remote Sync URL")
	}

	b, newETag, err := remotesync.FetchRemote(ctx, cfg.RemoteSyncURL, cfg.RemoteSyncToken, prevETag)
	if errors.Is(err, remotesync.ErrNotModified) {
		a.setSyncStatus(nil, "24/7 Cloud Sync: aktualny (304)")
		return nil
	}
	if err != nil {
		a.setSyncStatus(err, "")
		return err
	}

	houseID := b.HouseID
	if houseID > 0 && cfg.HouseID != houseID {
		_ = a.CfgMgr.Update(func(c *config.Config) { c.HouseID = houseID })
	}
	imported, err := a.Store.ImportRemoteSync(
		houseID,
		b.CommLastModTS,
		b.AucLastModTS,
		b.HourlyMetrics,
		b.Seasonality,
		b.LatestComm,
		b.LatestAuc,
	)
	if err != nil {
		a.setSyncStatus(err, "")
		return err
	}

	a.mu.Lock()
	a.remoteETag = newETag
	a.cachedAt = 0
	a.mu.Unlock()

	note := fmt.Sprintf("24/7 Cloud Sync: %d wierszy historii, %d+%d aukcji live", imported, len(b.LatestComm), len(b.LatestAuc))
	log.Printf("[RemoteSync] %s", note)
	a.setSyncStatus(nil, note)
	return nil
}

func (a *App) SyncBlizzardNow(ctx context.Context, force bool) error {
	a.mu.Lock()
	if a.syncInFlight {
		a.mu.Unlock()
		return errors.New("synchronizacja już trwa")
	}
	a.syncInFlight = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.syncInFlight = false
		a.mu.Unlock()
	}()

	cfg := a.CfgMgr.Get()
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		err := errors.New("brak Client ID / Client Secret")
		a.setSyncStatus(err, "")
		return err
	}
	client := blizzapi.NewClient(cfg.ClientID, cfg.ClientSecret, cfg.Region)

	houseID := cfg.HouseID
	if houseID <= 0 {
		a.mu.RLock()
		refs := a.refPrices
		a.mu.RUnlock()
		detID, _, err := client.DetectBestHouse(ctx, cfg.RulesetID, cfg.Faction, refs)
		if err != nil {
			a.setSyncStatus(err, "")
			return err
		}
		houseID = detID
		_ = a.CfgMgr.Update(func(c *config.Config) { c.HouseID = houseID })
	}

	var notes []string
	// Fetch primary house commodities & auctions
	for _, kind := range []string{"commodities", "auctions"} {
		note, err := a.syncOneStream(ctx, client, cfg.RulesetID, houseID, kind, force)
		if err != nil {
			a.setSyncStatus(err, strings.Join(notes, "; "))
			return err
		}
		if note != "" {
			notes = append(notes, note)
		}
	}

	// Optional: Alliance house for Cross-Faction radar
	if cfg.EnableCrossFaction && cfg.AllianceHouseID > 0 && cfg.AllianceHouseID != houseID {
		for _, kind := range []string{"commodities", "auctions"} {
			_, _ = a.syncOneStream(ctx, client, cfg.RulesetID, cfg.AllianceHouseID, kind, force)
		}
	}

	a.mu.Lock()
	a.cachedAt = 0
	a.mu.Unlock()
	a.setSyncStatus(nil, strings.Join(notes, " • "))
	return nil
}

func (a *App) syncOneStream(ctx context.Context, client *blizzapi.Client, rulesetID, houseID int, kind string, force bool) (string, error) {
	prevRun, err := a.Store.GetLatestSnapshotRun(houseID, kind)
	if err != nil {
		return "", err
	}
	var ifMod int64
	if prevRun != nil && !force {
		ifMod = prevRun.LastModTS
	}

	var raw []storage.RawAuction
	var lmTS int64
	if kind == "commodities" {
		raw, lmTS, err = client.FetchCommodities(ctx, rulesetID, houseID, ifMod)
	} else {
		raw, lmTS, err = client.FetchAuctions(ctx, rulesetID, houseID, ifMod)
	}
	if errors.Is(err, blizzapi.ErrNotModified) {
		return fmt.Sprintf("%s: bez zmian (304)", kind), nil
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", kind, err)
	}

	var prevRaw []storage.RawAuction
	var prevTS int64
	hasPrev := false
	if prevRun != nil {
		if prevRun.LastModTS == lmTS {
			return fmt.Sprintf("%s: aktualny snapshot", kind), nil
		}
		prevRaw, _ = a.Store.LoadRawAuctions(prevRun.RunID)
		prevTS = prevRun.LastModTS
		hasPrev = len(prevRaw) > 0
	}

	metrics, seasons := diffengine.ComputeDiff(houseID, lmTS, prevTS, prevRaw, raw, hasPrev)
	runID, err := a.Store.SaveSnapshotAndMetrics(houseID, kind, lmTS, raw, metrics, seasons)
	if err != nil {
		return "", err
	}
	if runID == 0 {
		return fmt.Sprintf("%s: duplikat pominięty", kind), nil
	}
	return fmt.Sprintf("%s: %d aukcji (%d itemów)", kind, len(raw), len(metrics)), nil
}

func (a *App) setSyncStatus(err error, note string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lastSyncAt = time.Now().Unix()
	a.lastSyncNote = note
	if err != nil {
		a.lastSyncErr = err.Error()
	} else {
		a.lastSyncErr = ""
	}
}

func (a *App) buildGraphInput(knownOnly bool, activeChars []string) (graph.Input, error) {
	cfg := a.CfgMgr.Get()
	summaries, err := a.Store.BuildItemSummaries(cfg.HouseID)
	if err != nil {
		return graph.Input{}, err
	}
	liveBook, err := a.Store.LoadLatestLiveOrderbook(cfg.HouseID)
	if err != nil {
		return graph.Input{}, err
	}
	deObs, err := a.Store.LoadDEObservations()
	if err != nil {
		return graph.Input{}, err
	}
	allChars, err := a.Store.LoadCharSnapshots()
	if err != nil {
		return graph.Input{}, err
	}
	chars := allChars
	if len(activeChars) > 0 {
		allow := make(map[string]bool, len(activeChars))
		for _, ck := range activeChars {
			if s := strings.TrimSpace(ck); s != "" {
				allow[s] = true
			}
		}
		var filtered []storage.CharSnapshot
		for _, ch := range allChars {
			if allow[ch.CharKey] {
				filtered = append(filtered, ch)
			}
		}
		if len(filtered) > 0 {
			chars = filtered
		}
	}
	pf, err := a.Store.ComputePersonalFriction()
	if err != nil {
		return graph.Input{}, err
	}
	var allSum map[string]*storage.ItemSummary
	if cfg.EnableCrossFaction && cfg.AllianceHouseID > 0 {
		allSum, _ = a.Store.BuildItemSummaries(cfg.AllianceHouseID)
	}

	return graph.Input{
		Catalog:            a.Cat,
		Summaries:          summaries,
		LiveOrderbook:      liveBook,
		DEObservations:     deObs,
		Chars:              chars,
		PersonalFriction:   pf,
		AllianceSummaries:  allSum,
		EnableCrossFaction: cfg.EnableCrossFaction,
		KnownRecipesOnly:   knownOnly,
		NowUnix:            time.Now().Unix(),
	}, nil
}

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", a.handleStatus)
	mux.HandleFunc("/api/sync/now", a.handleSyncNow)
	mux.HandleFunc("/api/bootstrap", a.handleBootstrap)
	mux.HandleFunc("/api/plan", a.handlePlan)
	mux.HandleFunc("/api/plan/export", a.handlePlanExport)
	mux.HandleFunc("/api/radar", a.handleRadar)
	mux.HandleFunc("/api/item/", a.handleItemInspect)
	mux.HandleFunc("/api/ledger", a.handleLedger)
	mux.HandleFunc("/api/config", a.handleConfig)
	mux.HandleFunc("/api/config/test-api", a.handleTestAPI)

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		data, err := fs.ReadFile(a.UIFS, "ui/index.html")
		if err != nil {
			http.Error(w, "UI missing", 500)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(data)
	})
	return mux
}

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	cfg := a.CfgMgr.Get()
	dbSt := a.Store.GetDBStatus(cfg.HouseID)
	chars, _ := a.Store.LoadCharSnapshots()
	var totalGold int64
	for _, ch := range chars {
		totalGold += ch.GoldCopper
	}
	a.mu.RLock()
	syncAt, syncErr, syncNote, inFlight := a.lastSyncAt, a.lastSyncErr, a.lastSyncNote, a.syncInFlight
	hasPlan := a.lastPlan != nil
	a.mu.RUnlock()

	snapAgeMin := -1
	if cr, ok := dbSt["commodities_run"].(*storage.SnapshotRun); ok && cr != nil {
		snapAgeMin = int(time.Since(time.Unix(cr.LastModTS, 0)).Minutes())
	}

	writeJSON(w, map[string]any{
		"catalog_build":       a.Cat.Build,
		"catalog_items":       len(a.Cat.Items),
		"catalog_recipes":     len(a.Cat.Recipes),
		"api_configured":      cfg.ClientID != "" && cfg.ClientSecret != "",
		"remote_sync_enabled": strings.TrimSpace(cfg.RemoteSyncURL) != "",
		"api_hours_collected": a.Store.CountCollectedHours(cfg.HouseID),
		"house_id":            cfg.HouseID,
		"region":             cfg.Region,
		"ruleset_id":         cfg.RulesetID,
		"faction":            cfg.Faction,
		"snapshot_age_min":   snapAgeMin,
		"last_sync_at":       syncAt,
		"last_sync_error":    syncErr,
		"last_sync_note":     syncNote,
		"sync_in_flight":     inFlight,
		"total_gold_copper":  totalGold,
		"characters":         chars,
		"db":                 dbSt,
		"has_active_plan":    hasPlan,
		"addon_dir":          cfg.AddonDir(),
		"sv_path":            cfg.ForeverDeskSVPath(),
		"default_budget":      cfg.DefaultBudgetGold,
		"default_mode":        cfg.DefaultMode,
		"min_roi_pct":         cfg.MinROIPct,
		"max_cancels_per_hr":  cfg.MaxCancelsPerHour,
	})
}

func (a *App) handleSyncNow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	force := r.URL.Query().Get("force") == "1"
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	cfg := a.CfgMgr.Get()
	var err error
	if strings.TrimSpace(cfg.RemoteSyncURL) != "" {
		err = a.SyncRemoteNow(ctx, force)
	}
	if strings.TrimSpace(cfg.RemoteSyncURL) == "" || (err != nil && cfg.ClientID != "" && cfg.ClientSecret != "") {
		err = a.SyncBlizzardNow(ctx, force)
	}
	a.mu.RLock()
	note := a.lastSyncNote
	a.mu.RUnlock()
	if err != nil {
		writeJSONStatus(w, 400, map[string]any{"ok": false, "error": err.Error(), "note": note})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "note": note})
}

func (a *App) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	res := a.RunBootstrap(true)
	a.CheckAndImportSV()
	res["ok"] = true
	writeJSON(w, res)
}

func (a *App) handlePlan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	cfg := a.CfgMgr.Get()
	var req allocator.PlanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		req = allocator.PlanRequest{Mode: cfg.DefaultMode, BudgetGold: cfg.DefaultBudgetGold}
	}
	if req.BudgetGold <= 0 {
		req.BudgetGold = cfg.DefaultBudgetGold
	}
	if req.Mode == "" {
		req.Mode = cfg.DefaultMode
	}
	if req.MinROIPct <= 0 {
		req.MinROIPct = cfg.MinROIPct
	}

	req.APIHoursCollected = a.Store.CountCollectedHours(cfg.HouseID)
	gIn, err := a.buildGraphInput(req.KnownRecipesOnly, req.ActiveChars)
	if err != nil {
		writeJSONStatus(w, 500, map[string]any{"error": err.Error()})
		return
	}
	opps := graph.Evaluate(gIn)
	lots, _ := a.Store.LoadOpenLots()
	plan := allocator.BuildSessionPlan(opps, req, gIn.Chars, lots, gIn.Summaries, cfg)

	a.mu.Lock()
	a.lastPlan = &plan
	a.cachedOpps = opps
	a.cachedAt = time.Now().Unix()
	a.mu.Unlock()

	_ = a.CfgMgr.Update(func(c *config.Config) {
		c.DefaultBudgetGold = req.BudgetGold
		c.DefaultMode = req.Mode
		if req.MinROIPct > 0 {
			c.MinROIPct = req.MinROIPct
		}
	})

	writeJSON(w, plan)
}

func (a *App) handlePlanExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	a.mu.RLock()
	plan := a.lastPlan
	a.mu.RUnlock()
	if plan == nil {
		writeJSONStatus(w, 400, map[string]any{"error": "Najpierw wygeneruj Plan Sesji."})
		return
	}
	cfg := a.CfgMgr.Get()
	summaries, _ := a.Store.BuildItemSummaries(cfg.HouseID)
	lots, _ := a.Store.LoadOpenLots()
	snapAge := 0
	if cr, _ := a.Store.GetLatestSnapshotRun(cfg.HouseID, "commodities"); cr != nil {
		snapAge = int(time.Since(time.Unix(cr.LastModTS, 0)).Minutes())
	}
	path, err := wowbridge.WritePlanLua(cfg.AddonDir(), *plan, summaries, lots, a.Cat, snapAge)
	if err != nil {
		writeJSONStatus(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "path": path, "plan_id": plan.PlanID})
}

func (a *App) handleRadar(w http.ResponseWriter, r *http.Request) {
	strat := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("strategy")))
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	knownOnly := r.URL.Query().Get("known_only") == "1"
	charFilter := strings.TrimSpace(r.URL.Query().Get("char"))
	var activeChars []string
	if charFilter != "" {
		activeChars = []string{charFilter}
	}

	gIn, err := a.buildGraphInput(knownOnly, activeChars)
	if err != nil {
		writeJSONStatus(w, 500, map[string]any{"error": err.Error()})
		return
	}
	opps := graph.Evaluate(gIn)

	cfg := a.CfgMgr.Get()
	minROI := cfg.MinROIPct
	if minROI <= 0 {
		minROI = 15.0
	}
	var filtered []graph.Opportunity
	for _, o := range opps {
		if o.ROIPct < minROI {
			continue
		}
		if strat != "" && strat != "ALL" {
			if strat == "WAYLAID_WRIT" {
				if o.DemandTag == "" {
					continue
				}
			} else if string(o.Strategy) != strat {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(o.Title), q) && !strings.Contains(strings.ToLower(o.Reason), q) && !strings.Contains(o.PrimaryItemKey, q) {
			continue
		}
		filtered = append(filtered, o)
		if len(filtered) >= 120 {
			break
		}
	}

	// Also allow direct catalog/market search when query returns few opportunities
	type marketHit struct {
		ItemKey        string  `json:"item_key"`
		ItemID         int     `json:"item_id"`
		Name           string  `json:"name"`
		FloorPrice     int64   `json:"floor_price"`
		VWAP7d         int64   `json:"vwap_7d"`
		RealizedVol24h float64 `json:"realized_vol_24h"`
		LIFOHalfLife   float64 `json:"lifo_half_life_min"`
		SellThrough    float64 `json:"sell_through_rate"`
		TotalQty       int     `json:"total_qty"`
	}
	var marketHits []marketHit
	if q != "" {
		for k, sm := range gIn.Summaries {
			nm := a.Cat.ItemName(sm.ItemID)
			if strings.Contains(strings.ToLower(nm), q) || k == q {
				marketHits = append(marketHits, marketHit{
					ItemKey: k, ItemID: sm.ItemID, Name: nm,
					FloorPrice: sm.FloorPrice, VWAP7d: sm.VWAP7d,
					RealizedVol24h: sm.RealizedVol24h, LIFOHalfLife: sm.LIFOHalfLifeMin,
					SellThrough: sm.SellThroughRate, TotalQty: sm.TotalQtyNow,
				})
			}
		}
		sort.Slice(marketHits, func(i, j int) bool {
			return marketHits[i].RealizedVol24h*float64(marketHits[i].FloorPrice) > marketHits[j].RealizedVol24h*float64(marketHits[j].FloorPrice)
		})
		if len(marketHits) > 25 {
			marketHits = marketHits[:25]
		}
	}

	writeJSON(w, map[string]any{
		"total_opportunities": len(opps),
		"opportunities":       filtered,
		"market_hits":         marketHits,
	})
}

func (a *App) handleItemInspect(w http.ResponseWriter, r *http.Request) {
	itemKey := strings.TrimPrefix(r.URL.Path, "/api/item/")
	itemKey = strings.TrimSpace(itemKey)
	if itemKey == "" {
		http.Error(w, "missing item key", 400)
		return
	}
	itemID, _ := strconv.Atoi(strings.SplitN(itemKey, ":", 2)[0])
	cfg := a.CfgMgr.Get()
	gIn, err := a.buildGraphInput(false, nil)
	if err != nil {
		writeJSONStatus(w, 500, map[string]any{"error": err.Error()})
		return
	}
	sm := gIn.Summaries[itemKey]
	if sm == nil && itemID > 0 {
		sm = gIn.Summaries[strconv.Itoa(itemID)]
	}
	hf := graph.ComputeHardFloor(gIn, itemKey, itemID)
	history, _ := a.Store.LoadItemHistory(cfg.HouseID, itemKey, 7)
	season, _ := a.Store.LoadItemSeasonality(cfg.HouseID, itemKey)

	// Aggregate live orderbook levels for step chart (top 30 price tiers)
	type bookLevel struct {
		UnitPrice int64 `json:"unit_price"`
		Qty       int   `json:"qty"`
		CumQty    int   `json:"cum_qty"`
		CumCost   int64 `json:"cum_cost"`
	}
	var levels []bookLevel
	rawBook := gIn.LiveOrderbook[itemKey]
	cumQ := 0
	var cumC int64
	for _, auc := range rawBook {
		if len(levels) > 0 && levels[len(levels)-1].UnitPrice == auc.UnitPrice {
			levels[len(levels)-1].Qty += auc.Quantity
		} else {
			if len(levels) >= 35 {
				break
			}
			levels = append(levels, bookLevel{UnitPrice: auc.UnitPrice, Qty: auc.Quantity})
		}
	}
	for i := range levels {
		cumQ += levels[i].Qty
		cumC += int64(levels[i].Qty) * levels[i].UnitPrice
		levels[i].CumQty = cumQ
		levels[i].CumCost = cumC
	}

	writeJSON(w, map[string]any{
		"item_key":       itemKey,
		"item_id":        itemID,
		"name":           a.Cat.ItemName(itemID),
		"meta":           a.Cat.Items[itemID],
		"summary":        sm,
		"hard_floor":     hf,
		"orderbook":      levels,
		"history":        history,
		"seasonality":    season,
		"is_waylaid":     a.Cat.WaylaidTargetSet[itemID],
		"is_writ_target": a.Cat.WritTargetSet[itemID],
	})
}

func (a *App) handleLedger(w http.ResponseWriter, r *http.Request) {
	days := 30
	if d, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && d > 0 && d <= 365 {
		days = d
	}
	trades, _ := a.Store.LoadRealizedTrades(days)
	lots, _ := a.Store.LoadOpenLots()
	pf, _ := a.Store.ComputePersonalFriction()
	cfg := a.CfgMgr.Get()
	summaries, _ := a.Store.BuildItemSummaries(cfg.HouseID)

	type stratAgg struct {
		Strategy   string  `json:"strategy"`
		Trades     int     `json:"trades"`
		Wins       int     `json:"wins"`
		NetCopper  int64   `json:"net_copper"`
		RevCopper  int64   `json:"rev_copper"`
		FeeCopper  int64   `json:"fee_copper"`
		AvgHoldHrs float64 `json:"avg_hold_hrs"`
	}
	sMap := make(map[string]*stratAgg)
	type eqPt struct {
		TS        int64 `json:"ts"`
		CumCopper int64 `json:"cum_copper"`
	}
	var equity []eqPt
	var cumNet, totRev, totFee, totCost int64

	for _, t := range trades {
		cumNet += t.NetCopper
		totRev += t.RevenueCopper
		totFee += t.FeeCopper
		totCost += t.CostCopper
		equity = append(equity, eqPt{TS: t.TS, CumCopper: cumNet})
		st := t.StrategyTag
		if st == "" {
			st = "UNASSIGNED"
		}
		sa := sMap[st]
		if sa == nil {
			sa = &stratAgg{Strategy: st}
			sMap[st] = sa
		}
		sa.Trades++
		if t.NetCopper > 0 {
			sa.Wins++
		}
		sa.NetCopper += t.NetCopper
		sa.RevCopper += t.RevenueCopper
		sa.FeeCopper += t.FeeCopper
		sa.AvgHoldHrs += t.HoldHours
	}
	var byStrat []stratAgg
	for _, sa := range sMap {
		if sa.Trades > 0 {
			sa.AvgHoldHrs /= float64(sa.Trades)
		}
		byStrat = append(byStrat, *sa)
	}
	sort.Slice(byStrat, func(i, j int) bool { return byStrat[i].NetCopper > byStrat[j].NetCopper })

	type lotView struct {
		storage.InventoryLot
		Name          string  `json:"name"`
		CurrentVWAP   int64   `json:"current_vwap"`
		UnrealizedNet int64   `json:"unrealized_net"`
		AgeHours      float64 `json:"age_hours"`
	}
	now := time.Now().Unix()
	var lockedCapital int64
	var lotViews []lotView
	for _, l := range lots {
		lockedCapital += int64(l.QtyRemaining) * l.UnitCost
		vwap := int64(0)
		if sm, ok := summaries[strconv.Itoa(l.ItemID)]; ok && sm != nil {
			vwap = sm.VWAP7d
			if vwap <= 0 {
				vwap = sm.FloorPrice
			}
		}
		unreal := int64(0)
		if vwap > 0 {
			unreal = int64(float64(vwap*int64(l.QtyRemaining))*graph.AHFeeMult) - int64(l.QtyRemaining)*l.UnitCost
		}
		lotViews = append(lotViews, lotView{
			InventoryLot:  l,
			Name:          a.Cat.ItemName(l.ItemID),
			CurrentVWAP:   vwap,
			UnrealizedNet: unreal,
			AgeHours:      float64(now-l.AcquiredAt) / 3600.0,
		})
	}

	type frictionView struct {
		ItemID   int     `json:"item_id"`
		Name     string  `json:"name"`
		Friction float64 `json:"friction"`
	}
	var frictions []frictionView
	for id, f := range pf {
		frictions = append(frictions, frictionView{ItemID: id, Name: a.Cat.ItemName(id), Friction: f})
	}
	sort.Slice(frictions, func(i, j int) bool { return frictions[i].Friction < frictions[j].Friction })

	writeJSON(w, map[string]any{
		"net_profit_copper":     cumNet,
		"total_revenue_copper":  totRev,
		"total_cost_copper":     totCost,
		"total_fees_copper":     totFee,
		"locked_capital_copper": lockedCapital,
		"trade_count":           len(trades),
		"equity_curve":          equity,
		"by_strategy":           byStrat,
		"open_lots":             lotViews,
		"personal_friction":     frictions,
	})
}

func (a *App) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		c := a.CfgMgr.Get()
		hasSecret := c.ClientSecret != ""
		hasRemoteTok := c.RemoteSyncToken != ""
		c.ClientSecret = "" // never echo raw secrets back to browser
		c.RemoteSyncToken = ""
		writeJSON(w, map[string]any{"config": c, "has_secret": hasSecret, "has_remote_token": hasRemoteTok})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var in config.Config
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSONStatus(w, 400, map[string]any{"error": err.Error()})
		return
	}
	err := a.CfgMgr.Update(func(c *config.Config) {
		if strings.TrimSpace(in.ClientID) != "" {
			c.ClientID = strings.TrimSpace(in.ClientID)
		}
		if strings.TrimSpace(in.ClientSecret) != "" {
			c.ClientSecret = strings.TrimSpace(in.ClientSecret)
		}
		if in.Region != "" {
			c.Region = strings.ToLower(strings.TrimSpace(in.Region))
		}
		if in.RulesetID > 0 {
			c.RulesetID = in.RulesetID
		}
		if in.Faction != "" {
			c.Faction = in.Faction
		}
		if in.HouseID >= 0 {
			c.HouseID = in.HouseID
		}
		c.AllianceHouseID = in.AllianceHouseID
		c.NeutralHouseID = in.NeutralHouseID
		c.EnableCrossFaction = in.EnableCrossFaction
		if in.WowForeverDir != "" {
			c.WowForeverDir = in.WowForeverDir
		}
		if in.AccountName != "" {
			c.AccountName = in.AccountName
		}
		if in.MaxCancelsPerHour > 0 {
			c.MaxCancelsPerHour = in.MaxCancelsPerHour
		}
		if in.PollIntervalMinutes >= 5 {
			c.PollIntervalMinutes = in.PollIntervalMinutes
		}
		if in.RiskMaxItemPctPassive >= 5 {
			c.RiskMaxItemPctPassive = in.RiskMaxItemPctPassive
		}
		if in.RiskMaxItemPctActive >= 5 {
			c.RiskMaxItemPctActive = in.RiskMaxItemPctActive
		}
		c.RemoteSyncURL = strings.TrimSpace(in.RemoteSyncURL)
		if strings.TrimSpace(in.RemoteSyncToken) != "" {
			c.RemoteSyncToken = strings.TrimSpace(in.RemoteSyncToken)
		}
	})
	if err != nil {
		writeJSONStatus(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (a *App) handleTestAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var body struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		Region       string `json:"region"`
		RulesetID    int    `json:"ruleset_id"`
		Faction      string `json:"faction"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	cfg := a.CfgMgr.Get()
	cid := strings.TrimSpace(body.ClientID)
	if cid == "" {
		cid = cfg.ClientID
	}
	sec := strings.TrimSpace(body.ClientSecret)
	if sec == "" {
		sec = cfg.ClientSecret
	}
	reg := body.Region
	if reg == "" {
		reg = cfg.Region
	}
	rs := body.RulesetID
	if rs <= 0 {
		rs = cfg.RulesetID
	}
	fac := body.Faction
	if fac == "" {
		fac = cfg.Faction
	}

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	client := blizzapi.NewClient(cid, sec, reg)
	a.mu.RLock()
	refs := a.refPrices
	a.mu.RUnlock()
	bestID, houses, err := client.DetectBestHouse(ctx, rs, fac, refs)
	if err != nil {
		writeJSONStatus(w, 400, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Save credentials & detected houseID immediately
	_ = a.CfgMgr.Update(func(c *config.Config) {
		c.ClientID = cid
		c.ClientSecret = sec
		c.Region = reg
		c.RulesetID = rs
		c.Faction = fac
		c.HouseID = bestID
	})
	writeJSON(w, map[string]any{
		"ok":               true,
		"detected_house":   bestID,
		"available_houses": houses,
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	writeJSONStatus(w, 200, v)
}

func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
