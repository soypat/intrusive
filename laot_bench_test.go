package intrusive

import (
	"math/rand/v2"
	"runtime"
	"testing"
	"unsafe"
)

// These benchmarks back the "Compact, and invisible to the GC" table in the
// README. They compare a LAOT against the pointer tree it replaces, on the same
// node count, the same tree shape and the same per-node payload, and they report
// what the collector actually sees:
//
//   - ns/op on BenchmarkGCMark is the wall time of one runtime.GC() with the
//     structure live and nothing else on the heap. That is a whole cycle, mark
//     included; it is the cost the tree imposes on every collection for as long
//     as it exists.
//   - BenchmarkHeapFootprint reports the heap objects and the bytes the structure
//     adds. Objects is the number that matters: mark cost tracks objects far more
//     than it tracks bytes.
//
// Run them with:
//
//	go test -run '^$' -bench 'GCMark|HeapFootprint' -benchtime 20x
const (
	// gcNodes is the tree size the README quotes.
	gcNodes = 200_000
	// Fixed seeds keep the tree shape identical across variants and across runs.
	gcSeedA, gcSeedB = 0x1a075f9b7c31e2d4, 0x6f3d9a1c5e820b47
)

// gcPayload is a pointer-free payload, sized so that thing[gcPayload, kind] is
// 64 bytes: 4 B generation, 4 link indices at 4 B each, one byte of kind, 3 of
// padding, and 40 bytes of T.
type gcPayload [10]uint32

// gcPayloadStr is the same 64 bytes, except one field is a string. That single
// pointer is what puts the whole arena back on the collector's scan list, which
// is the claim the laot-string variant exists to measure. The strings all point
// into one shared backing array, so the variant adds no extra heap objects: what
// it measures is the scan, not the allocation.
type gcPayloadStr struct {
	s string
	w [6]uint32
}

// gcStrBacking is the one heap object every gcPayloadStr string points into.
var gcStrBacking = func() string {
	b := make([]byte, 1024)
	for i := range b {
		b[i] = byte('a' + i%26)
	}
	return string(b)
}()

// ptrNode is the textbook tree a LAOT replaces: same fields, same circular child
// ring, pointers instead of indices. On a 64-bit target it is 4 pointers plus the
// kind plus the payload.
type ptrNode struct {
	parent      *ptrNode
	nextSibling *ptrNode
	prevSibling *ptrNode
	firstChild  *ptrNode
	kind        kind
	V           gcPayload
}

// appendChild mirrors LAOT.appendChild: the children of a node form a circular
// doubly linked ring, and the last child is firstChild.prevSibling.
func (p *ptrNode) appendChild(c *ptrNode) {
	c.parent = p
	first := p.firstChild
	if first == nil {
		p.firstChild = c
		c.nextSibling, c.prevSibling = c, c
		return
	}
	last := first.prevSibling
	last.nextSibling = c
	c.prevSibling = last
	c.nextSibling = first
	first.prevSibling = c
}

// buildPtrTree grows an n node tree by hanging each new node off a uniformly
// chosen existing one. The scratch slice of every node is dropped on return, so
// a collection afterwards sees the tree and nothing else.
func buildPtrTree(n int) *ptrNode {
	rng := rand.New(rand.NewPCG(gcSeedA, gcSeedB))
	root := &ptrNode{kind: kindNode}
	nodes := make([]*ptrNode, 1, n)
	nodes[0] = root
	for i := 1; i < n; i++ {
		c := &ptrNode{kind: kindNode}
		nodes[rng.IntN(len(nodes))].appendChild(c)
		nodes = append(nodes, c)
	}
	return root
}

// buildLAOT grows the same shape in a LAOT. Its scratch slice holds indices, not
// refs: a []LAOTRef would carry a LAOT pointer per entry and put pointers back
// into the very thing being measured.
func buildLAOT[T any](n int, set func(i int, v *T)) *LAOT[T, kind] {
	rng := rand.New(rand.NewPCG(gcSeedA, gcSeedB))
	laot := new(LAOT[T, kind])
	laot.Reset(n)
	idxs := make([]thingidx, 1, n)
	idxs[0] = laot.New(kindNode).Idx()
	for i := 1; i < n; i++ {
		c := laot.Ref(idxs[rng.IntN(len(idxs))]).NewChild(kindNode)
		if set != nil {
			set(i, c.Value())
		}
		idxs = append(idxs, c.Idx())
	}
	return laot
}

func buildLAOTPlain(n int) *LAOT[gcPayload, kind] {
	return buildLAOT[gcPayload](n, nil)
}

func buildLAOTStr(n int) *LAOT[gcPayloadStr, kind] {
	return buildLAOT(n, func(i int, v *gcPayloadStr) {
		off := i % (len(gcStrBacking) - 16)
		v.s = gcStrBacking[off : off+16]
	})
}

// gcSink keeps the structure under test reachable, and reachable only through
// this one root, for the duration of the measurement.
var gcSink any

// BenchmarkGCMark times a full collection with each structure live. The empty
// case is the floor: whatever the test binary itself costs to collect.
func BenchmarkGCMark(b *testing.B) {
	b.Run("empty", func(b *testing.B) { benchGCMark(b, func() any { return nil }) })
	b.Run("ptrtree", func(b *testing.B) { benchGCMark(b, func() any { return buildPtrTree(gcNodes) }) })
	b.Run("laot", func(b *testing.B) { benchGCMark(b, func() any { return buildLAOTPlain(gcNodes) }) })
	b.Run("laot-string", func(b *testing.B) { benchGCMark(b, func() any { return buildLAOTStr(gcNodes) }) })
}

func benchGCMark(b *testing.B, build func() any) {
	gcSink = nil
	runtime.GC()
	gcSink = build()
	// Collect twice before timing so the heap is settled: the first cycle frees
	// the builder's scratch, the second sees only what survived it.
	runtime.GC()
	runtime.GC()
	b.ResetTimer()
	for b.Loop() {
		runtime.GC()
	}
	b.StopTimer()
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/1e6, "ms/GC")
	runtime.KeepAlive(gcSink)
	gcSink = nil
	runtime.GC() // Do not leave the next benchmark to pay for this one's heap.
}

// BenchmarkHeapFootprint reports what each structure adds to the live heap:
// object count, which is what mark cost tracks, and bytes per node. ns/op is
// suppressed because an iteration here is a build plus two collections, which is
// not a number anyone should quote.
func BenchmarkHeapFootprint(b *testing.B) {
	b.Run("ptrtree", func(b *testing.B) {
		benchHeapFootprint(b, func() any { return buildPtrTree(gcNodes) }, int(unsafe.Sizeof(ptrNode{})))
	})
	b.Run("laot", func(b *testing.B) {
		benchHeapFootprint(b, func() any { return buildLAOTPlain(gcNodes) }, new(LAOT[gcPayload, kind]).SizePerItem())
	})
	b.Run("laot-string", func(b *testing.B) {
		benchHeapFootprint(b, func() any { return buildLAOTStr(gcNodes) }, new(LAOT[gcPayloadStr, kind]).SizePerItem())
	})
}

func benchHeapFootprint(b *testing.B, build func() any, sizePerNode int) {
	var before, after runtime.MemStats
	for b.Loop() {
		runtime.GC()
		runtime.ReadMemStats(&before)
		build()      // b.Loop should keep this alive.
		runtime.GC() // Drop the builder scratch so only the structure is left standing.
		runtime.ReadMemStats(&after)
		b.ReportMetric(float64(after.HeapObjects-before.HeapObjects), "objects")
		b.ReportMetric(float64(after.HeapAlloc-before.HeapAlloc)/gcNodes, "heapB/node")
		b.ReportMetric(float64(sizePerNode), "structB/node")
		b.ReportMetric(0, "ns/op")
	}
	gcSink = nil
	runtime.GC()
}
