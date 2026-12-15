package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/config"
)

const gatewaySecret = "a-gateway-secret-of-at-least-32-bytes"

func lookupIn(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, found := values[name]
		return value, found
	}
}

func TestLoadAppliesDefaults(t *testing.T) {
	lookup := lookupIn(map[string]string{
		"DATABASE_URL": "postgres://authenticator@localhost/baseveo", "OWNER_DATABASE_URL": "postgres://owner@localhost/baseveo", "GATEWAY_SECRET": gatewaySecret,
	})

	settings, err := config.Load(lookup)

	require.NoError(t, err)
	assert.Equal(t, config.Config{
		Port:             "8004",
		DatabaseURL:      "postgres://authenticator@localhost/baseveo",
		OwnerDatabaseURL: "postgres://owner@localhost/baseveo",
		GatewaySecret:    gatewaySecret,
		StoragePath:      "/data",
		MaxFileSize:      50 << 20,
		StatementTimeout: 10 * time.Second,
	}, settings)
}

func TestLoadReportsEveryProblem(t *testing.T) {
	lookup := lookupIn(map[string]string{"MAX_FILE_SIZE": "-1", "STATEMENT_TIMEOUT": "soon"})

	_, err := config.Load(lookup)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "DATABASE_URL is required")
	assert.Contains(t, err.Error(), "OWNER_DATABASE_URL is required")
	assert.Contains(t, err.Error(), "GATEWAY_SECRET")
	assert.Contains(t, err.Error(), "MAX_FILE_SIZE")
	assert.Contains(t, err.Error(), "STATEMENT_TIMEOUT")
}
