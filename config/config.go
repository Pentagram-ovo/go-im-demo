package config

import (
	"fmt"
	"time"

	"github.com/spf13/viper"
)

type Config struct {
	Server             ServerConfig    `mapstructure:"server"`
	MySQL              MySQLConfig     `mapstructure:"mysql"`
	Redis              RedisConfig     `mapstructure:"redis"`
	JWT                JWTConfig       `mapstructure:"jwt"`
	Log                LogConfig       `mapstructure:"log"`
	RateLimit          RateLimitConfig `mapstructure:"rate_limit"`
	SensitiveWordsFile string          `mapstructure:"sensitive_words_file"`
}

type ServerConfig struct {
	Port            string        `mapstructure:"port"`
	GRPCPort        string        `mapstructure:"grpc_port"`
	ReadTimeout     time.Duration `mapstructure:"read_timeout"`
	WriteTimeout    time.Duration `mapstructure:"write_timeout"`
	ShutdownTimeout time.Duration `mapstructure:"shutdown_timeout"`
}

type MySQLConfig struct {
	Host            string        `mapstructure:"host"`
	Port            string        `mapstructure:"port"`
	User            string        `mapstructure:"user"`
	Password        string        `mapstructure:"password"`
	Database        string        `mapstructure:"database"`
	MaxIdleConns    int           `mapstructure:"max_idle_conns"`
	MaxOpenConns    int           `mapstructure:"max_open_conns"`
	ConnMaxLifetime time.Duration `mapstructure:"conn_max_lifetime"`
}

func (m MySQLConfig) DSN() string {
	return fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?charset=utf8mb4&parseTime=True&loc=Local",
		m.User, m.Password, m.Host, m.Port, m.Database)
}

type RedisConfig struct {
	Host     string `mapstructure:"host"`
	Port     string `mapstructure:"port"`
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
}

func (r RedisConfig) Addr() string {
	return r.Host + ":" + r.Port
}

type JWTConfig struct {
	Secret      string `mapstructure:"secret"`
	ExpireHours int    `mapstructure:"expire_hours"`
}

type LogConfig struct {
	Level  string `mapstructure:"level"`
	Format string `mapstructure:"format"`
}

type RateLimitConfig struct {
	Enabled     bool    `mapstructure:"enabled"`
	GlobalRPS   float64 `mapstructure:"global_rps"`
	PerIPRPS    float64 `mapstructure:"per_ip_rps"`
	LoginRPS    float64 `mapstructure:"login_rps"`
	RegisterRPS float64 `mapstructure:"register_rps"`
}

var AppConfig *Config

func LoadConfig(configPath string) (*Config, error) {
	v := viper.New()
	v.SetConfigFile(configPath)
	v.SetConfigType("yaml")

	v.AutomaticEnv()

	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %w", err)
	}

	// 环境变量覆盖
	if env := v.GetString("SERVER_PORT"); env != "" {
		cfg.Server.Port = env
	}
	if env := v.GetString("MYSQL_HOST"); env != "" {
		cfg.MySQL.Host = env
	}
	if env := v.GetString("MYSQL_PORT"); env != "" {
		cfg.MySQL.Port = env
	}
	if env := v.GetString("MYSQL_USER"); env != "" {
		cfg.MySQL.User = env
	}
	if env := v.GetString("MYSQL_PASSWORD"); env != "" {
		cfg.MySQL.Password = env
	}
	if env := v.GetString("MYSQL_DB"); env != "" {
		cfg.MySQL.Database = env
	}
	if env := v.GetString("REDIS_HOST"); env != "" {
		cfg.Redis.Host = env
	}
	if env := v.GetString("REDIS_PORT"); env != "" {
		cfg.Redis.Port = env
	}
	if env := v.GetString("JWT_SECRET_KEY"); env != "" {
		cfg.JWT.Secret = env
	}
	if env := v.GetString("GRPC_PORT"); env != "" {
		cfg.Server.GRPCPort = env
	}
	if env := v.GetString("PORT"); env != "" {
		cfg.Server.Port = env
	}

	AppConfig = &cfg
	return &cfg, nil
}
