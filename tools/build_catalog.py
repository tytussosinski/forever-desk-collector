#!/usr/bin/env python3
"""
Build forever_catalog.json.gz directly from wago.tools DB2 CSVs for WoW Forever (product: wowf).
Includes:
  - All tradeable/reference items from ItemSparse + Item (name, sell, ilvl, quality, class, subclass, inv_type, bonding, stack, req_lvl)
  - All crafting recipes across 9 professions (with exact cast time, station, cooldown)
  - Verified unlimited NPC vendor reagents
  - All 30 Waylaid Crates + detected Craftsman's Writ target items
  - Classic/Forever Disenchanting prior tables (quality x armor/weapon x ilvl bracket)
"""
import csv
import gzip
import io
import json
import os
import re
import sys
import urllib.request
from collections import defaultdict

BASE_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OUT_PATH = os.path.join(BASE_DIR, "assets", "forever_catalog.json.gz")

CRAFT_SKILLS = {
    129: "First Aid",
    164: "Blacksmithing",
    165: "Leatherworking",
    171: "Alchemy",
    185: "Cooking",
    186: "Mining",
    197: "Tailoring",
    202: "Engineering",
    333: "Enchanting",
}

# Strictly verified unlimited NPC vendor supplies (copper)
VENDOR_BUY_PRICES = {
    159: 5,       # Refreshing Spring Water
    1179: 25,     # Ice Cold Milk
    2320: 10,     # Coarse Thread
    2321: 100,    # Fine Thread
    2324: 25,     # Bleach
    2325: 1000,   # Black Dye
    2593: 150,    # Flask of Stormwind Tawny
    2594: 1500,   # Flagon of Dwarven Honeymead
    2595: 2000,   # Jug of Badlands Bourbon
    2596: 120,    # Skin of Dwarven Stout
    2604: 50,     # Red Dye
    2605: 100,    # Green Dye
    2678: 2,      # Mild Spices
    2692: 40,     # Hot Spices
    2723: 50,     # Bottle of Dalaran Noir
    2880: 100,    # Weak Flux
    2894: 50,     # Rhapsody Malt
    3371: 4,      # Empty Vial
    3372: 40,     # Leaded Vial
    3466: 2000,   # Strong Flux
    3703: 145,    # Southshore Stout
    3713: 160,    # Soothing Spices
    3857: 500,    # Coal
    4289: 50,     # Salt
    4291: 500,    # Silken Thread
    4340: 350,    # Gray Dye
    4341: 500,    # Yellow Dye
    4342: 2500,   # Purple Dye
    4400: 2000,   # Heavy Stock
    4470: 38,     # Simple Wood
    4536: 5,      # Shiny Red Apple
    6260: 50,     # Blue Dye
    6261: 1000,   # Orange Dye
    8343: 2000,   # Heavy Silken Thread
    8925: 500,    # Crystal Vial
    10290: 2500,  # Pink Dye
    10647: 2000,  # Engineer's Ink
    10648: 500,   # Blank Parchment
    11291: 4500,  # Star Wood
    14341: 5000,  # Rune Thread
    18567: 150000,# Elemental Flux
}

WAYLAID_CRATES = [
    {"id": 248682, "tier": "Apprentice", "coins": 5, "fills": [[2447,20],[765,20],[2449,10],[785,10],[2450,10]]},
    {"id": 248683, "tier": "Apprentice", "coins": 5, "fills": [[2770,20],[2771,20]]},
    {"id": 248684, "tier": "Apprentice", "coins": 5, "fills": [[2589,40],[2318,20]]},
    {"id": 248685, "tier": "Apprentice", "coins": 5, "fills": [[10940,20],[10939,4],[10978,6],[11084,2]]},
    {"id": 248686, "tier": "Journeyman", "coins": 10, "fills": [[3820,10],[2453,10],[3355,10],[3369,10],[3356,10]]},
    {"id": 248687, "tier": "Journeyman", "coins": 10, "fills": [[2775,10],[2772,20]]},
    {"id": 248688, "tier": "Journeyman", "coins": 10, "fills": [[2592,20],[4306,40],[2319,20]]},
    {"id": 248689, "tier": "Journeyman", "coins": 10, "fills": [[11083,20],[11082,4],[11138,6],[11139,2]]},
    {"id": 248690, "tier": "Expert", "coins": 15, "fills": [[3357,20],[3818,10],[3821,10],[3358,10]]},
    {"id": 248691, "tier": "Expert", "coins": 15, "fills": [[3819,10],[4625,10],[8831,20],[8836,10]]},
    {"id": 248692, "tier": "Expert", "coins": 15, "fills": [[2776,10],[3858,20]]},
    {"id": 248693, "tier": "Expert", "coins": 15, "fills": [[4338,40],[4234,20]]},
    {"id": 248694, "tier": "Expert", "coins": 15, "fills": [[11137,20],[11135,4],[11177,6],[11178,2]]},
    {"id": 248695, "tier": "Artisan", "coins": 20, "fills": [[13464,10],[8838,20],[8839,10],[8845,10],[8846,10]]},
    {"id": 248696, "tier": "Artisan", "coins": 20, "fills": [[13463,20],[13465,20],[13466,20],[13467,20]]},
    {"id": 248697, "tier": "Artisan", "coins": 20, "fills": [[7911,10],[10620,20],[11370,20]]},
    {"id": 248698, "tier": "Artisan", "coins": 20, "fills": [[14047,40],[4304,20],[8170,20]]},
    {"id": 248699, "tier": "Artisan", "coins": 20, "fills": [[11176,20],[11175,4],[14343,6],[14344,2]]},
    {"id": 248702, "tier": "Apprentice", "coins": 10, "fills": [[4231,2],[2996,20]]},
    {"id": 248703, "tier": "Apprentice", "coins": 10, "fills": [[2840,20],[3576,20],[2841,10]]},
    {"id": 248704, "tier": "Apprentice", "coins": 10, "fills": [[4359,16],[4361,16],[4363,4]]},
    {"id": 248705, "tier": "Journeyman", "coins": 20, "fills": [[2997,6],[4305,10],[4233,2]]},
    {"id": 248706, "tier": "Journeyman", "coins": 20, "fills": [[2842,10],[3575,20]]},
    {"id": 248707, "tier": "Journeyman", "coins": 20, "fills": [[4371,8],[4375,7],[4382,4],[10558,45]]},
    {"id": 248708, "tier": "Expert", "coins": 30, "fills": [[4339,8],[4236,2]]},
    {"id": 248709, "tier": "Expert", "coins": 30, "fills": [[3860,20],[3859,15],[3577,10]]},
    {"id": 248710, "tier": "Expert", "coins": 30, "fills": [[4387,8],[10559,5],[10560,12],[10561,5]]},
    {"id": 248711, "tier": "Artisan", "coins": 40, "fills": [[14048,8],[8172,2]]},
    {"id": 248712, "tier": "Artisan", "coins": 40, "fills": [[11371,2],[6037,10],[12359,20]]},
    {"id": 248713, "tier": "Artisan", "coins": 40, "fills": [[15994,5],[18631,5],[16000,2]]},
]

# Classic/Forever Disenchanting baseline priors: bracket -> list of {item_id, expected_qty}
# Bracket keys match CraftShuffle convention: "{quality}:{a|w}:{tier}"
# Tier mapping by ItemLevel:
#  1: 5..15,  2: 16..20, 3: 21..25, 4: 26..30, 5: 31..35,
#  6: 36..40, 7: 41..45, 8: 46..50, 9: 51..55, 10: 56..60, 11: 61..65
DE_PRIORS = {
    # Uncommon Armor
    "2:a:1":  [[10940, 1.20], [10938, 0.30]],
    "2:a:2":  [[10940, 2.00], [10938, 0.30], [10978, 0.05]],
    "2:a:3":  [[10940, 3.00], [10939, 0.30], [10978, 0.05]],
    "2:a:4":  [[11083, 1.15], [10998, 0.30], [11084, 0.05]],
    "2:a:5":  [[11083, 2.65], [11082, 0.30], [11084, 0.05]],
    "2:a:6":  [[11137, 1.15], [11134, 0.30], [11138, 0.05]],
    "2:a:7":  [[11137, 2.65], [11135, 0.30], [11139, 0.05]],
    "2:a:8":  [[11176, 1.15], [11174, 0.30], [11177, 0.05]],
    "2:a:9":  [[11176, 2.65], [11175, 0.30], [11178, 0.05]],
    "2:a:10": [[16204, 1.15], [16202, 0.30], [14343, 0.05]],
    "2:a:11": [[16204, 2.65], [16203, 0.30], [14344, 0.05]],
    # Uncommon Weapons (higher essence rate: ~75% essence, ~20% dust, ~5% shard)
    "2:w:1":  [[10940, 0.30], [10938, 1.15]],
    "2:w:2":  [[10940, 0.50], [10938, 1.15], [10978, 0.05]],
    "2:w:3":  [[10940, 0.70], [10939, 1.15], [10978, 0.05]],
    "2:w:4":  [[11083, 0.30], [10998, 1.15], [11084, 0.05]],
    "2:w:5":  [[11083, 0.70], [11082, 1.15], [11084, 0.05]],
    "2:w:6":  [[11137, 0.30], [11134, 1.15], [11138, 0.05]],
    "2:w:7":  [[11137, 0.70], [11135, 1.15], [11139, 0.05]],
    "2:w:8":  [[11176, 0.30], [11174, 1.15], [11177, 0.05]],
    "2:w:9":  [[11176, 0.70], [11175, 1.15], [11178, 0.05]],
    "2:w:10": [[16204, 0.30], [16202, 1.15], [14343, 0.05]],
    "2:w:11": [[16204, 0.70], [16203, 1.15], [14344, 0.05]],
    # Rare Armor/Weapons (shards)
    "3:a:3":  [[10978, 0.99]],
    "3:a:4":  [[11084, 0.99]],
    "3:a:5":  [[11084, 0.99]],
    "3:a:6":  [[11138, 0.99]],
    "3:a:7":  [[11139, 0.99]],
    "3:a:8":  [[11177, 0.99]],
    "3:a:9":  [[11178, 0.99]],
    "3:a:10": [[14343, 0.99]],
    "3:a:11": [[14344, 0.99]],
    "3:w:3":  [[10978, 0.99]],
    "3:w:4":  [[11084, 0.99]],
    "3:w:5":  [[11084, 0.99]],
    "3:w:6":  [[11138, 0.99]],
    "3:w:7":  [[11139, 0.99]],
    "3:w:8":  [[11177, 0.99]],
    "3:w:9":  [[11178, 0.99]],
    "3:w:10": [[14343, 0.99]],
    "3:w:11": [[14344, 0.99]],
}


def fetch_url(url: str) -> str:
    req = urllib.request.Request(url, headers={"User-Agent": "ForeverDesk-CatalogBuilder/1.0"})
    with urllib.request.urlopen(req, timeout=45) as resp:
        return resp.read().decode("utf-8", errors="replace")


def fetch_csv(table: str, build: str):
    url = f"https://wago.tools/db2/{table}/csv?build={build}"
    print(f"Fetching {table} ({build})...", file=sys.stderr)
    raw = fetch_url(url)
    return list(csv.DictReader(io.StringIO(raw)))


def main():
    build_info = json.loads(fetch_url("https://wago.tools/api/builds/wowf/latest"))
    build = build_info["version"]
    print(f"Latest WoW Forever build: {build}", file=sys.stderr)

    item_rows = fetch_csv("Item", build)
    item_class = {}
    for r in item_rows:
        iid = int(r["ID"])
        item_class[iid] = (int(r["ClassID"]), int(r["SubclassID"]), int(r["InventoryType"]))

    sparse_rows = fetch_csv("ItemSparse", build)
    items = {}
    name_to_ids = defaultdict(list)
    writ_names = []
    for r in sparse_rows:
        iid = int(r["ID"])
        name = (r.get("Display_lang") or "").strip()
        if not name:
            continue
        cls, sub, inv = item_class.get(iid, (-1, 0, int(r.get("InventoryType") or 0)))
        sell = int(r.get("SellPrice") or 0)
        ilvl = int(r.get("ItemLevel") or 0)
        qual = int(r.get("OverallQualityID") or 0)
        bonding = int(r.get("Bonding") or 0)
        stack = int(r.get("Stackable") or 1)
        req_lvl = int(r.get("RequiredLevel") or 0)
        items[str(iid)] = {
            "n": name,
            "s": sell,
            "il": ilvl,
            "q": qual,
            "c": cls,
            "sc": sub,
            "it": inv,
            "b": bonding,
            "st": stack,
            "rl": req_lvl,
        }
        name_to_ids[name.lower()].append(iid)
        if name.startswith("Craftsman's Writ:"):
            target_nm = name.split(":", 1)[1].strip()
            if target_nm:
                writ_names.append((iid, target_nm))

    # Match Craftsman's Writs to target crafted item IDs
    writ_targets = set()
    for _, tname in writ_names:
        for tid in name_to_ids.get(tname.lower(), []):
            writ_targets.add(tid)

    # Waylaid Crate target items
    waylaid_targets = set()
    for cr in WAYLAID_CRATES:
        for fid, _ in cr["fills"]:
            waylaid_targets.add(fid)

    # Recipes & spell tables
    spell_names = {int(r["ID"]): r["Name_lang"] for r in fetch_csv("SpellName", build)}
    cast_times = {int(r["ID"]): int(r["Base"]) / 1000.0 for r in fetch_csv("SpellCastTimes", build)}
    spell_cast = {}
    for r in fetch_csv("SpellMisc", build):
        sid = int(r["SpellID"])
        ct_idx = int(r["CastingTimeIndex"] or 0)
        if ct_idx in cast_times:
            spell_cast[sid] = cast_times[ct_idx]

    focus_names = {int(r["ID"]): r["Name_lang"] for r in fetch_csv("SpellFocusObject", build)}
    spell_station = {}
    for r in fetch_csv("SpellCastingRequirements", build):
        sid = int(r["SpellID"])
        fid = int(r["RequiresSpellFocus"] or 0)
        if fid in focus_names:
            spell_station[sid] = focus_names[fid]

    spell_cd = {}
    for r in fetch_csv("SpellCooldowns", build):
        sid = int(r["SpellID"])
        rec = max(int(r.get("RecoveryTime") or 0), int(r.get("CategoryRecoveryTime") or 0))
        if rec >= 3600000:  # >= 1 hour cooldown
            spell_cd[sid] = rec // 1000

    spell_reagents = {}
    for r in fetch_csv("SpellReagents", build):
        sid = int(r["SpellID"])
        regs = []
        for i in range(8):
            rid = int(r.get(f"Reagent_{i}") or 0)
            rcnt = int(r.get(f"ReagentCount_{i}") or 0)
            if rid > 0 and rcnt > 0:
                regs.append([rid, rcnt])
        if regs:
            spell_reagents[sid] = regs

    # Effect 24 = Create Item
    spell_creates = {}
    for r in fetch_csv("SpellEffect", build):
        if int(r.get("Effect") or 0) == 24:
            sid = int(r["SpellID"])
            cid = int(r.get("EffectItemType") or 0)
            base_pts = float(r.get("EffectBasePointsF") or 0.0)
            qty = max(1, int(round(base_pts))) if base_pts >= 1.0 else 1
            if cid > 0:
                spell_creates[sid] = (cid, qty)

    recipes = []
    seen_spells = set()
    for r in fetch_csv("SkillLineAbility", build):
        sl = int(r.get("SkillLine") or 0)
        if sl not in CRAFT_SKILLS:
            continue
        sid = int(r.get("Spell") or 0)
        if sid in seen_spells or sid not in spell_creates or sid not in spell_reagents:
            continue
        cid, cqty = spell_creates[sid]
        if str(cid) not in items:
            continue
        seen_spells.add(sid)
        nm = spell_names.get(sid) or items[str(cid)]["n"]
        # Detect cooldowns both by SpellCooldowns and well-known Forever transmute/mooncloth names
        cd_sec = spell_cd.get(sid, 0)
        if cd_sec == 0 and (nm.startswith("Transmute:") or nm == "Mooncloth" or nm == "Refined Deeprock Salt"):
            cd_sec = 86400
        recipes.append({
            "sid": sid,
            "sl": sl,
            "n": nm,
            "cid": cid,
            "cq": cqty,
            "rs": int(r.get("MinSkillLineRank") or 0),
            "ct": round(max(1.5, spell_cast.get(sid, 2.0)), 2),
            "st": spell_station.get(sid, ""),
            "cd": cd_sec,
            "rg": spell_reagents[sid],
        })

    catalog = {
        "build": build,
        "skills": {str(k): v for k, v in CRAFT_SKILLS.items()},
        "items": items,
        "vendor_buy": {str(k): v for k, v in VENDOR_BUY_PRICES.items()},
        "recipes": recipes,
        "waylaid_crates": WAYLAID_CRATES,
        "waylaid_targets": sorted(waylaid_targets),
        "writ_targets": sorted(writ_targets),
        "de_priors": DE_PRIORS,
    }

    os.makedirs(os.path.dirname(OUT_PATH), exist_ok=True)
    with gzip.open(OUT_PATH, "wt", encoding="utf-8", compresslevel=9) as f:
        json.dump(catalog, f, separators=(",", ":"))

    sz = os.path.getsize(OUT_PATH)
    print(
        f"Built {OUT_PATH} ({sz/1024:.1f} KB): {len(items)} items, {len(recipes)} recipes, "
        f"{len(waylaid_targets)} waylaid items, {len(writ_targets)} writ targets.",
        file=sys.stderr,
    )


if __name__ == "__main__":
    main()
