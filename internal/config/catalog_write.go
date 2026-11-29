package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
)

func ChatCompletionsEndpoint(base string) (string, error) {
	parsed, err := url.Parse(base)
	if err != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.User != nil ||
		parsed.Hostname() == "" || parsed.RawPath != "" {
		return "", errors.New("invalid base URL")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	if !strings.HasSuffix(parsed.Path, "/chat/completions") {
		parsed.Path += "/chat/completions"
	}
	return parsed.String(), nil
}

func AddCatalogModel(dir string, provider ProviderSpec, entry ModelSpec) error {
	const filename = "models.json"
	path := filepath.Join(dir, filename)
	var editErr error
	err := changeUserJSON(dir, filename, func(dir string) (map[string]json.RawMessage, error) {
		data, err := configFile(dir, filename)
		if err != nil || data == "" {
			return map[string]json.RawMessage{}, err
		}
		if _, _, err := parseCatalog([]byte(data), path); err != nil {
			return nil, err
		}
		return object([]byte(data))
	}, func(document map[string]json.RawMessage) bool {
		var providers []json.RawMessage
		if raw := document["providers"]; raw != nil {
			_ = json.Unmarshal(raw, &providers)
		}
		provider.Models = []ModelSpec{entry}
		found := false
		for i, raw := range providers {
			var existing ProviderSpec
			_ = json.Unmarshal(raw, &existing)
			if existing.ID != provider.ID {
				continue
			}
			if existing.Endpoint != provider.Endpoint || existing.Protocol != provider.Protocol ||
				existing.CredentialEnv != provider.CredentialEnv || existing.NoAuth != provider.NoAuth ||
				existing.Flavor != provider.Flavor || existing.MaxTokensField != provider.MaxTokensField ||
				existing.OmitStreamUsage != provider.OmitStreamUsage {
				editErr = fmt.Errorf("provider %s already exists with different connection settings", provider.ID)
				return false
			}
			for _, m := range existing.Models {
				if m.ID == entry.ID {
					editErr = fmt.Errorf("model %s/%s already exists", provider.ID, entry.ID)
					return false
				}
			}
			fields, err := object(raw)
			if err != nil {
				editErr = err
				return false
			}
			var models []json.RawMessage
			_ = json.Unmarshal(fields["models"], &models)
			added, _ := json.Marshal(entry)
			fields["models"], _ = json.Marshal(append(models, added))
			providers[i], _ = json.Marshal(fields)
			found = true
			break
		}
		if !found {
			added, _ := json.Marshal(provider)
			providers = append(providers, added)
		}
		document["providers"], _ = json.Marshal(providers)
		serialized, _ := json.Marshal(document)
		_, _, editErr = parseCatalog(serialized, path)
		return editErr == nil
	})
	return errors.Join(err, editErr)
}
