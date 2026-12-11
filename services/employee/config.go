package main

import (
	"fmt"
	"os"
	"time"
)

type lifetimes struct {
	access, refresh, absolute, activation, reset time.Duration
}

func localLifetimes() (lifetimes, error) {
	result := lifetimes{}
	settings := []struct {
		name, fallback string
		value          *time.Duration
	}{
		{"ACCESS_TTL", "15m", &result.access}, {"REFRESH_TTL", "168h", &result.refresh},
		{"SESSION_TTL", "720h", &result.absolute}, {"ACTIVATION_TTL", "24h", &result.activation}, {"RESET_TTL", "30m", &result.reset},
	}
	for _, setting := range settings {
		value := os.Getenv(setting.name)
		if value == "" {
			value = setting.fallback
		}
		duration, err := time.ParseDuration(value)
		if err != nil || duration <= 0 {
			return result, fmt.Errorf("invalid %s", setting.name)
		}
		*setting.value = duration
	}
	if result.refresh > result.absolute {
		return result, fmt.Errorf("refresh lifetime exceeds session lifetime")
	}
	return result, nil
}
