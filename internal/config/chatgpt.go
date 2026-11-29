package config

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jiangbo202/pigo/internal/model/chatgpt"
)

const chatGPTKey = "_chatgpt_oauth"

type ChatGPTAuth struct {
	Host     string                     `json:"host"`
	Active   string                     `json:"active,omitempty"`
	Accounts map[string]chatgpt.Account `json:"accounts"`
}

func LoadChatGPTAuth(dir string) (ChatGPTAuth, error) {
	entries, err := readCredentials(dir)
	if err != nil {
		return ChatGPTAuth{}, err
	}
	return decodeChatGPTAuth(entries)
}

func decodeChatGPTAuth(entries map[string]json.RawMessage) (ChatGPTAuth, error) {
	var auth ChatGPTAuth
	if raw := entries[chatGPTKey]; raw != nil {
		if json.Unmarshal(raw, &auth) != nil {
			return ChatGPTAuth{}, errors.New("invalid ChatGPT login record in auth.json")
		}
	}
	if auth.Accounts == nil {
		auth.Accounts = make(map[string]chatgpt.Account)
	}
	return auth, nil
}

// UpdateChatGPTAuth holds the same lock used by API key writes. Refresh
// callbacks run under the lock so rotating tokens cannot be used twice.
func UpdateChatGPTAuth(dir string, update func(*ChatGPTAuth) (bool, error)) error {
	var updateErr error
	err := changeUserJSON(dir, authFile, readCredentials, func(entries map[string]json.RawMessage) bool {
		auth, err := decodeChatGPTAuth(entries)
		if err != nil {
			updateErr = err
			return false
		}
		modified, err := update(&auth)
		if err != nil || !modified {
			updateErr = err
			return false
		}
		entries[chatGPTKey], updateErr = json.Marshal(auth)
		return updateErr == nil
	})
	return errors.Join(err, updateErr)
}

func ChatGPTHost(dir string) (string, error) {
	var host string
	err := UpdateChatGPTAuth(dir, func(auth *ChatGPTAuth) (bool, error) {
		if auth.Host != "" {
			host = auth.Host
			return false, nil
		}
		var id [16]byte
		rand.Read(id[:])
		id[6] = (id[6] & 0x0f) | 0x40
		id[8] = (id[8] & 0x3f) | 0x80
		host = fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
		auth.Host = host
		return true, nil
	})
	return host, err
}
