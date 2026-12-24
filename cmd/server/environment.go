package main

import (
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"filecodebox/internal/api/handler/common"
	"filecodebox/internal/config"
)

func applyEnvironment(cfg *config.StaticConfig) (time.Duration, error) {
	if host := os.Getenv("HOST"); host != "" {
		cfg.Server.Host = host
	}
	if port := os.Getenv("PORT"); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return 0, fmt.Errorf("PORT 必须在 1 到 65535 之间")
		}
		cfg.Server.Port = n
	}
	idle := 5 * time.Second
	if raw := os.Getenv("TIMEOUT_KEEP_ALIVE"); raw != "" {
		duration, err := time.ParseDuration(raw + "s")
		if err != nil || duration <= 0 {
			return 0, fmt.Errorf("TIMEOUT_KEEP_ALIVE 必须为正秒数")
		}
		idle = duration
	}
	return idle, nil
}

func setVersion() error {
	if version := os.Getenv("APP_VERSION"); version != "" {
		common.AppVersion = version
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`).MatchString(common.AppVersion) {
		return fmt.Errorf("无效的 APP_VERSION")
	}
	return nil
}

func configureLogging(level string) error {
	if env := os.Getenv("LOG_LEVEL"); env != "" {
		level = env
	}
	if strings.EqualFold(level, "warning") {
		level = "warn"
	}
	var threshold slog.Level
	if err := threshold.UnmarshalText([]byte(level)); err != nil {
		return err
	}
	slog.SetLogLoggerLevel(threshold)
	return nil
}
