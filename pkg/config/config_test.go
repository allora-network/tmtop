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
	require.Equal(t, []string{"http://localhost:26657"}, cfg.RPCHosts)

	cfgCustom, err := ParseAndValidateConfig(InputConfig{
		RPCHost:               "http://localhost:26657",
		RPCHosts:              []string{"http://rpc-b:26657, http://rpc-c:26657", "http://localhost:26657"},
		RefreshRate:           300 * time.Millisecond,
		ValidatorsRefreshRate: 2 * time.Minute,
		NetInfoRefreshRate:    15 * time.Second,
		BlocksBehind:          100,
	})
	require.NoError(t, err)
	require.Equal(t, 2*time.Minute, cfgCustom.ValidatorsRefreshRate)
	require.Equal(t, 15*time.Second, cfgCustom.NetInfoRefreshRate)
	require.Equal(t, []string{
		"http://localhost:26657",
		"http://rpc-b:26657",
		"http://rpc-c:26657",
	}, cfgCustom.RPCHosts)
	require.Equal(t, cfgCustom.RPCHosts, cfgCustom.EffectiveRPCHosts())
}
