package cache

import (
	"container/list"
	"sync"

	"github.com/victorzhuk/gohan/core/types"
)

// DefaultStoreCapacity bounds a store built without an explicit capacity.
const DefaultStoreCapacity = 1024

// StoreOption adjusts a Store at construction.
type StoreOption func(*Store)

// WithStoreCapacity bounds the store to n entries. A non-positive n leaves
// the store unbounded.
func WithStoreCapacity(n int) StoreOption {
	return func(s *Store) { s.capacity = n }
}

type storeEntry struct {
	key string
	req types.ModelRequest
}

// Store is the exact-match memory store behind the seam. Scoping lives in
// the key: Key folds the tenant and the scope class in, so an entry written
// for one tenant or scope class never resolves for another.
type Store struct {
	mu       sync.Mutex
	capacity int
	entries  map[string]*list.Element
	order    *list.List
}

// NewStore returns an empty in-memory store bounded by DefaultStoreCapacity.
func NewStore(opts ...StoreOption) *Store {
	s := &Store{
		capacity: DefaultStoreCapacity,
		entries:  make(map[string]*list.Element),
		order:    list.New(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// Get reports the prefix stored under key, or ok == false on a miss.
func (s *Store) Get(key string) (types.ModelRequest, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.entries[key]
	if !ok {
		return types.ModelRequest{}, false
	}
	s.order.MoveToFront(el)
	return el.Value.(*storeEntry).req, true
}

// Put stores the prefix under key, replacing any previous entry.
func (s *Store) Put(key string, prefix types.ModelRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.entries[key]; ok {
		el.Value.(*storeEntry).req = prefix
		s.order.MoveToFront(el)
		return
	}
	el := s.order.PushFront(&storeEntry{key: key, req: prefix})
	s.entries[key] = el
	if s.capacity > 0 && s.order.Len() > s.capacity {
		if oldest := s.order.Back(); oldest != nil {
			s.order.Remove(oldest)
			delete(s.entries, oldest.Value.(*storeEntry).key)
		}
	}
}
