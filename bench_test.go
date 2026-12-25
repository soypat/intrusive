package intrusive

import "testing"

type benchLAOT = LAOT[uint32, uint32]

// BenchmarkChurn creates and deletes one thing in a LAOT half full.
func BenchmarkChurn(b *testing.B) {
	var l benchLAOT
	l.Allocate(1024)
	for range 512 {
		l.New(1)
	}
	for b.Loop() {
		l.New(1).Delete()
	}
}

// tree fills l with n things, four children each, in tree order: each thing's children are
// made before the next thing's.
func tree(l *benchLAOT, n int) LAOTRef[uint32, uint32] {
	root := l.New(1)
	queue := []LAOTRef[uint32, uint32]{root}
	for made := 1; made < n; {
		p := queue[0]
		queue = queue[1:]
		for range 4 {
			if made == n {
				break
			}
			queue = append(queue, p.NewChild(1).Set(uint32(made)))
			made++
		}
	}
	return root
}

func walk(r LAOTRef[uint32, uint32]) (sum uint32) {
	sum = *r.Value()
	for c := range r.AllChildren {
		sum += walk(c)
	}
	return sum
}

var benchSink uint32

// BenchmarkAll sweeps 64k things; the time per op is per thing.
func BenchmarkAll(b *testing.B) {
	const n = 1 << 16
	var l benchLAOT
	l.Allocate(n)
	tree(&l, n)
	for b.Loop() {
		for r := range l.All {
			benchSink += *r.Value()
		}
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/n, "ns/thing")
}

// BenchmarkWalk walks a 64k-thing tree from its root.
func BenchmarkWalk(b *testing.B) {
	const n = 1 << 16
	var l benchLAOT
	l.Allocate(n)
	root := tree(&l, n)
	for b.Loop() {
		benchSink += walk(root)
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/n, "ns/thing")
}

// BenchmarkDeleteSubtree builds a 1k-thing tree and deletes it from its root.
func BenchmarkDeleteSubtree(b *testing.B) {
	const n = 1 << 10
	var l benchLAOT
	l.Allocate(n)
	for b.Loop() {
		tree(&l, n).Delete()
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/n, "ns/thing")
}
