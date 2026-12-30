package mongo

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"sync"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/bldsoft/gost/cache"
	"github.com/bldsoft/gost/log"
	"github.com/bldsoft/gost/repository"
)

type cacheWatcher[T any, U repository.IEntityIDPtr[T]] struct {
	cache      cache.ILocalCacheRepository
	opt        CachedRepositoryOptions
	mu         sync.Mutex
	generation uint64
}

func newCacheWatcher[T any, U repository.IEntityIDPtr[T]](cache cache.ILocalCacheRepository, opt CachedRepositoryOptions) *cacheWatcher[T, U] {
	return &cacheWatcher[T, U]{
		cache: cache,
		opt:   opt,
	}
}

func (h *cacheWatcher[T, U]) WarmUp(ctx context.Context, rep repository.Repository[T, U]) error {
	if !h.opt.WarmUp {
		return nil
	}
	generation := h.generationSnapshot()
	entities, err := rep.GetAll(ctx)
	if err != nil {
		return err
	}
	err = h.cacheSetIfCurrent(generation, entities...)
	if err != nil {
		return fmt.Errorf("failed to cache entities: %w", err)
	}

	return nil
}

func (h *cacheWatcher[T, U]) OnEvent(upd repository.Event[T, U]) {
	switch upd.Type {
	case repository.EventTypeCreate:
		fallthrough
	case repository.EventTypeUpdate:
		if withArchived, ok := any(upd.Entity).(IEntityArchived); ok && withArchived.IsArchived() {
			if err := h.CacheDelete(upd.Entity.StringID()); err != nil {
				log.Logger.DebugWithFields(log.Fields{"err": err, "cache key": h.cacheKey(upd.Entity.StringID())}, "failed to evict archived entity from cache")
			}
		} else if err := h.CacheSet(upd.Entity); err != nil {
			log.Logger.ErrorWithFields(log.Fields{"err": err, "operation": upd.Type}, "failed to update cache value")
		}
	case repository.EventTypeDelete:
		if err := h.CacheDelete(upd.Entity.StringID()); err != nil {
			log.Logger.DebugWithFields(log.Fields{"err": err, "cache key": h.cacheKey(upd.Entity.StringID())}, "failed to delete cache value")
		}
	}
}

func (h *cacheWatcher[T, U]) cacheMarshal(e U) ([]byte, error) {
	if marshal := h.opt.Marshal; marshal != nil {
		return marshal(e)
	}
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	if err := enc.Encode(e); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

func (h *cacheWatcher[T, U]) cacheUnmarshal(data []byte) (U, error) {
	var e T
	var err error
	if unmarshal := h.opt.Unmarshal; unmarshal != nil {
		err = unmarshal(data, &e)
	} else {
		dec := gob.NewDecoder(bytes.NewBuffer(data))
		err = dec.Decode(&e)
	}
	if err != nil {
		return nil, err
	}

	return &e, nil
}

func (h *cacheWatcher[T, U]) cacheKey(id string) string {
	return fmt.Sprintf("%s:%s", h.opt.CacheKeyPrefix, id)
}

func (h *cacheWatcher[T, U]) CacheSet(entity U) error {
	_, err := h.cacheSetOne(entity, nil)

	return err
}

func (h *cacheWatcher[T, U]) generationSnapshot() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.generation
}

func (h *cacheWatcher[T, U]) cacheSetIfCurrent(generation uint64, entities ...U) error {
	for _, e := range entities {
		current, err := h.cacheSetOne(e, &generation)
		if err != nil {
			return err
		}
		if !current {
			return nil
		}
	}

	return nil
}

func (h *cacheWatcher[T, U]) cacheSetOne(e U, expectedGeneration *uint64) (bool, error) {
	if e == nil {
		return true, nil
	}
	if withArchived, ok := any(e).(IEntityArchived); ok && withArchived.IsArchived() {
		return true, nil
	}
	data, err := h.cacheMarshal(e)
	if err != nil {
		return false, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if expectedGeneration != nil && h.generation != *expectedGeneration {
		return false, nil
	}
	if expectedGeneration == nil {
		h.generation++
	}

	return true, h.cache.Set(h.cacheKey(e.StringID()), data)
}

func (h *cacheWatcher[T, U]) CacheDelete(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.generation++

	return h.cache.Delete(h.cacheKey(id))
}

func (h *cacheWatcher[T, U]) CacheGet(id string) (U, error) {
	data, err := h.cache.Get(h.cacheKey(id))
	if err != nil {
		return nil, err
	}

	return h.cacheUnmarshal(data)
}

type CachedRepositoryOptions struct {
	CacheKeyPrefix string
	WarmUp         bool
	Marshal        func(any) ([]byte, error)      // gob if nil
	Unmarshal      func(data []byte, v any) error // gob if nil
}

type CachedRepository[T any, U repository.IEntityIDPtr[T]] struct {
	*WatchedRepository[T, U]
	cache *cacheWatcher[T, U]
}

func NewCachedRepository[T any, U repository.IEntityIDPtr[T]](db *Storage, collectionName string, cache cache.ILocalCacheRepository, opt ...CachedRepositoryOptions) *CachedRepository[T, U] {
	gob.Register(bson.NilObjectID)
	var options CachedRepositoryOptions
	if len(opt) > 0 {
		options = opt[0]
	}
	cacheWatcher := newCacheWatcher[T, U](cache, options)

	return &CachedRepository[T, U]{
		WatchedRepository: NewWatchedRepository(db, collectionName, cacheWatcher),
		cache:             cacheWatcher,
	}
}

func (r *CachedRepository[T, U]) cacheFindByID(ctx context.Context, id string) U {
	strID := repository.ToStringID[T, U](id)
	e, err := r.cache.CacheGet(strID)
	if err != nil {
		if !errors.Is(err, cache.ErrCacheMiss) {
			log.FromContext(ctx).WarnWithFields(log.Fields{"err": err, "collection": r.Name(), "id": strID}, "failed to get entity from cache")
		}

		return nil
	}

	return e
}

func (r *CachedRepository[T, U]) cacheFindByIDs(ctx context.Context, ids []string) []U {
	cachedRes := make([]U, 0, len(ids))
	for _, id := range ids {
		if e := r.cacheFindByID(ctx, id); e != nil {
			cachedRes = append(cachedRes, e)
		} else {
			return nil
		}
	}

	return cachedRes
}

func (r *CachedRepository[T, U]) FindByID(ctx context.Context, id any, options ...*repository.QueryOptions) (U, error) {
	if e := r.cacheFindByID(ctx, repository.ToStringID[T, U](id)); e != nil {
		log.FromContext(ctx).TraceWithFields(log.Fields{"collection": r.Name()}, "cache hit")

		return e, nil
	}

	generation := r.cache.generationSnapshot()
	res, err := r.Repository.FindByID(ctx, id, options...)
	if err != nil {
		return nil, err
	}

	if err = r.cache.cacheSetIfCurrent(generation, res); err != nil {
		log.FromContext(ctx).ErrorWithFields(log.Fields{"err": err}, "CachedRepository: failed to cache entity")
	}

	return res, nil
}

func (r *CachedRepository[T, U]) FindByStringIDs(ctx context.Context, ids []string, preserveOrder bool, options ...*repository.QueryOptions) ([]U, error) {
	if cachedRes := r.cacheFindByIDs(ctx, ids); cachedRes != nil {
		log.FromContext(ctx).TraceWithFields(log.Fields{"collection": r.Name()}, "cache hit")

		return cachedRes, nil
	}

	generation := r.cache.generationSnapshot()
	res, err := r.Repository.FindByStringIDs(ctx, ids, preserveOrder, options...)
	if err != nil {
		return nil, err
	}

	if err = r.cache.cacheSetIfCurrent(generation, res...); err != nil {
		log.FromContext(ctx).ErrorWithFields(log.Fields{"err": err}, "CachedRepository: failed to cache entity")
	}

	return res, nil
}

func (r *CachedRepository[T, U]) FindByIDs(ctx context.Context, ids []any, preserveOrder bool, options ...*repository.QueryOptions) ([]U, error) {
	if cachedRes := r.cacheFindByIDs(ctx, repository.ToStringIDs[T, U](ids)); cachedRes != nil {
		log.FromContext(ctx).TraceWithFields(log.Fields{"collection": r.Name()}, "cache hit")

		return cachedRes, nil
	}

	generation := r.cache.generationSnapshot()
	res, err := r.Repository.FindByIDs(ctx, ids, preserveOrder, options...)
	if err != nil {
		return nil, err
	}

	if err = r.cache.cacheSetIfCurrent(generation, res...); err != nil {
		log.FromContext(ctx).ErrorWithFields(log.Fields{"err": err}, "CachedRepository: failed to cache entity")
	}

	return res, nil
}

func (r *CachedRepository[T, U]) Delete(ctx context.Context, id any, options ...*repository.QueryOptions) error {
	strID := repository.ToStringID[T, U](id)
	if err := r.cache.CacheDelete(strID); err != nil {
		log.Logger.DebugWithFields(log.Fields{"err": err, "cache key": id}, "failed to delete cache value")
	}

	if err := r.Repository.Delete(ctx, id, options...); err != nil {
		return err
	}
	if err := r.cache.CacheDelete(strID); err != nil {
		log.Logger.DebugWithFields(log.Fields{"err": err, "cache key": id}, "failed to delete cache value")
	}

	return nil
}
