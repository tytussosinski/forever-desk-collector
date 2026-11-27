package catalog

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
)

type ItemMeta struct {
	ID         int    `json:"-"`
	Name       string `json:"n"`
	SellPrice  int64  `json:"s"`  // vendor sell copper
	ItemLevel  int    `json:"il"` // item level
	Quality    int    `json:"q"`  // 0=Poor,1=Common,2=Uncommon,3=Rare,4=Epic
	ClassID    int    `json:"c"`  // 2=Weapon,4=Armor,7=TradeGoods,0=Consumable,9=Recipe
	SubclassID int    `json:"sc"`
	InvType    int    `json:"it"`
	Bonding    int    `json:"b"`  // 0=None,1=BoP,2=BoE,3=BoU
	StackSize  int    `json:"st"`
	ReqLevel   int    `json:"rl"`
}

type Recipe struct {
	SpellID     int      `json:"sid"`
	SkillLine   int      `json:"sl"`
	Name        string   `json:"n"`
	CraftedID   int      `json:"cid"`
	CraftedQty  int      `json:"cq"`
	ReqSkill    int      `json:"rs"`
	CastSec     float64  `json:"ct"`
	Station     string   `json:"st"`
	CooldownSec int      `json:"cd"`
	Reagents    [][2]int `json:"rg"`
}

type WaylaidCrate struct {
	ID    int      `json:"id"`
	Tier  string   `json:"tier"`
	Coins int      `json:"coins"`
	Fills [][2]int `json:"fills"`
}

type DEPriorEntry struct {
	MatItemID   int
	ExpectedQty float64
}

type rawCatalog struct {
	Build          string                `json:"build"`
	Skills         map[string]string     `json:"skills"`
	Items          map[string]ItemMeta   `json:"items"`
	VendorBuy      map[string]int64      `json:"vendor_buy"`
	Recipes        []Recipe              `json:"recipes"`
	WaylaidCrates  []WaylaidCrate        `json:"waylaid_crates"`
	WaylaidTargets []int                 `json:"waylaid_targets"`
	WritTargets    []int                 `json:"writ_targets"`
	DEPriors       map[string][][2]any   `json:"de_priors"`
}

type Catalog struct {
	Build             string
	Skills            map[int]string
	Items             map[int]ItemMeta
	VendorBuy         map[int]int64
	Recipes           []Recipe
	RecipesByOutput   map[int][]Recipe
	RecipesBySpell    map[int]Recipe
	WaylaidCrates     []WaylaidCrate
	WaylaidTargetSet  map[int]bool
	WritTargetSet     map[int]bool
	DEPriors          map[string][]DEPriorEntry
}

func LoadGzip(r io.Reader) (*Catalog, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	var raw rawCatalog
	if err := json.NewDecoder(gz).Decode(&raw); err != nil {
		return nil, err
	}

	c := &Catalog{
		Build:            raw.Build,
		Skills:           make(map[int]string, len(raw.Skills)),
		Items:            make(map[int]ItemMeta, len(raw.Items)),
		VendorBuy:        make(map[int]int64, len(raw.VendorBuy)),
		Recipes:          raw.Recipes,
		RecipesByOutput:  make(map[int][]Recipe),
		RecipesBySpell:   make(map[int]Recipe, len(raw.Recipes)),
		WaylaidCrates:    raw.WaylaidCrates,
		WaylaidTargetSet: make(map[int]bool, len(raw.WaylaidTargets)),
		WritTargetSet:    make(map[int]bool, len(raw.WritTargets)),
		DEPriors:         make(map[string][]DEPriorEntry, len(raw.DEPriors)),
	}

	for k, v := range raw.Skills {
		if id, err := strconv.Atoi(k); err == nil {
			c.Skills[id] = v
		}
	}
	for k, v := range raw.Items {
		if id, err := strconv.Atoi(k); err == nil {
			v.ID = id
			c.Items[id] = v
		}
	}
	for k, v := range raw.VendorBuy {
		if id, err := strconv.Atoi(k); err == nil {
			c.VendorBuy[id] = v
		}
	}
	for _, rec := range raw.Recipes {
		c.RecipesByOutput[rec.CraftedID] = append(c.RecipesByOutput[rec.CraftedID], rec)
		c.RecipesBySpell[rec.SpellID] = rec
	}
	for _, id := range raw.WaylaidTargets {
		c.WaylaidTargetSet[id] = true
	}
	for _, id := range raw.WritTargets {
		c.WritTargetSet[id] = true
	}
	for br, list := range raw.DEPriors {
		entries := make([]DEPriorEntry, 0, len(list))
		for _, pair := range list {
			midF, ok1 := pair[0].(float64)
			qtyF, ok2 := pair[1].(float64)
			if ok1 && ok2 && midF > 0 && qtyF > 0 {
				entries = append(entries, DEPriorEntry{MatItemID: int(midF), ExpectedQty: qtyF})
			}
		}
		if len(entries) > 0 {
			c.DEPriors[br] = entries
		}
	}
	return c, nil
}

func (c *Catalog) ItemName(itemID int) string {
	if it, ok := c.Items[itemID]; ok && it.Name != "" {
		return it.Name
	}
	return fmt.Sprintf("Item #%d", itemID)
}

// DEBracket returns CraftShuffle-compatible bracket key ("{q}:{a|w}:{tier}") if item is disenchantable gear.
func (c *Catalog) DEBracket(itemID int) (string, bool) {
	it, ok := c.Items[itemID]
	if !ok {
		return "", false
	}
	// Only Uncommon (2) and Rare (3) equipment
	if it.Quality != 2 && it.Quality != 3 {
		return "", false
	}
	var kind string
	switch it.ClassID {
	case 2: // Weapon
		kind = "w"
	case 4: // Armor (exclude shirts=4, tabards=19, bags, non-equippable)
		if it.InvType == 0 || it.InvType == 4 || it.InvType == 19 {
			return "", false
		}
		kind = "a"
	default:
		return "", false
	}
	ilvl := it.ItemLevel
	if ilvl < 5 || ilvl > 70 {
		return "", false
	}
	var tier int
	switch {
	case ilvl <= 15:
		tier = 1
	case ilvl <= 20:
		tier = 2
	case ilvl <= 25:
		tier = 3
	case ilvl <= 30:
		tier = 4
	case ilvl <= 35:
		tier = 5
	case ilvl <= 40:
		tier = 6
	case ilvl <= 45:
		tier = 7
	case ilvl <= 50:
		tier = 8
	case ilvl <= 55:
		tier = 9
	case ilvl <= 60:
		tier = 10
	default:
		tier = 11
	}
	br := fmt.Sprintf("%d:%s:%d", it.Quality, kind, tier)
	if _, ok := c.DEPriors[br]; !ok {
		return "", false
	}
	return br, true
}

// EstimateDeposit returns WoW Forever approximate AH deposit in copper.
// In Classic/Forever: 15% of vendor sell price for 12h (scaled for 2h/8h/24h: ~5%/15%/30%, min 1s for stackable commodities with sell price).
func (c *Catalog) EstimateDeposit(itemID int, qty int, durationCode int) int64 {
	it, ok := c.Items[itemID]
	if !ok || it.SellPrice <= 0 {
		return 0
	}
	// Herbs & enchanting mats generally have near-zero or tiny sell price; vendor sell drives deposit
	mult := 0.05 // 2h (duration 1)
	if durationCode == 2 {
		mult = 0.15 // 8h
	} else if durationCode >= 3 {
		mult = 0.30 // 24h
	}
	dep := int64(float64(it.SellPrice*int64(qty)) * mult)
	if dep < 100 && it.SellPrice > 0 {
		dep = 100 // minimum 1 silver per posting
	}
	return dep
}

func (c *Catalog) IsTradeGoodOrConsumable(itemID int) bool {
	it, ok := c.Items[itemID]
	if !ok {
		return false
	}
	return it.ClassID == 7 || it.ClassID == 0 || it.ClassID == 5
}

func (c *Catalog) IsBoEOrRecipe(itemID int) bool {
	it, ok := c.Items[itemID]
	if !ok {
		return false
	}
	if it.ClassID == 9 { // Recipe
		return true
	}
	return (it.ClassID == 2 || it.ClassID == 4) && (it.Bonding == 2 || it.Bonding == 0)
}
