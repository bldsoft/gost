package cache_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/bldsoft/gost/cache"
	"github.com/bldsoft/gost/cache/bigcache"
	"github.com/bldsoft/gost/cache/ristretto"
)

var (
	key  = "key"
	data = []byte("value")
)

func Test_SetFor(t *testing.T) {
	tests := []struct {
		Name string
		Rep  cache.IExpiringCacheRepository
	}{
		{"bigcache", bigcache.NewExpiringRepository("{}")},
		{"ristretto", ristretto.NewRepository("{}")},
	}

	for _, tt := range tests {
		t.Run(tt.Name, func(t *testing.T) {
			err := tt.Rep.SetFor(key, data, 3*time.Second)
			assert.NoError(t, err)

			assert.Eventually(t, func() bool {
				value, err := tt.Rep.Get(key)

				return err == nil && string(value) == string(data)
			}, time.Second, 10*time.Millisecond)

			assert.Eventually(t, func() bool {
				_, err := tt.Rep.Get(key)

				return errors.Is(err, cache.ErrCacheMiss)
			}, 5*time.Second, 10*time.Millisecond)
		})
	}
}
