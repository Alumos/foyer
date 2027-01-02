// Package config 从环境变量读取运行配置。
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
)

type Config struct {
	DatabaseURL string
	ListenAddr  string
	// DataDir 存放密钥等不进数据库的文件。
	DataDir  string
	LogLevel slog.Level
	// DriveReadOnly 为 true 时不整理，识别失败的也不移到“未识别”，供开发时保护真实文件。
	DriveReadOnly bool
	// FFprobe 是 ffprobe 的位置，为空时从 PATH 里找。
	FFprobe string
}

// Load 的 getenv 通常传 os.Getenv。
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		DatabaseURL: getenv("FOYER_DATABASE_URL"),
		ListenAddr:  ListenAddr(getenv),
		DataDir:     getenv("FOYER_DATA_DIR"),
		FFprobe:     getenv("FOYER_FFPROBE"),
	}

	var errs []error
	if cfg.DatabaseURL == "" {
		errs = append(errs, errors.New("FOYER_DATABASE_URL 未设置"))
	} else if u, err := url.Parse(cfg.DatabaseURL); err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		// 不回显原值，里面有密码。
		errs = append(errs, errors.New("FOYER_DATABASE_URL 不是有效的 postgres:// 地址"))
	}
	if cfg.DataDir == "" {
		errs = append(errs, errors.New("FOYER_DATA_DIR 未设置"))
	}
	if _, _, err := net.SplitHostPort(cfg.ListenAddr); err != nil {
		errs = append(errs, fmt.Errorf("FOYER_LISTEN_ADDR 无效: %w", err))
	}
	if v := getenv("FOYER_LOG_LEVEL"); v != "" {
		if err := cfg.LogLevel.UnmarshalText([]byte(v)); err != nil {
			errs = append(errs, fmt.Errorf("FOYER_LOG_LEVEL 无效: %w", err))
		}
	}
	if v := getenv("FOYER_DRIVE_READONLY"); v != "" {
		var err error
		if cfg.DriveReadOnly, err = strconv.ParseBool(v); err != nil {
			errs = append(errs, errors.New("FOYER_DRIVE_READONLY 只能是 true 或 false"))
		}
	}
	return cfg, errors.Join(errs...)
}

// ListenAddr 单独提供给 healthcheck 子命令，它不需要数据库配置。
func ListenAddr(getenv func(string) string) string {
	if v := getenv("FOYER_LISTEN_ADDR"); v != "" {
		return v
	}
	return "127.0.0.1:8080"
}
