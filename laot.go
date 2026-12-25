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
//   - Allocation failure, a stale ref, a ref from another LAOT, and a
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
// A LAOT must be given memory before use: the zero LAOT has no backing array, so it
// has no null sink to absorb a dereference. [LAOT.Attach] views memory the caller
// provides, a [Header] and an array of [Thing], as it is. [LAOT.Allocate] attaches
// newly allocated memory, and is the only method that allocates. Reuse either with
// [LAOT.Clear], which empties the LAOT in place.
//
// Clear leaves every ref taken beforehand stale. Such a ref resolves to the
// null sink from then on, rather than silently naming whatever thing lands in its
// slot next. Attach and Allocate cannot do that, since generations live in the
// memory they replace: drop the refs taken before them, unless the memory
// attached is a copy of the one they were taken from.
//
// # Plain state
//
// The Header and the Things are all of a LAOT's state: words with no pointer in
// them. Declared inside a larger value, such as the state of a deterministic
// simulation, they are copied, checksummed and saved with it, and a byte copy
// attached elsewhere is the same LAOT. A [Ref] stored inside that state names the
// same thing in every copy. For a Thing to hold no padding, give it a 32-bit kind and
// a T whose size is a multiple of 4.
//
// # Bounded loops
//
// Every loop over links stops after as many steps as the LAOT has slots, so links
// that loaded bytes corrupted cannot hang an operation, and a link past the end
// resolves to the null sink rather than panicking. Such an operation refuses or
// stops early, and [LAOT.Check] reports the corruption.
package intrusive

import (
	"errors"
	"unsafe"
)

// thingidx indexes into [LAOT.arrthings]. Zero is the null sink, never a live thing.
type thingidx = uint32

// LAOT is a Large Array Of Thing. Its capacity is that of the memory it is attached
// to and never grows, so pointers returned by [LAOTRef.Value] stay valid until the
// next [LAOT.Attach], [LAOT.Allocate] or [LAOT.Clear].
//
// The zero LAOT is not usable: it has no backing array, and so no null sink to
// absorb a dereference. [LAOT.Len], [LAOT.Cap], [LAOT.Check] and [LAOT.New] are
// safe on one, but dereferencing a ref taken from it panics. Attach or
// allocate it first.
type LAOT[T any, K comparable] struct {
	hdr       *Header
	arrthings []Thing[T, K]
}

// Header is the bookkeeping of a LAOT: four words, which with its [Thing] array are
// all of its state. Declare one next to the array to [LAOT.Attach] them.
type Header struct {
	// last is the high water mark of slots ever handed out.
	last thingidx
	// free is the head of a LIFO freelist chained through the nextSibling of freed
	// things. Push and pop are both O(1) at the head.
	free thingidx
	// live counts things with a non-zero kind. Validated by Check.
	live uint32
	// full counts the things not made because the LAOT was full.
	full uint32
}

var (
	errNoSink = errors.New("intrusive: attach needs at least one thing, the null sink")
	errHeader = errors.New("intrusive: header out of range of its things")
)

// Thing is one slot of a LAOT: five words of links, a kind and a value. Declare an
// array of them, one more than the things it should hold, to [LAOT.Attach] it.
type Thing[T any, K comparable] struct {
	// gen is bumped every time the slot is freed, so a ref to a recycled
	// slot can be told apart from a ref to the thing living there now.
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
func (thing *Thing[T, K]) Kind() K { return thing.kind }

// Allocate attaches the LAOT to newly allocated memory that holds up to maxThings
// live things at once, leaving any memory it was attached to as it was. It is
// [LAOT.Attach] with a new [Header] and maxThings+1 new things, the extra one being
// the null sink. Drop refs taken before the call: the new memory knows nothing of
// them, so one may name a new thing. To empty a LAOT, use [LAOT.Clear].
func (laot *LAOT[T, K]) Allocate(maxThings int) {
	things := make([]Thing[T, K], max(maxThings, 0)+1)
	if err := laot.Attach(new(Header), things); err != nil {
		panic(err) // More things than an index can name.
	}
}

// Attach makes the LAOT a view of h and things, memory the caller owns, as they
// are: zeroed memory is an empty LAOT, and a byte copy of another LAOT's is that
// LAOT. It holds up to len(things)-1 live things; things[0] is the null sink. It
// returns an error, and leaves the LAOT as it was, if things is empty or h is out of
// range of things. It checks no link: [LAOT.Check] does. Drop refs taken before the
// call, unless things is a copy of the memory they were taken from.
func (laot *LAOT[T, K]) Attach(h *Header, things []Thing[T, K]) error {
	if h == nil || len(things) == 0 || uint64(len(things)) > 1<<32 {
		return errNoSink
	}
	if n := uint32(len(things) - 1); h.last > n || h.free > h.last || h.live > h.last {
		return errHeader
	}
	*laot = LAOT[T, K]{hdr: h, arrthings: things}
	return nil
}

// Clear discards every thing in place, keeping the memory and so the capacity. It
// does not allocate. Refs taken before the call are all stale afterwards. It does
// nothing to the zero LAOT, which has no memory to clear.
func (laot *LAOT[T, K]) Clear() {
	if laot.hdr == nil {
		return
	}
	// Slots past the high water mark were never handed out, so they are already
	// clear: zeroed memory, or cleared by an earlier Clear. That is what lets this
	// cost what was used, not what was reserved, and Check asserts it rather than
	// trusting it.
	for i, high := thingidx(1), laot.high(); i <= high; i++ {
		t := laot.thing(i)
		// The generation is the one field that must survive. Bumping it is what makes
		// every ref from the previous life resolve to the null sink, instead of
		// silently naming whatever thing lands in its slot next.
		*t = laot.zerothing(t.gen + 1)
	}
	laot.arrthings[0] = laot.zerothing(0) // Scrub the sink. Its generation stays 0, forever.
	*laot.hdr = Header{}
}

// Full returns how many things were not made because the LAOT was full, since the
// last Clear. The count is part of the [Header], so Attach carries it over.
func (laot *LAOT[T, K]) Full() int {
	if laot.hdr == nil {
		return 0
	}
	return int(laot.hdr.full)
}

// SizePerItem returns the size of each individual item.
//
//	laot.SizePerItem() * laot.Cap() // Total memory used by LAOT.
func (laot *LAOT[T, K]) SizePerItem() int {
	return int(unsafe.Sizeof(laot.zerothing(0)))
}

func (laot *LAOT[T, K]) zerothing(gen uint32) Thing[T, K] {
	return Thing[T, K]{gen: gen}
}

// high returns the high water mark, within the array however corrupt the header.
func (laot *LAOT[T, K]) high() thingidx {
	if laot.hdr == nil || len(laot.arrthings) == 0 {
		return 0
	}
	return min(laot.hdr.last, thingidx(len(laot.arrthings)-1))
}

// Cap returns the maximum number of live things.
func (laot *LAOT[T, K]) Cap() int {
	if len(laot.arrthings) == 0 {
		return 0
	}
	return len(laot.arrthings) - 1
}

// Len returns the number of live things.
func (laot *LAOT[T, K]) Len() int {
	if laot.hdr == nil {
		return 0
	}
	return int(laot.hdr.live)
}

// New allocates a solitary, parentless thing of kind k. It returns the null ref
// if the LAOT is full, counted by [LAOT.Full], or if k is the zero value of K, which
// is reserved to mark free slots and so cannot name a live thing.
func (laot *LAOT[T, K]) New(k K) LAOTRef[T, K] {
	var zerok K
	if k == zerok || laot.hdr == nil {
		return laot.null()
	}
	return laot.At(laot.alloc(k))
}

// RawArray exported for users who need access to raw data for performance reasons.
// Match indices to a item in returned array to the LAOT directly with [LAOT.At] and back with [LAOTRef.Idx].
func (laot *LAOT[T, K]) RawArray() []Thing[T, K] {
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
	for i, high := thingidx(1), laot.high(); i <= high; i++ {
		if laot.alive(i) && !yield(laot.At(i)) {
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
		for i, high := thingidx(1), laot.high(); i <= high; i++ {
			if laot.arrthings[i].kind == k && !yield(laot.At(i)) {
				return
			}
		}
	}
}

// At returns a [LAOTRef] to idx, tagged with the generation currently living
// there. Out of range indices yield the null ref. It is for walking: an index
// stored across a delete names whatever thing lands in its slot next. Store a
// [Ref] instead.
func (laot *LAOT[T, K]) At(idx thingidx) LAOTRef[T, K] {
	if laot == nil || uint(idx) >= uint(len(laot.arrthings)) {
		return laot.null()
	}
	return LAOTRef[T, K]{laot: laot, r: Ref{Idx: idx, Gen: laot.arrthings[idx].gen}}
}

func (laot *LAOT[T, K]) null() LAOTRef[T, K] { return LAOTRef[T, K]{laot: laot} }

// LAOTRef is a reference to a [Thing] in the [LAOT] and provides primitives to walk the LAOT tree.
// It is invalidated on LAOT generation advance and will return null thing when stale.
// Keep in mind it stores a pointer to the LAOT and thus is not suitable to be stored within a T
// nor sending over the wire- use a [Ref] for those cases via [LAOTRef.Ref].
type LAOTRef[T any, K comparable] struct {
	laot *LAOT[T, K]
	r    Ref
}

// Ref is a [LAOTRef] without the [LAOT] pointer, just Idx and Gen fields.
// It can live within a T without compromising GC scan and can easily be sent over the wire.
// It does not know which LAOT it came from. Used on an unrelated LAOT, it may name
// a different live thing that has the same index and generation.
type Ref struct{ Idx, Gen uint32 }

// Ref returns ref without its LAOT, which is the form to store, or the zero Ref if
// ref is null. [LAOT.AtRef] is the way back.
func (ref LAOTRef[T, K]) Ref() Ref {
	if ref.IsNull() {
		return Ref{}
	}
	return ref.r
}

// AtRef binds r to the LAOT, so that the thing it names can be used. It returns the
// null ref if r is stale.
func (laot *LAOT[T, K]) AtRef(r Ref) LAOTRef[T, K] {
	ref := LAOTRef[T, K]{laot: laot, r: r}
	if laot.resolve(ref) == 0 {
		return laot.null()
	}
	return ref
}

// resolve turns a ref into a raw index, and is the single point at which that
// happens. Null, stale, out of range, foreign, and arena-less refs all resolve
// to the null sink.
func (laot *LAOT[T, K]) resolve(ref LAOTRef[T, K]) thingidx {
	if laot == nil || ref.laot != laot || uint(ref.r.Idx) >= uint(len(laot.arrthings)) {
		return 0
	}
	var zerok K
	t := &laot.arrthings[ref.r.Idx]
	if t.gen != ref.r.Gen || t.kind == zerok {
		return 0 // Stale ref, or the slot is free. Index 0 lands here too: the sink is never live.
	}
	return ref.r.Idx
}

// thing is raw, unchecked access. Index 0 yields the null sink, and so does an
// index past the end, which only corrupt bytes can hold.
//
// A nil LAOT has no sink to yield, so it manufactures one. That is the zero value
// of [LAOTRef] -- which every wrapper type built over a ref inherits as its own
// zero value -- and it has to absorb reads and writes like any other null ref
// rather than panicking, or the null-sink contract would stop one level above this
// package.
func (laot *LAOT[T, K]) thing(i thingidx) *Thing[T, K] {
	if laot == nil {
		return new(Thing[T, K])
	}
	if uint(i) >= uint(len(laot.arrthings)) {
		i = 0
	}
	return &laot.arrthings[i]
}

func (laot *LAOT[T, K]) alive(i thingidx) bool {
	var zerok K
	return i != 0 && uint(i) < uint(len(laot.arrthings)) && laot.arrthings[i].kind != zerok
}

// alloc pops the freelist, else bumps the high water mark. It returns 0 when the
// LAOT is full, and counts it. The returned thing is zeroed except for its
// generation, and is a ring of one.
func (laot *LAOT[T, K]) alloc(k K) thingidx {
	h := laot.hdr
	var (
		i     thingidx
		zerok K
	)
	switch {
	case h.free != 0:
		i = h.free
		if uint(i) >= uint(len(laot.arrthings)) || laot.arrthings[i].kind != zerok {
			return 0 // A freelist into a live slot or past the end: corrupt bytes. Refuse to hand out a live thing.
		}
		h.free = laot.arrthings[i].nextSibling
	case uint64(h.last)+1 < uint64(len(laot.arrthings)):
		h.last++
		i = h.last
	default:
		h.full++
		return 0
	}
	t := laot.thing(i)
	gen := t.gen // Survives the reuse; that is what makes old refs detectably stale.
	*t = Thing[T, K]{gen: gen, kind: k, nextSibling: i, prevSibling: i}
	h.live++
	return i
}

// free zeroes i and pushes it onto the freelist. It assumes i is already
// unlinked from any ring.
func (laot *LAOT[T, K]) free(i thingidx) {
	if i == 0 {
		return // Never free the sink: bumping its generation would poison every null ref.
	}
	t := laot.thing(i)
	var zerok K
	if t.kind == zerok {
		return // Already free. Without this, a double free splices the freelist into a cycle.
	}
	*t = laot.zerothing(t.gen + 1)
	t.nextSibling = laot.hdr.free
	laot.hdr.free = i
	laot.hdr.live--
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
// graph, and every parent walk in this package would then run forever. A chain
// longer than the LAOT, which only corrupt bytes can hold, counts as a cycle, so the
// operation asking is refused.
func (laot *LAOT[T, K]) isAncestor(anc, i thingidx) bool {
	for range len(laot.arrthings) { // Proven: a chain visits each slot once, then reaches 0.
		if i == 0 {
			return false
		}
		if i == anc {
			return true
		}
		i = laot.thing(i).parent
	}
	return true
}

// ringLen counts the members of the ring headed by first. A ring that does not
// close within the LAOT, which only corrupt bytes can hold, counts as one that holds
// every slot, so a walk over it still ends.
func (laot *LAOT[T, K]) ringLen(first thingidx) int {
	if first == 0 {
		return 0
	}
	c := first
	for n := 1; n < len(laot.arrthings); n++ { // Proven: a ring holds each live slot once.
		c = laot.thing(c).nextSibling
		if c == first || c == 0 {
			return n
		}
	}
	return len(laot.arrthings) - 1
}

// freeSubtree frees root, which is parentless and solitary, and every one of its
// descendants, children before parents and in ring order. It does not recurse, as a
// deep tree would overflow a small stack, and it edits no link of a thing it has not
// freed: it goes down first children to a leaf, frees it, and carries on down from
// the leaf's next sibling, or back up to its parent after the last one. The last is
// the one whose next sibling is its parent's first child, which stays as it was
// until the parent is freed.
func (laot *LAOT[T, K]) freeSubtree(root thingidx) {
	i, down := root, true
	for range 2 * len(laot.arrthings) { // Proven: each step goes down into a thing, once each, or frees one.
		t := laot.thing(i)
		if down && t.firstChild != 0 {
			i = t.firstChild
			continue
		}
		if i == root || i == 0 {
			laot.free(i)
			return
		}
		p, next := t.parent, t.nextSibling
		laot.free(i)
		if next == laot.thing(p).firstChild {
			i, down = p, false
		} else {
			i, down = next, true
		}
	}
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
func (ref LAOTRef[T, K]) thing() *Thing[T, K] { return ref.laot.thing(ref.laot.resolve(ref)) }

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
// [LAOT.At] to get a ref back.
func (ref LAOTRef[T, K]) Idx() thingidx { return ref.laot.resolve(ref) }

func (ref LAOTRef[T, K]) Parent() LAOTRef[T, K] { return ref.laot.At(ref.thing().parent) }
func (ref LAOTRef[T, K]) Sib() LAOTRef[T, K]    { return ref.laot.At(ref.thing().nextSibling) }
func (ref LAOTRef[T, K]) SibPrev() LAOTRef[T, K] {
	return ref.laot.At(ref.thing().prevSibling)
}
func (ref LAOTRef[T, K]) FirstChild() LAOTRef[T, K] {
	return ref.laot.At(ref.thing().firstChild)
}

// LastChild returns the last child of ref, derived from the ring rather than stored.
func (ref LAOTRef[T, K]) LastChild() LAOTRef[T, K] {
	return ref.laot.At(ref.laot.tail(ref.laot.resolve(ref)))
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
		if !yield(laot.At(c)) {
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
	return laot.At(c)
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
	return laot.At(n)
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
	c := first
	for range len(laot.arrthings) { // Proven: a ring holds each live slot once.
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
// outstanding ref to them goes stale: such a ref resolves to the null sink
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
