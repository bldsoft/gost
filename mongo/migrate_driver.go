package mongo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"

	"github.com/golang-migrate/migrate/v4/database"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// schema_migrations documents are {version, dirty}, the shape written by the
// upstream v1 driver. An existing collection must still decode.
const defaultMigrationsCollection = "schema_migrations"

type migrateDriver struct {
	db         *mongo.Database
	collection string
	locked     atomic.Bool
}

func newMigrateDriver(client *mongo.Client, dbName, collection string) (database.Driver, error) {
	if client == nil {
		return nil, errors.New("mongo migrate driver: nil client")
	}
	if dbName == "" {
		return nil, errors.New("mongo migrate driver: no database name")
	}
	if collection == "" {
		collection = defaultMigrationsCollection
	}

	driver := &migrateDriver{
		db:         client.Database(dbName),
		collection: collection,
	}
	if _, _, err := driver.Version(); err != nil {
		return nil, err
	}

	return driver, nil
}

// Open is unused. Migrations run on the client Storage already connected.
func (d *migrateDriver) Open(string) (database.Driver, error) {
	return nil, errors.New("mongo migrate driver: use the storage client")
}

// Close leaves the client open. Storage owns it and disconnects it.
func (d *migrateDriver) Close() error {
	return nil
}

func (d *migrateDriver) Lock() error {
	if !d.locked.CompareAndSwap(false, true) {
		return database.ErrLocked
	}

	return nil
}

func (d *migrateDriver) Unlock() error {
	if !d.locked.CompareAndSwap(true, false) {
		return database.ErrNotLocked
	}

	return nil
}

func (d *migrateDriver) Run(migration io.Reader) error {
	body, err := io.ReadAll(migration)
	if err != nil {
		return err
	}

	var cmds []bson.D
	if err = bson.UnmarshalExtJSON(body, true, &cmds); err != nil {
		return fmt.Errorf("unmarshaling json error: %w", err)
	}

	for _, cmd := range cmds {
		if err = d.db.RunCommand(context.Background(), cmd).Err(); err != nil {
			return &database.Error{OrigErr: err, Err: fmt.Sprintf("failed to execute command: %v", cmd)}
		}
	}

	return nil
}

func (d *migrateDriver) SetVersion(version int, dirty bool) error {
	coll := d.db.Collection(d.collection)
	if err := coll.Drop(context.Background()); err != nil {
		return &database.Error{OrigErr: err, Err: "drop migrations collection failed"}
	}

	_, err := coll.InsertOne(context.Background(), bson.M{"version": version, "dirty": dirty})
	if err != nil {
		return &database.Error{OrigErr: err, Err: "save version failed"}
	}

	return nil
}

func (d *migrateDriver) Version() (int, bool, error) {
	var info struct {
		Version int  `bson:"version"`
		Dirty   bool `bson:"dirty"`
	}
	err := d.db.Collection(d.collection).FindOne(context.Background(), bson.D{}).Decode(&info)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		return database.NilVersion, false, nil
	case err != nil:
		return 0, false, &database.Error{OrigErr: err, Err: "failed to get migration version"}
	default:
		return info.Version, info.Dirty, nil
	}
}

func (d *migrateDriver) Drop() error {
	return d.db.Drop(context.Background())
}
