package render

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/j4v3l/SkyFeed/internal/domain"
)

const (
	mapWidth  = 920
	mapHeight = 700
	mapRadius = 296
	cx        = mapWidth / 2
	cy        = mapHeight / 2
)

var (
	radarWhite  = color.RGBA{222, 242, 255, 255}
	radarBlue   = color.RGBA{136, 179, 207, 255}
	radarTeal   = color.RGBA{76, 248, 204, 255}
	radarGround = color.RGBA{255, 192, 98, 255}
	radarAlert  = color.RGBA{255, 106, 132, 255}
	radarInk    = color.RGBA{9, 24, 43, 255}
	radarGrid   = sync.OnceValue(newRadarGrid)
)

func blend(c *image.RGBA, x, y int, ink color.RGBA, weight float64) {
	if weight <= 0 {
		return
	}
	if weight >= 1 {
		c.SetRGBA(x, y, ink)
		return
	}
	from := c.RGBAAt(x, y)
	inv := 1 - weight
	c.SetRGBA(x, y, color.RGBA{
		uint8(float64(ink.R)*weight + float64(from.R)*inv),
		uint8(float64(ink.G)*weight + float64(from.G)*inv),
		uint8(float64(ink.B)*weight + float64(from.B)*inv), 255,
	})
}

// Thin anti-aliased strokes, including the rotating heading ticks.
func stroke(c *image.RGBA, x0, y0, x1, y1 int, ink color.RGBA, width float64) {
	dx, dy := float64(x1-x0), float64(y1-y0)
	length2 := max(1, dx*dx+dy*dy)
	pad := int(width) + 1
	for y := min(y0, y1) - pad; y <= max(y0, y1)+pad; y++ {
		for x := min(x0, x1) - pad; x <= max(x0, x1)+pad; x++ {
			px, py := float64(x-x0), float64(y-y0)
			t := min(1, max(0, (px*dx+py*dy)/length2))
			blend(c, x, y, ink, width/2+.5-math.Hypot(px-dx*t, py-dy*t))
		}
	}
}

func scopePoint(bearing, frac float64) image.Point {
	angle := bearing * math.Pi / 180
	return image.Pt(cx+int(math.Round(math.Sin(angle)*mapRadius*frac)), cy-int(math.Round(math.Cos(angle)*mapRadius*frac)))
}

func newRadarGrid() *image.RGBA {
	c := image.NewRGBA(image.Rect(0, 0, mapWidth, mapHeight))
	grid := color.RGBA{44, 96, 120, 255}
	for y := range mapHeight {
		for x := range mapWidth {
			dx, dy := x-cx, y-cy
			r := math.Hypot(float64(dx), float64(dy))
			glow := max(0, 1-r/480)
			c.SetRGBA(x, y, color.RGBA{7 + uint8(6*glow), 16 + uint8(22*glow), 31 + uint8(30*glow), 255})
			if dx%37 == 0 || dy%37 == 0 {
				blend(c, x, y, grid, .16)
			}
			if r <= mapRadius {
				if dx == 0 || dy == 0 {
					blend(c, x, y, grid, .95)
				}
				if (dx == dy || dx == -dy) && (x/5)%2 == 0 {
					blend(c, x, y, grid, .6)
				}
				ring := math.Abs(math.Remainder(r, mapRadius/4))
				blend(c, x, y, grid, 1.2-ring)
			}
			blend(c, x, y, color.RGBA{62, 159, 167, 255}, 1.55-math.Abs(r-mapRadius))
		}
	}
	for deg := 0; deg < 360; deg += 5 {
		width, into, ink := 1.3, .985, grid
		if deg%15 == 0 {
			width, into, ink = 1.8, .966, radarBlue
		}
		if deg%90 == 0 {
			width, into, ink = 3, .946, radarTeal
		}
		a, b := scopePoint(float64(deg), into), scopePoint(float64(deg), 1.002)
		stroke(c, a.X, a.Y, b.X, b.Y, ink, width)
	}
	for i, name := range []string{"N", "E", "S", "W"} {
		p := scopePoint(float64(i*90), 1.092)
		ink := radarBlue
		if i == 0 {
			ink = radarTeal
		}
		drawLabel(c, p.X-8, p.Y-10, 3, name, ink)
	}
	drawLabel(c, 30, 30, 2, "AIRPORT", radarBlue)
	drawLabel(c, mapWidth-30-labelWidth("RANGE", 2), 30, 2, "RANGE", radarBlue)
	for i, key := range []struct {
		name string
		ink  color.RGBA
	}{{"FLIGHT", radarTeal}, {"GROUND", radarGround}, {"ALERT", radarAlert}} {
		y := 596 + 26*i
		stroke(c, 32, y+7, 43, y+7, key.ink, 6)
		drawLabel(c, 56, y, 2, key.name, radarWhite)
	}
	// Public airport marker. No receiver coordinates enter the canvas.
	for i := 0; i < 4; i++ {
		a, b := scopePoint(float64(i*90), .044), scopePoint(float64(i*90+90), .044)
		stroke(c, a.X, a.Y, b.X, b.Y, radarWhite, 2)
	}
	stroke(c, cx, cy, cx, cy, radarWhite, 6)
	return c
}

type scopeTarget struct {
	point    image.Point
	aircraft domain.Aircraft
	ink      color.RGBA
}

// A one-decimal label would put the 25 NM map's first ring at 6.2 NM
// and round the 1 NM map's quarter-mile ring to 0.2 NM.
func ringStep(radius float64, units domain.UnitSystem) string {
	step, suffix := radius/4, " NM"
	switch unitsFor(units).system {
	case domain.UnitsMetric:
		step, suffix = step*1.852, " KM"
	case domain.UnitsImperial:
		step, suffix = step*nauticalMilesToStatuteMiles, " MI"
	}
	return strconv.FormatFloat(math.Round(step*100)/100, 'f', -1, 64) + suffix
}

// RadarMap accepts only public-airport-relative distance and bearing for
// plotting. Callers provide nearest-first recent observations.
func RadarMap(airport string, radius float64, aircraft []domain.Aircraft, units domain.UnitSystem) ([]byte, error) {
	base := radarGrid()
	c := image.NewRGBA(base.Bounds())
	copy(c.Pix, base.Pix)
	drawLabel(c, 30, 56, 4, radarLabel(airport, 4), radarWhite)
	rangeLabel := strings.ToUpper(distance(radius, units))
	drawLabel(c, mapWidth-30-labelWidth(rangeLabel, 3), 56, 3, rangeLabel, radarWhite)
	ringLabel := ringStep(radius, units)
	drawLabel(c, mapWidth-30-labelWidth("RING STEP", 2), 607, 2, "RING STEP", radarBlue)
	drawLabel(c, mapWidth-30-labelWidth(ringLabel, 3), 636, 3, ringLabel, radarWhite)

	occupied := []image.Rectangle{
		image.Rect(0, 0, 175, 105), image.Rect(mapWidth-215, 0, mapWidth, 105),
		image.Rect(0, 566, 166, mapHeight), image.Rect(mapWidth-215, 585, mapWidth, mapHeight),
		image.Rect(cx-24, cy-24, cx+24, cy+24),
	}
	for deg := 0; deg < 360; deg += 90 {
		p := scopePoint(float64(deg), 1.092)
		occupied = append(occupied, image.Rect(p.X-18, p.Y-18, p.X+18, p.Y+18))
	}
	targets := make([]scopeTarget, 0, min(len(aircraft), RadarLimit))
	for _, a := range aircraft[:min(len(aircraft), RadarLimit)] {
		if !a.HasDistance || !(a.DistanceNM >= 0 && a.DistanceNM <= radius && radius > 0) || math.IsNaN(a.BearingDegrees) || math.IsInf(a.BearingDegrees, 0) {
			continue
		}
		p := scopePoint(a.BearingDegrees, a.DistanceNM/radius)
		ink := radarTeal
		if a.OnGround {
			ink = radarGround
		}
		if domain.EmergencyActive(a) {
			ink = radarAlert
		}
		targets = append(targets, scopeTarget{p, a, ink})
		occupied = append(occupied, image.Rect(p.X-18, p.Y-18, p.X+18, p.Y+18))
	}
	// Reserve all symbols before placing labels. Avoid hiding an unlabelled
	// flight behind the callsign of a closer neighbour.
	drawn := 0
	for _, t := range targets {
		if drawn >= 7 {
			break
		}
		if rect := t.callout(c, occupied, units); !rect.Empty() {
			occupied = append(occupied, rect.Inset(-6))
			drawn++
		}
	}
	for i := len(targets) - 1; i >= 0; i-- {
		targets[i].symbol(c)
	}
	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, c); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (t scopeTarget) callout(c *image.RGBA, occupied []image.Rectangle, units domain.UnitSystem) image.Rectangle {
	a, p := t.aircraft, t.point
	label := radarLabel(firstNonEmpty(a.Callsign, a.Registration, a.ICAO), 8)
	if label == "" {
		return image.Rectangle{}
	}
	alt := ""
	if a.OnGround {
		alt = "GROUND"
	} else if a.HasAltitude {
		alt = strings.ToUpper(strings.ReplaceAll(unitsFor(units).altitudeFeet(a.AltitudeFeet), ",", ""))
	}
	w, h := max(labelWidth(label, 3), labelWidth(alt, 2))+22, 37
	if alt != "" {
		h += 22
	}
	for _, d := range []image.Point{{1, -1}, {-1, -1}, {1, 1}, {-1, 1}, {1, 0}, {-1, 0}} {
		x, y := p.X+27, p.Y-h/2+d.Y*(h/2+20)
		if d.X < 0 {
			x = p.X - 27 - w
		}
		r := image.Rect(x, y, x+w, y+h)
		if !r.In(c.Bounds().Inset(14)) {
			continue
		}
		clear := true
		for _, used := range occupied {
			if used.Overlaps(r) {
				clear = false
				break
			}
		}
		if !clear {
			continue
		}
		end := max(y+8, min(y+h-8, p.Y))
		stroke(c, p.X, p.Y, max(x, min(x+w, p.X)), end, radarBlue, 1.3)
		draw.Draw(c, r, image.NewUniform(radarInk), image.Point{}, draw.Src)
		draw.Draw(c, image.Rect(x, y, x+3, y+h), image.NewUniform(t.ink), image.Point{}, draw.Src)
		drawLabel(c, x+12, y+8, 3, label, radarWhite)
		if alt != "" {
			drawLabel(c, x+12, y+36, 2, alt, radarBlue)
		}
		return r
	}
	return image.Rectangle{}
}

// Draw a heading-aligned plane only when a track is known. Dots have no
// implied heading, and square markers distinguish ground traffic.
func (t scopeTarget) symbol(c *image.RGBA) {
	p, a := t.point, t.aircraft
	for dy := -25; dy <= 25; dy++ {
		for dx := -25; dx <= 25; dx++ {
			r := math.Hypot(float64(dx), float64(dy))
			blend(c, p.X+dx, p.Y+dy, t.ink, max(0, 1-r/25)*.31)
		}
	}
	if a.OnGround {
		draw.Draw(c, image.Rect(p.X-7, p.Y-7, p.X+7, p.Y+7), image.NewUniform(t.ink), image.Point{}, draw.Src)
		return
	}
	if !a.HasTrack || math.IsNaN(a.TrackDegrees) || math.IsInf(a.TrackDegrees, 0) {
		stroke(c, p.X, p.Y, p.X, p.Y, t.ink, 16)
		stroke(c, p.X, p.Y, p.X, p.Y, radarInk, 7)
		return
	}
	s, co := math.Sincos(a.TrackDegrees * math.Pi / 180)
	point := func(x, y float64) (int, int) {
		return p.X + int(math.Round(x*co-y*s)), p.Y + int(math.Round(x*s+y*co))
	}
	for _, segment := range [][5]float64{{0, -15, 0, 14, 5.6}, {0, -5, 15, 4, 4.5}, {0, -5, -15, 4, 4.5}, {0, 10, 6, 14, 3.7}, {0, 10, -6, 14, 3.7}} {
		x0, y0 := point(segment[0], segment[1])
		x1, y1 := point(segment[2], segment[3])
		stroke(c, x0, y0, x1, y1, t.ink, segment[4])
	}
}
