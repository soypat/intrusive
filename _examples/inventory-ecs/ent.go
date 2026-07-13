package main

import (
	"fmt"

	"github.com/soypat/intrusive"
)

// ECS is our entity component system: one flat array of entities, with containment
// expressed as the tree between them.
type ECS = intrusive.LAOT[Entity, Kind]
type Ref = intrusive.LAOTRef[Entity, Kind]

// World owns the arena. It holds the LAOT in a named field rather than embedding
// it, so no raw ref and no raw LAOT method reaches the rest of the program: the
// only handle in this package is [Ent].
type World struct {
	ecs ECS
}

func (w *World) Reset(maxEntities int) { w.ecs.Reset(maxEntities) }
func (w *World) Clear()                { w.ecs.Clear() }
func (w *World) Len() int              { return w.ecs.Len() }
func (w *World) Cap() int              { return w.ecs.Cap() }
func (w *World) Check() error          { return w.ecs.Check() }

func (w *World) NewPlayer(name string) Ent    { return w.spawn(KindPlayer, name) }
func (w *World) NewContainer(name string) Ent { return w.spawn(KindContainer, name) }
func (w *World) NewItem(name string) Ent      { return w.spawn(KindItem, name) }

// spawn creates a rootless entity. A full world yields the null Ent rather than
// failing: see the note on [Ent].
func (w *World) spawn(k Kind, name string) Ent {
	return Ent{w.ecs.New(k).Set(Entity{Name: name, Quantity: 1})}
}

// Ent is a handle to an entity.
//
// It is safe to keep chaining on a null Ent. Every verb below resolves through the
// LAOT's null sink, so a chain against a full or reset world degrades to a null
// handle instead of panicking partway down it, and a lookup that misses flows
// straight into the next verb and does nothing. Check once, at the end -- not at
// every link.
type Ent struct {
	ref Ref
}

func (e Ent) Add(child Ent) {
	e.ref.AdoptChild(child.ref)
}
func (e Ent) IsNull() bool   { return e.ref.IsNull() }
func (e Ent) IsValid() bool  { return e.ref.IsValid() }
func (e Ent) Kind() Kind     { return e.ref.Kind() }
func (e Ent) Name() string   { return e.ref.Value().Name }
func (e Ent) Qty() uint8     { return e.ref.Value().Quantity }
func (e Ent) Rarity() Rarity { return e.ref.Value().Rarity }

// Data is the escape hatch down to the entity itself, for the fields with no verb.
func (e Ent) Data() *Entity { return e.ref.Value() }

// Spawning hangs off the parent and returns the child, so setters chain onto the
// new entity. Keep the parent in a variable and there is never a need to pop back
// up the tree.

// Setters are named so they do not collide with their getters: Rare sets, Rarity
// reads; Stack sets, Qty reads.

func (e Ent) Rare(q Rarity) Ent { return e.Update(func(v *Entity) { v.Rarity = q }) }
func (e Ent) Stack(n uint8) Ent { return e.Update(func(v *Entity) { v.Quantity = n }) }

// Update covers everything without a dedicated verb -- health, position -- and keeps
// the chain going while it does.
func (e Ent) Update(f func(*Entity)) Ent { return Ent{e.ref.Update(f)} }

// Actions. Each is a structural operation on the tree, said in the language of the
// game.

// MoveTo moves this entity into dst. It moves exactly this one: its siblings stay
// where they are, because sibling links only ever connect entities that share a
// holder. Returns the null Ent if the move is refused -- moving a container into
// something it already contains, for instance.
func (e Ent) MoveTo(dst Ent) Ent { return Ent{dst.ref.AdoptChild(e.ref)} }

// EmptyInto tips everything this entity holds into dst, in order, leaving it empty.
// It rewrites the holder of every entity it moves, which is why it is a different
// operation from moving them one at a time.
func (e Ent) EmptyInto(dst Ent) { dst.ref.AdoptChildrenOf(e.ref) }

// Drop takes this entity out of whatever holds it. Unlike [Ent.Destroy] it stays
// alive, keeps everything it holds, and simply belongs to nobody -- it is on the
// floor.
func (e Ent) Drop() Ent { e.ref.Orphan(); return e }

// Destroy removes this entity and everything inside it, freeing every slot in one
// pass. Nothing is orphaned and nothing leaks.
func (e Ent) Destroy() { e.ref.Delete() }

// Holder returns whatever holds this entity, or the null Ent if nothing does.
func (e Ent) Holder() Ent { return Ent{e.ref.Parent()} }

// NumContained returns how many entities this one holds directly.
func (e Ent) NumContained() int { return e.ref.NumChildren() }

// Items iterates what this entity holds directly. The body may drop or destroy the
// entity it was handed.
func (e Ent) Items(yield func(Ent) bool) {
	for c := range e.ref.AllChildren {
		if !yield(Ent{c}) {
			return
		}
	}
}

// Total sums the quantity held directly by this entity.
func (e Ent) Total() int {
	sum := 0
	for it := range e.Items {
		sum += int(it.Qty())
	}
	return sum
}

// Find returns the first entity held directly by this one with the given name, or
// the null Ent if there is none. The null Ent is the point: a miss chains onward
// into the next verb and does nothing, so a lookup needs no error to ignore.
func (e Ent) Find(name string) Ent {
	for it := range e.Items {
		if it.Name() == name {
			return it
		}
	}
	return Ent{e.ref.Null()} // Bound to the same world, so the chain sinks into its slot 0.
}

// String renders one entity, colored by its rarity.
func (e Ent) String() string {
	if e.IsNull() {
		return "[null]"
	}
	v := e.Data()
	s := fmt.Sprintf("[%s] %s", e.Kind(), v.Rarity.Colorize(v.Name))
	if v.Quantity > 1 {
		s += fmt.Sprintf(" x%d", v.Quantity)
	}
	if v.Rarity != RarityStock {
		s += fmt.Sprintf(" (%s)", v.Rarity.Colorize(v.Rarity.String()))
	}
	return s
}

// Dump prints this entity and everything below it.
func (e Ent) Dump() { e.dumpAt(0) }

func (e Ent) dumpAt(depth int) {
	if e.IsNull() {
		return
	}
	fmt.Printf("%*s%s\n", depth*2, "", e)
	for it := range e.Items {
		it.dumpAt(depth + 1)
	}
}
