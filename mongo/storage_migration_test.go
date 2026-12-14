//go:build integration_test

package mongo

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/bldsoft/gost/config"
	"github.com/bldsoft/gost/internal/testcontainers"
	"github.com/bldsoft/gost/log"
)

func TestStorageMigrations(t *testing.T) {
	log.SetLogLevel("")

	uri, cleanup, err := testcontainers.StartMongo(context.Background())
	require.NoError(t, err)
	t.Cleanup(cleanup)

	t.Run("fresh", func(t *testing.T) {
		db := connectMigrating(t, uri, "migrate_fresh")

		requireMarker(t, db, "m1", true)
		requireMarker(t, db, "m2", true)
		version, dirty := migrationState(t, db)
		require.Equal(t, 2, version)
		require.False(t, dirty)

		require.NoError(t, db.runMigrations(db.Db.Name()))
		version, dirty = migrationState(t, db)
		require.Equal(t, 2, version)
		require.False(t, dirty)
	})

	t.Run("continues recorded version", func(t *testing.T) {
		seedMigration(t, uri, "migrate_continue", 1, false)
		db := connectMigrating(t, uri, "migrate_continue")

		requireMarker(t, db, "m1", false)
		requireMarker(t, db, "m2", true)
		version, dirty := migrationState(t, db)
		require.Equal(t, 2, version)
		require.False(t, dirty)
	})

	t.Run("stops on dirty version", func(t *testing.T) {
		seedMigration(t, uri, "migrate_dirty", 1, true)
		db := connectMigrating(t, uri, "migrate_dirty")

		requireMarker(t, db, "m1", false)
		requireMarker(t, db, "m2", false)
		version, dirty := migrationState(t, db)
		require.Equal(t, 1, version)
		require.True(t, dirty)
	})
}

func connectMigrating(t *testing.T, uri, dbName string) *Storage {
	t.Helper()

	var cfg Config
	cfg.SetDefaults()
	cfg.Server = config.ConnectionString(uri)
	cfg.DbName = dbName

	db := NewStorage(cfg)
	db.AddMigration(1, markerMigration("m1"), `[{"delete":"markers","deletes":[{"q":{},"limit":0}]}]`)
	db.AddMigration(2, markerMigration("m2"), `[{"delete":"markers","deletes":[{"q":{},"limit":0}]}]`)
	db.Connect()
	t.Cleanup(func() {
		require.NoError(t, db.Disconnect(context.Background()))
	})

	return db
}

func seedMigration(t *testing.T, uri, dbName string, version int, dirty bool) {
	t.Helper()

	ctx := context.Background()
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, client.Disconnect(ctx))
	})

	_, err = client.Database(dbName).Collection(defaultMigrationsCollection).InsertOne(ctx, bson.M{
		"version": version,
		"dirty":   dirty,
	})
	require.NoError(t, err)
}

func markerMigration(id string) string {
	return fmt.Sprintf(`[{"insert":"markers","documents":[{"_id":"%s"}]}]`, id)
}

func requireMarker(t *testing.T, db *Storage, id string, want bool) {
	t.Helper()

	err := db.Db.Collection("markers").FindOne(context.Background(), bson.M{"_id": id}).Err()
	if want {
		require.NoError(t, err)

		return
	}
	require.ErrorIs(t, err, mongo.ErrNoDocuments)
}

func migrationState(t *testing.T, db *Storage) (int, bool) {
	t.Helper()

	var info struct {
		Version int  `bson:"version"`
		Dirty   bool `bson:"dirty"`
	}
	err := db.Db.Collection(defaultMigrationsCollection).FindOne(context.Background(), bson.D{}).Decode(&info)
	require.NoError(t, err)

	return info.Version, info.Dirty
}
