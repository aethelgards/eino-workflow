package expr

import (
	"container/list"
	"crypto/sha256"
	"sync"
)

const cacheShardCount = 16

type cacheKey struct {
	kind ScopeKind
	hash [32]byte
}

func makeCacheKey(kind ScopeKind, src string) cacheKey {
	return cacheKey{kind: kind, hash: sha256.Sum256([]byte(src))}
}

type cacheEntry struct {
	key  cacheKey
	prog *Program
}

type cacheShard struct {
	mu    sync.Mutex
	ll    *list.List
	items map[cacheKey]*list.Element
	cap   int
}

func newCacheShard(capacity int) *cacheShard {
	capacity = max(capacity, 1)
	return &cacheShard{
		ll:    list.New(),
		items: make(map[cacheKey]*list.Element, capacity),
		cap:   capacity,
	}
}

func (s *cacheShard) get(k cacheKey) (*Program, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.items[k]
	if !ok {
		return nil, false
	}
	s.ll.MoveToFront(el)
	return el.Value.(*cacheEntry).prog, true
}

func (s *cacheShard) put(k cacheKey, p *Program) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.items[k]; ok {
		el.Value.(*cacheEntry).prog = p
		s.ll.MoveToFront(el)
		return
	}
	el := s.ll.PushFront(&cacheEntry{key: k, prog: p})
	s.items[k] = el
	for s.ll.Len() > s.cap {
		back := s.ll.Back()
		if back == nil {
			break
		}
		s.ll.Remove(back)
		delete(s.items, back.Value.(*cacheEntry).key)
	}
}

func (s *cacheShard) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ll.Len()
}

// CompiledCache is a 16-shard, fixed-capacity, concurrency-safe LRU cache of
// compiled CEL programs. Each shard owns an independent mutex + linked list.
type CompiledCache struct {
	shards [cacheShardCount]*cacheShard
	total  int
}

func NewCompiledCache(capacity int) *CompiledCache {
	if capacity <= 0 {
		capacity = 4096
	}
	perShard := max(capacity/cacheShardCount, 1)
	c := &CompiledCache{total: capacity}
	for i := range c.shards {
		c.shards[i] = newCacheShard(perShard)
	}
	return c
}

func (c *CompiledCache) shardFor(k cacheKey) *cacheShard {
	return c.shards[k.hash[0]&(cacheShardCount-1)]
}

func (c *CompiledCache) Get(k cacheKey) (*Program, bool) {
	return c.shardFor(k).get(k)
}

func (c *CompiledCache) Put(k cacheKey, p *Program) {
	c.shardFor(k).put(k, p)
}

func (c *CompiledCache) Len() int {
	n := 0
	for _, s := range c.shards {
		n += s.len()
	}
	return n
}
