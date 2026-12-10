package registrycache

import "container/list"

// lru is a bounded map that drops its least recently used key when full.
// Get and Put are O(1). It is not safe for concurrent use: Cache guards it
// with its mutex.
type lru[V any] struct {
	max   int
	order *list.List // front: most recently used
	items map[string]*list.Element
}

type lruItem[V any] struct {
	key   string
	value V
}

func newLRU[V any](max int) *lru[V] {
	return &lru[V]{max: max, order: list.New(), items: map[string]*list.Element{}}
}

// Get returns key's value and marks it used.
func (l *lru[V]) Get(key string) (V, bool) {
	if e, ok := l.items[key]; ok {
		l.order.MoveToFront(e)
		return e.Value.(*lruItem[V]).value, true
	}
	var zero V
	return zero, false
}

// Put sets key's value, dropping the least recently used key when full.
func (l *lru[V]) Put(key string, value V) {
	if e, ok := l.items[key]; ok {
		e.Value.(*lruItem[V]).value = value
		l.order.MoveToFront(e)
		return
	}
	if l.order.Len() >= l.max {
		if oldest := l.order.Back(); oldest != nil {
			l.order.Remove(oldest)
			delete(l.items, oldest.Value.(*lruItem[V]).key)
		}
	}
	l.items[key] = l.order.PushFront(&lruItem[V]{key: key, value: value})
}

// Len is the number of keys held.
func (l *lru[V]) Len() int { return l.order.Len() }
