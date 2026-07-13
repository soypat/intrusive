package intrusive

type thingidx = int

// LAOT represents a Large Array Of Thing implementation
// as described by Anton Mikhailov in https://www.youtube.com/watch?v=ShSGHb65f3M.
type LAOT[T any, K comparable] struct {
	lastAssignedSlot thingidx
	freeParent       thingidx
	arrthings        []thing[T, K]
	used             []bool
}

type thing[T any, K comparable] struct {
	kind        K
	v           T
	Parent      thingidx
	NextSibling thingidx
	PrevSibling thingidx
	FirstChild  thingidx
	LastChild   thingidx // Allows for circular list. Needs to keep track of first child for iteration.
}

// zerorefs anulls all references within thing.
// Since it does not zero external references (siblings/parents) it may lead to invalid state.
func (t *thing[T, K]) zerorefs() {
	t.Parent = 0
	t.NextSibling = 0
	t.PrevSibling = 0
	t.FirstChild = 0
	t.LastChild = 0
}

func (laot *LAOT[T, K]) Ref(idx thingidx) LAOTRef[T, K] {
	return LAOTRef[T, K]{laot: laot, idx: idx}
}

type LAOTRef[T any, K comparable] struct {
	laot *LAOT[T, K]
	idx  thingidx
}

func (ref LAOTRef[T, K]) thing() *thing[T, K] {
	return &ref.laot.arrthings[ref.idx]
}

func (ref LAOTRef[T, K]) Value() *T { return &ref.thing().v }

func (ref LAOTRef[T, K]) IsValid() bool { return ref.idx != 0 }
func (ref LAOTRef[T, K]) IsNull() bool  { return ref.idx == 0 }
func (ref LAOTRef[T, K]) Sib() LAOTRef[T, K] {
	return ref.laot.Ref(ref.thing().NextSibling)
}
func (ref LAOTRef[T, K]) SibPrev() LAOTRef[T, K] {
	return ref.laot.Ref(ref.thing().PrevSibling)
}

// AllChildren implements [iter.Seq] for children of ref.
func (ref LAOTRef[T, K]) AllChildren(yield func(LAOTRef[T, K]) bool) {
	firstChild := ref.thing().FirstChild
	child := firstChild
	for child != 0 && yield(ref.laot.Ref(child)) {
		child = ref.laot.thing(child).NextSibling
		if child == firstChild {
			break
		}
	}
}

// AllSiblings implements [iter.Seq] for siblings of ref including itself.
func (ref LAOTRef[T, K]) AllSiblings(yield func(LAOTRef[T, K]) bool) {
	firstSibling := ref.idx
	sib := firstSibling
	for sib != 0 && yield(ref.laot.Ref(sib)) {
		sib = ref.laot.thing(sib).NextSibling
		if sib == firstSibling {
			break
		}
	}
}
func (ref LAOTRef[T, K]) HasParent() bool { return ref.thing().Parent != 0 }

func (ref LAOTRef[T, K]) Orphan() { // SiblingPop
	t := ref.thing()
	t.NextSibling = 0
	t.PrevSibling = 0
	prev := ref.SibPrev()
	next := ref.SibPrev()
	if prev.IsValid() {
		if next.IsNull() {
			panic("invalid state")
		}
		p := prev.thing()
		n := next.thing()
		p.NextSibling = next.idx
		n.PrevSibling = prev.idx
	}
}

func (ref LAOTRef[T, K]) NewChild(k K) LAOTRef[T, K] {
	child := ref.laot.New(k)
	ref.AdoptChild(child)
	return child

}

func (ref LAOTRef[T, K]) AdoptChild(child LAOTRef[T, K]) {

	p := ref.thing()
	c := child.thing()
	c.Parent = ref.idx
	if p.FirstChild == 0 {
		p.FirstChild = child.idx
		return
	}
	sib := ref.laot.Ref(p.FirstChild)
	sib.AdoptSib(child)
}

func (ref LAOTRef[T, K]) AdoptSib(newsib LAOTRef[T, K]) {

}

func (ref LAOTRef[T, K]) Parent() LAOTRef[T, K] {
	return ref.laot.Ref(ref.thing().Parent)
}

func (laot *LAOT[T, K]) New(k K) LAOTRef[T, K] {
	var zk K
	if k == zk {
		panic("zero value of K is invalid/empty")
	}
	var slot thingidx
	if laot.lastAssignedSlot+1 < laot.maxThings() {
		laot.lastAssignedSlot++
		slot = laot.lastAssignedSlot
	}
	if slot == 0 {
		return laot.Ref(0) // Null reference.
	}

	t := &laot.arrthings[slot]
	*t = laot.zero()
	t.kind = k
	laot.used[slot] = true
	return laot.Ref(slot)
}

func (laot *LAOT[T, K]) Delete(idx thingidx) {
	if idx > 0 && idx < laot.maxThings() {
		laot.used[idx] = false
		if laot.freeParent == 0 {
			laot.freeParent = idx
		} else {
			freelist := laot.thing(laot.freeParent)
			if freelist.FirstChild == 0 {
				freelist.FirstChild = idx
			} else {
				// idx should lose all siblings and parent so should be safe.
				laot.Ref(laot.freeParent).AdoptChild(laot.Ref(idx))
			}
		}
	}
}

func (laot *LAOT[T, K]) maxThings() int {
	return len(laot.arrthings)
}
func (laot *LAOT[T, K]) zero() thing[T, K] {
	return thing[T, K]{}
}
func (laot *LAOT[T, K]) thing(idx thingidx) *thing[T, K] {
	return &laot.arrthings[idx]
}
