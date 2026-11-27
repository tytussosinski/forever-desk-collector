package diffengine

import (
	"math"
	"sort"
	"time"

	"foreverdesk/internal/storage"
)

// ComputeDiff compares consecutive hourly snapshots (prev -> curr) by unique auction_id,
// extracting realized volume, clearing VWAP, expirations, cancels, LIFO entrant velocity,
// orderbook depth prices, and micro-reset price gaps.
// If prevTS > 0 and (currTS - prevTS) > 7200s (a >2h outage/downtime gap), orderbook floor/depth/gap
// metrics are still recorded, while 1-hour volume/LIFO diffing is skipped to avoid inflated hourly stats.
func ComputeDiff(
	houseID int,
	currTS int64,
	prevTS int64,
	prev []storage.RawAuction,
	curr []storage.RawAuction,
	hasPrev bool,
) ([]storage.HourlyMetric, []storage.SeasonalitySlot) {
	if hasPrev && prevTS > 0 {
		delta := currTS - prevTS
		if delta <= 0 || delta > 7200 {
			hasPrev = false
		}
	}
	tsHour := (currTS / 3600) * 3600
	tUTC := time.Unix(currTS, 0).Local()
	dow := (int(tUTC.Weekday()) + 6) % 7 // 0=Mon..6=Sun
	hour := tUTC.Hour()

	prevByItem := make(map[string][]storage.RawAuction)
	prevByID := make(map[int64]storage.RawAuction, len(prev))
	for _, a := range prev {
		prevByItem[a.ItemKey] = append(prevByItem[a.ItemKey], a)
		prevByID[a.AuctionID] = a
	}

	currByItem := make(map[string][]storage.RawAuction)
	currByID := make(map[int64]storage.RawAuction, len(curr))
	for _, a := range curr {
		currByItem[a.ItemKey] = append(currByItem[a.ItemKey], a)
		currByID[a.AuctionID] = a
	}

	// Union of all active item keys across prev & curr
	keys := make(map[string]int, len(currByItem)+len(prevByItem))
	for k, list := range currByItem {
		if len(list) > 0 {
			keys[k] = list[0].ItemID
		}
	}
	for k, list := range prevByItem {
		if _, ok := keys[k]; !ok && len(list) > 0 {
			keys[k] = list[0].ItemID
		}
	}

	metrics := make([]storage.HourlyMetric, 0, len(keys))
	seasons := make([]storage.SeasonalitySlot, 0, len(keys))

	for itemKey, itemID := range keys {
		cList := currByItem[itemKey]
		pList := prevByItem[itemKey]

		sort.Slice(cList, func(i, j int) bool { return cList[i].UnitPrice < cList[j].UnitPrice })
		sort.Slice(pList, func(i, j int) bool { return pList[i].UnitPrice < pList[j].UnitPrice })

		var m storage.HourlyMetric
		m.TSHour = tsHour
		m.HouseID = houseID
		m.ItemKey = itemKey
		m.ItemID = itemID
		m.AuctionCount = len(cList)

		// 1. Current orderbook curve stats (floor, p10, p25, gap detection)
		totQty := 0
		for _, a := range cList {
			totQty += a.Quantity
		}
		m.TotalQty = totQty
		if len(cList) > 0 {
			m.FloorPrice = cList[0].UnitPrice
			m.DepthP10Price = priceAtCumQty(cList, maxInt(1, int(math.Ceil(float64(totQty)*0.10))))
			m.DepthP25Price = priceAtCumQty(cList, maxInt(1, int(math.Ceil(float64(totQty)*0.25))))
			m.GapJumpPct, m.GapBuyoutCost, m.GapBuyoutQty = detectOrderbookGap(cList, totQty)
		}

		// 2. Auction-ID Diffing (prev -> curr)
		if hasPrev && len(pList) > 0 {
			prevFloor := pList[0].UnitPrice
			prevTotQty := 0
			for _, a := range pList {
				prevTotQty += a.Quantity
			}

			// Map cumulative volume percentile in prev orderbook so we can distinguish floor sales from deep cancels
			cumQty := 0
			vwapNum := 0.0
			vwapDen := 0.0

			for _, pa := range pList {
				cumBefore := cumQty
				cumQty += pa.Quantity
				if ca, stillThere := currByID[pa.AuctionID]; stillThere {
					// Case A: Partial commodity fill (100% confirmed sale!)
					if ca.Quantity < pa.Quantity {
						sold := pa.Quantity - ca.Quantity
						m.ConfirmedVol += sold
						m.RealizedVol += float64(sold)
						vwapNum += float64(sold) * float64(pa.UnitPrice)
						vwapDen += float64(sold)
					}
					continue
				}

				// Case B: Auction disappeared completely
				if pa.TimeLeft == "SHORT" {
					m.ExpiredVol += pa.Quantity
					continue
				}

				// Position-weighted probability of real sale vs manual cancel
				volPos := float64(cumBefore) / math.Max(1.0, float64(prevTotQty))
				priceRatio := float64(pa.UnitPrice) / math.Max(1.0, float64(prevFloor))

				switch {
				case priceRatio <= 1.02:
					// At the exact floor of LIFO queue -> high probability sale
					w := 0.90
					m.RealizedVol += float64(pa.Quantity) * w
					vwapNum += float64(pa.Quantity) * w * float64(pa.UnitPrice)
					vwapDen += float64(pa.Quantity) * w
				case priceRatio <= 1.12 || volPos <= 0.15:
					// Top of book -> probable sale
					w := 0.72
					m.RealizedVol += float64(pa.Quantity) * w
					vwapNum += float64(pa.Quantity) * w * float64(pa.UnitPrice)
					vwapDen += float64(pa.Quantity) * w
				default:
					// Deep in the orderbook with MEDIUM/LONG/VERY_LONG -> likely manual cancel
					m.CancelVol += pa.Quantity
				}
			}

			if vwapDen > 0 {
				m.VWAPClearing = int64(math.Round(vwapNum / vwapDen))
			}

			// 3. LIFO Competition Index: count brand-new auction IDs landing within +2% of current floor
			if m.FloorPrice > 0 {
				floorBand := int64(math.Ceil(float64(m.FloorPrice) * 1.02))
				for _, ca := range cList {
					if ca.UnitPrice > floorBand {
						break
					}
					if _, existed := prevByID[ca.AuctionID]; !existed {
						m.NewLIFOEntrants++
						m.NewFloorSupply += ca.Quantity
					}
				}
			}
		}

		if m.FloorPrice > 0 || m.RealizedVol > 0 {
			metrics = append(metrics, m)
			if m.FloorPrice > 0 {
				seasons = append(seasons, storage.SeasonalitySlot{
					HouseID:  houseID,
					ItemKey:  itemKey,
					DOW:      dow,
					Hour:     hour,
					Samples:  1,
					EMAFloor: float64(m.FloorPrice),
					EMAVWAP:  float64(m.VWAPClearing),
					EMAVol:   m.RealizedVol,
					EMALCI:   float64(m.NewLIFOEntrants),
				})
			}
		}
	}

	return metrics, seasons
}

// OrderbookBuyCost integrates the exact marginal cost of buying `qty` units through the sorted live orderbook.
// Returns (totalCostCopper, maxUnitPriceHit, actualQtyAvailable).
func OrderbookBuyCost(sortedBook []storage.RawAuction, qty int) (int64, int64, int) {
	if qty <= 0 || len(sortedBook) == 0 {
		return 0, 0, 0
	}
	rem := qty
	var totalCost int64
	var maxUnit int64
	bought := 0
	for _, a := range sortedBook {
		if rem <= 0 {
			break
		}
		take := rem
		if a.Quantity < take {
			take = a.Quantity
		}
		totalCost += int64(take) * a.UnitPrice
		if a.UnitPrice > maxUnit {
			maxUnit = a.UnitPrice
		}
		bought += take
		rem -= take
	}
	return totalCost, maxUnit, bought
}

func priceAtCumQty(sorted []storage.RawAuction, targetQty int) int64 {
	cum := 0
	for _, a := range sorted {
		cum += a.Quantity
		if cum >= targetQty {
			return a.UnitPrice
		}
	}
	return sorted[len(sorted)-1].UnitPrice
}

// detectOrderbookGap scans the cheapest 15% of book depth (or up to 8 price levels)
// for a clean micro-reset discontinuity where clearing a small cheap pile jumps the floor by >=15%.
func detectOrderbookGap(sorted []storage.RawAuction, totalQty int) (bestJumpPct float64, buyoutCost int64, buyoutQty int) {
	if len(sorted) < 2 || totalQty <= 0 {
		return 0, 0, 0
	}
	// Aggregate by price level
	type lvl struct {
		price int64
		qty   int
	}
	var levels []lvl
	for _, a := range sorted {
		if len(levels) > 0 && levels[len(levels)-1].price == a.UnitPrice {
			levels[len(levels)-1].qty += a.Quantity
		} else {
			levels = append(levels, lvl{price: a.UnitPrice, qty: a.Quantity})
		}
	}
	if len(levels) < 2 {
		return 0, 0, 0
	}

	maxScanQty := maxInt(25, int(math.Ceil(float64(totalQty)*0.20)))
	cumQty := 0
	var cumCost int64
	for i := 0; i < len(levels)-1 && i < 8; i++ {
		cumQty += levels[i].qty
		cumCost += int64(levels[i].qty) * levels[i].price
		if cumQty > maxScanQty {
			break
		}
		avgCost := float64(cumCost) / float64(cumQty)
		nextP := float64(levels[i+1].price)
		jumpPct := ((nextP - avgCost) / math.Max(1.0, avgCost)) * 100.0
		if jumpPct > bestJumpPct {
			bestJumpPct = jumpPct
			buyoutCost = cumCost
			buyoutQty = cumQty
		}
	}
	return bestJumpPct, buyoutCost, buyoutQty
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
