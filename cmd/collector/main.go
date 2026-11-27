package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"time"

	"foreverdesk/internal/blizzapi"
	"foreverdesk/internal/diffengine"
	"foreverdesk/internal/remotesync"
	"foreverdesk/internal/storage"
)

// Headless 24/7 GitHub Actions collector: fetches hourly Blizzard Game Data API snapshots
// for WoW Forever, computes Auction-ID diffs against the previous bundle, and writes an updated
// compressed sync_bundle.json.gz (zero SQLite dependency, ~2s build time in CI).
func main() {
	inPath := flag.String("in", "sync_bundle.json.gz", "Path to previous sync_bundle.json.gz (optional)")
	outPath := flag.String("out", "sync_bundle.json.gz", "Path to write updated sync_bundle.json.gz")
	retentionDays := flag.Int("retention-days", 21, "Rolling days of hourly metrics kept in bundle")
	force := flag.Bool("force", false, "Ignore If-Modified-Since and force download")
	flag.Parse()

	clientID := os.Getenv("BLIZZ_CLIENT_ID")
	clientSecret := os.Getenv("BLIZZ_CLIENT_SECRET")
	region := envOr("BLIZZ_REGION", "eu")
	rulesetID := envIntOr("BLIZZ_RULESET_ID", 1)
	houseID := envIntOr("BLIZZ_HOUSE_ID", 113)

	if clientID == "" || clientSecret == "" {
		log.Fatal("missing BLIZZ_CLIENT_ID / BLIZZ_CLIENT_SECRET environment variables")
	}

	var bundle *remotesync.SyncBundle
	if b, err := remotesync.ReadFile(*inPath); err == nil && b.HouseID == houseID {
		bundle = b
		log.Printf("[Collector] Loaded prior bundle: metrics=%d, seasonality=%d, commTS=%d, aucTS=%d",
			len(b.HourlyMetrics), len(b.Seasonality), b.CommLastModTS, b.AucLastModTS)
	} else {
		bundle = &remotesync.SyncBundle{
			Version:   1,
			Region:    region,
			RulesetID: rulesetID,
			HouseID:   houseID,
		}
		log.Printf("[Collector] Starting fresh bundle for %s ruleset=%d house=%d", region, rulesetID, houseID)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	client := blizzapi.NewClient(clientID, clientSecret, region)
	changed := false

	// 1. Commodities stream
	var commIfMod int64
	if !*force {
		commIfMod = bundle.CommLastModTS
	}
	commRaw, commLM, err := client.FetchCommodities(ctx, rulesetID, houseID, commIfMod)
	if errors.Is(err, blizzapi.ErrNotModified) {
		log.Printf("[Collector] Commodities unchanged (304)")
	} else if err != nil {
		log.Fatalf("[Collector] FetchCommodities failed: %v", err)
	} else if commLM != bundle.CommLastModTS || *force {
		hasPrev := len(bundle.LatestComm) > 0
		m, s := diffengine.ComputeDiff(houseID, commLM, bundle.CommLastModTS, bundle.LatestComm, commRaw, hasPrev)
		remotesync.MergeIntoBundle(bundle, m, s, *retentionDays)
		bundle.LatestComm = commRaw
		bundle.CommLastModTS = commLM
		changed = true
		log.Printf("[Collector] Commodities updated: %d auctions -> %d item metrics (Last-Modified: %s)",
			len(commRaw), len(m), time.Unix(commLM, 0).UTC().Format(time.RFC3339))
	}

	// 2. Non-commodity auctions stream (BoE, recipes, Tier 0, random suffixes)
	var aucIfMod int64
	if !*force {
		aucIfMod = bundle.AucLastModTS
	}
	aucRaw, aucLM, err := client.FetchAuctions(ctx, rulesetID, houseID, aucIfMod)
	if errors.Is(err, blizzapi.ErrNotModified) {
		log.Printf("[Collector] Auctions unchanged (304)")
	} else if err != nil {
		log.Fatalf("[Collector] FetchAuctions failed: %v", err)
	} else if aucLM != bundle.AucLastModTS || *force {
		hasPrev := len(bundle.LatestAuc) > 0
		m, s := diffengine.ComputeDiff(houseID, aucLM, bundle.AucLastModTS, bundle.LatestAuc, aucRaw, hasPrev)
		remotesync.MergeIntoBundle(bundle, m, s, *retentionDays)
		bundle.LatestAuc = aucRaw
		bundle.AucLastModTS = aucLM
		changed = true
		log.Printf("[Collector] Auctions updated: %d listings -> %d item metrics (Last-Modified: %s)",
			len(aucRaw), len(m), time.Unix(aucLM, 0).UTC().Format(time.RFC3339))
	}

	if !changed {
		log.Printf("[Collector] No new Blizzard snapshot since last run.")
		writeGHOutput("changed", "false")
		return
	}

	bundle.GeneratedAt = time.Now().Unix()
	if err := remotesync.WriteFile(*outPath, bundle); err != nil {
		log.Fatalf("[Collector] WriteFile %s: %v", *outPath, err)
	}
	fi, _ := os.Stat(*outPath)
	szKB := float64(0)
	if fi != nil {
		szKB = float64(fi.Size()) / 1024.0
	}
	log.Printf("[Collector] Wrote %s (%.1f KB): %d hourly rows, %d seasonality slots, %d+%d live auctions",
		*outPath, szKB, len(bundle.HourlyMetrics), len(bundle.Seasonality), len(bundle.LatestComm), len(bundle.LatestAuc))
	writeGHOutput("changed", "true")
	_ = storage.RawAuction{}
}

func writeGHOutput(k, v string) {
	if p := os.Getenv("GITHUB_OUTPUT"); p != "" {
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%s=%s\n", k, v)
			_ = f.Close()
		}
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envIntOr(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}
