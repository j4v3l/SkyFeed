"""Build SkyFeed's offline public-airport subset from an OurAirports CSV dump."""

import csv
import hashlib
import math
from pathlib import Path
import re
import sys
import unicodedata


# Airport authority names may be newer than the source snapshot.
OFFICIAL_NAMES = {"KOKC": "OKC Will Rogers International Airport"}  # https://flyokc.com/


def compact(value):
    return " ".join(value.split())


def build(path):
    rows = {}
    with path.open(encoding="utf-8-sig", newline="") as fp:
        for item in csv.DictReader(fp):
            code = item["icao_code"]
            if not (item["type"] in ("medium_airport", "large_airport")
                    and item["scheduled_service"] == "yes"
                    and re.fullmatch("[A-Z]{4}", code)):
                continue
            lat, lon = float(item["latitude_deg"]), float(item["longitude_deg"])
            if (code in rows or not -90 <= lat <= 90 or not -180 <= lon <= 180
                    or (lat, lon) == (0, 0)):
                raise ValueError(f"Invalid or duplicate reference for {code}")
            iata, country = item["iata_code"], item["iso_country"]
            if not re.fullmatch("[A-Z]{3}|", iata) or not re.fullmatch("[A-Z]{2}", country):
                raise ValueError(f"Invalid airport codes for {code}")
            elevation = item["elevation_ft"]
            if elevation and not math.isfinite(float(elevation)):
                raise ValueError(f"Invalid elevation for {code}")
            city = compact(item["municipality"])
            name = OFFICIAL_NAMES.get(code, compact(item["name"]))
            names = f"{city} {name}"
            alias = "".join(c for c in unicodedata.normalize("NFD", names) if not unicodedata.combining(c))
            rows[code] = (code, iata, country, city, name, f"{lat:.6f}", f"{lon:.6f}", elevation,
                          alias if alias != names else "")
    if len(rows) < 2500:
        raise ValueError("Input appears incomplete")
    dest = Path(__file__).resolve().parents[1] / "internal/airports/catalog.csv"
    with dest.open("w", encoding="utf-8", newline="") as fp:
        writer = csv.writer(fp, lineterminator="\n")
        writer.writerows(rows[code] for code in sorted(rows))
    print(len(rows), "airports, input SHA-256", hashlib.sha256(path.read_bytes()).hexdigest())


if __name__ == "__main__":
    build(Path(sys.argv[1]))
