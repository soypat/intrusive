package intrusive

import (
	"errors"
	"fmt"
)

// Check walks the entire LAOT and verifies every structural invariant. It is the
// executable form of this package's contract: each error below corresponds to a
// state the rest of the code exists to make unreachable.
//
// It is O(n) and intended for tests, fuzzing, and debug builds. Nothing in the
// normal API calls it.
func (laot *LAOT[T, K]) Check() error {
	if len(laot.arrthings) == 0 {
		if laot.nlive != 0 || laot.freeHead != 0 || laot.lastAssignedSlot != 0 {
			return errors.New("empty LAOT has non-zero bookkeeping")
		}
		return nil
	}
	if laot.arrthings[0].gen != 0 {
		return errors.New("null sink generation was bumped: every null handle is now stale")
	}
	if int(laot.lastAssignedSlot) >= len(laot.arrthings) {
		return fmt.Errorf("high water mark %d out of range for %d slots", laot.lastAssignedSlot, len(laot.arrthings))
	}

	high := laot.lastAssignedSlot
	inRange := func(i thingidx) bool { return i <= high }

	// childOf[i] records the parent whose child ring i was found in, so that a
	// node appearing in two rings at once is caught rather than silently owned twice.
	childOf := make([]thingidx, high+1)

	nlive := 0
	for i := thingidx(1); i <= high; i++ {
		if !laot.alive(i) {
			continue
		}
		nlive++
		t := laot.thing(i)

		// A live thing is never outside a ring: solitary is a ring of one, so a
		// zero sibling link is corruption by definition.
		if t.NextSibling == 0 || t.PrevSibling == 0 {
			return fmt.Errorf("thing %d: zero sibling link (Next=%d Prev=%d); live things are always in a ring", i, t.NextSibling, t.PrevSibling)
		}
		if !inRange(t.NextSibling) || !inRange(t.PrevSibling) || !inRange(t.Parent) || !inRange(t.FirstChild) {
			return fmt.Errorf("thing %d: link out of range (Parent=%d Next=%d Prev=%d FirstChild=%d, high=%d)", i, t.Parent, t.NextSibling, t.PrevSibling, t.FirstChild, high)
		}
		// No live thing may link into a freed slot: that is a use after free.
		for _, l := range [...]struct {
			name string
			idx  thingidx
		}{{"Parent", t.Parent}, {"NextSibling", t.NextSibling}, {"PrevSibling", t.PrevSibling}, {"FirstChild", t.FirstChild}} {
			if l.idx != 0 && !laot.alive(l.idx) {
				return fmt.Errorf("thing %d: %s links to freed slot %d", i, l.name, l.idx)
			}
		}
		// The ring is doubly linked, so both halves of every link must agree.
		if laot.thing(t.NextSibling).PrevSibling != i {
			return fmt.Errorf("thing %d: half-link, Next=%d but %d.Prev=%d", i, t.NextSibling, t.NextSibling, laot.thing(t.NextSibling).PrevSibling)
		}
		if laot.thing(t.PrevSibling).NextSibling != i {
			return fmt.Errorf("thing %d: half-link, Prev=%d but %d.Next=%d", i, t.PrevSibling, t.PrevSibling, laot.thing(t.PrevSibling).NextSibling)
		}
		// A ring's members all share one parent. This is the invariant that
		// detach-single adoption exists to preserve.
		if pn := laot.thing(t.NextSibling).Parent; pn != t.Parent {
			return fmt.Errorf("thing %d: ring disagrees on parent, self.Parent=%d but sibling %d.Parent=%d", i, t.Parent, t.NextSibling, pn)
		}
		if t.FirstChild != 0 && laot.thing(t.FirstChild).Parent != i {
			return fmt.Errorf("thing %d: FirstChild=%d but that thing's Parent=%d", i, t.FirstChild, laot.thing(t.FirstChild).Parent)
		}
		// Parent chains terminate. If one does not, the tree has become a graph
		// and every walk in this package runs forever.
		steps := 0
		for a := t.Parent; a != 0; a = laot.thing(a).Parent {
			if steps++; steps > int(high) {
				return fmt.Errorf("thing %d: parent chain does not terminate (cycle)", i)
			}
		}
	}

	// Every child ring is walked once, which both catches a node held by two
	// parents and lets us verify that Parent and ring membership agree.
	for i := thingidx(1); i <= high; i++ {
		if !laot.alive(i) {
			continue
		}
		first := laot.thing(i).FirstChild
		if first == 0 {
			continue
		}
		steps := 0
		for c := first; ; {
			if steps++; steps > int(high) {
				return fmt.Errorf("thing %d: child ring does not close", i)
			}
			if childOf[c] != 0 {
				return fmt.Errorf("thing %d is in the child ring of both %d and %d", c, childOf[c], i)
			}
			childOf[c] = i
			if laot.thing(c).Parent != i {
				return fmt.Errorf("thing %d is in %d's child ring but its Parent=%d", c, i, laot.thing(c).Parent)
			}
			c = laot.thing(c).NextSibling
			if c == first {
				break
			}
		}
	}
	for i := thingidx(1); i <= high; i++ {
		if !laot.alive(i) {
			continue
		}
		if p := laot.thing(i).Parent; childOf[i] != p {
			if p == 0 {
				return fmt.Errorf("thing %d has no parent but sits in %d's child ring", i, childOf[i])
			}
			return fmt.Errorf("thing %d has Parent=%d but is not in that thing's child ring", i, p)
		}
	}

	// The freelist holds exactly the dead slots, once each, and does not cycle.
	nfree := 0
	seen := make([]bool, high+1)
	for f := laot.freeHead; f != 0; {
		if !inRange(f) {
			return fmt.Errorf("freelist entry %d out of range (high=%d)", f, high)
		}
		if seen[f] {
			return fmt.Errorf("freelist cycles at %d: slot %d would be handed out twice", f, f)
		}
		if laot.alive(f) {
			return fmt.Errorf("freelist entry %d is live", f)
		}
		seen[f] = true
		nfree++
		f = laot.thing(f).NextSibling
	}
	// Slots past the high water mark have never been handed out in this life, and
	// reset declines to clear them on exactly that basis. Check the whole capacity
	// rather than the length, because a Reset that shrinks and later grows back
	// re-exposes slots that are beyond the length but still inside the array: if
	// reset ever left one dirty, this is where it surfaces, at the reset that did it.
	var zerok K
	all := laot.arrthings[:cap(laot.arrthings)]
	for i := int(high) + 1; i < len(all); i++ {
		if all[i].kind != zerok {
			return fmt.Errorf("slot %d is past the high water mark %d but still holds a live kind: a reset left it dirty", i, high)
		}
	}

	// Accounting closes: everything ever handed out is either live or on the
	// freelist. A gap means a leak; an overlap means a double free.
	if nlive+nfree != int(high) {
		return fmt.Errorf("accounting: %d live + %d free != %d handed out (leak or double free)", nlive, nfree, high)
	}
	if nlive != laot.nlive {
		return fmt.Errorf("accounting: Len()=%d but %d things are live", laot.nlive, nlive)
	}
	return nil
}
