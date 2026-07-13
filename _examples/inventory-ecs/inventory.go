package main

import (
	"github.com/soypat/geometry/ms2"
	"github.com/soypat/intrusive"
)

// ECS is our entity component system.
type ECS = intrusive.LAOT[Entity, Kind]
type Kind uint

const (
	_ Kind = iota
	KindPlayer
	KindItem
)

type Entity struct {
	Position ms2.Vec
	Health   uint8

	Quantity uint8 // 255 max item quantity.
}

func main() {
	var ecs ECS
	ecs.Reset()
}
