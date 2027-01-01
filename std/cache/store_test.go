package cache

import (
	"strconv"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestStore(t *testing.T) {
	tenantA := func() string { return key(t, principal("t1", "u1"), input()) }
	tenantB := func() string { return key(t, principal("t2", "u1"), input()) }

	t.Run("hit", func(t *testing.T) {
		s := NewStore()
		prefix := types.ModelRequest{Options: types.ModelOptions{MaxTokens: 7}}
		s.Put(tenantA(), prefix)
		got, ok := s.Get(tenantA())
		if !ok {
			t.Fatal("expected hit")
		}
		if got.Options.MaxTokens != 7 {
			t.Fatalf("got %+v, want the stored prefix", got)
		}
	})

	t.Run("miss", func(t *testing.T) {
		s := NewStore()
		if _, ok := s.Get(tenantA()); ok {
			t.Fatal("expected miss on an empty store")
		}
	})

	t.Run("tenant isolation", func(t *testing.T) {
		s := NewStore()
		s.Put(tenantA(), types.ModelRequest{Options: types.ModelOptions{MaxTokens: 7}})
		if _, ok := s.Get(tenantB()); ok {
			t.Fatal("entry from tenant t1 resolved for tenant t2")
		}
	})

	t.Run("cache.scope-isolation", func(t *testing.T) {
		s := NewStore()
		shared := input()
		shared.Scope = ScopeShared
		perUser := input()
		perUser.Scope = ScopeUser
		sharedKey, err := Key(principal("t1", "u1"), shared)
		if err != nil {
			t.Fatalf("Key: %v", err)
		}
		userKey, err := Key(principal("t1", "u1"), perUser)
		if err != nil {
			t.Fatalf("Key: %v", err)
		}
		s.Put(sharedKey, types.ModelRequest{Options: types.ModelOptions{MaxTokens: 7}})
		if _, ok := s.Get(userKey); ok {
			t.Fatal("shared-scope entry resolved for the per-user scope class")
		}
	})

	t.Run("put replaces", func(t *testing.T) {
		s := NewStore()
		k := tenantA()
		s.Put(k, types.ModelRequest{Options: types.ModelOptions{MaxTokens: 7}})
		s.Put(k, types.ModelRequest{Options: types.ModelOptions{MaxTokens: 9}})
		got, ok := s.Get(k)
		if !ok || got.Options.MaxTokens != 9 {
			t.Fatalf("got %+v ok=%v, want the replaced prefix", got, ok)
		}
	})
}

func TestStoreCapacity(t *testing.T) {
	req := func(n int) types.ModelRequest {
		return types.ModelRequest{Options: types.ModelOptions{MaxTokens: n}}
	}

	t.Run("default capacity evicts the oldest entry", func(t *testing.T) {
		s := NewStore()
		for i := range DefaultStoreCapacity {
			s.Put(strconv.Itoa(i), req(i))
		}
		s.Put("overflow", req(DefaultStoreCapacity))
		if _, ok := s.Get("0"); ok {
			t.Fatal("oldest entry survived the default capacity")
		}
		if got, ok := s.Get("overflow"); !ok || got.Options.MaxTokens != DefaultStoreCapacity {
			t.Fatalf("newest entry = %+v ok=%v, want a hit", got, ok)
		}
	})

	t.Run("lru touches on get and put", func(t *testing.T) {
		s := NewStore(WithStoreCapacity(2))
		s.Put("a", req(1))
		s.Put("b", req(2))
		if _, ok := s.Get("a"); !ok {
			t.Fatal("a missing after put")
		}
		s.Put("c", req(3))
		if _, ok := s.Get("b"); ok {
			t.Fatal("least recently used entry was not evicted")
		}
		if got, ok := s.Get("a"); !ok || got.Options.MaxTokens != 1 {
			t.Fatalf("touched entry = %+v ok=%v, want hit", got, ok)
		}
		s.Put("c", req(4))
		if got, ok := s.Get("c"); !ok || got.Options.MaxTokens != 4 {
			t.Fatalf("replaced entry = %+v ok=%v, want hit", got, ok)
		}
		if _, ok := s.Get("a"); !ok {
			t.Fatal("replacing a key evicted another entry")
		}
	})

	t.Run("non-positive capacity is unbounded", func(t *testing.T) {
		for _, capacity := range []int{0, -1} {
			s := NewStore(WithStoreCapacity(capacity))
			for i := range DefaultStoreCapacity + 8 {
				s.Put(strconv.Itoa(i), req(i))
			}
			if _, ok := s.Get("0"); !ok {
				t.Fatalf("capacity %d evicted an entry", capacity)
			}
		}
	})
}
