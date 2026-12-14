package mongo

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

func TestNewMigrateDriverValidation(t *testing.T) {
	t.Parallel()

	_, err := newMigrateDriver(nil, "db", defaultMigrationsCollection)
	require.EqualError(t, err, "mongo migrate driver: nil client")

	_, err = newMigrateDriver(&mongo.Client{}, "", defaultMigrationsCollection)
	require.EqualError(t, err, "mongo migrate driver: no database name")
}
