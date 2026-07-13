package main

import "github.com/soypat/geometry/ms2"

//go:generate go tool stringer -linecomment -output=stringers.go -type=Kind,Rarity

type Kind uint

const (
	_             Kind = iota // The zero kind marks a free slot, so it can never name a live entity.
	KindPlayer                // player
	KindContainer             // container
	KindItem                  // item
)

type Rarity uint8

const (
	RarityStock     Rarity = iota // stock
	RarityCommon                  // common
	RarityUncommon                // uncommon
	RarityRare                    // rare
	RarityEpic                    // epic
	RarityLegendary               // legendary
	RarityMythic                  // mythic
)

// Entity is the data an entity carries. The tree it sits in lives in the LAOT, not
// here: nothing in this struct points at another entity.
type Entity struct {
	Name     string
	Position ms2.Vec
	Health   uint8
	Rarity   Rarity
	Quantity uint8 // 255 max item quantity.
}

// ansiReset ends a color run. Anything opened by [Rarity.ColorANSICode] must be
// closed with it, or the color bleeds into the rest of the terminal.
const ansiReset = "\x1b[0m"

func (q Rarity) ColorANSICode() (cc string) {
	switch q {
	case RarityStock:
		cc = "" // no coloring
	case RarityCommon:
		cc = "\x1b[90m" // grey.
	case RarityUncommon:
		cc = "\x1b[32m" // green
	case RarityRare:
		cc = "\x1b[34m" // blue
	case RarityEpic:
		cc = "\x1b[35m" // purple
	case RarityLegendary:
		cc = "\x1b[38;5;208m" // orange
	case RarityMythic:
		cc = "\x1b[38;5;220m" // gold
	default:
		cc = "\x1b[31m" // unknown, set as red. clearly expose bugs.
	}
	return cc
}

// Colorize wraps s in the rarity's color. Stock rarity is left alone, so plain
// entities emit no escape codes at all.
func (q Rarity) Colorize(s string) string {
	cc := q.ColorANSICode()
	if cc == "" {
		return s
	}
	return cc + s + ansiReset
}
