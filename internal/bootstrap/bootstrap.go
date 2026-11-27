package bootstrap

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"foreverdesk/internal/storage"
)

// ImportAuctionatorCBOR reads Auctionator.lua (__dbversion = 8 CBOR) and converts numeric items
// into decaying Day-0 bootstrap priors plus reference prices for houseId auto-detection.
func ImportAuctionatorCBOR(svPath string, realmKey string) ([]storage.BootstrapPrior, map[int]int64, error) {
	raw, err := os.ReadFile(svPath)
	if err != nil {
		return nil, nil, err
	}
	dbIdx := bytes.Index(raw, []byte("AUCTIONATOR_PRICE_DATABASE"))
	if dbIdx < 0 {
		return nil, nil, errors.New("AUCTIONATOR_PRICE_DATABASE not found")
	}
	sub := raw[dbIdx:]
	if realmKey == "" {
		realmKey = "PvP Horde"
	}
	needle := []byte(fmt.Sprintf(`["%s"] = "`, realmKey))
	rIdx := bytes.Index(sub, needle)
	if rIdx < 0 {
		// Fallback: find first realm string value after __dbversion
		re := regexp.MustCompile(`\["([^"_][^"]*)"\]\s*=\s*"`)
		loc := re.FindSubmatchIndex(sub)
		if loc == nil {
			return nil, nil, errors.New("no realm CBOR entry found in Auctionator.lua")
		}
		rIdx = loc[1] - 1 // right at opening quote
		sub = sub[rIdx+1:]
	} else {
		sub = sub[rIdx+len(needle):]
	}

	cborBytes := unescapeLuaString(sub)
	dec := &cborDecoder{data: cborBytes}
	val, err := dec.decode()
	if err != nil {
		return nil, nil, fmt.Errorf("cbor decode: %w", err)
	}
	root, ok := val.(map[string]any)
	if !ok {
		return nil, nil, errors.New("unexpected CBOR root type")
	}

	now := time.Now().Unix()
	priors := make([]storage.BootstrapPrior, 0, len(root)/4)
	refPrices := make(map[int]int64)

	for k, v := range root {
		id, err := strconv.Atoi(k)
		if err != nil || id <= 0 {
			continue
		}
		rec, ok := v.(map[string]any)
		if !ok {
			continue
		}
		cur := asInt64(rec["m"])
		if cur <= 0 {
			continue
		}
		refPrices[id] = cur

		hMap, _ := rec["h"].(map[string]any)
		lMap, _ := rec["l"].(map[string]any)
		aMap, _ := rec["a"].(map[string]any)

		var days []int
		for dk := range hMap {
			if d, err := strconv.Atoi(dk); err == nil {
				days = append(days, d)
			}
		}
		sort.Ints(days)
		if len(days) == 0 {
			priors = append(priors, storage.BootstrapPrior{
				ItemKey:     k,
				ItemID:      id,
				CurPrice:    cur,
				MedLow:      cur,
				MedHigh:     cur,
				EstDailyVol: 1,
				DaysCount:   1,
				LatestAvail: 1,
				ImportedAt:  now,
			})
			continue
		}

		var lows, highs []int64
		var avails []int
		for _, d := range days {
			ds := strconv.Itoa(d)
			hp := asInt64(hMap[ds])
			lp := asInt64(lMap[ds])
			if lp <= 0 {
				lp = hp
			}
			if hp > 0 {
				highs = append(highs, hp)
			}
			if lp > 0 {
				lows = append(lows, lp)
			}
			if av := int(asInt64(aMap[ds])); av > 0 {
				avails = append(avails, av)
			}
		}
		medL := median64(lows)
		if medL <= 0 {
			medL = cur
		}
		medH := median64(highs)
		if medH < medL {
			medH = medL
		}
		estVol := 0.0
		latestAvail := 0
		if len(avails) > 0 {
			latestAvail = avails[len(avails)-1]
		}
		if len(avails) >= 2 {
			var diffSum float64
			for i := 1; i < len(avails); i++ {
				diffSum += math.Abs(float64(avails[i] - avails[i-1]))
			}
			estVol = diffSum / float64(len(avails)-1)
		} else if latestAvail > 0 {
			estVol = float64(latestAvail) * 0.25
		}

		priors = append(priors, storage.BootstrapPrior{
			ItemKey:     k,
			ItemID:      id,
			CurPrice:    cur,
			MedLow:      medL,
			MedHigh:     medH,
			EstDailyVol: estVol,
			DaysCount:   len(days),
			LatestAvail: latestAvail,
			ImportedAt:  now,
		})
	}
	return priors, refPrices, nil
}

// ImportCraftShuffleDE extracts empirical disenchant observations from CraftShuffle.lua if present.
func ImportCraftShuffleDE(svPath string) ([]storage.DEObservation, error) {
	raw, err := os.ReadFile(svPath)
	if err != nil {
		return nil, err
	}
	txt := string(raw)
	idx := strings.Index(txt, `["brackets"]`)
	if idx < 0 {
		return nil, nil
	}
	brace := strings.IndexByte(txt[idx:], '{')
	if brace < 0 {
		return nil, nil
	}
	block := extractBalancedBraces(txt[idx+brace:])
	reBracket := regexp.MustCompile(`\["([23]:[aw]:\d+)"\]\s*=\s*\{`)
	matches := reBracket.FindAllStringSubmatchIndex(block, -1)
	reN := regexp.MustCompile(`\["n"\]\s*=\s*(\d+)`)
	reKV := regexp.MustCompile(`\[(\d+)\]\s*=\s*(\d+)`)

	var out []storage.DEObservation
	for _, loc := range matches {
		bKey := block[loc[2]:loc[3]]
		sub := extractBalancedBraces(block[loc[1]-1:])
		nm := reN.FindStringSubmatch(sub)
		if nm == nil {
			continue
		}
		sampleN, _ := strconv.Atoi(nm[1])
		if sampleN <= 0 {
			continue
		}
		matsMap := parseIntMap(sub, `["mats"]`, reKV)
		hitsMap := parseIntMap(sub, `["hits"]`, reKV)
		for matID, totQty := range matsMap {
			if matID <= 0 || totQty <= 0 {
				continue
			}
			hits := hitsMap[matID]
			if hits <= 0 {
				hits = 1
			}
			out = append(out, storage.DEObservation{
				BracketKey: bKey,
				MatItemID:  matID,
				TotalQty:   totQty,
				Hits:       hits,
				SampleN:    sampleN,
			})
		}
	}
	return out, nil
}

func parseIntMap(sub, field string, reKV *regexp.Regexp) map[int]int {
	res := make(map[int]int)
	idx := strings.Index(sub, field)
	if idx < 0 {
		return res
	}
	brace := strings.IndexByte(sub[idx:], '{')
	if brace < 0 {
		return res
	}
	blk := extractBalancedBraces(sub[idx+brace:])
	for _, m := range reKV.FindAllStringSubmatch(blk, -1) {
		k, _ := strconv.Atoi(m[1])
		v, _ := strconv.Atoi(m[2])
		if k > 0 && v > 0 {
			res[k] = v
		}
	}
	return res
}

func extractBalancedBraces(s string) string {
	if len(s) == 0 || s[0] != '{' {
		return ""
	}
	depth := 0
	inStr := false
	esc := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[:i+1]
			}
		}
	}
	return s
}

func unescapeLuaString(raw []byte) []byte {
	out := make([]byte, 0, len(raw)/2)
	n := len(raw)
	for i := 0; i < n; {
		b := raw[i]
		if b == '"' {
			break
		}
		if b == '\\' {
			i++
			if i >= n {
				break
			}
			nxt := raw[i]
			switch {
			case nxt == 'n':
				out = append(out, '\n')
				i++
			case nxt == 'r':
				out = append(out, '\r')
				i++
			case nxt == 't':
				out = append(out, '\t')
				i++
			case nxt == '\\':
				out = append(out, '\\')
				i++
			case nxt == '"':
				out = append(out, '"')
				i++
			case nxt == '\'':
				out = append(out, '\'')
				i++
			case nxt >= '0' && nxt <= '9':
				val := 0
				end := i + 3
				if end > n {
					end = n
				}
				j := i
				for j < end && raw[j] >= '0' && raw[j] <= '9' {
					val = val*10 + int(raw[j]-'0')
					j++
				}
				out = append(out, byte(val&0xFF))
				i = j
			default:
				out = append(out, nxt)
				i++
			}
		} else {
			out = append(out, b)
			i++
		}
	}
	return out
}

type cborDecoder struct {
	data []byte
	pos  int
}

func (d *cborDecoder) readUint(ai byte) (uint64, error) {
	switch {
	case ai < 24:
		return uint64(ai), nil
	case ai == 24:
		if d.pos+1 > len(d.data) {
			return 0, errors.New("cbor eof")
		}
		v := uint64(d.data[d.pos])
		d.pos++
		return v, nil
	case ai == 25:
		if d.pos+2 > len(d.data) {
			return 0, errors.New("cbor eof")
		}
		v := uint64(binary.BigEndian.Uint16(d.data[d.pos : d.pos+2]))
		d.pos += 2
		return v, nil
	case ai == 26:
		if d.pos+4 > len(d.data) {
			return 0, errors.New("cbor eof")
		}
		v := uint64(binary.BigEndian.Uint32(d.data[d.pos : d.pos+4]))
		d.pos += 4
		return v, nil
	case ai == 27:
		if d.pos+8 > len(d.data) {
			return 0, errors.New("cbor eof")
		}
		v := binary.BigEndian.Uint64(d.data[d.pos : d.pos+8])
		d.pos += 8
		return v, nil
	default:
		return 0, fmt.Errorf("unsupported cbor ai %d", ai)
	}
}

func (d *cborDecoder) decode() (any, error) {
	if d.pos >= len(d.data) {
		return nil, errors.New("cbor eof")
	}
	b := d.data[d.pos]
	d.pos++
	mt := b >> 5
	ai := b & 0x1F

	switch mt {
	case 0:
		u, err := d.readUint(ai)
		return int64(u), err
	case 1:
		u, err := d.readUint(ai)
		return -1 - int64(u), err
	case 2, 3:
		if ai == 31 {
			var buf bytes.Buffer
			for d.pos < len(d.data) && d.data[d.pos] != 0xFF {
				part, err := d.decode()
				if err != nil {
					return nil, err
				}
				if s, ok := part.(string); ok {
					buf.WriteString(s)
				}
			}
			d.pos++
			return buf.String(), nil
		}
		ln, err := d.readUint(ai)
		if err != nil {
			return nil, err
		}
		end := d.pos + int(ln)
		if end > len(d.data) {
			return nil, errors.New("cbor str eof")
		}
		s := string(d.data[d.pos:end])
		d.pos = end
		return s, nil
	case 4:
		if ai == 31 {
			var res []any
			for d.pos < len(d.data) && d.data[d.pos] != 0xFF {
				v, err := d.decode()
				if err != nil {
					return nil, err
				}
				res = append(res, v)
			}
			d.pos++
			return res, nil
		}
		ln, err := d.readUint(ai)
		if err != nil {
			return nil, err
		}
		res := make([]any, int(ln))
		for i := 0; i < int(ln); i++ {
			v, err := d.decode()
			if err != nil {
				return nil, err
			}
			res[i] = v
		}
		return res, nil
	case 5:
		res := make(map[string]any)
		if ai == 31 {
			for d.pos < len(d.data) && d.data[d.pos] != 0xFF {
				k, err := d.decode()
				if err != nil {
					return nil, err
				}
				v, err := d.decode()
				if err != nil {
					return nil, err
				}
				res[fmt.Sprint(k)] = v
			}
			d.pos++
			return res, nil
		}
		ln, err := d.readUint(ai)
		if err != nil {
			return nil, err
		}
		for i := 0; i < int(ln); i++ {
			k, err := d.decode()
			if err != nil {
				return nil, err
			}
			v, err := d.decode()
			if err != nil {
				return nil, err
			}
			res[fmt.Sprint(k)] = v
		}
		return res, nil
	case 6:
		if _, err := d.readUint(ai); err != nil {
			return nil, err
		}
		return d.decode()
	case 7:
		switch ai {
		case 20:
			return false, nil
		case 21:
			return true, nil
		case 22, 23:
			return nil, nil
		case 25:
			d.pos += 2
			return 0.0, nil
		case 26:
			if d.pos+4 > len(d.data) {
				return nil, errors.New("cbor f32 eof")
			}
			bits := binary.BigEndian.Uint32(d.data[d.pos : d.pos+4])
			d.pos += 4
			return float64(math.Float32frombits(bits)), nil
		case 27:
			if d.pos+8 > len(d.data) {
				return nil, errors.New("cbor f64 eof")
			}
			bits := binary.BigEndian.Uint64(d.data[d.pos : d.pos+8])
			d.pos += 8
			return math.Float64frombits(bits), nil
		default:
			return nil, nil
		}
	default:
		return nil, fmt.Errorf("unknown cbor major type %d", mt)
	}
}

func asInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(math.Round(x))
	default:
		return 0
	}
}

func median64(arr []int64) int64 {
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
