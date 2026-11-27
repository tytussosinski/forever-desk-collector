package remotesync

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"foreverdesk/internal/storage"
)

var ErrNotModified = errors.New("remote bundle not modified")

// SyncBundle is the compact, self-contained 24/7 market snapshot & rolling history file
// published hourly by GitHub Actions (latest-data release asset: sync_bundle.json.gz).
// Contains ONLY public Blizzard AH data — zero credentials, zero player data.
type SyncBundle struct {
	Version       int                       `json:"v"`
	GeneratedAt   int64                     `json:"generated_at"`
	Region        string                    `json:"region"`
	RulesetID     int                       `json:"ruleset_id"`
	HouseID       int                       `json:"house_id"`
	CommLastModTS int64                     `json:"comm_last_mod_ts"`
	AucLastModTS  int64                     `json:"auc_last_mod_ts"`
	HourlyMetrics []storage.HourlyMetric    `json:"hourly_metrics"`
	Seasonality   []storage.SeasonalitySlot `json:"seasonality"`
	LatestComm    []storage.RawAuction      `json:"latest_comm"`
	LatestAuc     []storage.RawAuction      `json:"latest_auc"`
}

func ReadFile(path string) (*SyncBundle, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return DecodeGzip(f)
}

func DecodeGzip(r io.Reader) (*SyncBundle, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	var b SyncBundle
	if err := json.NewDecoder(gz).Decode(&b); err != nil {
		return nil, err
	}
	return &b, nil
}

func WriteFile(path string, b *SyncBundle) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	gz, err := gzip.NewWriterLevel(f, gzip.BestCompression)
	if err != nil {
		f.Close()
		return err
	}
	if err := json.NewEncoder(gz).Encode(b); err != nil {
		gz.Close()
		f.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// MergeIntoBundle appends newly computed hourly metrics & EMA seasonality into an existing bundle
// and prunes hourly metrics older than retentionDays (e.g. 21 days to keep bundle ultra-fast <5 MB).
func MergeIntoBundle(
	b *SyncBundle,
	newMetrics []storage.HourlyMetric,
	newSeasons []storage.SeasonalitySlot,
	retentionDays int,
) {
	if retentionDays <= 0 {
		retentionDays = 21
	}
	cutoff := time.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour).Unix()

	// Deduplicate hourly metrics by (ts_hour, item_key)
	type mKey struct {
		ts int64
		ik string
	}
	mMap := make(map[mKey]storage.HourlyMetric, len(b.HourlyMetrics)+len(newMetrics))
	for _, m := range b.HourlyMetrics {
		if m.TSHour >= cutoff {
			mMap[mKey{ts: m.TSHour, ik: m.ItemKey}] = m
		}
	}
	for _, m := range newMetrics {
		if m.TSHour >= cutoff {
			mMap[mKey{ts: m.TSHour, ik: m.ItemKey}] = m
		}
	}
	mergedM := make([]storage.HourlyMetric, 0, len(mMap))
	for _, m := range mMap {
		mergedM = append(mergedM, m)
	}
	b.HourlyMetrics = mergedM

	// Merge seasonality 24x7 with EMA alpha=0.30
	type sKey struct {
		ik   string
		dow  int
		hour int
	}
	sMap := make(map[sKey]storage.SeasonalitySlot, len(b.Seasonality)+len(newSeasons))
	for _, sl := range b.Seasonality {
		sMap[sKey{ik: sl.ItemKey, dow: sl.DOW, hour: sl.Hour}] = sl
	}
	for _, sl := range newSeasons {
		k := sKey{ik: sl.ItemKey, dow: sl.DOW, hour: sl.Hour}
		if cur, ok := sMap[k]; ok {
			cur.Samples++
			cur.EMAFloor = cur.EMAFloor*0.70 + sl.EMAFloor*0.30
			if sl.EMAVWAP > 0 {
				if cur.EMAVWAP > 0 {
					cur.EMAVWAP = cur.EMAVWAP*0.70 + sl.EMAVWAP*0.30
				} else {
					cur.EMAVWAP = sl.EMAVWAP
				}
			}
			cur.EMAVol = cur.EMAVol*0.70 + sl.EMAVol*0.30
			cur.EMALCI = cur.EMALCI*0.70 + sl.EMALCI*0.30
			sMap[k] = cur
		} else {
			sl.Samples = 1
			sMap[k] = sl
		}
	}
	mergedS := make([]storage.SeasonalitySlot, 0, len(sMap))
	for _, sl := range sMap {
		mergedS = append(mergedS, sl)
	}
	b.Seasonality = mergedS
}

// FetchRemote downloads a gzipped SyncBundle from an HTTPS URL (e.g. GitHub Release asset)
// using ETag caching so unchanged bundles cost near-zero bandwidth.
func FetchRemote(ctx context.Context, bundleURL string, token string, prevETag string) (*SyncBundle, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(bundleURL), nil)
	if err != nil {
		return nil, prevETag, err
	}
	req.Header.Set("User-Agent", "ForeverDesk-Sync/1.0")
	if strings.TrimSpace(token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	}
	if prevETag != "" {
		req.Header.Set("If-None-Match", prevETag)
	}

	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, prevETag, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return nil, prevETag, ErrNotModified
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, prevETag, fmt.Errorf("remote sync HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	b, err := DecodeGzip(resp.Body)
	if err != nil {
		return nil, prevETag, fmt.Errorf("decode remote sync bundle: %w", err)
	}
	newETag := resp.Header.Get("ETag")
	if newETag == "" {
		newETag = prevETag
	}
	return b, newETag, nil
}
