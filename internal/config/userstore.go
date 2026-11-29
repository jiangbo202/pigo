package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
)

const authFile = "auth.json"

type apiCredential struct {
	Type string `json:"type"`
	Key  string `json:"key"`
}

func LoadCredentials(dir string) (map[string]string, error) {
	entries, err := readCredentials(dir)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]string, len(entries))
	for provider, raw := range entries {
		var entry apiCredential
		if json.Unmarshal(raw, &entry) == nil && entry.Type == "api_key" && validStoredCredential(entry.Key) {
			keys[provider] = entry.Key
		}
	}
	return keys, nil
}

func IsCredentialCommand(value string) bool {
	return strings.HasPrefix(value, "!")
}

func validStoredCredential(value string) bool {
	if IsCredentialCommand(value) {
		return len(value) <= 8192 && strings.TrimSpace(value[1:]) != "" &&
			!strings.ContainsFunc(value, unicode.IsControl)
	}
	return ValidAPIKey(value)
}

func ValidAPIKey(key string) bool {
	return key != "" && len(key) <= 8192 && !strings.ContainsFunc(key, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

func SaveCredential(dir, provider, key string) error {
	key = strings.TrimSpace(key)
	if !validStoredCredential(key) {
		return errors.New("enter a valid API key or a single-line !command")
	}
	return changeUserJSON(dir, authFile, readCredentials, func(entries map[string]json.RawMessage) bool {
		entries[provider], _ = json.Marshal(apiCredential{Type: "api_key", Key: key})
		return true
	})
}

func DeleteCredential(dir, provider string) error {
	return changeUserJSON(dir, authFile, readCredentials, func(entries map[string]json.RawMessage) bool {
		if _, ok := entries[provider]; !ok {
			return false
		}
		delete(entries, provider)
		return true
	})
}

func readCredentials(dir string) (map[string]json.RawMessage, error) {
	return readPrivateJSON(dir, authFile)
}

func readPrivateJSON(dir, name string) (map[string]json.RawMessage, error) {
	path := filepath.Join(dir, name)
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return make(map[string]json.RawMessage), nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("%s must be a private regular file (chmod 600)", name)
	}
	const maxBytes = 1 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("%s exceeds 1 MiB", name)
	}
	entries, err := object(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return entries, nil
}

func SaveDefaultModel(dir, provider, model string) error {
	return changeSettings(dir, func(entries map[string]json.RawMessage) bool {
		entries["defaultProvider"], _ = json.Marshal(provider)
		entries["defaultModel"], _ = json.Marshal(model)
		return true
	})
}

func SaveEnabledModels(dir string, names []string) error {
	return changeSettings(dir, func(entries map[string]json.RawMessage) bool {
		entries["enabledModels"], _ = json.Marshal(names)
		return true
	})
}

func SaveHideThinkingBlock(dir string, hide bool) error {
	return changeSettings(dir, func(entries map[string]json.RawMessage) bool {
		entries["hideThinkingBlock"], _ = json.Marshal(hide)
		return true
	})
}

func changeSettings(dir string, change func(map[string]json.RawMessage) bool) error {
	const filename = "settings.json"
	return changeUserJSON(dir, filename, func(dir string) (map[string]json.RawMessage, error) {
		data, err := configFile(dir, filename)
		if err != nil || data == "" {
			return make(map[string]json.RawMessage), err
		}
		return object([]byte(data))
	}, change)
}

// Lock a stable file across the read/modify/rename sequence, including the first write.
func changeUserJSON(dir, name string, read func(string) (map[string]json.RawMessage, error), change func(map[string]json.RawMessage) bool) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "."+name+".lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	info, err := lock.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errors.New("user configuration lock must be a private regular file")
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	entries, err := read(dir)
	if err != nil || !change(entries) {
		return err
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	limit := 1 << 20
	if name == "settings.json" || name == "models.json" || name == modelOverridesFile {
		limit = maxInstructionBytes
	}
	if len(data)+1 > limit {
		return fmt.Errorf("%s exceeds its size limit", name)
	}
	temp, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, writeErr := temp.Write(append(data, '\n'))
	syncErr := temp.Sync()
	closeErr := temp.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

// SavePreference validates a user-facing setting and preserves unrelated keys.
func SavePreference(dir, key string, value any) error {
	allowed := map[string]bool{"steeringMode": true, "followUpMode": true, "tuiMode": true, "imagePreview": true, "imageWidth": true, "autoCompact": true, "theme": true, "wheelLines": true, "scrollbar": true, "editorPadding": true, "outputPadding": true, "autocompleteItems": true, "hideThinkingBlock": true, "modelThinkingLevels": true}
	if !allowed[key] {
		return fmt.Errorf("unsupported preference %q", key)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	candidate := Settings{Sources: map[string]string{}}
	if err := candidate.set(key, raw, "settings"); err != nil {
		return err
	}
	return changeSettings(dir, func(entries map[string]json.RawMessage) bool { entries[key] = raw; return true })
}
