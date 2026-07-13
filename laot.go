// Package intrusive implements a Large Array Of Things (LAOT) as described by
// Anton Mikhailov in https://www.youtube.com/watch?v=ShSGHb65f3M.
//
// A LAOT stores a forest of uniformly shaped nodes in one flat array, linked by
// integer indices rather than pointers. Children of a node form a circular
// doubly linked ring; a node that belongs to no ring is a ring of one.
//
// # The null sink
//
// Index 0 is the null sink. It is a real, allocated thing that is never handed
// out, never freed, and never owned by anyone. It exists so that no operation on
// an initialized LAOT has to panic or return an error:
//
//   - A link field equal to 0 means "none" and is never followed as a node.
//   - Allocation failure, a stale handle, a handle from another LAOT, and a
//     refused operation all resolve to the null ref.
//   - Reading and writing the null sink is legal. Garbage written there is only
//     reachable by starting from a null ref, so no live tree can be corrupted
//     by it.
//
// The contract is therefore: check the ref you were handed. [LAOTRef.IsNull]
// reports whether a ref resolves to the sink; operating on one anyway is a
// no-op or yields another null ref.
//
// # Lifecycle
//
// A LAOT must be [LAOT.Reset] before use: the zero LAOT has no backing array, so
// it has no null sink to absorb a dereference. Reuse it with [LAOT.Clear], which
// empties it while keeping its capacity, so a reuse costs no allocation.
//
// Both discard everything, and both leave every handle taken beforehand stale.
// Such a handle resolves to the null sink from then on, rather than silently
// naming whatever thing lands in its slot next.
package intrusive

import (
	"slices"
	"unsafe"
)

// thingidx indexes into [LAOT.arrthings]. Zero is the null sink, never a live thing.
type thingidx = uint32

// LAOT is a Large Array Of Thing. Its capacity is fixed between resets, so
// pointers returned by [LAOTRef.Value] stay valid until the next [LAOT.Reset] or
// [LAOT.Clear].
//
// The zero LAOT is not usable: it has no backing array, and so no null sink to
// absorb a dereference. [LAOT.Len], [LAOT.Cap], [LAOT.Check] and [LAOT.New] are
// safe on one, but dereferencing a ref taken from it panics. Reset it first.
type LAOT[T any, K comparable] struct {
	// lastAssignedSlot is the high water mark of slots ever handed out.
	lastAssignedSlot thingidx
	// freeHead is the head of a LIFO freelist chained through the NextSibling
	// of freed things. Push and pop are both O(1) at the head.
	freeHead thingidx
	// nlive counts things with a non-zero kind. Validated by Check.
	nlive     int
	arrthings []thing[T, K]
}

type thing[T any, K comparable] struct {
	// gen is bumped every time the slot is freed, so a handle to a recycled
	// slot can be told apart from a handle to the thing living there now.
	gen uint32

	parent thingidx
	// nextSibling doubles as the freelist link while the slot is free.
	nextSibling thingidx
	prevSibling thingidx
	// firstChild heads a circular ring. The last child is
	// thing(firstChild).PrevSibling, so no LastChild field is stored: it would
	// be derived state that could disagree with the ring.
	firstChild thingidx
	// kind is the zero value of K if and only if the slot is free. This is the
	// single source of truth for liveness, and it is what makes a double free
	// detectable before it can splice the freelist into a cycle.
	kind K
	V    T
}

// Kind exported for users of [LAOT.RawArray]. Setting Kind=0 is unsafe so only provide getter.
func (thing *thing[T, K]) Kind() K { return thing.kind }

// Reset discards every thing and resizes the LAOT to hold up to maxThings live
// things at once. Handles taken before the call are all stale afterwards.
func (laot *LAOT[T, K]) Reset(maxThings int) { laot.reset(maxThings) }

// Clear discards every thing but keeps the capacity, so reusing a LAOT costs no
// allocation. Handles taken before the call are all stale afterwards.
func (laot *LAOT[T, K]) Clear() { laot.reset(laot.Cap()) }

// SizePerItem returns the size of each individual item.
//
//	laot.SizePerItem() * laot.Cap() // Total memory used by LAOT.
func (laot *LAOT[T, K]) SizePerItem() int {
	return int(unsafe.Sizeof(laot.zerothing(0)))
}

func (laot *LAOT[T, K]) zerothing(gen uint32) thing[T, K] {
	return thing[T, K]{gen: gen}
}

// reset clears every slot this life ever handed out, then resizes. It is the
// single primitive behind Reset and Clear.
func (laot *LAOT[T, K]) reset(maxThings int) {
	if maxThings < 0 {
		maxThings = 0
	}
	// Clear before resizing, and clear the whole high water mark even when the
	// LAOT is about to shrink below it: a later Reset that grows back into these
	// slots must not find them still holding a live kind and a matching generation.
	//
	// Slots past the high water mark were never handed out, so they are already
	// clear -- zeroed by make, or cleared by the reset that ended the previous
	// life. That is what lets this cost what was used, not what was reserved, and
	// Check asserts it rather than trusting it.
	for i := thingidx(1); i <= laot.lastAssignedSlot; i++ {
		t := laot.thing(i)
		// The generation is the one field that must survive a reset. Bumping it is
		// what makes every handle from the previous life resolve to the null sink,
		// instead of silently naming whatever thing lands in its slot next.
		*t = laot.zerothing(t.gen + 1)
	}

	need := maxThings + 1 // Slot 0 is the null sink.
	if need > cap(laot.arrthings) {
		// Grow the full slice, never arrthings[:0]: Grow copies what the length
		// says, and a reallocation has to carry the generations across with it.
		laot.arrthings = slices.Grow(laot.arrthings, need-len(laot.arrthings))
	}
	laot.arrthings = laot.arrthings[:need]
	laot.arrthings[0] = laot.zerothing(0) // Scrub the sink. Its generation stays 0, forever.
	laot.lastAssignedSlot = 0
	laot.freeHead = 0
	laot.nlive = 0
}

// Cap returns the maximum number of live things.
func (laot *LAOT[T, K]) Cap() int {
	if len(laot.arrthings) == 0 {
		return 0
	}
	return len(laot.arrthings) - 1
}

// Len returns the number of live things.
func (laot *LAOT[T, K]) Len() int { return laot.nlive }

// New allocates a solitary, parentless thing of kind k. It returns the null ref
// if the LAOT is full, or if k is the zero value of K, which is reserved to mark
// free slots and so cannot name a live thing.
func (laot *LAOT[T, K]) New(k K) LAOTRef[T, K] {
	var zerok K
	if k == zerok {
		return laot.null()
	}
	return laot.Ref(laot.alloc(k))
}

// RawArray exported for users who need access to raw data for performance reasons.
// Match indices to a item in returned array to the LAOT directly with [LAOT.Ref] and back with [LAOTRef.Idx].
func (laot *LAOT[T, K]) RawArray() []thing[T, K] {
	return laot.arrthings
}

// All implements [iter.Seq] over every live thing, in slot order, ignoring the
// tree entirely.
//
// This is the access pattern a flat array exists for. It is a sequential sweep, so
// the hardware prefetcher works and it runs several times faster per thing than
// walking the tree does -- a tree walk chases a chain of dependent loads, and an
// index chain is no cheaper to chase than a pointer chain. Reach for this whenever
// the job is "touch everything" rather than "descend from here".
//
// The body may [LAOTRef.Delete] the thing it was handed. It may not rely on things
// created during the iteration being visited; they may land in a recycled slot
// already behind the cursor.
func (laot *LAOT[T, K]) All(yield func(LAOTRef[T, K]) bool) {
	if laot == nil {
		return
	}
	for i := thingidx(1); i <= laot.lastAssignedSlot; i++ {
		if laot.alive(i) && !yield(laot.Ref(i)) {
			return
		}
	}
}

// AllOfKind implements [iter.Seq] over every live thing of kind k, in slot order.
// It is [LAOT.All] with a filter, and carries the same caveats.
func (laot *LAOT[T, K]) AllOfKind(k K) func(yield func(LAOTRef[T, K]) bool) {
	return func(yield func(LAOTRef[T, K]) bool) {
		var zerok K
		if laot == nil || k == zerok {
			return // The zero kind marks free slots, so it names nothing live.
		}
		for i := thingidx(1); i <= laot.lastAssignedSlot; i++ {
			if laot.arrthings[i].kind == k && !yield(laot.Ref(i)) {
				return
			}
		}
	}
}

// Ref returns a handle to idx, tagged with the generation currently living
// there. Out of range indices yield the null ref.
func (laot *LAOT[T, K]) Ref(idx thingidx) LAOTRef[T, K] {
	if laot == nil || uint(idx) >= uint(len(laot.arrthings)) {
		return laot.null()
	}
	return LAOTRef[T, K]{laot: laot, idx: idx, gen: laot.arrthings[idx].gen}
}

func (laot *LAOT[T, K]) null() LAOTRef[T, K] { return LAOTRef[T, K]{laot: laot} }

// LAOTRef is a handle to a thing. It is an ephemeral cursor: get one, use it,
// drop it.
//
// Do not store a LAOTRef inside a T. It carries a back pointer to the arena,
// which defeats the point of a LAOT and makes the arena neither relocatable nor
// serializable. Store a bare index and call [LAOT.Ref] when you need to walk.
type LAOTRef[T any, K comparable] struct {
	laot *LAOT[T, K]
	idx  thingidx
	gen  uint32
}

// resolve turns a handle into a raw index, and is the single point at which that
// happens. Null, stale, out of range, foreign, and arena-less handles all resolve
// to the null sink.
func (laot *LAOT[T, K]) resolve(ref LAOTRef[T, K]) thingidx {
	if laot == nil || ref.laot != laot || uint(ref.idx) >= uint(len(laot.arrthings)) {
		return 0
	}
	var zerok K
	t := &laot.arrthings[ref.idx]
	if t.gen != ref.gen || t.kind == zerok {
		return 0 // Stale handle, or the slot is free. Index 0 lands here too: the sink is never live.
	}
	return ref.idx
}

// thing is raw, unchecked access. Index 0 yields the null sink.
//
// A nil LAOT has no sink to yield, so it manufactures one. That is the zero value
// of [LAOTRef] -- which every wrapper type built over a ref inherits as its own
// zero value -- and it has to absorb reads and writes like any other null ref
// rather than panicking, or the null-sink contract would stop one level above this
// package.
func (laot *LAOT[T, K]) thing(i thingidx) *thing[T, K] {
	if laot == nil {
		return new(thing[T, K])
	}
	return &laot.arrthings[i]
}

func (laot *LAOT[T, K]) alive(i thingidx) bool {
	var zerok K
	return i != 0 && uint(i) < uint(len(laot.arrthings)) && laot.arrthings[i].kind != zerok
}

// alloc pops the freelist, else bumps the high water mark. It returns 0 when the
// LAOT is full. The returned thing is zeroed except for its generation, and is a
// ring of one.
func (laot *LAOT[T, K]) alloc(k K) thingidx {
	var i thingidx
	switch {
	case laot.freeHead != 0:
		i = laot.freeHead
		laot.freeHead = laot.thing(i).nextSibling
	case int(laot.lastAssignedSlot)+1 < len(laot.arrthings):
		laot.lastAssignedSlot++
		i = laot.lastAssignedSlot
	default:
		return 0 // Full.
	}
	t := laot.thing(i)
	gen := t.gen // Survives the reuse; that is what makes old handles detectably stale.
	*t = thing[T, K]{gen: gen, kind: k, nextSibling: i, prevSibling: i}
	laot.nlive++
	return i
}

// free zeroes i and pushes it onto the freelist. It assumes i is already
// unlinked from any ring.
func (laot *LAOT[T, K]) free(i thingidx) {
	if i == 0 {
		return // Never free the sink: bumping its generation would poison every null handle.
	}
	t := laot.thing(i)
	var zerok K
	if t.kind == zerok {
		return // Already free. Without this, a double free splices the freelist into a cycle.
	}
	*t = laot.zerothing(t.gen + 1)
	t.nextSibling = laot.freeHead
	laot.freeHead = i
	laot.nlive--
}

// unlink splices i out of its sibling ring, re-seats its parent's FirstChild if
// i headed the ring, and leaves i solitary and parentless. It is idempotent.
//
// There is no null check here, and none is needed: a solitary node has
// prev == next == i, so the splice writes are self writes; and a parentless node
// writes to the sink, which is harmless by contract.
func (laot *LAOT[T, K]) unlink(i thingidx) {
	t := laot.thing(i)
	prev, next := t.prevSibling, t.nextSibling
	laot.thing(prev).nextSibling = next
	laot.thing(next).prevSibling = prev

	p := laot.thing(t.parent)
	if p.firstChild == i {
		if next == i {
			p.firstChild = 0 // i was the only child.
		} else {
			p.firstChild = next
		}
	}
	t.parent = 0
	t.nextSibling, t.prevSibling = i, i // Solitary is a ring of one.
}

// linkAfter splices solitary i into anchor's ring, directly after anchor. It does
// not touch Parent; callers set it.
func (laot *LAOT[T, K]) linkAfter(anchor, i thingidx) {
	at, it := laot.thing(anchor), laot.thing(i)
	next := at.nextSibling
	at.nextSibling = i
	it.prevSibling = anchor
	it.nextSibling = next
	laot.thing(next).prevSibling = i
}

// tail returns the last child of p, or 0 if p has none.
func (laot *LAOT[T, K]) tail(p thingidx) thingidx {
	first := laot.thing(p).firstChild
	if first == 0 {
		return 0
	}
	return laot.thing(first).prevSibling
}

// appendChild detaches c from wherever it was and links it as p's last child.
func (laot *LAOT[T, K]) appendChild(p, c thingidx) {
	laot.unlink(c)
	laot.thing(c).parent = p
	first := laot.thing(p).firstChild
	if first == 0 {
		laot.thing(p).firstChild = c // Already a ring of one, courtesy of unlink.
		return
	}
	laot.linkAfter(laot.thing(first).prevSibling, c)
}

// isAncestor reports whether anc is i or one of i's ancestors. It is the cycle
// guard: linking a node beneath its own descendant would turn the tree into a
// graph, and every parent walk in this package would then run forever.
func (laot *LAOT[T, K]) isAncestor(anc, i thingidx) bool {
	for i != 0 {
		if i == anc {
			return true
		}
		i = laot.thing(i).parent
	}
	return false
}

// ringLen counts the members of the ring headed by first.
func (laot *LAOT[T, K]) ringLen(first thingidx) int {
	if first == 0 {
		return 0
	}
	n := 0
	for c := first; ; {
		n++
		c = laot.thing(c).nextSibling
		if c == first || c == 0 {
			return n
		}
	}
}

// freeSubtree frees i and every one of its descendants.
func (laot *LAOT[T, K]) freeSubtree(i thingidx) {
	if i == 0 {
		return
	}
	first := laot.thing(i).firstChild
	if first != 0 {
		for c := first; ; {
			next := laot.thing(c).nextSibling // Read before the free clobbers it.
			laot.freeSubtree(c)
			if next == first {
				break
			}
			c = next
		}
	}
	laot.free(i)
}

// IsNull reports whether ref resolves to the null sink: it is the null ref, or
// its thing has been deleted, or it names a slot that has since been recycled.
func (ref LAOTRef[T, K]) IsNull() bool { return ref.laot == nil || ref.laot.resolve(ref) == 0 }

// Null returns the null ref of ref's LAOT. It is what a lookup returns when it
// finds nothing: a null bound to the same arena, so that the chain that follows
// sinks into slot 0 rather than into a manufactured one.
func (ref LAOTRef[T, K]) Null() LAOTRef[T, K] { return ref.laot.null() }

// IsValid reports whether ref names a live thing.
func (ref LAOTRef[T, K]) IsValid() bool { return !ref.IsNull() }

// thing resolves ref. Null, stale, and deleted refs all yield the null sink,
// which is safe to read and to write.
func (ref LAOTRef[T, K]) thing() *thing[T, K] { return ref.laot.thing(ref.laot.resolve(ref)) }

// Value returns a pointer to the stored value. The pointer stays valid for the
// life of the LAOT, since the backing array never moves. A null ref yields a
// pointer into the sink.
func (ref LAOTRef[T, K]) Value() *T { return &ref.thing().V }

// Set assigns the stored value and returns ref, so that allocating a thing and
// initializing it chain into one expression. Setting through a null ref writes to
// the sink, harmlessly.
func (ref LAOTRef[T, K]) Set(v T) LAOTRef[T, K] {
	ref.thing().V = v
	return ref
}

// Update applies f to the stored value in place and returns ref. It is the
// chainable form of [LAOTRef.Value]: a fluent layer built over a LAOT needs it to
// stay fluent for the fields it has no dedicated verb for. Updating through a null
// ref applies f to the sink, harmlessly.
func (ref LAOTRef[T, K]) Update(f func(*T)) LAOTRef[T, K] {
	f(&ref.thing().V)
	return ref
}

// Kind returns the thing's kind, or the zero K for a null ref.
func (ref LAOTRef[T, K]) Kind() K { return ref.thing().kind }

// Idx returns the raw index, suitable for storing inside a T. Pair it with
// [LAOT.Ref] to get a handle back.
func (ref LAOTRef[T, K]) Idx() thingidx { return ref.laot.resolve(ref) }

func (ref LAOTRef[T, K]) Parent() LAOTRef[T, K] { return ref.laot.Ref(ref.thing().parent) }
func (ref LAOTRef[T, K]) Sib() LAOTRef[T, K]    { return ref.laot.Ref(ref.thing().nextSibling) }
func (ref LAOTRef[T, K]) SibPrev() LAOTRef[T, K] {
	return ref.laot.Ref(ref.thing().prevSibling)
}
func (ref LAOTRef[T, K]) FirstChild() LAOTRef[T, K] {
	return ref.laot.Ref(ref.thing().firstChild)
}

// LastChild returns the last child of ref, derived from the ring rather than stored.
func (ref LAOTRef[T, K]) LastChild() LAOTRef[T, K] {
	return ref.laot.Ref(ref.laot.tail(ref.laot.resolve(ref)))
}

func (ref LAOTRef[T, K]) HasParent() bool   { return ref.thing().parent != 0 }
func (ref LAOTRef[T, K]) HasChildren() bool { return ref.thing().firstChild != 0 }

// NumChildren returns the number of direct children of ref.
func (ref LAOTRef[T, K]) NumChildren() int {
	return ref.laot.ringLen(ref.thing().firstChild)
}

// AllChildren implements [iter.Seq] over the direct children of ref, in ring order.
//
// The body may [LAOTRef.Delete] or [LAOTRef.Orphan] the child it was handed —
// including the first one. Any other structural change to this ring during
// iteration is undefined.
//
// TODO(perf): a tree walk built on this costs roughly 2-3x the same walk over a
// pointer tree, and none of that is a cache effect -- the dependent-load chain is
// identical. It is validation: every node is resolved twice (once here, once by
// whatever the body calls), each resolve doing a bounds check, a generation compare
// and a kind compare, on top of the ring pre-count below. A walk that resolved once
// per node and skipped the pre-count would close most of the gap, but the pre-count
// is exactly what makes delete-during-iteration safe, so it wants to be a second
// iterator with a narrower contract rather than a change to this one. Use
// [LAOT.All] instead wherever the job does not actually need the tree.
func (ref LAOTRef[T, K]) AllChildren(yield func(LAOTRef[T, K]) bool) {
	laot := ref.laot
	first := ref.thing().firstChild
	// Counting the ring up front, then walking a fixed number of steps and
	// reading the next index before each yield, is what lets the body remove the
	// node it is looking at. Terminating on "came back to the head" instead would
	// loop forever the moment the body removed the head.
	laot.iterRing(first, laot.ringLen(first), yield)
}

// AllSiblings implements [iter.Seq] over ref's sibling ring, starting at ref and
// including it. A solitary thing yields only itself. The same mutation rule as
// [LAOTRef.AllChildren] applies.
func (ref LAOTRef[T, K]) AllSiblings(yield func(LAOTRef[T, K]) bool) {
	laot := ref.laot
	self := laot.resolve(ref)
	if self == 0 {
		return
	}
	laot.iterRing(self, laot.ringLen(self), yield)
}

func (laot *LAOT[T, K]) iterRing(first thingidx, n int, yield func(LAOTRef[T, K]) bool) {
	c := first
	for i := 0; i < n; i++ {
		next := laot.thing(c).nextSibling
		if !yield(laot.Ref(c)) {
			return
		}
		c = next
	}
}

// NewChild allocates a thing of kind k and appends it to ref's children. It
// returns the null ref if ref is not live, if k is the zero K, or if the LAOT is
// full.
func (ref LAOTRef[T, K]) NewChild(k K) LAOTRef[T, K] {
	laot := ref.laot
	if laot.resolve(ref) == 0 {
		return laot.null()
	}
	child := laot.New(k)
	if child.IsNull() {
		return child
	}
	return ref.AdoptChild(child)
}

// AdoptChild appends child to ref's children, detaching it from its previous
// parent and sibling ring first. Its former siblings stay where they are: sibling
// links only ever connect things that share a parent, and that is what keeps the
// ring and the Parent field from ever disagreeing. To move a whole child ring at
// once, use [LAOTRef.AdoptChildrenOf].
//
// It returns child, or the null ref if the adoption is refused: either side not
// live, child from a different LAOT, or child being ref itself or one of ref's
// ancestors, which would cycle the tree.
func (ref LAOTRef[T, K]) AdoptChild(child LAOTRef[T, K]) LAOTRef[T, K] {
	laot := ref.laot
	p, c := laot.resolve(ref), laot.resolve(child)
	if p == 0 || c == 0 || laot.isAncestor(c, p) {
		return laot.null()
	}
	laot.appendChild(p, c)
	return laot.Ref(c)
}

// InsertAfter places node directly after ref in ref's sibling ring, giving it
// ref's parent and detaching it from its own ring first. It returns node, or the
// null ref if refused.
func (ref LAOTRef[T, K]) InsertAfter(node LAOTRef[T, K]) LAOTRef[T, K] {
	return ref.insert(node, false)
}

// InsertBefore places node directly before ref in ref's sibling ring, giving it
// ref's parent and detaching it from its own ring first. It returns node, or the
// null ref if refused.
//
// Inserting before the head child re-seats the parent's FirstChild onto node, so
// node really does become the first child. Without that, the ring being circular
// would quietly make it the last one instead.
func (ref LAOTRef[T, K]) InsertBefore(node LAOTRef[T, K]) LAOTRef[T, K] {
	return ref.insert(node, true)
}

func (ref LAOTRef[T, K]) insert(node LAOTRef[T, K], before bool) LAOTRef[T, K] {
	laot := ref.laot
	a, n := laot.resolve(ref), laot.resolve(node)
	if a == 0 || n == 0 || a == n {
		return laot.null()
	}
	parent := laot.thing(a).parent
	if laot.isAncestor(n, parent) {
		return laot.null() // node is parent, or an ancestor of it: would cycle the tree.
	}
	laot.unlink(n) // May re-seat parent's FirstChild if n was the head; we fix it up below.
	laot.thing(n).parent = parent
	anchor := a
	if before {
		anchor = laot.thing(a).prevSibling
	}
	laot.linkAfter(anchor, n)
	if before && laot.thing(parent).firstChild == a {
		laot.thing(parent).firstChild = n // n goes ahead of the old head, so it is the head now.
	}
	return laot.Ref(n)
}

// AdoptChildrenOf moves every child of other onto the end of ref's child ring,
// in order, leaving other childless.
//
// This is the operation that "adopt a child along with its siblings" wants to be.
// It is separate from [LAOTRef.AdoptChild] because it carries an obligation that
// AdoptChild does not: every moved node needs its Parent rewritten, which is O(n).
// Skipping that rewrite is what leaves a node reachable from one parent's ring
// while its Parent field still names another, and every later unlink and delete
// then does its surgery on the wrong ring.
func (ref LAOTRef[T, K]) AdoptChildrenOf(other LAOTRef[T, K]) {
	laot := ref.laot
	p, o := laot.resolve(ref), laot.resolve(other)
	if p == 0 || o == 0 || p == o || laot.isAncestor(o, p) {
		return
	}
	first := laot.thing(o).firstChild
	if first == 0 {
		return
	}
	for c := first; ; {
		next := laot.thing(c).nextSibling
		laot.thing(c).parent = p
		if next == first {
			break
		}
		c = next
	}
	laot.thing(o).firstChild = 0

	pfirst := laot.thing(p).firstChild
	if pfirst == 0 {
		laot.thing(p).firstChild = first
		return
	}
	// Splice the whole ring onto p's tail in O(1).
	last, ptail := laot.thing(first).prevSibling, laot.thing(pfirst).prevSibling
	laot.thing(ptail).nextSibling = first
	laot.thing(first).prevSibling = ptail
	laot.thing(last).nextSibling = pfirst
	laot.thing(pfirst).prevSibling = last
}

// Orphan detaches ref from its parent and siblings. ref stays alive as a solitary
// root and keeps its own children.
func (ref LAOTRef[T, K]) Orphan() {
	laot := ref.laot
	if i := laot.resolve(ref); i != 0 {
		laot.unlink(i)
	}
}

// Delete frees ref and its entire subtree. The slots are recycled, and every
// outstanding handle to them goes stale: such a handle resolves to the null sink
// from now on, rather than silently addressing whatever thing lands there next.
func (ref LAOTRef[T, K]) Delete() {
	laot := ref.laot
	i := laot.resolve(ref)
	if i == 0 {
		return
	}
	laot.unlink(i) // Detach first, or the parent's ring would be left linking into a free slot.
	laot.freeSubtree(i)
}
