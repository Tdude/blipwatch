"""Where a ship says it is going: the free text crews type as "destination", read as a country.

The ship feeds stop at the edge of their receivers, but every ship states a destination, so traffic bound
for Germany, Poland or Denmark can be counted and drawn as intentions even where it cannot be observed.
The text is typed by hand: a port code ("DEHAM", "RU LED"), a name ("HAMBURG"), a route ("FI HEL>DE TRV"),
or not a destination at all ("FOR ORDERS", "FAIRWAY WORKS"). Read with plain rules; what they cannot read is
counted as unclear, not guessed. (docs/DECISIONS.md D23.)
"""

from __future__ import annotations

import re
from dataclasses import dataclass
from functools import lru_cache

from blipwatch.picture import Blip

# Countries a ship in these waters plausibly names, and where to draw its line to: lon, lat of a main
# approach. Those outside the Baltic share the Skagen point, the way out past Denmark.
SKAGEN = (10.9, 57.9)
COUNTRIES: dict[str, tuple[str, tuple[float, float]]] = {
    "FI": ("Finland", (24.9, 60.1)), "SE": ("Sweden", (18.6, 59.2)), "EE": ("Estonia", (24.8, 59.5)),
    "LV": ("Latvia", (24.0, 57.1)), "LT": ("Lithuania", (21.0, 55.7)), "RU": ("Russia", (29.6, 59.95)),
    "PL": ("Poland", (18.8, 54.5)), "DE": ("Germany", (11.2, 54.2)), "DK": ("Denmark", (12.7, 55.6)),
    "NO": ("Norway", (10.6, 59.0)),
    "NL": ("Netherlands", SKAGEN), "BE": ("Belgium", SKAGEN), "GB": ("United Kingdom", SKAGEN),
    "FR": ("France", SKAGEN), "ES": ("Spain", SKAGEN), "PT": ("Portugal", SKAGEN), "IE": ("Ireland", SKAGEN),
    "IS": ("Iceland", SKAGEN), "IT": ("Italy", SKAGEN), "GR": ("Greece", SKAGEN), "TR": ("Turkey", SKAGEN),
    "EG": ("Egypt", SKAGEN), "MA": ("Morocco", SKAGEN), "US": ("United States", SKAGEN),
    "CA": ("Canada", SKAGEN), "BR": ("Brazil", SKAGEN), "CN": ("China", SKAGEN), "SG": ("Singapore", SKAGEN),
    "IN": ("India", SKAGEN), "SA": ("Saudi Arabia", SKAGEN), "AE": ("United Arab Emirates", SKAGEN),
    "DZ": ("Algeria", SKAGEN), "NG": ("Nigeria", SKAGEN), "ZA": ("South Africa", SKAGEN),
}
# A five-letter word can look like a port code by accident (INKOO is not in India), so codes written
# without a space are trusted only for the countries seen here every day.
NEARBY = frozenset({"FI", "SE", "EE", "LV", "LT", "RU", "PL", "DE", "DK", "NO", "NL", "BE", "GB", "FR", "ES", "PT"})

PORTS = {
    "FI": "HELSINKI TURKU RAUMA PORI KOTKA HAMINA HANKO INKOO PORVOO SKOLDVIK KILPILAHTI NAANTALI UUSIKAUPUNKI OULU "
          "KEMI TORNIO RAAHE KOKKOLA PIETARSAARI VAASA KASKINEN KRISTIINANKAUPUNKI LOVIISA VALKO MARIEHAMN LANGNAS "
          "PARGAS PARAINEN TAMMISAARI SAVONLINNA LAPPEENRANTA PANSIO VUOSAARI ECKERO KALAJOKI MUSTOLA",
    "SE": "STOCKHOLM GOTEBORG GOTHENBURG MALMO HELSINGBORG NORRKOPING GAVLE SUNDSVALL UMEA LULEA KAPELLSKAR "
          "NYNASHAMN OXELOSUND VISBY TRELLEBORG KARLSHAMN KARLSKRONA HUSUM SKELLEFTEA PITEA ORNSKOLDSVIK GRISSLEHAMN",
    "EE": "TALLINN TALLIN MUUGA PALDISKI SILLAMAE KUNDA PARNU HUNDIPEA VANASADAM",
    "LV": "RIGA VENTSPILS LIEPAJA", "LT": "KLAIPEDA BUTINGE",
    "RU": "ST PETERSBURG ST.PETERSBURG SAINT PETERSBURG UST LUGA UST-LUGA USTLUGA PRIMORSK VYSOTSK VYBORG "
          "KALININGRAD KRONSTADT BRONKA",
    "PL": "GDANSK GDYNIA SZCZECIN SWINOUJSCIE POLICE KOLOBRZEG",
    "DE": "HAMBURG KIEL LUBECK LUEBECK TRAVEMUNDE TRAVEMUENDE ROSTOCK WISMAR BREMEN BREMERHAVEN BRUNSBUTTEL "
          "BRUNSBUETTEL WILHELMSHAVEN EMDEN STRALSUND SASSNITZ MUKRAN RENDSBURG",
    "DK": "COPENHAGEN KOBENHAVN AARHUS ARHUS FREDERICIA KALUNDBORG SKAGEN ESBJERG AALBORG ALBORG KOGE RONNE "
          "GEDSER RODBY FREDERIKSHAVN",
    "NO": "OSLO BERGEN STAVANGER KRISTIANSAND TRONDHEIM MONGSTAD NARVIK TROMSO TROMSOE AALESUND ALESUND RORVIK FLORO "
          "FREDRIKSTAD TANANGER KRISTIANSUND HARSTAD SVOLVAER BODO BODOE KRAGERO FARSUND NAMSOS HAUGESUND MOLDE "
          "HAMMERFEST KIRKENES LARVIK DRAMMEN MOSS PORSGRUNN BREVIK EGERSUND MALOY SANDNESSJOEN BRONNOYSUND",
    "NL": "ROTTERDAM AMSTERDAM TERNEUZEN VLISSINGEN", "BE": "ANTWERP ANTWERPEN GHENT GENT ZEEBRUGGE",
    "GB": "IMMINGHAM HULL LONDON TILBURY", "TR": "TURKEY ISTANBUL", "FR": "ROUEN DUNKERQUE DUNKIRK LE HAVRE",
}
_MULTIWORD = sorted((name for names in PORTS.values() for name in ("ST PETERSBURG", "SAINT PETERSBURG", "UST LUGA",
                    "LE HAVRE") if name in names), key=len, reverse=True)
_PORT_COUNTRY = {word: code for code, names in PORTS.items() for word in names.split()}
_PORT_COUNTRY.update({"ST PETERSBURG": "RU", "SAINT PETERSBURG": "RU", "UST LUGA": "RU", "LE HAVRE": "FR"})

# Typed where a destination belongs, but describing work rather than a place.
_WORKING = re.compile(r"\b(ORDERS?|ASSISTANCE|TOWAGE|TUG|WORKS?|WORKING|RESEARCH|SURVEY|SAR|PATROL|DREDGING|"
                      r"FISHING|FISH ?FARMS?|TESTPOINT|TRIALS?|ICEBREAKING|ESCORT|STANDBY|STAND BY|COASTGUARD|KYSTFART|"
                      r"CH ?\d+|VHF ?\d*|TLF)\b")
_SPLIT = re.compile(r"\s*(?:<->|<=>|<>|->|=>|>>|>|<| TO )\s*")
_CODE_SPACED = re.compile(r"^([A-Z]{2})[ .]([A-Z]{3})\b")
_CODE_JOINED = re.compile(r"^([A-Z]{2})([A-Z]{3})$")
_WORD = re.compile(r"[A-Z][A-Z.\-]+")


@dataclass(frozen=True)
class Reading:
    country: str | None  # two-letter code when one could be read
    kind: str  # "place", "working" (not a destination), "unclear" or "none" (nothing typed)


def _country_of(part: str) -> str | None:
    """One end of a route: a known port name first, then a port code."""
    for name in _MULTIWORD:
        if name in part:
            return _PORT_COUNTRY[name]
    for word in _WORD.findall(part):
        if word in _PORT_COUNTRY:
            return _PORT_COUNTRY[word]
    spaced = _CODE_SPACED.match(part)
    if spaced and spaced.group(1) in COUNTRIES:
        return spaced.group(1)
    for token in re.split(r"[ \-]+", part):  # also FITKU-FILAN-SESTO
        joined = _CODE_JOINED.match(token)
        if joined and joined.group(1) in NEARBY:
            return joined.group(1)
    return None


@lru_cache(maxsize=4096)
def read(text: str) -> Reading:
    cleaned = " ".join(text.upper().replace("_", " ").split())
    if not cleaned or set(cleaned) <= set(" .-?0@"):
        return Reading(None, "none")
    parts = [p for p in _SPLIT.split(cleaned) if p]
    if len(parts) == 1 and _CODE_JOINED.match(cleaned.split("-")[-1]) and "-" in cleaned:
        parts = cleaned.split("-")  # codes joined by hyphens are a route too
    for part in reversed(parts):  # a route names where it ends last
        country = _country_of(part)
        if country:
            return Reading(country, "place")
    return Reading(None, "working" if _WORKING.search(cleaned) else "unclear")


def bound_for(text: str) -> str | None:
    return read(text).country


def summary(blips: list[Blip]) -> dict:
    """Ships per stated destination country, most first, and how many could not be read and why."""
    ships = [b for b in blips if b.domain == "ship"]
    counts: dict[str, int] = {}
    other = {"working": 0, "unclear": 0, "none": 0}
    for ship in ships:
        reading = read(ship.destination)
        if reading.country:
            counts[reading.country] = counts.get(reading.country, 0) + 1
        else:
            other[reading.kind] += 1
    rows = [{"country": code, "name": COUNTRIES[code][0], "ships": n, "lon": COUNTRIES[code][1][0],
             "lat": COUNTRIES[code][1][1]} for code, n in sorted(counts.items(), key=lambda kv: (-kv[1], kv[0]))]
    return {"ships": len(ships), "countries": rows, **other}
