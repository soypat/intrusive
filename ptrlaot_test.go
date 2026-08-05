package intrusive

import "testing"

// This file mirrors the LAOT in pointers so the benchmarks can compare against
// something that is type matched by construction rather than by convention: same
// T, same K, same tree shape, same payload bytes. There is one builder -- the
// LAOT one -- and every pointer structure here is copied out of a finished LAOT,
// so the two sides cannot drift apart.
//
// Two pointer designs are worth measuring, and they are genuinely different
// designs rather than two modes of one:
//
//   - ptrLAOT is what a LAOT would be if you kept the flat array but refused to
//     give up pointers: one allocation, slot indexed, and it supports All because
//     holding the array is exactly what All needs. Comparing against it isolates
//     one variable, pointers versus indices, with allocation strategy and memory
//     layout held constant.
//   - copyToTree is the idiomatic Go tree: one heap object per node, reachable
//     only from the root, no sweep. It is what people actually write, and it is
//     where the heap object count in the README comes from.

// ptrThing is thing[T, K] with pointers in place of indices.
type ptrThing[T any, K comparable] struct {
	// The four links lead deliberately. A uint32 in front of them would sit in its
	// own 8 byte slot and add 8 bytes of padding to every node, which would flatter
	// the LAOT's bytes/node against a layout nobody would ship.
	parent      *ptrThing[T, K]
	nextSibling *ptrThing[T, K]
	prevSibling *ptrThing[T, K]
	firstChild  *ptrThing[T, K]
	// gen is carried only for field for field parity with thing[T, K]. Nothing
	// here reads it: a pointer tree reuses no slots, so it has no stale handles to
	// tell apart.
	gen  uint32
	kind K
	V    T
}

// ringLen counts the ring t belongs to. A nil receiver is a ring of none, which
// is how a childless node reports zero children.
func (t *ptrThing[T, K]) ringLen() int {
	if t == nil {
		return 0
	}
	n := 1
	for c := t.nextSibling; c != t; c = c.nextSibling {
		n++
	}
	return n
}

func (t *ptrThing[T, K]) NumChildren() int {
	if t == nil {
		return 0
	}
	return t.firstChild.ringLen()
}

// AllChildren mirrors [LAOTRef.AllChildren], pre-count included, so a walk built
// on it does the same amount of work per node as the LAOT one does.
func (t *ptrThing[T, K]) AllChildren(yield func(*ptrThing[T, K]) bool) {
	if t == nil {
		return
	}
	c := t.firstChild
	for i, n := 0, c.ringLen(); i < n; i++ {
		next := c.nextSibling
		if !yield(c) {
			return
		}
		c = next
	}
}

// ptrLAOT holds its nodes in one allocation, like a LAOT, and links them with
// pointers, unlike a LAOT.
type ptrLAOT[T any, K comparable] struct {
	all []ptrThing[T, K]
	// nassigned is the high water mark of slots handed out, mirroring
	// LAOT.lastAssignedSlot. All stops here rather than at len(all).
	nassigned int
	nlive     int
}

// Reset sizes the array for maxthings live nodes. Slot 0 is the null sink and is
// never handed out, exactly as in [LAOT.reset].
func (p *ptrLAOT[T, K]) Reset(maxthings int) {
	if maxthings < 0 {
		maxthings = 0
	}
	p.all = make([]ptrThing[T, K], maxthings+1)
	p.nassigned, p.nlive = 0, 0
}

func (p *ptrLAOT[T, K]) Len() int { return p.nlive }

func (p *ptrLAOT[T, K]) Cap() int {
	if len(p.all) == 0 {
		return 0
	}
	return len(p.all) - 1
}

// thing is the single point at which a slot becomes a pointer. Slot 0 is the
// sink and maps to nil, which is what lets CopyLAOT turn a null ref straight into
// a nil pointer with no special casing anywhere.
func (p *ptrLAOT[T, K]) thing(i thingidx) *ptrThing[T, K] {
	if i == 0 || uint(i) >= uint(len(p.all)) {
		return nil
	}
	return &p.all[i]
}

// New bumps the high water mark, mirroring [LAOT.alloc] minus the freelist: these
// fixtures are built once and never freed.
func (p *ptrLAOT[T, K]) New(k K) *ptrThing[T, K] {
	var zerok K
	if k == zerok || p.nassigned+1 >= len(p.all) {
		return nil
	}
	p.nassigned++
	return p.newAt(thingidx(p.nassigned), k)
}

// newAt places a live node at a specific slot. That is what lets CopyLAOT
// reproduce the source's slot layout, holes and all, instead of compacting it --
// a compacted copy would quietly turn a churned LAOT back into a tidy one and
// make the churn benchmarks measure the wrong thing.
func (p *ptrLAOT[T, K]) newAt(i thingidx, k K) *ptrThing[T, K] {
	t := p.thing(i)
	var zerok K
	if t == nil || k == zerok {
		return nil
	}
	t.kind = k
	t.nextSibling, t.prevSibling = t, t // A new node is a ring of one, as in LAOT.alloc.
	if int(i) > p.nassigned {
		p.nassigned = int(i)
	}
	p.nlive++
	return t
}

// All mirrors [LAOT.All]: slot order, skipping dead slots, ignoring the tree.
func (p *ptrLAOT[T, K]) All(yield func(*ptrThing[T, K]) bool) {
	var zerok K
	for i := 1; i <= p.nassigned; i++ {
		t := &p.all[i]
		if t.kind != zerok && !yield(t) {
			return
		}
	}
}

// CopyLAOT replicates laot slot for slot. Because the replica keeps the source's
// indices, p.thing is itself the index-to-pointer map and no scratch table is
// needed -- which also means nothing large is left alive behind the copy.
func (p *ptrLAOT[T, K]) CopyLAOT(laot *LAOT[T, K]) {
	p.Reset(laot.Cap()) // Cap, not Len: the slots have to line up one to one.
	for ref := range laot.All {
		p.newAt(ref.Idx(), ref.Kind())
	}
	for ref := range laot.All {
		t := p.thing(ref.Idx())
		t.V = *ref.Value()
		// A null ref resolves to index 0 and p.thing(0) is nil, so "no parent" and
		// "no children" translate themselves. A solitary node's Sib is itself, so
		// rings of one come out self linked.
		t.parent = p.thing(ref.Parent().Idx())
		t.nextSibling = p.thing(ref.Sib().Idx())
		t.prevSibling = p.thing(ref.SibPrev().Idx())
		t.firstChild = p.thing(ref.FirstChild().Idx())
	}
}

// copyToTree replicates laot as the tree a Go programmer would have written
// instead: one heap object per node, reachable only through the returned root.
//
// The slot-to-pointer table is scratch and dies with the call, so a collection
// afterwards sees the tree and nothing else. That is the whole point of this
// fixture -- it is the only one whose heap object count is allowed to be N.
//
// It panics on a forest, because a second root would be unreachable from the
// return value and would silently shrink the structure under measurement.
func copyToTree[T any, K comparable](laot *LAOT[T, K]) *ptrThing[T, K] {
	idx := make([]*ptrThing[T, K], laot.Cap()+1)
	for ref := range laot.All {
		idx[ref.Idx()] = &ptrThing[T, K]{kind: ref.Kind()}
	}
	var root *ptrThing[T, K]
	for ref := range laot.All {
		t := idx[ref.Idx()]
		t.V = *ref.Value()
		t.parent = idx[ref.Parent().Idx()]
		t.nextSibling = idx[ref.Sib().Idx()]
		t.prevSibling = idx[ref.SibPrev().Idx()]
		t.firstChild = idx[ref.FirstChild().Idx()]
		if t.parent == nil {
			if root != nil {
				panic("copyToTree: source is a forest; a second root would be dropped")
			}
			root = t
		}
	}
	return root
}

// setTestPayload gives every node a distinct payload. Without it the fixtures are
// all zero and the payload comparisons below pass no matter what the copy did
// with V.
func setTestPayload(i int, v *gcPayload) {
	v[0], v[9] = uint32(i)+1, ^uint32(i)
}

// TestCopyLAOT is what lets the benchmarks be believed. Every number in the
// README's tables assumes the pointer structures are exact replicas of the LAOT
// they were copied from; if a copy silently dropped nodes, mangled a ring or
// compacted the slot layout, the benchmarks would still run and would still
// produce plausible numbers for the wrong structure.
func TestCopyLAOT(t *testing.T) {
	const n = 500
	for _, tc := range []struct {
		name  string
		build func() *LAOT[gcPayload, kind]
	}{
		{"tree-order", func() *LAOT[gcPayload, kind] { return buildTreeOrder(n, setTestPayload) }},
		{"scattered", func() *LAOT[gcPayload, kind] { return buildScattered(n, setTestPayload) }},
		{"churned", func() *LAOT[gcPayload, kind] {
			l := buildScattered(n, setTestPayload)
			churn(l, n) // Leaves holes in the slot layout, which the copy must preserve.
			return l
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			laot := tc.build()
			if err := laot.Check(); err != nil {
				t.Fatalf("source LAOT is already broken: %v", err)
			}
			root := laot.Ref(1)
			if root.IsNull() || root.HasParent() {
				t.Fatalf("slot 1 is not the root; the walk benchmarks assume it is")
			}

			arr := ptrArrayOf(laot)
			if arr.Len() != laot.Len() {
				t.Errorf("ptr-array Len = %d, want %d", arr.Len(), laot.Len())
			}
			if got := checkTreeEqual(t, root, arr.thing(1)); got != laot.Len() {
				t.Errorf("ptr-array holds %d nodes, want %d", got, laot.Len())
			}
			// Slot alignment is checked directly, because nothing else catches a
			// compacted copy: All skips holes on both sides, so a replica that packed
			// the live nodes together would still yield the same sequence.
			for ref := range laot.All {
				pt := arr.thing(ref.Idx())
				if pt == nil || pt.kind != ref.Kind() || pt.V != *ref.Value() {
					t.Fatalf("slot %d does not hold its source node in the replica", ref.Idx())
				}
			}
			if arr.Cap() != laot.Cap() {
				t.Errorf("ptr-array Cap = %d, want %d", arr.Cap(), laot.Cap())
			}

			// All must visit the same things in the same order.
			var want []gcPayload
			for ref := range laot.All {
				want = append(want, *ref.Value())
			}
			i := 0
			for pt := range arr.All {
				if i >= len(want) {
					t.Fatalf("ptr-array All yielded more than %d things", len(want))
				}
				if pt.V != want[i] {
					t.Fatalf("ptr-array All differs at %d", i)
				}
				i++
			}
			if i != len(want) {
				t.Errorf("ptr-array All yielded %d things, want %d", i, len(want))
			}

			if got := checkTreeEqual(t, root, copyToTree(laot)); got != laot.Len() {
				t.Errorf("ptr-tree holds %d nodes, want %d", got, laot.Len())
			}
		})
	}
}

// checkTreeEqual walks a LAOT and a pointer replica in lockstep and returns the
// number of nodes visited. T is comparable so the payload is compared by value:
// a copy that rebuilt the shape but forgot the contents would otherwise pass.
func checkTreeEqual[T comparable](t *testing.T, ref LAOTRef[T, kind], p *ptrThing[T, kind]) int {
	t.Helper()
	if p == nil {
		t.Fatalf("replica is missing the node at slot %d", ref.Idx())
	}
	if p.kind != ref.Kind() {
		t.Fatalf("slot %d: kind %v, want %v", ref.Idx(), p.kind, ref.Kind())
	}
	if p.V != *ref.Value() {
		t.Fatalf("slot %d: payload was not copied", ref.Idx())
	}
	if p.NumChildren() != ref.NumChildren() {
		t.Fatalf("slot %d: %d children, want %d", ref.Idx(), p.NumChildren(), ref.NumChildren())
	}
	// A ring whose halves disagree is the corruption Check exists to catch on the
	// LAOT side, so the replica is held to the same standard.
	if p.nextSibling == nil || p.nextSibling.prevSibling != p || p.prevSibling.nextSibling != p {
		t.Fatalf("slot %d: replica sibling ring is half-linked", ref.Idx())
	}

	var kids []LAOTRef[T, kind]
	for c := range ref.AllChildren {
		kids = append(kids, c)
	}
	n, i := 1, 0
	for pc := range p.AllChildren {
		if i >= len(kids) {
			t.Fatalf("slot %d: replica has more children than the source", ref.Idx())
		}
		if pc.parent != p {
			t.Fatalf("slot %d: child %d does not point back at its parent", ref.Idx(), i)
		}
		n += checkTreeEqual(t, kids[i], pc)
		i++
	}
	if i != len(kids) {
		t.Fatalf("slot %d: replica has %d children, source has %d", ref.Idx(), i, len(kids))
	}
	return n
}
