// Command inventory-ecs models a game inventory as a tree of entities in a LAOT.
//
// Containment is the tree: a player holds a bag, the bag holds items. So "what is
// in this container" is a child ring walk, "move this item" is a single adoption,
// and "destroy this chest and everything in it" is one Delete.
package main

import (
	"fmt"
	"log"

	"github.com/soypat/geometry/ms2"
	"github.com/soypat/intrusive"
)

// ECS is our entity component system.
type ECS = intrusive.LAOT[Entity, Kind]
type Ref = intrusive.LAOTRef[Entity, Kind]
type Kind uint

//go:generate go tool stringer -linecomment -output=stringers.go -type=Kind,Rarity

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

func (q Rarity) ColorANSICode() (cc string) {
	switch q {
	case RarityStock:
		cc = "" // greyish
	case RarityCommon:
		cc = "" // white.
	case RarityUncommon:
		cc = "" // green
	case RarityRare:
		cc = "" // blue
	case RarityEpic:
		cc = "" // purple
	case RarityLegendary:
		cc = "" // orange
	case RarityMythic:
		cc = "" // gold
	default:
		cc = "" // unknown, set as red
	}
	return cc
}

type Entity struct {
	Name     string
	Position ms2.Vec
	Health   uint8
	Rarity   Rarity
	Quantity uint8 // 255 max item quantity.
}

func main() {
	var ecs ECS
	ecs.Reset(100) // A LAOT must be Reset before use.

	player := spawn(&ecs, KindPlayer, "player", 0)
	player.Value().Health = 100
	player.Value().Position = ms2.Vec{X: 3, Y: 4}

	bag := child(player, KindContainer, "bag", 0)
	sword := child(bag, KindItem, "sword", 1)
	child(bag, KindItem, "potion", 3)
	child(bag, KindItem, "rope", 1)

	chest := spawn(&ecs, KindContainer, "chest", 0)
	child(chest, KindItem, "gold", 120)

	fmt.Println("-- start")
	dump(player)
	dump(chest)

	// Moving one item moves exactly that item: its siblings stay in the bag. Sibling
	// links only ever connect entities that share a parent, so an adoption cannot
	// drag a run of them along by accident.
	chest.AdoptChild(sword)
	fmt.Println("\n-- sword moved to the chest")
	dump(player)
	dump(chest)

	// Emptying the bag is a different operation, and says so. It rewrites the parent
	// of every entity it moves, which is exactly why it is not spelled AdoptChild.
	chest.AdoptChildrenOf(bag)
	fmt.Println("\n-- bag emptied into the chest")
	dump(player)
	dump(chest)
	fmt.Printf("chest holds %d items totalling %d units\n", chest.NumChildren(), total(chest))

	// The body of an AllChildren loop may delete the entity it was handed.
	for item := range chest.AllChildren {
		if item.Value().Name == "potion" {
			item.Delete()
		}
	}
	fmt.Printf("\n-- potion drunk: %d entities live\n", ecs.Len())

	// Deleting a container takes everything inside it, in one pass. Nothing is
	// orphaned, and no slot is leaked.
	before := ecs.Len()
	chest.Delete()
	fmt.Printf("-- chest destroyed: %d entities freed, %d live\n", before-ecs.Len(), ecs.Len())

	// A new run reuses the arena without allocating. Every handle from the previous
	// run goes stale: it resolves to the null sink rather than naming whichever
	// entity happens to land in its slot next.
	ecs.Clear()
	fmt.Printf("\n-- new run: %d live, capacity %d still reserved\n", ecs.Len(), ecs.Cap())

	newPlayer := spawn(&ecs, KindPlayer, "player2", 0)
	fmt.Printf("player handle from the last run: IsNull=%v\n", player.IsNull())
	fmt.Printf("its old slot now holds %q, and the stale handle cannot reach it\n", newPlayer.Value().Name)

	if err := ecs.Check(); err != nil {
		log.Fatal("invariant violated: ", err)
	}
}

// spawn creates a root entity. Checking the ref is the caller's job: a full LAOT
// hands back the null ref rather than panicking.
func spawn(ecs *ECS, k Kind, name string, qty uint8) Ref {
	return set(ecs.New(k), name, qty)
}

func child(parent Ref, k Kind, name string, qty uint8) Ref {
	return set(parent.NewChild(k), name, qty)
}

func set(ref Ref, name string, qty uint8) Ref {
	if ref.IsNull() {
		log.Fatalf("out of entities spawning %q", name)
	}
	*ref.Value() = Entity{Name: name, Quantity: qty}
	return ref
}

// total sums the quantity held directly in a container.
func total(container Ref) int {
	sum := 0
	for item := range container.AllChildren {
		sum += int(item.Value().Quantity)
	}
	return sum
}

func dump(ref Ref) { dumpAt(ref, 0) }

func dumpAt(ref Ref, depth int) {
	if ref.IsNull() {
		return
	}
	e := ref.Value()
	fmt.Printf("%*s%s %s", depth*2, "", ref.Kind(), e.Name)
	if e.Quantity > 1 {
		fmt.Printf(" x%d", e.Quantity)
	}
	fmt.Println()
	for c := range ref.AllChildren {
		dumpAt(c, depth+1)
	}
}

func (k Kind) String() string {
	switch k {
	case KindPlayer:
		return "[player]"
	case KindContainer:
		return "[container]"
	case KindItem:
		return "[item]"
	}
	return "[none]"
}
