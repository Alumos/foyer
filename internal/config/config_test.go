package config

import (
	"log/slog"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(map[string]string{"FOYER_DATABASE_URL": "postgres://u@db/foyer", "FOYER_DATA_DIR": "/data"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != "127.0.0.1:8080" || cfg.LogLevel != slog.LevelInfo || cfg.DriveReadOnly {
		t.Fatalf("默认值不对: %+v", cfg)
	}
}

func TestLoadReportsEveryProblemWithoutLeakingURL(t *testing.T) {
	_, err := Load(env(map[string]string{
		"FOYER_DATABASE_URL":   "mysql://u:topsecret@db/foyer",
		"FOYER_LISTEN_ADDR":    "8080",
		"FOYER_LOG_LEVEL":      "loud",
		"FOYER_DRIVE_READONLY": "maybe",
	}))
	if err == nil {
		t.Fatal("应当报错")
	}
	for _, want := range []string{"FOYER_DATABASE_URL", "FOYER_DATA_DIR", "FOYER_LISTEN_ADDR", "FOYER_LOG_LEVEL", "FOYER_DRIVE_READONLY"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("错误里缺少 %s: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "topsecret") {
		t.Errorf("错误泄露了密码: %v", err)
	}
}
