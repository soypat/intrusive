// Command inventory-ecs models a game inventory as a tree of entities in a LAOT.
//
// Containment is the tree: a player holds a satchel, the satchel holds items. So "what is
// in this container" is a child ring walk, "move this item" is a single adoption,
// and "destroy this chest and everything in it" is one delete.
//
// Nothing below touches the LAOT directly. [World] and [Ent] in ent.go are the
// whole surface, and every verb on them returns another Ent, so a chain against a
// full world or a lookup that misses degrades to the null Ent rather than blowing
// up. See ent.go.
package main

import (
	"fmt"
	"log"

	"github.com/soypat/geometry/ms2"
)

func main() {
	var w World
	w.Allocate(100) // A world needs memory before use.

	player := w.NewPlayer("hero").Update(func(e *Entity) {
		e.Health = 100
		e.Position = ms2.Vec{X: 3, Y: 4}
	})
	satchel := w.NewContainer("satchel")
	sword := w.NewItem("longsword").Rare(RarityUncommon)
	player.Add(satchel)

	satchel.Add(sword)
	satchel.Add(w.NewItem("potion").Stack(3).Rare(RarityRare))
	satchel.Add(w.NewItem("rope").Rare(RarityCommon))

	chest := w.NewContainer("chest")
	chest.Add(w.NewItem("gold").Stack(120))
	chest.Add(w.NewItem("lich crown").Rare(RarityLegendary))
	chest.Add(w.NewItem("twine").Rare(RarityCommon))

	fmt.Println("-- start")
	player.Dump()
	chest.Dump()

	// Moving one item moves exactly that item: its siblings stay in the satchel. Sibling
	// links only ever connect entities that share a holder, so a move cannot drag a
	// run of them along by accident.
	sword.MoveTo(chest)
	fmt.Println("\n-- sword moved to the chest")
	player.Dump()
	chest.Dump()

	// Emptying the satchel is a different operation, and says so. It rewrites the holder
	// of every entity it moves, which is exactly why it is not spelled MoveTo.
	satchel.EmptyInto(chest)
	fmt.Println("\n-- satchel emptied into the chest")
	player.Dump()
	chest.Dump()
	fmt.Printf("chest holds %d items totalling %d units\n", chest.NumContained(), chest.Total())

	// A miss yields the null Ent, so Find needs no error to ignore: it just chains.
	chest.Find("potion").Destroy()
	fmt.Printf("\n-- potion drunk: %d entities live\n", w.Len())

	// Dropping the junk on the floor. The loop body may unlink the entity it holds,
	// and a dropped entity is still alive -- it just belongs to nobody now.
	for it := range chest.Items {
		if it.Rarity() == RarityCommon {
			it.Drop()
		}
	}
	fmt.Printf("-- junk dropped: chest holds %d, world still has %d entities\n", chest.NumContained(), w.Len())

	// Destroying a container takes everything inside it, in one pass. Nothing is
	// orphaned, and no slot is leaked.
	before := w.Len()
	chest.Destroy()
	fmt.Printf("-- chest destroyed: %d entities freed, %d live\n", before-w.Len(), w.Len())

	// Nothing here panics and nothing here happens. A null Ent absorbs the whole
	// chain, which is what lets every verb above skip its error check.
	ghost := chest.Find("banana") // chest is itself destroyed by now, so doubly null.
	ghost.Rare(RarityMythic).Stack(99).MoveTo(satchel)
	fmt.Printf("\n-- ghost: IsNull=%v, and the world is untouched at %d entities\n", ghost.IsNull(), w.Len())

	// A new run reuses the arena without allocating. Every handle from the previous
	// run goes stale: it resolves to the null sink rather than naming whichever
	// entity happens to land in its slot next.
	w.Clear()
	fmt.Printf("\n-- new run: %d live, capacity %d still reserved\n", w.Len(), w.Cap())

	newPlayer := w.NewPlayer("hero2")
	fmt.Printf("player handle from the last run: IsNull=%v\n", player.IsNull())
	fmt.Printf("its old slot now holds %q, and the stale handle cannot reach it\n", newPlayer.Name())

	if err := w.Check(); err != nil {
		log.Fatal("invariant violated: ", err)
	}
}
