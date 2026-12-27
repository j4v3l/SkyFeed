# Public airport catalog

This subset of the [OurAirports public-domain data](https://ourairports.com/data/)
was built from the December 26, 2026 dump. It includes 3,258 medium and large
airports offering scheduled service with a four-letter ICAO code. It omits
small airfields, private strips, seaplane bases, heliports and closed airports.
The generator uses [the airport authority’s current name](https://flyokc.com/) for KOKC.
The data is approximate and unsuitable for navigation.

The columns in order are ICAO, IATA, ISO country, municipality, name,
public latitude, public longitude, elevation in feet and an optional search
alias with combining accents removed. The input SHA-256
is `ed64faa610eb4897fc6f0a2cd4b825221d78147a727b8c71f0d3c784132e9024`.

To refresh, download the [CSV dump](https://davidmegginson.github.io/ourairports-data/airports.csv)
and run `python3 scripts/airport-catalog.py /path/to/airports.csv`. Review
the diff, update this note and run `go test ./internal/airports`.
The bot uses only the embedded copy at runtime.
