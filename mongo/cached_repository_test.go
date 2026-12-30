package mongo

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/bldsoft/gost/cache"
	"github.com/bldsoft/gost/repository"
)

type cacheTestEntity struct {
	EntityID
	Value string
}

type cacheTestRepository struct {
	mu     sync.Mutex
	values map[string][]byte
}

func newCacheTestRepository() *cacheTestRepository {
	return &cacheTestRepository{values: make(map[string][]byte)}
}

func (r *cacheTestRepository) Get(key string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	value, ok := r.values[key]
	if !ok {
		return nil, cache.ErrCacheMiss
	}

	return value, nil
}

func (r *cacheTestRepository) Set(key string, value []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values[key] = append([]byte(nil), value...)

	return nil
}

func (r *cacheTestRepository) Delete(key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.values, key)

	return nil
}

func (r *cacheTestRepository) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.values)
}

type cacheTestDatabase struct {
	Repository[cacheTestEntity, *cacheTestEntity]
	find      func() (*cacheTestEntity, error)
	findCalls int
	onDelete  func() error
}

func (r *cacheTestDatabase) Name() string { return "test" }

func (r *cacheTestDatabase) FindByID(context.Context, any, ...*repository.QueryOptions) (*cacheTestEntity, error) {
	r.findCalls++

	return r.find()
}

func (r *cacheTestDatabase) FindByIDs(context.Context, []any, bool, ...*repository.QueryOptions) ([]*cacheTestEntity, error) {
	e, err := r.FindByID(context.Background(), nil)

	return []*cacheTestEntity{e}, err
}

func (r *cacheTestDatabase) FindByStringIDs(context.Context, []string, bool, ...*repository.QueryOptions) ([]*cacheTestEntity, error) {
	e, err := r.FindByID(context.Background(), nil)

	return []*cacheTestEntity{e}, err
}

func (r *cacheTestDatabase) Delete(context.Context, any, ...*repository.QueryOptions) error {
	return r.onDelete()
}

func newCachedTestRepository(db Repository[cacheTestEntity, *cacheTestEntity], localCache *cacheTestRepository) *CachedRepository[cacheTestEntity, *cacheTestEntity] {
	watcher := newCacheWatcher[cacheTestEntity, *cacheTestEntity](localCache, CachedRepositoryOptions{CacheKeyPrefix: "test"})

	return &CachedRepository[cacheTestEntity, *cacheTestEntity]{
		WatchedRepository: &WatchedRepository[cacheTestEntity, *cacheTestEntity]{Repository: db},
		cache:             watcher,
	}
}

func TestCachedRepositoryLookupDoesNotOverwriteChange(t *testing.T) {
	ctx := context.Background()
	oldEntity := &cacheTestEntity{EntityID: EntityID{ID: [12]byte{1}}, Value: "old"}
	newEntity := &cacheTestEntity{EntityID: oldEntity.EntityID, Value: "new"}

	lookups := map[string]func(*CachedRepository[cacheTestEntity, *cacheTestEntity]) (*cacheTestEntity, error){
		"FindByID": func(r *CachedRepository[cacheTestEntity, *cacheTestEntity]) (*cacheTestEntity, error) {
			return r.FindByID(ctx, oldEntity)
		},
		"FindByIDs": func(r *CachedRepository[cacheTestEntity, *cacheTestEntity]) (*cacheTestEntity, error) {
			entities, err := r.FindByIDs(ctx, []any{oldEntity}, true)
			if err != nil {
				return nil, err
			}

			return entities[0], nil
		},
		"FindByStringIDs": func(r *CachedRepository[cacheTestEntity, *cacheTestEntity]) (*cacheTestEntity, error) {
			entities, err := r.FindByStringIDs(ctx, []string{oldEntity.StringID()}, true)
			if err != nil {
				return nil, err
			}

			return entities[0], nil
		},
	}

	for name, lookup := range lookups {
		t.Run(name, func(t *testing.T) {
			db := &cacheTestDatabase{}
			r := newCachedTestRepository(db, newCacheTestRepository())
			db.find = func() (*cacheTestEntity, error) {
				r.cache.OnEvent(repository.Event[cacheTestEntity, *cacheTestEntity]{Entity: newEntity, Type: repository.EventTypeUpdate})

				return oldEntity, nil
			}

			actual, err := lookup(r)
			require.NoError(t, err)
			require.Equal(t, oldEntity, actual)
			actual, err = lookup(r)
			require.NoError(t, err)
			require.Equal(t, newEntity, actual)
			require.Equal(t, 1, db.findCalls)
		})
	}
}

func TestCachedRepositoryDeleteEvictsLookupDuringDelete(t *testing.T) {
	ctx := context.Background()
	entity := &cacheTestEntity{EntityID: EntityID{ID: [12]byte{1}}, Value: "deleted"}
	db := &cacheTestDatabase{find: func() (*cacheTestEntity, error) { return entity, nil }}
	r := newCachedTestRepository(db, newCacheTestRepository())
	db.onDelete = func() error {
		_, err := r.FindByID(ctx, entity)

		return err
	}

	require.NoError(t, r.Delete(ctx, entity))
	actual, err := r.cache.CacheGet(entity.StringID())
	require.ErrorIs(t, err, cache.ErrCacheMiss)
	require.Nil(t, actual)
}
