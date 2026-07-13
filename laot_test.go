package intrusive

import "iter"

// Iterators implementations.
type defaultlaot = LAOTRef[any, uint]

// compile time guarantee of iterator implementations.
var (
	_defaultRef                       = defaultlaot{}
	_           iter.Seq[defaultlaot] = _defaultRef.AllChildren
	_           iter.Seq[defaultlaot] = _defaultRef.AllSiblings
)
