package intrusive

import (
	"iter"
	"slices"
	"testing"
)

// Iterator implementations.
type defaultlaot = LAOTRef[any, uint]

// compile time guarantee of iterator implementations.
var (
	_defaultRef                       = defaultlaot{}
	_           iter.Seq[defaultlaot] = _defaultRef.AllChildren
	_           iter.Seq[defaultlaot] = _defaultRef.AllSiblings
)

type kind uint8

const (
	kindNone kind = iota // The zero kind marks a free slot and can never name a live thing.
	kindNode
)

type (
	testLAOT = LAOT[string, kind]
	testRef  = LAOTRef[string, kind]
)

// ck runs the full invariant check. Every test calls it after every mutation:
// the invariant list and the validator are the same document.
func ck(t *testing.T, laot *testLAOT) {
	t.Helper()
	if err := laot.Check(); err != nil {
		t.Fatalf("invariant violated: %v", err)
	}
}

// mk allocates a named thing.
func mk(t *testing.T, laot *testLAOT, name string) testRef {
	t.Helper()
	ref := laot.New(kindNode)
	if ref.IsNull() {
		t.Fatalf("New(%q) returned the null ref", name)
	}
	*ref.Value() = name
	return ref
}

// kids returns the names of ref's children, in ring order.
func kids(ref testRef) []string {
	var got []string
	for c := range ref.AllChildren {
		got = append(got, *c.Value())
	}
	return got
}

func wantKids(t *testing.T, ref testRef, want ...string) {
	t.Helper()
	got := kids(ref)
	if !slices.Equal(got, want) {
		t.Errorf("children of %q = %v, want %v", *ref.Value(), got, want)
	}
	if n := ref.NumChildren(); n != len(want) {
		t.Errorf("NumChildren of %q = %d, want %d", *ref.Value(), n, len(want))
	}
}

func TestNewAndKind(t *testing.T) {
	var laot testLAOT
	laot.Reset(8)
	ck(t, &laot)
	if laot.Cap() != 8 || laot.Len() != 0 {
		t.Fatalf("Cap=%d Len=%d, want 8 and 0", laot.Cap(), laot.Len())
	}

	a := mk(t, &laot, "a")
	ck(t, &laot)
	if laot.Len() != 1 {
		t.Fatalf("Len=%d, want 1", laot.Len())
	}
	if a.Kind() != kindNode {
		t.Errorf("Kind=%v, want kindNode", a.Kind())
	}
	if *a.Value() != "a" {
		t.Errorf("Value=%q, want %q", *a.Value(), "a")
	}
	// A fresh thing is a solitary root: a ring of one, containing only itself.
	if a.HasParent() || a.HasChildren() {
		t.Error("fresh thing should have neither parent nor children")
	}
	var sibs []string
	for s := range a.AllSiblings {
		sibs = append(sibs, *s.Value())
	}
	if !slices.Equal(sibs, []string{"a"}) {
		t.Errorf("AllSiblings of a solitary thing = %v, want [a]", sibs)
	}

	// The zero kind is reserved to mark free slots, so it cannot name a live thing.
	if !laot.New(kindNone).IsNull() {
		t.Error("New(kindNone) should return the null ref")
	}
	ck(t, &laot)
}

func TestChildOrder(t *testing.T) {
	var laot testLAOT
	laot.Reset(8)
	p := mk(t, &laot, "p")
	for _, name := range []string{"a", "b", "c"} {
		c := p.NewChild(kindNode)
		if c.IsNull() {
			t.Fatalf("NewChild(%q) returned null", name)
		}
		*c.Value() = name
		ck(t, &laot)
	}
	wantKids(t, p, "a", "b", "c")

	if *p.FirstChild().Value() != "a" {
		t.Errorf("FirstChild = %q, want a", *p.FirstChild().Value())
	}
	// LastChild is derived from the ring, not stored.
	if *p.LastChild().Value() != "c" {
		t.Errorf("LastChild = %q, want c", *p.LastChild().Value())
	}
	// The ring is circular: the last child's next sibling is the first.
	if *p.LastChild().Sib().Value() != "a" {
		t.Error("ring is not circular: last child's Sib is not the first child")
	}
	if *p.FirstChild().SibPrev().Value() != "c" {
		t.Error("ring is not circular: first child's SibPrev is not the last child")
	}
}

// TestAdoptIsDetachSingle pins the central invariant: sibling links only ever
// connect things that share a parent, so adopting a child never drags its
// siblings along.
func TestAdoptIsDetachSingle(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(8)
	p1, p2 := mk(t, laot, "p1"), mk(t, laot, "p2")
	a, b, c := mk(t, laot, "a"), mk(t, laot, "b"), mk(t, laot, "c")
	x := mk(t, laot, "x")
	for _, ref := range []testRef{a, b, c} {
		p1.AdoptChild(ref)
	}
	p2.AdoptChild(x)
	ck(t, laot)
	wantKids(t, p1, "a", "b", "c")
	wantKids(t, p2, "x")

	// b has two siblings. Adopting it must move b alone.
	if got := p2.AdoptChild(b); got.IsNull() {
		t.Fatal("AdoptChild(b) was refused")
	}
	ck(t, laot)
	wantKids(t, p1, "a", "c")
	wantKids(t, p2, "x", "b")
	if *b.Parent().Value() != "p2" {
		t.Errorf("b.Parent = %q, want p2", *b.Parent().Value())
	}

	// Adopting the head child re-seats the old parent's FirstChild.
	p2.AdoptChild(a)
	ck(t, laot)
	wantKids(t, p1, "c")
	wantKids(t, p2, "x", "b", "a")

	// Adopting the only child leaves the old parent childless.
	p2.AdoptChild(c)
	ck(t, laot)
	wantKids(t, p1)
	if p1.HasChildren() {
		t.Error("p1 should be childless")
	}
	wantKids(t, p2, "x", "b", "a", "c")
}

func TestAdoptChildrenOf(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(8)
	p1, p2 := mk(t, laot, "p1"), mk(t, laot, "p2")
	for _, name := range []string{"a", "b", "c"} {
		*p1.NewChild(kindNode).Value() = name
	}
	*p2.NewChild(kindNode).Value() = "x"
	ck(t, laot)

	p2.AdoptChildrenOf(p1)
	ck(t, laot)
	wantKids(t, p1)
	wantKids(t, p2, "x", "a", "b", "c")
	// The O(n) parent rewrite is the whole point of this being its own operation.
	for c := range p2.AllChildren {
		if *c.Parent().Value() != "p2" {
			t.Errorf("moved child %q has Parent %q, want p2", *c.Value(), *c.Parent().Value())
		}
	}

	// Into an empty parent.
	p1.AdoptChildrenOf(p2)
	ck(t, laot)
	wantKids(t, p2)
	wantKids(t, p1, "x", "a", "b", "c")
}

func TestOrphan(t *testing.T) {
	for _, tc := range []struct {
		name   string
		orphan string
		want   []string
	}{
		{"head", "a", []string{"b", "c"}},
		{"middle", "b", []string{"a", "c"}},
		{"tail", "c", []string{"a", "b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			laot := new(testLAOT)
			laot.Reset(8)
			p := mk(t, laot, "p")
			refs := map[string]testRef{}
			for _, name := range []string{"a", "b", "c"} {
				c := p.NewChild(kindNode)
				*c.Value() = name
				refs[name] = c
			}
			ck(t, laot)

			target := refs[tc.orphan]
			target.Orphan()
			ck(t, laot)
			wantKids(t, p, tc.want...)

			// The orphan is alive, parentless, and solitary.
			if !target.IsValid() {
				t.Error("orphan should still be alive")
			}
			if target.HasParent() {
				t.Error("orphan should have no parent")
			}
			if !target.Sib().IsNull() && *target.Sib().Value() != tc.orphan {
				t.Error("orphan should be a ring of one")
			}
		})
	}

	t.Run("only child", func(t *testing.T) {
		laot := new(testLAOT)
		laot.Reset(8)
		p := mk(t, laot, "p")
		a := p.NewChild(kindNode)
		*a.Value() = "a"
		a.Orphan()
		ck(t, laot)
		wantKids(t, p)
		if p.HasChildren() {
			t.Error("p should be childless after its only child is orphaned")
		}
		a.Orphan() // Idempotent.
		ck(t, laot)
	})
}

func TestInsert(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(8)
	p := mk(t, laot, "p")
	a, c := p.NewChild(kindNode), p.NewChild(kindNode)
	*a.Value(), *c.Value() = "a", "c"

	b := mk(t, laot, "b")
	a.InsertAfter(b)
	ck(t, laot)
	wantKids(t, p, "a", "b", "c")

	// Inserting before the head really makes it the head, rather than wrapping
	// around to last as a naive circular splice would.
	z := mk(t, laot, "z")
	a.InsertBefore(z)
	ck(t, laot)
	wantKids(t, p, "z", "a", "b", "c")
	if *p.FirstChild().Value() != "z" {
		t.Errorf("FirstChild = %q, want z", *p.FirstChild().Value())
	}

	// Inserting before a middle node.
	m := mk(t, laot, "m")
	c.InsertBefore(m)
	ck(t, laot)
	wantKids(t, p, "z", "a", "b", "m", "c")
}

func TestDeleteSubtree(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(16)
	root := mk(t, laot, "root")
	a, b := root.NewChild(kindNode), root.NewChild(kindNode)
	*a.Value(), *b.Value() = "a", "b"
	a1, a2 := a.NewChild(kindNode), a.NewChild(kindNode)
	*a1.Value(), *a2.Value() = "a1", "a2"
	a1x := a1.NewChild(kindNode)
	*a1x.Value() = "a1x"
	ck(t, laot)
	if laot.Len() != 6 {
		t.Fatalf("Len=%d, want 6", laot.Len())
	}

	a.Delete()
	ck(t, laot)
	// a and all four of its descendants are gone; root and b remain.
	if laot.Len() != 2 {
		t.Errorf("Len=%d, want 2 (root and b)", laot.Len())
	}
	wantKids(t, root, "b")
	for _, ref := range []testRef{a, a1, a2, a1x} {
		if ref.IsValid() {
			t.Errorf("%q should be dead after its subtree was deleted", *ref.Value())
		}
	}
	a.Delete() // Double delete is a no-op.
	ck(t, laot)
}

// TestStaleHandle covers the ABA case: a slot is freed and handed out again, and
// the old handle must not silently address the new thing living there.
func TestStaleHandle(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(4)
	a := mk(t, laot, "a")
	a.Delete()
	ck(t, laot)
	if a.IsValid() {
		t.Error("handle to a deleted thing should be null")
	}

	// The freelist hands the same slot straight back.
	b := mk(t, laot, "b")
	ck(t, laot)
	if b.Idx() != 1 {
		t.Fatalf("expected the freed slot 1 to be reused, got %d", b.Idx())
	}
	if a.IsValid() {
		t.Error("stale handle came back to life when its slot was recycled")
	}
	if *a.Value() == "b" {
		t.Error("stale handle is reading the new thing in its old slot")
	}
	// Writing through the stale handle lands in the null sink and must not touch b.
	*a.Value() = "clobber"
	if *b.Value() != "b" {
		t.Errorf("write through a stale handle corrupted a live thing: b = %q", *b.Value())
	}
	ck(t, laot)
}

// TestNullSink covers the contract that every degenerate case funnels into slot 0,
// where reads and writes are harmless.
func TestNullSink(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(2)
	a, b := mk(t, laot, "a"), mk(t, laot, "b")
	ck(t, laot)

	// Exhaustion yields the null ref rather than panicking.
	full := laot.New(kindNode)
	if !full.IsNull() {
		t.Fatal("New on a full LAOT should return the null ref")
	}
	if !a.NewChild(kindNode).IsNull() {
		t.Error("NewChild on a full LAOT should return the null ref")
	}
	ck(t, laot)

	// Every operation on the null ref is a no-op or another null ref, and none
	// of them may disturb the live tree.
	null := laot.Ref(0)
	if !null.IsNull() {
		t.Fatal("Ref(0) should be null")
	}
	*null.Value() = "garbage" // Legal: lands in the sink.
	null.Orphan()
	null.Delete()
	null.AdoptChildrenOf(a)
	if !null.AdoptChild(a).IsNull() {
		t.Error("adoption by the null ref should be refused")
	}
	if !a.AdoptChild(null).IsNull() {
		t.Error("adopting the null ref should be refused")
	}
	if !null.NewChild(kindNode).IsNull() || !null.Parent().IsNull() || !null.FirstChild().IsNull() {
		t.Error("navigating from the null ref should stay null")
	}
	for range null.AllChildren {
		t.Error("the null ref should have no children")
	}
	for range null.AllSiblings {
		t.Error("the null ref should have no siblings")
	}
	ck(t, laot)
	if laot.Len() != 2 || !a.IsValid() || !b.IsValid() {
		t.Error("the live tree was disturbed by operations on the null ref")
	}
}

// TestCycleGuard covers the one corruption nothing else in the design catches: a
// parent chain that loops, which would make every ancestor walk run forever.
func TestCycleGuard(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(8)
	root := mk(t, laot, "root")
	child := root.NewChild(kindNode)
	*child.Value() = "child"
	grand := child.NewChild(kindNode)
	*grand.Value() = "grand"
	ck(t, laot)

	if !root.AdoptChild(root).IsNull() {
		t.Error("self-adoption should be refused")
	}
	if !child.AdoptChild(root).IsNull() {
		t.Error("adopting one's own parent should be refused")
	}
	if !grand.AdoptChild(root).IsNull() {
		t.Error("adopting one's own grandparent should be refused")
	}
	if !grand.AdoptChild(child).IsNull() {
		t.Error("adopting one's own ancestor should be refused")
	}
	grand.AdoptChildrenOf(root) // Would move child, an ancestor of grand, beneath grand.
	if !grand.InsertAfter(root).IsNull() {
		t.Error("inserting an ancestor as one's own sibling should be refused")
	}
	ck(t, laot)

	// The tree is untouched, and every walk still terminates.
	wantKids(t, root, "child")
	wantKids(t, child, "grand")
	if *grand.Parent().Parent().Value() != "root" {
		t.Error("tree shape changed")
	}
}

func TestForeignRefRefused(t *testing.T) {
	l1, l2 := new(testLAOT), new(testLAOT)
	l1.Reset(4)
	l2.Reset(4)
	a := mk(t, l1, "a")
	b := mk(t, l2, "b")
	if !a.AdoptChild(b).IsNull() {
		t.Error("adopting a ref from another LAOT should be refused")
	}
	ck(t, l1)
	ck(t, l2)
	if a.HasChildren() || l1.Len() != 1 || l2.Len() != 1 {
		t.Error("a foreign ref leaked across LAOTs")
	}
}

// TestDeleteDuringIteration pins the documented mutation rule: the loop body may
// remove the node it was handed, including the head.
func TestDeleteDuringIteration(t *testing.T) {
	for _, victim := range []string{"a", "b", "c"} {
		t.Run("delete "+victim, func(t *testing.T) {
			laot := new(testLAOT)
			laot.Reset(8)
			p := mk(t, laot, "p")
			for _, name := range []string{"a", "b", "c"} {
				*p.NewChild(kindNode).Value() = name
			}
			var seen []string
			for c := range p.AllChildren {
				seen = append(seen, *c.Value())
				if *c.Value() == victim {
					c.Delete()
				}
			}
			// Every child is still visited exactly once, whichever one was removed.
			if !slices.Equal(seen, []string{"a", "b", "c"}) {
				t.Errorf("visited %v, want [a b c]", seen)
			}
			ck(t, laot)
			want := slices.DeleteFunc([]string{"a", "b", "c"}, func(s string) bool { return s == victim })
			wantKids(t, p, want...)
		})
	}

	t.Run("delete all", func(t *testing.T) {
		laot := new(testLAOT)
		laot.Reset(8)
		p := mk(t, laot, "p")
		for _, name := range []string{"a", "b", "c"} {
			*p.NewChild(kindNode).Value() = name
		}
		n := 0
		for c := range p.AllChildren {
			n++
			c.Delete()
		}
		if n != 3 {
			t.Errorf("visited %d children, want 3", n)
		}
		ck(t, laot)
		wantKids(t, p)
		if laot.Len() != 1 {
			t.Errorf("Len=%d, want 1", laot.Len())
		}
	})

	t.Run("early break", func(t *testing.T) {
		laot := new(testLAOT)
		laot.Reset(8)
		p := mk(t, laot, "p")
		for _, name := range []string{"a", "b", "c"} {
			*p.NewChild(kindNode).Value() = name
		}
		var seen []string
		for c := range p.AllChildren {
			seen = append(seen, *c.Value())
			break
		}
		if !slices.Equal(seen, []string{"a"}) {
			t.Errorf("visited %v, want [a]", seen)
		}
		ck(t, laot)
	})
}

// TestSlotRecycling exercises the freelist: capacity is reclaimed and reused.
func TestSlotRecycling(t *testing.T) {
	const capacity = 4
	laot := new(testLAOT)
	laot.Reset(capacity)
	for round := 0; round < 3; round++ {
		var refs []testRef
		for i := 0; i < capacity; i++ {
			refs = append(refs, mk(t, laot, "x"))
		}
		ck(t, laot)
		if !laot.New(kindNode).IsNull() {
			t.Fatal("LAOT should be full")
		}
		for _, ref := range refs {
			ref.Delete()
		}
		ck(t, laot)
		if laot.Len() != 0 {
			t.Fatalf("round %d: Len=%d after deleting everything, want 0", round, laot.Len())
		}
	}
}

// TestSetUpdate covers the two chainable value methods, and in particular that
// they inherit the null sink: a fluent layer built on top of them must be able to
// keep chaining through a dead handle without panicking or corrupting anything.
func TestSetUpdate(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(8)

	// Allocation and initialization chain into one expression.
	a := laot.New(kindNode).Set("a")
	if !a.IsValid() || *a.Value() != "a" {
		t.Fatalf("Set: got %q (valid=%v), want %q", *a.Value(), a.IsValid(), "a")
	}
	// Both return the ref they were called on, so they compose.
	b := laot.New(kindNode).Set("b").Update(func(s *string) { *s += "!" })
	if *b.Value() != "b!" {
		t.Errorf("Set().Update(): got %q, want %q", *b.Value(), "b!")
	}
	ck(t, laot)

	// Through a null ref: writes land in the sink and touch nothing live.
	null := laot.Ref(0)
	called := false
	got := null.Set("clobber").Update(func(s *string) { called = true; *s = "clobber2" })
	if !called {
		t.Error("Update through a null ref should still run f, on the sink")
	}
	if !got.IsNull() {
		t.Error("chaining through a null ref should stay null")
	}

	// Through a stale ref: the slot is recycled, and the old handle must not reach
	// the thing now living in it.
	stale, slot := a, a.Idx() // Idx resolves, so grab it while the ref is still live.
	a.Delete()
	fresh := laot.New(kindNode).Set("fresh")
	if fresh.Idx() != slot {
		t.Fatalf("fresh landed in slot %d, want the recycled %d; the test is not exercising staleness", fresh.Idx(), slot)
	}
	stale.Set("clobber").Update(func(s *string) { *s = "clobber" })
	if *fresh.Value() != "fresh" {
		t.Errorf("a stale Set/Update reached the live thing in its old slot: %q", *fresh.Value())
	}
	ck(t, laot)
	if laot.Len() != 2 {
		t.Errorf("Len=%d, want 2", laot.Len())
	}
}

// TestZeroValueRef pins that a ref with no arena behaves as a null ref rather than
// panicking. Every wrapper type built over a LAOTRef inherits this as its own zero
// value -- a lookup that misses and returns one, say -- so if it panicked, the
// null-sink contract would stop dead one level above this package.
func TestZeroValueRef(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(4)
	live := mk(t, laot, "live")

	var zero testRef // No arena at all.
	if !zero.IsNull() || zero.IsValid() {
		t.Error("a ref with no arena should be null")
	}
	// Reads yield zero values; writes go nowhere. Nothing panics.
	if *zero.Value() != "" || zero.Kind() != kindNone || zero.Idx() != 0 {
		t.Error("a ref with no arena should read as empty")
	}
	zero.Set("clobber").Update(func(s *string) { *s = "clobber2" })
	zero.Orphan()
	zero.Delete()
	zero.AdoptChildrenOf(live)
	if !zero.NewChild(kindNode).IsNull() || !zero.AdoptChild(live).IsNull() ||
		!zero.InsertAfter(live).IsNull() || !zero.InsertBefore(live).IsNull() {
		t.Error("mutating from a ref with no arena should yield null refs")
	}
	if !zero.Parent().IsNull() || !zero.FirstChild().IsNull() || !zero.LastChild().IsNull() ||
		!zero.Sib().IsNull() || !zero.SibPrev().IsNull() {
		t.Error("navigating from a ref with no arena should stay null")
	}
	if zero.NumChildren() != 0 || zero.HasParent() || zero.HasChildren() {
		t.Error("a ref with no arena holds nothing")
	}
	for range zero.AllChildren {
		t.Error("a ref with no arena has no children")
	}
	for range zero.AllSiblings {
		t.Error("a ref with no arena has no siblings")
	}

	// A null bound to the arena sinks into its slot 0 instead of a manufactured one.
	null := live.Null()
	if !null.IsNull() {
		t.Error("Null() should be null")
	}
	null.Set("sunk")
	if *live.Value() != "live" {
		t.Errorf("writing through Null() corrupted a live thing: %q", *live.Value())
	}
	ck(t, laot)
	if laot.Len() != 1 {
		t.Errorf("Len=%d, want 1: an arena-less ref disturbed the LAOT", laot.Len())
	}
}

// TestAll covers the linear iterators: they ignore the tree and sweep the array in
// slot order, which is the access pattern a flat array is for.
func TestAll(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(8)

	var none []string
	for r := range laot.All {
		none = append(none, *r.Value())
	}
	if len(none) != 0 {
		t.Errorf("All over an empty LAOT yielded %v", none)
	}

	// A tree, so that slot order and tree order genuinely differ.
	p := mk(t, laot, "p")
	c := p.NewChild(kindNode)
	*c.Value() = "c"
	g := c.NewChild(kindNode)
	*g.Value() = "g"
	mk(t, laot, "orphan") // Reachable from no tree at all.

	// All sees every live thing regardless of where it sits, orphans included.
	var got []string
	for r := range laot.All {
		got = append(got, *r.Value())
	}
	if want := []string{"p", "c", "g", "orphan"}; !slices.Equal(got, want) {
		t.Errorf("All = %v, want %v (slot order)", got, want)
	}

	// Freed slots are skipped, and the sweep survives holes in the middle.
	c.Delete() // Takes g with it.
	got = got[:0]
	for r := range laot.All {
		got = append(got, *r.Value())
	}
	if want := []string{"p", "orphan"}; !slices.Equal(got, want) {
		t.Errorf("All after a delete = %v, want %v", got, want)
	}
	ck(t, laot)

	// Early break.
	n := 0
	for range laot.All {
		n++
		break
	}
	if n != 1 {
		t.Errorf("All ignored an early break: visited %d", n)
	}

	// The body may delete what it is handed.
	for r := range laot.All {
		r.Delete()
	}
	ck(t, laot)
	if laot.Len() != 0 {
		t.Errorf("Len=%d after deleting during All, want 0", laot.Len())
	}
}

func TestAllOfKind(t *testing.T) {
	const kindOther kind = 2
	laot := new(testLAOT)
	laot.Reset(8)
	*laot.New(kindNode).Value() = "a"
	*laot.New(kindOther).Value() = "x"
	*laot.New(kindNode).Value() = "b"

	var nodes, others []string
	for r := range laot.AllOfKind(kindNode) {
		nodes = append(nodes, *r.Value())
	}
	for r := range laot.AllOfKind(kindOther) {
		others = append(others, *r.Value())
	}
	if want := []string{"a", "b"}; !slices.Equal(nodes, want) {
		t.Errorf("AllOfKind(kindNode) = %v, want %v", nodes, want)
	}
	if want := []string{"x"}; !slices.Equal(others, want) {
		t.Errorf("AllOfKind(kindOther) = %v, want %v", others, want)
	}
	// The zero kind marks free slots, so it names nothing live.
	for range laot.AllOfKind(kindNone) {
		t.Error("AllOfKind(zero) should yield nothing: the zero kind marks free slots")
	}
	ck(t, laot)
}

func TestReset(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(8)
	ck(t, laot)
	if laot.Cap() != 8 || laot.Len() != 0 {
		t.Fatalf("Cap=%d Len=%d, want 8 and 0", laot.Cap(), laot.Len())
	}

	// Reset over a live tree.
	p := mk(t, laot, "p")
	for _, name := range []string{"a", "b", "c"} {
		*p.NewChild(kindNode).Value() = name
	}
	ck(t, laot)

	laot.Reset(4)
	ck(t, laot)
	if laot.Cap() != 4 || laot.Len() != 0 {
		t.Fatalf("after Reset(4): Cap=%d Len=%d, want 4 and 0", laot.Cap(), laot.Len())
	}
	// The whole capacity is usable again, so nothing was left behind holding a slot.
	for i := 0; i < 4; i++ {
		mk(t, laot, "fresh")
	}
	ck(t, laot)
	if !laot.New(kindNode).IsNull() {
		t.Error("LAOT should be full at its new capacity")
	}
}

func TestClear(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(8)
	p := mk(t, laot, "p")
	for _, name := range []string{"a", "b", "c"} {
		*p.NewChild(kindNode).Value() = name
	}
	ck(t, laot)

	before := &laot.arrthings[0]
	laot.Clear()
	ck(t, laot)

	// Clear is the reuse path: it must not touch the allocator.
	if &laot.arrthings[0] != before {
		t.Error("Clear reallocated the backing array")
	}
	if laot.Cap() != 8 {
		t.Errorf("Cap=%d after Clear, want 8 (capacity is preserved)", laot.Cap())
	}
	if laot.Len() != 0 {
		t.Errorf("Len=%d after Clear, want 0", laot.Len())
	}
	for i := 0; i < 8; i++ {
		mk(t, laot, "fresh")
	}
	ck(t, laot)
}

// TestHandlesDieOnReuse is the point of the lifecycle design: a reset that zeroed
// generations would let a handle from the previous life name whatever thing lands
// in its slot next, which is the very ABA the generation counter exists to stop.
func TestHandlesDieOnReuse(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reuse func(*testLAOT)
	}{
		{"Clear", func(l *testLAOT) { l.Clear() }},
		{"Reset", func(l *testLAOT) { l.Reset(8) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			laot := new(testLAOT)
			laot.Reset(8)
			old := []testRef{mk(t, laot, "old0"), mk(t, laot, "old1"), mk(t, laot, "old2")}
			old[0].AdoptChild(old[1])
			old[1].AdoptChild(old[2])
			ck(t, laot)

			tc.reuse(laot)
			ck(t, laot)

			// The same slots are handed straight back out, which is exactly when a
			// stale handle would alias a live thing.
			fresh := []testRef{mk(t, laot, "new0"), mk(t, laot, "new1"), mk(t, laot, "new2")}
			ck(t, laot)
			for i, ref := range fresh {
				if got := ref.Idx(); got != thingidx(i+1) {
					t.Fatalf("fresh[%d] landed in slot %d, want %d; the test is not exercising reuse", i, got, i+1)
				}
			}

			for i, ref := range old {
				if ref.IsValid() {
					t.Errorf("old[%d] survived the reuse", i)
				}
				// Every stale handle resolves to the one null sink, so reads and
				// writes through them land there and see each other's garbage. What
				// must never happen is a stale handle reaching the live thing that
				// now occupies its old slot.
				if v := *ref.Value(); v == *fresh[i].Value() {
					t.Errorf("old[%d] reads %q: a stale handle is aliasing the live thing in its old slot", i, v)
				}
				*ref.Value() = "clobber"
				if !ref.Parent().IsNull() || !ref.FirstChild().IsNull() {
					t.Errorf("old[%d] still navigates the tree it used to be in", i)
				}
				ref.Delete() // Must not free a live slot.
			}
			ck(t, laot)

			for i, ref := range fresh {
				want := "new" + string(rune('0'+i))
				if !ref.IsValid() || *ref.Value() != want {
					t.Errorf("fresh[%d] = %q (valid=%v), want %q: stale handles corrupted it", i, *ref.Value(), ref.IsValid(), want)
				}
			}
			if laot.Len() != 3 {
				t.Errorf("Len=%d, want 3", laot.Len())
			}
		})
	}
}

// TestResetShrinkGrow covers the case that a naive "clear only what the new length
// covers" reset gets wrong: shrinking below the high water mark and later growing
// back must not re-expose the slots in between.
func TestResetShrinkGrow(t *testing.T) {
	laot := new(testLAOT)
	laot.Reset(64)
	var old []testRef
	for i := 0; i < 40; i++ {
		old = append(old, mk(t, laot, "old"))
	}
	ck(t, laot)

	laot.Reset(2) // Well below the high water mark of 40.
	ck(t, laot)
	if laot.Cap() != 2 {
		t.Fatalf("Cap=%d, want 2", laot.Cap())
	}

	laot.Reset(64) // Grow back over the slots that were just dropped.
	ck(t, laot)
	if laot.Len() != 0 {
		t.Errorf("Len=%d after growing back, want 0: a thing from the first life was resurrected", laot.Len())
	}
	for i, ref := range old {
		if ref.IsValid() {
			t.Fatalf("old[%d] came back to life across a shrink and a grow", i)
		}
	}
	// The full capacity is genuinely free.
	for i := 0; i < 64; i++ {
		mk(t, laot, "fresh")
	}
	ck(t, laot)
}

func TestZeroValueLAOT(t *testing.T) {
	var laot testLAOT
	ck(t, &laot) // A zero LAOT violates nothing; it just holds nothing.
	if laot.Len() != 0 || laot.Cap() != 0 {
		t.Errorf("Len=%d Cap=%d, want 0 and 0", laot.Len(), laot.Cap())
	}
	// New must refuse rather than panic: alloc finds no room and returns the null ref.
	if !laot.New(kindNode).IsNull() {
		t.Error("New on a zero LAOT should return the null ref")
	}
	if !laot.Ref(0).IsNull() || !laot.Ref(1).IsNull() {
		t.Error("every ref from a zero LAOT should be null")
	}
	// Clear on a zero LAOT is legal and leaves it usable-but-empty.
	laot.Clear()
	ck(t, &laot)
	if laot.Cap() != 0 {
		t.Errorf("Cap=%d after Clear, want 0", laot.Cap())
	}
}

func FuzzLAOT(f *testing.F) {
	f.Add([]byte{0, 0, 0, 1, 1, 2, 3, 4, 5, 6, 7})
	f.Add([]byte{0, 1, 0, 1, 2, 2, 6, 6, 3, 3, 4, 4, 5, 5})
	f.Fuzz(func(t *testing.T, ops []byte) {
		const capacity = 16
		laot := new(testLAOT)
		laot.Reset(capacity)
		var live []testRef // May contain stale refs; that is the point.

		pick := func(b byte) testRef {
			if len(live) == 0 {
				return laot.Ref(0)
			}
			return live[int(b)%len(live)]
		}
		for i := 0; i+2 < len(ops); i += 3 {
			op, x, y := ops[i], ops[i+1], ops[i+2]
			a, b := pick(x), pick(y)
			switch op % 10 {
			case 0:
				if ref := laot.New(kindNode); ref.IsValid() {
					live = append(live, ref)
				}
			case 1:
				if ref := a.NewChild(kindNode); ref.IsValid() {
					live = append(live, ref)
				}
			case 2:
				a.AdoptChild(b)
			case 3:
				a.AdoptChildrenOf(b)
			case 4:
				a.InsertAfter(b)
			case 5:
				a.InsertBefore(b)
			case 6:
				a.Orphan()
			case 7:
				a.Delete()
			case 8:
				// Every ref still in live is now stale, and gets fed straight back
				// into the operations above. That is the point.
				laot.Clear()
			case 9:
				laot.Reset(int(y) % 24) // Shrinks and grows, re-exposing old slots.
			}
			// The structure must be valid after every single operation, however
			// degenerate the arguments were.
			if err := laot.Check(); err != nil {
				t.Fatalf("op %d (%d,%d) broke an invariant: %v", op%10, x, y, err)
			}
			// Walking from any handle, live or stale, must terminate.
			for _, ref := range live {
				for range ref.AllChildren {
				}
				for range ref.AllSiblings {
				}
			}
		}
	})
}
