package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParseAndValidateConfigRefreshDefaults(t *testing.T) {
	cfg, err := ParseAndValidateConfig(InputConfig{
		RPCHost:      "http://localhost:26657",
		RefreshRate:  300 * time.Millisecond,
		BlocksBehind: 100,
	})
	require.NoError(t, err)
	require.Equal(t, DefaultValidatorsRefreshRate, cfg.ValidatorsRefreshRate)
	require.Equal(t, DefaultNetInfoRefreshRate, cfg.NetInfoRefreshRate)

	cfgCustom, err := ParseAndValidateConfig(InputConfig{
		RPCHost:               "http://localhost:26657",
		RefreshRate:           300 * time.Millisecond,
		ValidatorsRefreshRate: 2 * time.Minute,
		NetInfoRefreshRate:    15 * time.Second,
		BlocksBehind:          100,
	})
	require.NoError(t, err)
	require.Equal(t, 2*time.Minute, cfgCustom.ValidatorsRefreshRate)
	require.Equal(t, 15*time.Second, cfgCustom.NetInfoRefreshRate)
}
