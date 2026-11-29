package config

import (
	"encoding/json"
	"time"

	"github.com/jiangbo202/pigo/internal/model"
)

const modelCacheFile = "models-cache.json"

type CachedModels struct {
	Scope   string           `json:"scope"`
	Updated time.Time        `json:"updated"`
	Models  []model.Metadata `json:"models"`
}

func LoadModelCache(dir string) (map[string]CachedModels, error) {
	data, err := readPrivateJSON(dir, modelCacheFile)
	if err != nil {
		return nil, err
	}
	cache := make(map[string]CachedModels, len(data))
	for provider, raw := range data {
		var record CachedModels
		if json.Unmarshal(raw, &record) == nil {
			cache[provider] = record
		}
	}
	return cache, nil
}

func SaveModelCache(dir string, records map[string]CachedModels) error {
	if len(records) == 0 {
		return nil
	}
	return changeUserJSON(dir, modelCacheFile, func(dir string) (map[string]json.RawMessage, error) {
		return readPrivateJSON(dir, modelCacheFile)
	}, func(data map[string]json.RawMessage) bool {
		changed := false
		for provider, record := range records {
			var previous CachedModels
			_ = json.Unmarshal(data[provider], &previous)
			if !record.Updated.Before(previous.Updated) {
				data[provider], _ = json.Marshal(record)
				changed = true
			}
		}
		return changed
	})
}
