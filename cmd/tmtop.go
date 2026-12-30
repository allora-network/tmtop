package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"main/pkg"
	configPkg "main/pkg/config"
	"main/pkg/logger"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var version = "unknown"

func Execute(inputConfig configPkg.InputConfig, args []string, configFile string) {
	// Load configuration from file if specified
	if err := loadConfigFile(configFile, &inputConfig); err != nil {
		logger.GetDefaultLogger().Fatal().Err(err).Msg("Could not load configuration file")
	}

	// Override RPC host(s) with positional arguments if provided
	if len(args) > 0 && args[0] != "" {
		inputConfig.RPCHost = args[0]
		if len(args) > 1 {
			inputConfig.RPCHosts = append(append([]string(nil), args...), inputConfig.RPCHosts...)
		}
	} else if inputConfig.RPCHost == "" && len(inputConfig.RPCHosts) > 0 {
		inputConfig.RPCHost = inputConfig.RPCHosts[0]
	} else if inputConfig.RPCHost == "" {
		inputConfig.RPCHost = "http://localhost:26657"
	}

	config, err := configPkg.ParseAndValidateConfig(inputConfig)
	if err != nil {
		panic(err)
	}

	app := pkg.NewApp(config, version)

	// Trigger a graceful shutdown on SIGINT/SIGTERM. When tview owns
	// the terminal the user will typically quit with 'q' or Ctrl+C
	// (tview catches Ctrl+C itself), so this is mostly for kill
	// signals from outside.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigs
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Stop(ctx)
	}()

	app.Start()
}

// loadConfigFile loads configuration from file using viper.
func loadConfigFile(configFile string, config *configPkg.InputConfig) error {
	fmt.Println("Loading config file:", configFile)

	v := viper.New()

	// Set config file path
	if configFile != "" {
		// Use specified config file
		v.SetConfigFile(configFile)
	} else {
		// Use default locations
		homeDir, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("locating user home directory: %w", err)
		}

		configDir := filepath.Join(homeDir, ".config", "tmtop")
		v.SetConfigName("config")
		v.SetConfigType("toml")
		v.AddConfigPath(configDir) // ~/.config/tmtop/
		v.AddConfigPath(".")       // current directory
	}

	// Set environment variable prefix for automatic env binding
	v.SetEnvPrefix("TMTOP")
	v.AutomaticEnv()

	// Map config keys to viper keys (using kebab-case for consistency with CLI flags)
	v.BindEnv("rpc-host", "TMTOP_RPC_HOST")
	v.BindEnv("rpc-hosts", "TMTOP_RPC_HOSTS")
	v.BindEnv("provider-rpc-host", "TMTOP_PROVIDER_RPC_HOST")
	v.BindEnv("consumer-id", "TMTOP_CONSUMER_ID")
	v.BindEnv("refresh-rate", "TMTOP_REFRESH_RATE")
	v.BindEnv("validators-refresh-rate", "TMTOP_VALIDATORS_REFRESH_RATE")
	v.BindEnv("chain-info-refresh-rate", "TMTOP_CHAIN_INFO_REFRESH_RATE")
	v.BindEnv("upgrade-refresh-rate", "TMTOP_UPGRADE_REFRESH_RATE")
	v.BindEnv("block-time-refresh-rate", "TMTOP_BLOCK_TIME_REFRESH_RATE")
	v.BindEnv("net-info-refresh-rate", "TMTOP_NET_INFO_REFRESH_RATE")
	v.BindEnv("chain-type", "TMTOP_CHAIN_TYPE")
	v.BindEnv("verbose", "TMTOP_VERBOSE")
	v.BindEnv("disable-emojis", "TMTOP_DISABLE_EMOJIS")
	v.BindEnv("debug-file", "TMTOP_DEBUG_FILE")
	v.BindEnv("halt-height", "TMTOP_HALT_HEIGHT")
	v.BindEnv("blocks-behind", "TMTOP_BLOCKS_BEHIND")
	v.BindEnv("lcd-host", "TMTOP_LCD_HOST")
	v.BindEnv("timezone", "TMTOP_TIMEZONE")
	v.BindEnv("with-topology-api", "TMTOP_WITH_TOPOLOGY_API")
	v.BindEnv("topology-listen-addr", "TMTOP_TOPOLOGY_LISTEN_ADDR")
	v.BindEnv("database-path", "TMTOP_DATABASE_PATH")
	v.BindEnv("max-retain-blocks", "TMTOP_MAX_RETAIN_BLOCKS")
	v.BindEnv("max-retain-days", "TMTOP_MAX_RETAIN_DAYS")
	v.BindEnv("health-refresh-rate", "TMTOP_HEALTH_REFRESH_RATE")
	v.BindEnv("health-window-blocks", "TMTOP_HEALTH_WINDOW_BLOCKS")
	v.BindEnv("asn-database-path", "TMTOP_ASN_DATABASE_PATH")

	// Read config file
	if err := v.ReadInConfig(); err != nil {
		// Config file not found is acceptable - CLI flags/defaults will be used
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return fmt.Errorf("reading config file %s: %w", v.ConfigFileUsed(), err)
		}
	}
	if used := v.ConfigFileUsed(); used != "" {
		fmt.Println("Loaded config file:", used)
	}

	// Map viper values to config struct (only if they exist and are not zero values)
	if v.IsSet("rpc-host") {
		config.RPCHost = v.GetString("rpc-host")
	}
	if v.IsSet("rpc-hosts") {
		config.RPCHosts = v.GetStringSlice("rpc-hosts")
	}
	if v.IsSet("provider-rpc-host") {
		config.ProviderRPCHost = v.GetString("provider-rpc-host")
	}
	if v.IsSet("consumer-id") {
		config.ConsumerID = v.GetString("consumer-id")
	}
	if v.IsSet("refresh-rate") {
		config.RefreshRate = v.GetDuration("refresh-rate")
	}
	if v.IsSet("validators-refresh-rate") {
		config.ValidatorsRefreshRate = v.GetDuration("validators-refresh-rate")
	}
	if v.IsSet("chain-info-refresh-rate") {
		config.ChainInfoRefreshRate = v.GetDuration("chain-info-refresh-rate")
	}
	if v.IsSet("upgrade-refresh-rate") {
		config.UpgradeRefreshRate = v.GetDuration("upgrade-refresh-rate")
	}
	if v.IsSet("block-time-refresh-rate") {
		config.BlockTimeRefreshRate = v.GetDuration("block-time-refresh-rate")
	}
	if v.IsSet("net-info-refresh-rate") {
		config.NetInfoRefreshRate = v.GetDuration("net-info-refresh-rate")
	}
	if v.IsSet("chain-type") {
		config.ChainType = v.GetString("chain-type")
	}
	if v.IsSet("verbose") {
		config.Verbose = v.GetBool("verbose")
	}
	if v.IsSet("disable-emojis") {
		config.DisableEmojis = v.GetBool("disable-emojis")
	}
	if v.IsSet("debug-file") {
		config.DebugFile = v.GetString("debug-file")
	}
	if v.IsSet("halt-height") {
		config.HaltHeight = v.GetInt64("halt-height")
	}
	if v.IsSet("blocks-behind") {
		config.BlocksBehind = v.GetUint64("blocks-behind")
	}
	if v.IsSet("lcd-host") {
		config.LCDHost = v.GetString("lcd-host")
	}
	if v.IsSet("timezone") {
		config.Timezone = v.GetString("timezone")
	}
	if v.IsSet("with-topology-api") {
		config.WithTopologyAPI = v.GetBool("with-topology-api")
	}
	if v.IsSet("topology-listen-addr") {
		config.TopologyListenAddr = v.GetString("topology-listen-addr")
	}
	if v.IsSet("database-path") {
		config.DatabasePath = v.GetString("database-path")
	}
	if v.IsSet("max-retain-blocks") {
		config.MaxRetainBlocks = v.GetInt64("max-retain-blocks")
	}
	if v.IsSet("max-retain-days") {
		config.MaxRetainDays = v.GetInt("max-retain-days")
	}
	if v.IsSet("health-refresh-rate") {
		config.HealthRefreshRate = v.GetDuration("health-refresh-rate")
	}
	if v.IsSet("health-window-blocks") {
		config.HealthWindowBlocks = v.GetInt64("health-window-blocks")
	}
	if v.IsSet("asn-database-path") {
		config.ASNDatabasePath = v.GetString("asn-database-path")
	}

	return nil
}

func main() {
	var config configPkg.InputConfig
	var configFile string

	rootCmd := &cobra.Command{
		Use:     "tmtop [RPC host URL...]",
		Long:    "Observe the pre-voting status of any Tendermint-based blockchain.",
		Version: version,
		Args:    cobra.ArbitraryArgs,
		Run: func(cmd *cobra.Command, args []string) {
			Execute(config, args, configFile)
		},
	}

	// Configuration file flag
	rootCmd.PersistentFlags().StringVar(&configFile, "config-file", "", "Path to configuration file (default: ~/.config/tmtop/config.toml)")

	// All existing flags
	rootCmd.PersistentFlags().StringSliceVar(&config.RPCHosts, "rpc-hosts", nil, "Additional RPC host URLs for multi-RPC WebSocket fan-in (repeatable or comma-separated)")
	rootCmd.PersistentFlags().StringVar(&config.ProviderRPCHost, "provider-rpc-host", "", "Provider chain RPC host URL")
	rootCmd.PersistentFlags().StringVar(&config.ConsumerID, "consumer-id", "", "Consumer ID (not chain ID!)")
	rootCmd.PersistentFlags().DurationVar(&config.RefreshRate, "refresh-rate", time.Second, "Refresh rate")
	rootCmd.PersistentFlags().BoolVar(&config.Verbose, "verbose", false, "Display more debug logs")
	rootCmd.PersistentFlags().BoolVar(&config.DisableEmojis, "disable-emojis", false, "Disable emojis in output")
	rootCmd.PersistentFlags().StringVar(&config.ChainType, "chain-type", "cosmos-rpc", "Chain type. Allowed values are: 'cosmos-rpc', 'cosmos-lcd', 'tendermint'")
	rootCmd.PersistentFlags().DurationVar(&config.ValidatorsRefreshRate, "validators-refresh-rate", configPkg.DefaultValidatorsRefreshRate, "Validators refresh rate")
	rootCmd.PersistentFlags().DurationVar(&config.ChainInfoRefreshRate, "chain-info-refresh-rate", 5*time.Minute, "Chain info refresh rate")
	rootCmd.PersistentFlags().DurationVar(&config.UpgradeRefreshRate, "upgrade-refresh-rate", 30*time.Minute, "Upgrades refresh rate")
	rootCmd.PersistentFlags().DurationVar(&config.BlockTimeRefreshRate, "block-time-refresh-rate", 30*time.Second, "Block time refresh rate")
	rootCmd.PersistentFlags().DurationVar(&config.NetInfoRefreshRate, "net-info-refresh-rate", configPkg.DefaultNetInfoRefreshRate, "Net info refresh rate")
	rootCmd.PersistentFlags().StringVar(&config.LCDHost, "lcd-host", "", "LCD API host URL")
	rootCmd.PersistentFlags().StringVar(&config.DebugFile, "debug-file", "", "Path to file to write debug info/logs to")
	rootCmd.PersistentFlags().Int64Var(&config.HaltHeight, "halt-height", 0, "Custom halt-height")
	rootCmd.PersistentFlags().Uint64Var(&config.BlocksBehind, "blocks-behind", 1000, "How many blocks behind to check to calculate block time")
	rootCmd.PersistentFlags().StringVar(&config.Timezone, "timezone", "", "Timezone to display dates in")
	rootCmd.PersistentFlags().BoolVar(&config.WithTopologyAPI, "with-topology-api", false, "Enable topology API")
	rootCmd.PersistentFlags().StringVar(&config.TopologyListenAddr, "topology-listen-addr", "0.0.0.0:8080", "The address on which to serve topology API")
	rootCmd.PersistentFlags().StringVar(&config.DatabasePath, "database-path", "", "Path to SQLite database file (default: ~/.config/tmtop/tmtop.db)")
	rootCmd.PersistentFlags().Int64Var(&config.MaxRetainBlocks, "max-retain-blocks", 10000, "Maximum number of blocks to retain in database")
	rootCmd.PersistentFlags().IntVar(&config.MaxRetainDays, "max-retain-days", 7, "Maximum number of days to retain data (alternative to max-retain-blocks)")

	// Analytics flags
	rootCmd.PersistentFlags().BoolVar(&config.AnalyticsMode, "analytics", false, "Enable analytics mode (requires database)")
	rootCmd.PersistentFlags().StringVar(&config.AnalyticsValidator, "analytics-validator", "", "Validator address for analytics (required in analytics mode)")
	rootCmd.PersistentFlags().StringVar(&config.AnalyticsTimeWindow, "analytics-time-window", "24h", "Time window for analytics (Go duration: 30m, 1h, 24h, 168h, etc.)")
	rootCmd.PersistentFlags().StringVar(&config.AnalyticsCommand, "analytics-command", "performance", "Analytics command to run (performance, rankings, timeseries, debug, diagnose, search)")

	// Health metrics flags
	rootCmd.PersistentFlags().DurationVar(&config.HealthRefreshRate, "health-refresh-rate", 5*time.Second, "Health metrics refresh rate")
	rootCmd.PersistentFlags().Int64Var(&config.HealthWindowBlocks, "health-window-blocks", 1000, "Number of blocks to include in health metrics window")
	rootCmd.PersistentFlags().StringVar(&config.ASNDatabasePath, "asn-database-path", "", "Path to MaxMind GeoLite2-ASN database file")

	if err := rootCmd.Execute(); err != nil {
		logger.GetDefaultLogger().Fatal().Err(err).Msg("Could not start application")
	}
}
