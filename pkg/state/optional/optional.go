// Package optional finds the optional capabilities of a state store.
//
// Several capabilities exist only on the Postgres store, so handlers ask for
// them with a type assertion and report the feature as unavailable without it.
// As is that assertion for a store that may be wrapped, in the way
// http.ResponseController looks behind a wrapped http.ResponseWriter.
//
// The wrapper in question is pkg/state/statetest. A test fake that adds an
// optional capability used to embed the whole store, which costs the compiler a
// wrapper for each of its ~5,000 methods (ADR-982). With As the fake keeps the
// store in a field, and the handler still finds the capability.
//
// It imports nothing, so that a change here does not rebuild pkg/state.
package optional

// Store is a store that holds further capabilities in another value. The
// production stores do not implement it.
type Store interface {
	// OptionalStore returns the value that may implement capabilities the store
	// itself lacks. That value must implement each such interface completely.
	OptionalStore() any
}

// As returns store as a T when it implements T itself, and otherwise the value
// behind it when that does.
func As[T any](store any) (T, bool) {
	if t, ok := store.(T); ok {
		return t, true
	}
	if w, ok := store.(Store); ok {
		t, ok := w.OptionalStore().(T)
		return t, ok
	}
	var zero T
	return zero, false
}
