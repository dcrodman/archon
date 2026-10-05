package internal

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/viper"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const configEnvVarPrefix = "ARCHON"

var (
	// Config is a global reference to the server's configuration.
	Config = &archonConfig{}
	// Logger is the global application-level logger.
	Logger *zap.SugaredLogger
)

// InitConfig initializes Viper with the contents of the config file under configPath.
func InitConfig(configPath string) {
	viper.SetConfigType("yaml")
	if configPath != "" {
		viper.AddConfigPath(configPath)
	}
	viper.AddConfigPath("./server")

	viper.SetEnvPrefix(configEnvVarPrefix)
	viper.AutomaticEnv()

	var err error
	for _, filename := range []string{"config", "config.defaults"} {
		viper.SetConfigName(filename)
		if err = viper.ReadInConfig(); err == nil {
			break
		}
	}
	if err != nil {
		fmt.Printf("error reading config file: %v", err)
		os.Exit(1)
	}

	// This allows us to set nested yaml config options through environment
	// variables. For example, database.host can be set using: <envVarPrefix>_DATABASE_HOST
	for _, k := range viper.AllKeys() {
		envVar := strings.ReplaceAll(strings.ToUpper(k), ".", "_")
		if err := viper.BindEnv(k, configEnvVarPrefix+"_"+envVar); err != nil {
			fmt.Printf("error binding %s to %s", k, configEnvVarPrefix+"_"+envVar)
			os.Exit(1)
		}
	}

	if err := viper.Unmarshal(Config); err != nil {
		fmt.Printf("error unmrarshaling config object: %v", err)
		os.Exit(1)
	}

	Config.FilePath = viper.ConfigFileUsed()
	Config.BaseDir = filepath.Dir(viper.ConfigFileUsed())
}

// InitLogger initializes the global logger, which is used (or derived) by all sub-servers.
func InitLogger() error {
	logLvl, err := zapcore.ParseLevel(Config.Logging.LogLevel)
	if err != nil {
		return fmt.Errorf("parsing log level: %w", err)
	}

	logConfig := zap.NewDevelopmentConfig()
	logConfig.Level = zap.NewAtomicLevelAt(logLvl)
	if Config.Logging.LogFilePath != "" {
		logConfig.OutputPaths = []string{Config.Logging.LogFilePath}
	}
	logConfig.DisableCaller = !Config.Logging.IncludeCaller

	logConfig.EncoderConfig = zap.NewDevelopmentEncoderConfig()
	logConfig.EncoderConfig.EncodeTime = zapcore.TimeEncoderOfLayout("2006-01-02 15:04:05")
	logConfig.EncoderConfig.EncodeLevel = zapcore.CapitalColorLevelEncoder

	logger, err := logConfig.Build()
	if err != nil {
		return fmt.Errorf("building logger: %w", err)
	}

	Logger = logger.Sugar()
	return nil
}

// archonConfig contains all of the configuration options available to any of Archon's
// server components. Descriptions are in config.yaml.
type archonConfig struct {
	FilePath string
	BaseDir  string

	Hostname       string `mapstructure:"hostname"`
	ExternalIP     string `mapstructure:"external_ip"`
	MaxConnections int    `mapstructure:"max_connections"`

	Web struct {
		HTTPPort int `mapstructure:"http_port"`
	} `mapstructure:"web"`

	Database struct {
		Engine string `mapstructure:"engine"`
		// SQLite things.
		Filename string `mapstructure:"filename"`
		// SQL things.
		Host     string `mapstructure:"host"`
		Port     int    `mapstructure:"port"`
		Name     string `mapstructure:"name"`
		Username string `mapstructure:"username"`
		Password string `mapstructure:"password"`
		SSLMode  string `mapstructure:"disable"`
	} `mapstructure:"database"`

	PatchServer struct {
		AuthPort       int    `mapstructure:"auth_port"`
		DataPort       int    `mapstructure:"data_port"`
		WelcomeMessage string `mapstructure:"welcome_message"`
	} `mapstructure:"patch_server"`

	CharacterServer struct {
		AuthPort int `mapstructure:"auth_port"`
		DataPort int `mapstructure:"data_port"`
		// TODO: Restore this config option when adding support for overriding these files.
		// ParametersDir string `mapstructure:"parameters_dir"`
		ScrollMessage string `mapstructure:"scroll_message"`
	} `mapstructure:"character_server"`

	ShipServer struct {
		AuthPort   int    `mapstructure:"auth_port"`
		GamePort   int    `mapstructure:"game_port"`
		Name       string `mapstructure:"name"`
		NumLobbies int    `mapstructure:"num_lobbies"`
	} `mapstructure:"ship_server"`

	Logging struct {
		LogFilePath   string `mapstructure:"log_file_path"`
		LogLevel      string `mapstructure:"log_level"`
		IncludeCaller bool   `mapstructure:"include_caller"`
	} `mapstructure:"logging"`

	Debugging struct {
		Enabled                bool `mapstructure:"enabled"`
		PprofEnabled           bool `mapstructure:"pprof_enabled"`
		PprofPort              int  `mapstructure:"pprof_port"`
		PacketLoggingEnabled   bool `mapstructure:"packet_logging_enabled"`
		DatabaseLoggingEnabled bool `mapstructure:"database_logging_enabled"`
	} `mapstructure:"debugging"`

	cachedIPBytes [4]byte
}

// DatabaseURL returns a database URL generated from the provided config values.
func (c *archonConfig) DatabaseURL() string {
	return fmt.Sprintf(
		"host=%s port=%d dbname=%s user=%s password=%s sslmode=%s",
		c.Database.Host,
		c.Database.Port,
		c.Database.Name,
		c.Database.Username,
		c.Database.Password,
		c.Database.SSLMode,
	)
}

// BroadcastIP converts the configured broadcast IP string into 4 bytes to be used
// with the redirect packet common to several servers.
func (c *archonConfig) BroadcastIP() [4]byte {
	// Hacky, but chances are the IP address isn't going to start with 0 and a
	// fixed-length array can't be null.
	if c.cachedIPBytes[0] == 0x00 {
		parts := strings.Split(c.ExternalIP, ".")
		for i := 0; i < 4; i++ {
			tmp, _ := strconv.ParseUint(parts[i], 10, 8)
			c.cachedIPBytes[i] = uint8(tmp)
		}
	}
	return c.cachedIPBytes
}

// QualifiedPath returns the fully qualified path of files relative to c.BaseDir.
func (c *archonConfig) QualifiedPath(files ...string) string {
	args := append([]string{c.BaseDir}, files...)
	return filepath.Join(args...)
}
