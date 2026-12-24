package config

// Chassis describes the enclosure the drawing in the UI should show. Every model
// renders differently, so the artwork is generated from this block instead of being
// hard-coded to the reference box. Lengths are millimetres measured on the real case.
type Chassis struct {
	Model string `json:"model,omitempty"`
	// Plate is the text stamped on the lid plaque; empty leaves the plaque blank.
	Plate string `json:"plate,omitempty"`
	// WidthMm is the front width, DepthMm the front-to-back length, HeightMm the
	// body height excluding rubber feet. CornerMm is the plan-view radius of the
	// four vertical edges — each corner is a quarter cylinder; lid and base are
	// flat and meet the side walls on a hard edge.
	WidthMm  float64 `json:"widthMm,omitempty"`
	DepthMm  float64 `json:"depthMm,omitempty"`
	HeightMm float64 `json:"heightMm,omitempty"`
	CornerMm float64 `json:"cornerMm,omitempty"`
	// Louvres is the number of lid vent rows on each side of the plaque.
	Louvres int           `json:"louvres,omitempty"`
	Front   ChassisFace   `json:"front,omitempty"`
	Rear    ChassisFace   `json:"rear,omitempty"`
	Sides   []ChassisSide `json:"sides,omitempty"`
	// Cooling picks what sits under the lid: "blower" (fan plus heatsink),
	// "axial" (the legacy spinning rotor) or "none".
	Cooling string `json:"cooling,omitempty"`
}

// ChassisFace is one end panel. Ports are positioned from the left edge as the
// panel is seen by someone standing in front of it, and from the top edge down.
type ChassisFace struct {
	Ports []ChassisPort `json:"ports,omitempty"`
}

// ChassisPort is a single connector or lamp on a panel.
type ChassisPort struct {
	// ID matches the telemetry port id ("ETH0") or names a front connector ("USB 3.0 #2").
	ID string `json:"id"`
	// Kind selects the glyph: power, hdd, mic, usb3, usb2, rj45, dp, hdmi, dc, reset, jack, tf, console, sim.
	Kind string `json:"kind"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	// Label overrides the caption printed under the glyph; "-" hides it.
	Label string `json:"label,omitempty"`
	// Rotate turns the glyph 180 degrees, for connectors mounted upside down.
	Rotate bool `json:"rotate,omitempty"`
}

// ChassisSide describes what the drawing carves into a long side.
type ChassisSide struct {
	// Side is "left" or "right" as seen from the front.
	Side string `json:"side"`
	// Features are listed front to back along the panel.
	Features []ChassisSideFeature `json:"features,omitempty"`
}

// ChassisSideFeature is one opening on a side panel.
type ChassisSideFeature struct {
	Kind string `json:"kind"`
	// At is the centre position as a fraction of the panel length (0 front, 1 rear).
	At float64 `json:"at"`
	// Count is how many vent slots a louvre block holds; 0 uses the drawing default.
	Count int `json:"count,omitempty"`
}

// Dimensions returns the box size with the reference defaults filled in, so a
// partially written block still renders sensibly.
func (c *Chassis) Dimensions() (w, d, h, corner float64) {
	w, d, h, corner = c.WidthMm, c.DepthMm, c.HeightMm, c.CornerMm
	if w <= 0 {
		w = 136
	}
	if d <= 0 {
		d = w * 0.89
	}
	if h <= 0 {
		h = w * 0.257
	}
	if corner <= 0 {
		corner = w * 0.10
	}
	return w, d, h, corner
}
