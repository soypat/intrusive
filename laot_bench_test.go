package intrusive

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"testing"
	"unsafe"
)

// These benchmarks back both tables in the README. Every structure under test is
// derived from one LAOT built by one builder -- see ptrlaot_test.go -- so the
// payload type, the kind type and the tree shape are identical by construction
// rather than by convention.
//
// Three structures are compared:
//
//	laot       the LAOT itself: one allocation, no pointers at all.
//	ptr-array  the same flat array, linked by pointers instead of indices.
//	ptr-tree   the idiomatic Go tree: one heap object per node.
//
// ptr-array is the honest comparison for "indices beat pointers", because it
// holds allocation strategy and memory layout constant and varies only the link
// representation. ptr-tree is the honest comparison for "one object beats N",
// because it is what people actually write.
//
// Run them with:
//
//	go test -run '^$' -bench 'GCMark|HeapFootprint' -benchtime 20x
//	go test -run '^$' -bench 'All|TreeWalk'
const (
	// gcNodes is the tree size the README quotes.
	gcNodes = 200_000
	// Fixed seeds keep the tree shape identical across variants and across runs.
	gcSeedA, gcSeedB = 0x1a075f9b7c31e2d4, 0x6f3d9a1c5e820b47
	// treeFanout is the branching factor of the tree-order fixture.
	treeFanout = 4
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

func setStr(i int, v *gcPayloadStr) {
	off := i % (len(gcStrBacking) - 16)
	v.s = gcStrBacking[off : off+16]
}

// buildScattered grows an n node tree by hanging each new node off a uniformly
// chosen existing one, so a node and its children end up far apart in slot order.
// This is the pessimistic layout, and the one a LAOT filled by a real program
// tends to have.
//
// Its scratch slice holds indices, not refs: a []LAOTRef would carry a LAOT
// pointer per entry and put pointers back into the very thing being measured.
func buildScattered[T any](n int, set func(i int, v *T)) *LAOT[T, kind] {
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

// buildTreeOrder fills breadth first with a fixed fanout, so siblings occupy
// consecutive slots and a walk moves through memory roughly in order. This is the
// optimistic layout: what you get when a tree is built once, in order, and left
// alone.
func buildTreeOrder[T any](n int, set func(i int, v *T)) *LAOT[T, kind] {
	laot := new(LAOT[T, kind])
	laot.Reset(n)
	queue := make([]thingidx, 1, n)
	queue[0] = laot.New(kindNode).Idx()
	for head := 0; len(queue) < n; head++ {
		parent := laot.Ref(queue[head])
		for j := 0; j < treeFanout && len(queue) < n; j++ {
			c := parent.NewChild(kindNode)
			if set != nil {
				set(len(queue), c.Value())
			}
			queue = append(queue, c.Idx())
		}
	}
	return laot
}

// churn deletes leaves and creates replacements, so slots come back off the
// freelist in an order that no longer resembles the tree at all. This is the
// state a long lived LAOT ends up in, and it is the worst case for a walk.
func churn[T any](laot *LAOT[T, kind], rounds int) {
	rng := rand.New(rand.NewPCG(gcSeedB, gcSeedA))
	live := make([]thingidx, 0, laot.Len())
	for ref := range laot.All {
		live = append(live, ref.Idx())
	}
	for i := 0; i < rounds; i++ {
		// Stale indices are fine here: Ref tags the handle with whatever generation
		// lives in the slot now, so this always names something real or nothing.
		victim := laot.Ref(live[rng.IntN(len(live))])
		if victim.HasParent() && !victim.HasChildren() {
			victim.Delete()
		}
		if c := laot.Ref(live[rng.IntN(len(live))]).NewChild(kindNode); !c.IsNull() {
			live = append(live, c.Idx())
		}
	}
}

func laotPlain(n int) *LAOT[gcPayload, kind]  { return buildScattered[gcPayload](n, nil) }
func laotStr(n int) *LAOT[gcPayloadStr, kind] { return buildScattered(n, setStr) }

func ptrArrayOf[T any](laot *LAOT[T, kind]) *ptrLAOT[T, kind] {
	p := new(ptrLAOT[T, kind])
	p.CopyLAOT(laot)
	return p
}

// gcSink keeps the structure under test reachable, and reachable only through
// this one root, for the duration of the measurement.
var gcSink any

// BenchmarkGCMark times a full collection with each structure live. The empty
// case is the floor: whatever the test binary itself costs to collect.
//
// Each fixture drops its source LAOT before returning, so the two settling
// collections in benchGCMark leave only the structure named by the variant.
func BenchmarkGCMark(b *testing.B) {
	b.Run("empty", func(b *testing.B) { benchGCMark(b, func(nodes int) any { return nil }) })
	b.Run("ptr-tree", func(b *testing.B) { benchGCMark(b, func(nodes int) any { return copyToTree(laotPlain(nodes)) }) })
	b.Run("ptr-array", func(b *testing.B) { benchGCMark(b, func(nodes int) any { return ptrArrayOf(laotPlain(nodes)) }) })
	b.Run("laot", func(b *testing.B) { benchGCMark(b, func(nodes int) any { return laotPlain(nodes) }) })
	b.Run("laot-string", func(b *testing.B) { benchGCMark(b, func(nodes int) any { return laotStr(nodes) }) })
}

func benchGCMark(b *testing.B, build func(objects int) any) {
	const t1, t2, t3 = 1 << 16, 1 << 18, 1 << 22 // 16-bit index, 262k, 4M
	for _, nodes := range []int{t1, t2, t3} {
		b.Run(fmt.Sprintf("N%dk", nodes/1000), func(b *testing.B) {
			gcSink = nil
			runtime.GC()
			gcSink = build(nodes)
			// Collect twice before timing so the heap is settled: the first cycle frees the
			// source LAOT and the copy's scratch, the second sees only what survived it.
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
		})
	}
}

// BenchmarkHeapFootprint reports what each structure adds to the live heap:
// object count, which is what mark cost tracks, and bytes per node. ns/op is
// suppressed because an iteration here is a build plus two collections, which is
// not a number anyone should quote.
func BenchmarkHeapFootprint(b *testing.B) {
	ptrSize := int(unsafe.Sizeof(ptrThing[gcPayload, kind]{}))
	b.Run("ptr-tree", func(b *testing.B) {
		benchHeapFootprint(b, func() any { return copyToTree(laotPlain(gcNodes)) }, ptrSize)
	})
	b.Run("ptr-array", func(b *testing.B) {
		benchHeapFootprint(b, func() any { return ptrArrayOf(laotPlain(gcNodes)) }, ptrSize)
	})
	b.Run("laot", func(b *testing.B) {
		benchHeapFootprint(b, func() any { return laotPlain(gcNodes) }, new(LAOT[gcPayload, kind]).SizePerItem())
	})
	b.Run("laot-string", func(b *testing.B) {
		benchHeapFootprint(b, func() any { return laotStr(gcNodes) }, new(LAOT[gcPayloadStr, kind]).SizePerItem())
	})
}

func benchHeapFootprint(b *testing.B, build func() any, sizePerNode int) {
	var before, after runtime.MemStats
	for b.Loop() {
		gcSink = nil
		runtime.GC()
		runtime.ReadMemStats(&before)
		gcSink = build()
		runtime.GC() // Drop the source LAOT and scratch, leaving only the structure.
		runtime.ReadMemStats(&after)
		runtime.KeepAlive(gcSink)
		b.ReportMetric(float64(after.HeapObjects-before.HeapObjects), "objects")
		b.ReportMetric(float64(after.HeapAlloc-before.HeapAlloc)/gcNodes, "heapB/node")
		b.ReportMetric(float64(sizePerNode), "structB/node")
		b.ReportMetric(0, "ns/op")
	}
	gcSink = nil
	runtime.GC()
}

// walkSink defeats dead code elimination without allocating.
var walkSink int

func walkLAOT[T any](ref LAOTRef[T, kind]) int {
	n := 1
	for c := range ref.AllChildren {
		n += walkLAOT(c)
	}
	return n
}

func walkPtr[T any](t *ptrThing[T, kind]) int {
	n := 1
	for c := range t.AllChildren {
		n += walkPtr(c)
	}
	return n
}

// walkPtrNaive is the child loop someone actually writes over a pointer tree:
// follow the ring until it closes back on the head, and that is all.
//
// It is the same traversal as walkPtr minus the ring pre-count, and it is not
// safe against the body removing a node. That difference is worth isolating: the
// pre-count is most of what [LAOTRef.AllChildren] costs over a bare pointer hop,
// and charging the LAOT for it while the comparison skips it measures the API
// rather than the data structure.
func walkPtrNaive[T any](t *ptrThing[T, kind]) int {
	n := 1
	first := t.firstChild
	if first == nil {
		return n
	}
	for c := first; ; {
		next := c.nextSibling
		n += walkPtrNaive(c)
		if c = next; c == first {
			return n
		}
	}
}

// benchOrders is the three slot layouts the README's traversal table separates.
// The pointer replicas inherit whichever one their source LAOT has, so all three
// come free once the LAOT side exists.
var benchOrders = []struct {
	name  string
	build func() *LAOT[gcPayload, kind]
}{
	{"tree-order", func() *LAOT[gcPayload, kind] { return buildTreeOrder[gcPayload](gcNodes, nil) }},
	{"scattered", func() *LAOT[gcPayload, kind] { return laotPlain(gcNodes) }},
	{"churned", func() *LAOT[gcPayload, kind] {
		l := laotPlain(gcNodes)
		churn(l, gcNodes/2)
		return l
	}},
}

// BenchmarkAll measures the linear sweep: the access pattern a flat array exists
// for. ptr-tree has no row here, and that absence is the point -- a tree of
// individually allocated nodes has nothing to sweep, so reaching every node means
// walking the tree.
func BenchmarkAll(b *testing.B) {
	for _, o := range benchOrders {
		laot := o.build()
		arr := ptrArrayOf(laot)
		nodes := laot.Len()
		// Both bodies read the payload, which is the honest comparison: the LAOT
		// hands out a ref that has to be resolved before it names anything, the
		// pointer version hands out the node itself.
		b.Run(o.name+"/laot", func(b *testing.B) {
			n := 0
			for b.Loop() {
				for ref := range laot.All {
					n += int(ref.Value()[0])
				}
			}
			walkSink += n
			reportPerNode(b, nodes)
		})
		b.Run(o.name+"/ptr-array", func(b *testing.B) {
			n := 0
			for b.Loop() {
				for t := range arr.All {
					n += int(t.V[0])
				}
			}
			walkSink += n
			reportPerNode(b, nodes)
		})
	}
}

// BenchmarkTreeWalk measures a full descent through the child rings, which is the
// access pattern indices are worst at: every hop costs a bounds check, a
// generation compare and a kind compare that a pointer hop does not.
func BenchmarkTreeWalk(b *testing.B) {
	for _, o := range benchOrders {
		laot := o.build()
		root := laot.Ref(1)
		arr := ptrArrayOf(laot)
		tree := copyToTree(laot)
		nodes := laot.Len()
		b.Run(o.name+"/laot", func(b *testing.B) {
			n := 0
			for b.Loop() {
				n += walkLAOT(root)
			}
			walkSink += n
			reportPerNode(b, nodes)
		})
		b.Run(o.name+"/ptr-array", func(b *testing.B) {
			n := 0
			for b.Loop() {
				n += walkPtr(arr.thing(1))
			}
			walkSink += n
			reportPerNode(b, nodes)
		})
		b.Run(o.name+"/ptr-tree", func(b *testing.B) {
			n := 0
			for b.Loop() {
				n += walkPtr(tree)
			}
			walkSink += n
			reportPerNode(b, nodes)
		})
		b.Run(o.name+"/ptr-tree-naive", func(b *testing.B) {
			n := 0
			for b.Loop() {
				n += walkPtrNaive(tree)
			}
			walkSink += n
			reportPerNode(b, nodes)
		})
	}
}

func reportPerNode(b *testing.B, nodes int) {
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(nodes), "ns/node")
}
