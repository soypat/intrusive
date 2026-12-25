package intrusive

import (
	"slices"
	"testing"
)

type (
	plainLAOT = LAOT[uint32, uint32]
	plainRef  = LAOTRef[uint32, uint32]
)

// state is a LAOT as plain memory, the way a simulation declares one inside its state.
type state struct {
	Hdr    Header
	Things [17]Thing[uint32, uint32]
}

func (s *state) attach(t testing.TB) *plainLAOT {
	t.Helper()
	l := new(plainLAOT)
	if err := l.Attach(&s.Hdr, s.Things[:]); err != nil {
		t.Fatal(err)
	}
	return l
}

// used returns a state holding a root with children x and y, x with child z, and a freed slot:
// slots 1 to 4 are r, x, y, z.
func used(t testing.TB) (*state, *plainLAOT) {
	s := new(state)
	l := s.attach(t)
	r := l.New(1).Set(10)
	x := r.NewChild(1).Set(11)
	r.NewChild(1).Set(12)
	x.NewChild(1).Set(13)
	l.New(1).Delete()
	return s, l
}

func TestAttach(t *testing.T) {
	s, _ := used(t)
	for _, tc := range []struct {
		name   string
		hdr    *Header
		things []Thing[uint32, uint32]
		ok     bool
		len    int
	}{
		{"zeroed memory", &Header{}, make([]Thing[uint32, uint32], 17), true, 0},
		{"a used arena", &s.Hdr, s.Things[:], true, 4},
		{"no things", &Header{}, nil, false, 0},
		{"no header", nil, make([]Thing[uint32, uint32], 17), false, 0},
		{"last at the end", &Header{last: 16, live: 16}, make([]Thing[uint32, uint32], 17), true, 16},
		{"last past the end", &Header{last: 17}, make([]Thing[uint32, uint32], 17), false, 0},
		{"free past last", &Header{last: 3, free: 4}, make([]Thing[uint32, uint32], 17), false, 0},
		{"live past last", &Header{last: 3, live: 4}, make([]Thing[uint32, uint32], 17), false, 0},
	} {
		var l plainLAOT
		l.Allocate(2)
		err := l.Attach(tc.hdr, tc.things)
		if (err == nil) != tc.ok {
			t.Errorf("%s: got %v, want ok %v", tc.name, err, tc.ok)
			continue
		}
		if !tc.ok {
			if l.Cap() != 2 {
				t.Errorf("%s: a refused attach changed the LAOT", tc.name)
			}
			continue
		}
		if l.Len() != tc.len || l.Cap() != len(tc.things)-1 {
			t.Errorf("%s: Len %d Cap %d, want %d and %d", tc.name, l.Len(), l.Cap(), tc.len, len(tc.things)-1)
		}
	}
	// Zeroed memory is an empty LAOT that works.
	var z state
	l := z.attach(t)
	if l.New(1).Set(5).NewChild(1).IsNull() || l.Len() != 2 {
		t.Errorf("an attached zeroed LAOT made %d things, want 2", l.Len())
	}
	if err := l.Check(); err != nil {
		t.Error(err)
	}
}

// A ref names its thing while it lives, in any byte copy of the LAOT, and nothing once it
// is deleted, even when its slot holds another thing, which an index does name.
func TestRef(t *testing.T) {
	s, l := used(t)
	r := l.At(1)
	z := l.At(4)
	hr, hz := r.Ref(), z.Ref()
	z.Delete()
	w := l.New(1).Set(20) // Takes z's slot.
	if w.Idx() != hz.Idx {
		t.Fatalf("the new thing took slot %d, not z's %d", w.Idx(), hz.Idx)
	}
	copied := *s
	c := copied.attach(t)
	*c.AtRef(hr).Value() = 99 // The copy is its own: the original keeps 10.
	for _, tc := range []struct {
		name string
		l    *plainLAOT
		h    Ref
		want int // The value it resolves to, or -1 for null.
	}{
		{"live", l, hr, 10},
		{"deleted, slot reused", l, hz, -1},
		{"zero", l, Ref{}, -1},
		{"past the end", l, Ref{Idx: 100}, -1},
		{"in a byte copy", c, hr, 99},
		{"deleted, in a byte copy", c, hz, -1},
	} {
		ref, got := tc.l.AtRef(tc.h), -1
		if ref.IsValid() {
			got = int(*ref.Value())
		}
		if got != tc.want {
			t.Errorf("%s: resolves to %d, want %d", tc.name, got, tc.want)
		}
		if ref.IsValid() && ref.Ref() != tc.h {
			t.Errorf("%s: Ref() is %v, not %v", tc.name, ref.Ref(), tc.h)
		}
	}
	if !l.At(hz.Idx).IsValid() || *l.At(hz.Idx).Value() != 20 {
		t.Error("the index of a deleted thing should name the thing in its slot now")
	}
	l.Clear()
	if l.AtRef(hr).IsValid() || r.Ref() != (Ref{}) {
		t.Error("a ref survived Clear")
	}
	// Allocate detaches from the caller's memory and leaves it as it was.
	before := copied
	c.Allocate(4)
	c.New(1)
	if copied != before {
		t.Error("Allocate changed the memory the LAOT was attached to")
	}
}

// A LAOT attached to part of an array has no say over the rest of it.
func TestAttachPart(t *testing.T) {
	s, _ := used(t) // Its live things are slots 1 to 4, past the end of the part.
	var h Header
	var l plainLAOT
	things := s.Things[:]
	things[0] = Thing[uint32, uint32]{}
	things[1] = Thing[uint32, uint32]{}
	if err := l.Attach(&h, things[:2]); err != nil {
		t.Fatal(err)
	}
	rest := slices.Clone(things[2:])
	if err := l.Check(); err != nil {
		t.Errorf("Check looked past the end: %v", err)
	}
	l.New(1)
	if !l.New(1).IsNull() {
		t.Error("New handed out a slot past the end")
	}
	l.Clear()
	if !slices.Equal(things[2:], rest) {
		t.Error("the LAOT wrote past its end")
	}
}

func TestFull(t *testing.T) {
	var l plainLAOT
	l.Allocate(2)
	r := l.New(1)
	r.NewChild(1)
	for _, tc := range []struct {
		name string
		make func() plainRef
		full int
	}{
		{"New", func() plainRef { return l.New(1) }, 1},
		{"NewChild", func() plainRef { return r.NewChild(1) }, 2},
		{"zero kind", func() plainRef { return l.New(0) }, 2},
	} {
		if !tc.make().IsNull() || l.Full() != tc.full {
			t.Errorf("%s: Full %d, want %d", tc.name, l.Full(), tc.full)
		}
	}
	l.Clear()
	if l.Full() != 0 {
		t.Errorf("Full %d after Clear, want 0", l.Full())
	}
}

// Corrupt bytes, as a bad load could hold, make operations refuse or stop early, never hang,
// panic or hand out a live thing, and Check reports them. Each operation runs on a fresh copy of
// the corruption, so that no other operation reshapes it first.
func TestCorrupt(t *testing.T) {
	type op struct {
		name string
		do   func(l *plainLAOT, refs []plainRef)
	}
	each := func(f func(a plainRef)) func(*plainLAOT, []plainRef) {
		return func(_ *plainLAOT, refs []plainRef) {
			for _, a := range refs {
				f(a)
			}
		}
	}
	pairs := func(f func(a, b plainRef)) func(*plainLAOT, []plainRef) {
		return func(_ *plainLAOT, refs []plainRef) {
			for _, a := range refs {
				for _, b := range refs {
					f(a, b)
				}
			}
		}
	}
	ops := []op{
		{"walk", each(func(a plainRef) {
			for range a.AllChildren {
			}
			for range a.AllSiblings {
			}
			a.NumChildren()
			a.LastChild()
		})},
		{"all", func(l *plainLAOT, _ []plainRef) {
			for range l.All {
			}
		}},
		{"adopt", pairs(func(a, b plainRef) { a.AdoptChild(b) })},
		{"insert", pairs(func(a, b plainRef) { a.InsertBefore(b); a.InsertAfter(b) })},
		{"adopt children", pairs(func(a, b plainRef) { a.AdoptChildrenOf(b) })},
		{"new child", each(func(a plainRef) { a.NewChild(1) })},
		{"orphan", each(func(a plainRef) { a.Orphan() })},
		{"delete", each(func(a plainRef) { a.Delete() })},
		{"clear", func(l *plainLAOT, _ []plainRef) { l.Clear() }},
	}
	for _, tc := range []struct {
		name    string
		corrupt func(s *state)
	}{
		{"parent cycle", func(s *state) { s.Things[1].parent = 4 }},
		{"ring that does not close", func(s *state) { s.Things[3].nextSibling = 4 }},
		{"link past the end", func(s *state) { s.Things[2].parent, s.Things[3].firstChild = 1000, 1001 }},
		{"freelist into a live slot", func(s *state) { s.Hdr.free = 1 }},
		{"last past the end after a load", func(s *state) { s.Hdr.last = 1000 }},
		{"freelist cycle", func(s *state) { s.Things[5].nextSibling = 5; s.Hdr.free = 5 }},
		{"first child an ancestor", func(s *state) { s.Things[4].firstChild = 1 }},
	} {
		for _, o := range append(ops, op{"new", nil}) {
			func() {
				defer func() {
					if v := recover(); v != nil {
						t.Errorf("%s, %s: panic: %v", tc.name, o.name, v)
					}
				}()
				s, l := used(t)
				tc.corrupt(s)
				if l.Check() == nil {
					t.Errorf("%s: Check found nothing", tc.name)
				}
				if o.do != nil {
					o.do(l, []plainRef{l.At(1), l.At(2), l.At(3), l.At(4), l.At(5)})
					return
				}
				for range 4 {
					l.New(1)
				}
				for i, want := range []uint32{10, 11, 12, 13} {
					if got := s.Things[i+1].V; got != want {
						t.Errorf("%s: New overwrote thing %d: %d, want %d", tc.name, i+1, got, want)
					}
				}
			}()
		}
	}
}

// Deleting a deep tree takes no stack: freeSubtree does not recurse.
func TestDeepDelete(t *testing.T) {
	const depth = 50000
	var l plainLAOT
	l.Allocate(depth)
	cur := l.New(1) // Built from the leaf up: each adoption checks a chain of one.
	for range depth - 1 {
		p := l.New(1)
		p.AdoptChild(cur)
		cur = p
	}
	if l.Len() != depth {
		t.Fatalf("built %d things, want %d", l.Len(), depth)
	}
	cur.Delete()
	if l.Len() != 0 {
		t.Errorf("%d things left", l.Len())
	}
	if err := l.Check(); err != nil {
		t.Error(err)
	}
}

// The same operations on a LAOT that owns its memory and on one attached to plain memory, which is
// copied to fresh memory every few operations, leave the same bytes: a LAOT is all in its header
// and things, and a stored ref works in every copy.
func FuzzSnapshot(f *testing.F) {
	f.Add([]byte{0, 0, 0, 1, 1, 2, 3, 4, 5, 6, 7, 8, 1, 2, 7, 0, 0})
	f.Add([]byte{0, 1, 0, 1, 2, 2, 6, 6, 3, 3, 4, 4, 5, 5, 7, 7, 1})
	f.Fuzz(func(t *testing.T, ops []byte) {
		var a plainLAOT
		a.Allocate(16)
		s := new(state)
		b := s.attach(t)
		var hs []Ref // May hold stale refs; that is the point.
		pick := func(x byte) Ref {
			if len(hs) == 0 {
				return Ref{}
			}
			return hs[int(x)%len(hs)]
		}
		for i := 0; i+2 < len(ops); i += 3 {
			op, hx, hy := ops[i], pick(ops[i+1]), pick(ops[i+2])
			y := ops[i+2]
			for _, l := range []*plainLAOT{&a, b} {
				p, q := l.AtRef(hx), l.AtRef(hy)
				var made plainRef
				switch op % 9 {
				case 0:
					made = l.New(1).Set(uint32(y))
				case 1:
					made = p.NewChild(1).Set(uint32(y))
				case 2:
					p.AdoptChild(q)
				case 3:
					p.AdoptChildrenOf(q)
				case 4:
					p.InsertAfter(q)
				case 5:
					p.InsertBefore(q)
				case 6:
					p.Orphan()
				case 7:
					p.Delete()
				case 8:
					l.Clear()
				}
				if made.IsValid() && l == b {
					if h := made.Ref(); h != hs[len(hs)-1] {
						t.Fatalf("op %d: refs differ: %v and %v", i/3, hs[len(hs)-1], h)
					}
				} else if made.IsValid() {
					hs = append(hs, made.Ref())
				}
			}
			if i/3%5 == 4 {
				c := new(state)
				*c = *s
				*s = state{} // The old memory is gone; the copy carries on.
				s, b = c, c.attach(t)
			}
			if *a.hdr != s.Hdr || !slices.Equal(a.arrthings, s.Things[:]) {
				t.Fatalf("op %d (%d): the attached LAOT differs from the owned one", i/3, op%9)
			}
			if err := b.Check(); err != nil {
				t.Fatalf("op %d: %v", i/3, err)
			}
		}
	})
}
