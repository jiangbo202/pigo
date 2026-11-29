package config

import "time"

const (
	DefaultModel = "openai/gpt-4.1-mini"
	ModelEnv     = "PIGO_MODEL"
	RunTimeout   = 2 * time.Minute
)
