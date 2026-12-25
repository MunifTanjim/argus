package vterm

import (
	"encoding/json"
	"errors"
	"sync"

	"go.mitchellh.com/libghostty"
)

// field is one bit field of a packed cell.
type field struct{ lsb, width uint }

func (f field) get(v uint64) uint64 { return v >> f.lsb & (1<<f.width - 1) }

// cellLayout is where each field of a packed cell (GhosttyCell) is. The
// layout is not ABI-stable, so it comes from libghostty at run time.
type cellLayout struct {
	tag, codepoint, palette, r, g, b, styleID, wide, hyperlink field
}

var (
	layoutOnce sync.Once
	layout     cellLayout
	layoutErr  error
)

// cells returns the packed cell layout of the linked libghostty.
func cells() (cellLayout, error) {
	layoutOnce.Do(func() { layout, layoutErr = parseCellLayout(libghostty.TypeJSON()) })
	return layout, layoutErr
}

type jsonField struct {
	LSB   *uint                `json:"lsb"`
	Width uint                 `json:"width"`
	Bits  map[string]jsonField `json:"bits"`
	Arms  map[string]jsonField `json:"arms"`
}

func parseCellLayout(typeJSON string) (cellLayout, error) {
	var doc struct {
		Types map[string]struct {
			Kind       string               `json:"kind"`
			Underlying string               `json:"underlying"`
			Bits       map[string]jsonField `json:"bits"`
		} `json:"types"`
	}
	if err := json.Unmarshal([]byte(typeJSON), &doc); err != nil {
		return cellLayout{}, err
	}
	cell, ok := doc.Types["GhosttyCell"]
	if !ok || cell.Kind != "packed" || cell.Underlying != "u64" {
		return cellLayout{}, errors.New("vterm: libghostty has no packed u64 GhosttyCell")
	}
	var bad bool
	at := func(base uint, f jsonField) field {
		if f.LSB == nil || f.Width == 0 {
			bad = true
			return field{}
		}
		return field{lsb: base + *f.LSB, width: f.Width}
	}
	content := at(0, cell.Bits["content"])
	arm := func(name, bit string) field { return at(content.lsb, cell.Bits["content"].Arms[name].Bits[bit]) }
	l := cellLayout{
		tag:       at(0, cell.Bits["content_tag"]),
		codepoint: arm("CODEPOINT", "codepoint"),
		palette:   arm("BG_COLOR_PALETTE", "index"),
		r:         arm("BG_COLOR_RGB", "r"),
		g:         arm("BG_COLOR_RGB", "g"),
		b:         arm("BG_COLOR_RGB", "b"),
		styleID:   at(0, cell.Bits["style_id"]),
		wide:      at(0, cell.Bits["wide"]),
		hyperlink: at(0, cell.Bits["hyperlink"]),
	}
	if bad || arm("CODEPOINT_GRAPHEME", "codepoint") != l.codepoint {
		return cellLayout{}, errors.New("vterm: unexpected GhosttyCell layout")
	}
	return l, nil
}
