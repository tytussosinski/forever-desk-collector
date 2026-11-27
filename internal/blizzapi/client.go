package blizzapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"foreverdesk/internal/storage"
)

var ErrNotModified = errors.New("not modified (304)")

type Client struct {
	clientID     string
	clientSecret string
	region       string
	httpClient   *http.Client

	mu          sync.Mutex
	accessToken string
	tokenExpiry time.Time
}

type HouseEntry struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Href string `json:"href"`
}

func NewClient(clientID, clientSecret, region string) *Client {
	if region == "" {
		region = "eu"
	}
	return &Client{
		clientID:     strings.TrimSpace(clientID),
		clientSecret: strings.TrimSpace(clientSecret),
		region:       strings.ToLower(strings.TrimSpace(region)),
		httpClient:   &http.Client{Timeout: 60 * time.Second},
	}
}

func (c *Client) Namespace() string {
	return "dynamic-forever-" + c.region
}

func (c *Client) BaseURL() string {
	return fmt.Sprintf("https://%s.api.blizzard.com", c.region)
}

func (c *Client) ensureToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accessToken != "" && time.Now().Before(c.tokenExpiry.Add(-2*time.Minute)) {
		return c.accessToken, nil
	}
	if c.clientID == "" || c.clientSecret == "" {
		return "", errors.New("brak Client ID / Client Secret (skonfiguruj w zakładce Ustawienia)")
	}
	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth.battle.net/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(c.clientID, c.clientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("oauth request: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("oauth HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		return "", fmt.Errorf("oauth decode error: %s", string(body))
	}
	c.accessToken = tok.AccessToken
	c.tokenExpiry = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	return c.accessToken, nil
}

func (c *Client) doGet(ctx context.Context, path string, ifModifiedSince int64) ([]byte, int64, error) {
	tok, err := c.ensureToken(ctx)
	if err != nil {
		return nil, 0, err
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	fullURL := fmt.Sprintf("%s%s%snamespace=%s&locale=en_US", c.BaseURL(), path, sep, url.QueryEscape(c.Namespace()))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if ifModifiedSince > 0 {
		req.Header.Set("If-Modified-Since", time.Unix(ifModifiedSince, 0).UTC().Format(http.TimeFormat))
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return nil, ifModifiedSince, ErrNotModified
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != 200 {
		return nil, 0, fmt.Errorf("HTTP %d for %s: %s", resp.StatusCode, path, truncate(string(body), 300))
	}
	lmTS := time.Now().Truncate(time.Hour).Unix()
	if lmHdr := resp.Header.Get("Last-Modified"); lmHdr != "" {
		if t, err := http.ParseTime(lmHdr); err == nil {
			lmTS = t.Unix()
		}
	}
	return body, lmTS, nil
}

// ListAuctionHouses queries /data/wow/ruleset/{rulesetID}/auctions/ (trailing slash required by Forever API).
func (c *Client) ListAuctionHouses(ctx context.Context, rulesetID int) ([]HouseEntry, error) {
	body, _, err := c.doGet(ctx, fmt.Sprintf("/data/wow/ruleset/%d/auctions/", rulesetID), 0)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Auctions []struct {
			Key  struct{ Href string `json:"href"` } `json:"key"`
			ID   int                                `json:"id"`
			Name any                                `json:"name"`
		} `json:"auctions"`
		AuctionHouses []struct {
			Key  struct{ Href string `json:"href"` } `json:"key"`
			ID   int                                `json:"id"`
			Name any                                `json:"name"`
		} `json:"auction_houses"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("parse ruleset auction index: %w", err)
	}
	rawList := payload.Auctions
	if len(rawList) == 0 {
		rawList = payload.AuctionHouses
	}
	out := make([]HouseEntry, 0, len(rawList))
	for _, e := range rawList {
		name := ""
		switch v := e.Name.(type) {
		case string:
			name = v
		case map[string]any:
			if s, ok := v["en_US"].(string); ok {
				name = s
			} else if s, ok := v["en_GB"].(string); ok {
				name = s
			}
		}
		id := e.ID
		if id == 0 && e.Key.Href != "" {
			id = extractTrailingID(e.Key.Href)
		}
		if id > 0 {
			out = append(out, HouseEntry{ID: id, Name: name, Href: e.Key.Href})
		}
	}
	return out, nil
}

func extractTrailingID(href string) int {
	u, err := url.Parse(href)
	if err != nil {
		return 0
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if n, err := strconv.Atoi(parts[i]); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// FetchCommodities fetches stackable commodities for a ruleset + houseID.
func (c *Client) FetchCommodities(ctx context.Context, rulesetID, houseID int, ifModifiedSince int64) ([]storage.RawAuction, int64, error) {
	body, lmTS, err := c.doGet(ctx, fmt.Sprintf("/data/wow/ruleset/%d/auctions/%d/commodities", rulesetID, houseID), ifModifiedSince)
	if err != nil {
		return nil, lmTS, err
	}
	var payload struct {
		Commodities []rawBlizzAuction `json:"commodities"`
		Auctions    []rawBlizzAuction `json:"auctions"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, lmTS, fmt.Errorf("decode commodities: %w", err)
	}
	list := payload.Commodities
	if len(list) == 0 {
		list = payload.Auctions
	}
	out := make([]storage.RawAuction, 0, len(list))
	for _, a := range list {
		if a.Item.ID <= 0 || a.Quantity <= 0 {
			continue
		}
		price := a.UnitPrice
		if price <= 0 {
			price = a.Buyout
		}
		if price <= 0 {
			continue
		}
		out = append(out, storage.RawAuction{
			AuctionID: a.ID,
			ItemKey:   strconv.Itoa(a.Item.ID),
			ItemID:    a.Item.ID,
			UnitPrice: price,
			Quantity:  a.Quantity,
			TimeLeft:  normalizeTimeLeft(a.TimeLeft),
		})
	}
	return out, lmTS, nil
}

// FetchAuctions fetches non-commodity (equipment, recipes, BoE, random suffix) listings.
func (c *Client) FetchAuctions(ctx context.Context, rulesetID, houseID int, ifModifiedSince int64) ([]storage.RawAuction, int64, error) {
	body, lmTS, err := c.doGet(ctx, fmt.Sprintf("/data/wow/ruleset/%d/auctions/%d", rulesetID, houseID), ifModifiedSince)
	if err != nil {
		return nil, lmTS, err
	}
	var payload struct {
		Auctions []rawBlizzAuction `json:"auctions"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, lmTS, fmt.Errorf("decode auctions: %w", err)
	}
	out := make([]storage.RawAuction, 0, len(payload.Auctions))
	for _, a := range payload.Auctions {
		if a.Item.ID <= 0 {
			continue
		}
		qty := a.Quantity
		if qty <= 0 {
			qty = 1
		}
		price := a.Buyout
		if price <= 0 {
			price = a.UnitPrice
		}
		if price <= 0 {
			continue // bid-only auctions without buyout are skipped for instant execution pricing
		}
		unitP := price / int64(qty)
		if unitP <= 0 {
			continue
		}
		itemKey := strconv.Itoa(a.Item.ID)
		if a.Item.Rand != 0 {
			itemKey = fmt.Sprintf("%d:r:%d", a.Item.ID, a.Item.Rand)
		}
		out = append(out, storage.RawAuction{
			AuctionID: a.ID,
			ItemKey:   itemKey,
			ItemID:    a.Item.ID,
			UnitPrice: unitP,
			Quantity:  qty,
			TimeLeft:  normalizeTimeLeft(a.TimeLeft),
		})
	}
	return out, lmTS, nil
}

// DetectBestHouse correlates candidate faction houses against reference prices (e.g. from Auctionator.lua)
// to pick the exact houseId matching the player's AH.
func (c *Client) DetectBestHouse(ctx context.Context, rulesetID int, faction string, refPrices map[int]int64) (int, []HouseEntry, error) {
	houses, err := c.ListAuctionHouses(ctx, rulesetID)
	if err != nil {
		return 0, nil, err
	}
	if len(houses) == 0 {
		return 0, nil, errors.New("API zwróciło pustą listę domów aukcyjnych")
	}
	facLow := strings.ToLower(faction)
	var candidates []HouseEntry
	for _, h := range houses {
		nl := strings.ToLower(h.Name)
		if facLow == "" || strings.Contains(nl, facLow) {
			candidates = append(candidates, h)
		}
	}
	if len(candidates) == 0 {
		candidates = houses
	}
	if len(candidates) == 1 || len(refPrices) == 0 {
		return candidates[0].ID, houses, nil
	}

	bestID := candidates[0].ID
	bestScore := -1.0
	for _, h := range candidates {
		aucs, _, err := c.FetchCommodities(ctx, rulesetID, h.ID, 0)
		if err != nil || len(aucs) == 0 {
			continue
		}
		floorByID := make(map[int]int64)
		for _, a := range aucs {
			if cur, ok := floorByID[a.ItemID]; !ok || a.UnitPrice < cur {
				floorByID[a.ItemID] = a.UnitPrice
			}
		}
		matches, exact := 0, 0
		for id, refP := range refPrices {
			if p, ok := floorByID[id]; ok && refP > 0 {
				matches++
				ratio := float64(p) / float64(refP)
				if ratio >= 0.85 && ratio <= 1.15 {
					exact++
				}
			}
		}
		score := float64(exact)*2.0 + float64(matches)*0.05
		if score > bestScore {
			bestScore = score
			bestID = h.ID
		}
	}
	return bestID, houses, nil
}

type rawBlizzAuction struct {
	ID   int64 `json:"id"`
	Item struct {
		ID   int `json:"id"`
		Rand int `json:"rand"`
	} `json:"item"`
	Quantity  int    `json:"quantity"`
	UnitPrice int64  `json:"unit_price"`
	Buyout    int64  `json:"buyout"`
	TimeLeft  string `json:"time_left"`
}

func normalizeTimeLeft(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "SHORT", "MEDIUM", "LONG", "VERY_LONG":
		return strings.ToUpper(strings.TrimSpace(s))
	default:
		return "LONG"
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
