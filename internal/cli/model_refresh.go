package cli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/chatgpt"
	"github.com/jiangbo202/pigo/internal/model/modelcatalog"
)

const catalogTTL = 4 * time.Hour

type catalogTarget struct {
	provider            string
	selection           model.Selection
	source              modelcatalog.Source
	key, command, scope string
}

func (r invocation) catalogTargets() []catalogTarget {
	if r.Models == nil {
		return nil
	}
	keys, err := config.LoadCredentials(r.modelDir())
	if err != nil {
		return nil
	}
	selected := map[string]catalogTarget{}
	for _, entry := range r.Models.Catalog() {
		discover, ok := entry.Client.(modelcatalog.Discovery)
		if !ok || entry.Source == "provider catalog" {
			continue
		}
		provider, _, _ := strings.Cut(entry.Name, "/")
		if previous, ok := selected[provider]; ok && (previous.selection.Source == "built-in" || entry.Source != "built-in") {
			continue
		}
		key, command := "", ""
		if !entry.NoAuth {
			key = keys[provider]
			if config.IsCredentialCommand(key) {
				command = key
			}
			if key == "" && r.Env != nil {
				key = strings.TrimSpace(r.Env(entry.Credential))
			}
			if key == "" {
				continue
			}
		}
		source := discover.CatalogSource()
		if source.Endpoint == "" || source.Client == nil {
			continue
		}
		scope := fmt.Sprintf("%x", sha256.Sum256([]byte(source.Endpoint+"\x00"+string(source.Kind)+"\x00"+entry.Protocol+"\x00"+key)))
		selected[provider] = catalogTarget{provider: provider, selection: entry.Selection, source: source, key: key, command: command, scope: scope}
	}
	targets := make([]catalogTarget, 0, len(selected))
	for _, target := range selected {
		targets = append(targets, target)
	}
	slices.SortFunc(targets, func(a, b catalogTarget) int { return strings.Compare(a.provider, b.provider) })
	return targets
}

func (r *invocation) applyDiscoveredModels() {
	cache, err := config.LoadModelCache(r.modelDir())
	if err != nil || len(cache) == 0 {
		return
	}
	for _, target := range r.catalogTargets() {
		record := cache[target.provider]
		if record.Scope != target.scope {
			continue
		}
		selected := target.selection
		var additions []model.Metadata
		for _, entry := range record.Models {
			if _, err := r.Models.Lookup(target.provider + "/" + entry.ID); err == nil {
				continue
			}
			if selected.Protocol != "openai-chat-completions" {
				entry.Capabilities = nil
			}
			additions = append(additions, entry)
		}
		if len(additions) == 0 {
			continue
		}
		next, err := r.Models.WithProviders("provider catalog", model.Provider{ID: target.provider, Protocol: selected.Protocol,
			Credential: selected.Credential, NoAuth: selected.NoAuth, Client: selected.Client, Models: additions})
		if err == nil {
			r.Models = next
		}
	}
}

type catalogRefresh struct {
	targets []catalogTarget
	chatGPT bool
}

func (r invocation) planCatalogRefresh(provider string, force bool) catalogRefresh {
	var plan catalogRefresh
	cache, _ := config.LoadModelCache(r.modelDir())
	for _, target := range r.catalogTargets() {
		record := cache[target.provider]
		ttl := catalogTTL
		if target.selection.NoAuth || target.source.Kind == modelcatalog.OpenRouter {
			ttl = time.Minute
		}
		if (provider == "" || provider == target.provider) &&
			(force || record.Scope != target.scope || time.Since(record.Updated) >= ttl) {
			plan.targets = append(plan.targets, target)
		}
	}
	if provider == "" || provider == chatgpt.Provider {
		auth, _ := config.LoadChatGPTAuth(r.modelDir())
		account := auth.Accounts[auth.Active]
		plan.chatGPT = account.Refresh != "" && account.ClientID == r.chatGPTAccountID &&
			(force || time.Since(account.ModelsUpdated) >= catalogTTL)
	}
	return plan
}

func (p catalogRefresh) empty() bool { return len(p.targets) == 0 && !p.chatGPT }

func (r *invocation) refreshCatalog(ctx context.Context, plan catalogRefresh) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	type update struct {
		id     string
		record config.CachedModels
		err    error
	}
	results := make(chan update, len(plan.targets)+1)
	now := time.Now().UTC()
	for _, target := range plan.targets {
		wg.Go(func() {
			key := target.key
			var err error
			if target.command != "" {
				key, err = r.resolveAPIKey(ctx, target.command, target.selection.Credential)
				if err != nil {
					results <- update{id: target.provider, err: err}
					return
				}
			}
			entries, err := target.source.Fetch(ctx, key)
			results <- update{target.provider, config.CachedModels{Scope: target.scope, Updated: now, Models: entries}, err}
		})
	}
	if plan.chatGPT {
		wg.Go(func() {
			results <- update{id: chatgpt.Provider, err: r.refreshChatGPTModels(ctx)}
		})
	}
	wg.Wait()
	close(results)

	cache := make(map[string]config.CachedModels)
	var failures []error
	refreshed := 0
	for result := range results {
		if result.err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", result.id, result.err))
			continue
		}
		refreshed++
		if result.id != chatgpt.Provider {
			cache[result.id] = result.record
		}
	}
	slices.SortFunc(failures, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	if err := config.SaveModelCache(r.agentDir, cache); err != nil {
		failures = append(failures, err)
	}
	if refreshed != 0 {
		next := *r
		if err := next.loadCatalog(); err != nil {
			failures = append(failures, err)
		} else {
			*r = next
		}
	}
	return refreshed, errors.Join(failures...)
}

func (r invocation) refreshChatGPTModels(ctx context.Context) error {
	tokens, err := r.chatGPTToken(ctx)
	if err != nil {
		return err
	}
	catalog, err := chatgpt.New().Models(ctx, tokens.Access)
	if err != nil {
		return err
	}
	return config.UpdateChatGPTAuth(r.agentDir, func(auth *config.ChatGPTAuth) (bool, error) {
		account := auth.Accounts[auth.Active]
		if account.ClientID != r.chatGPTAccountID || account.Refresh == "" {
			return false, errors.New("active ChatGPT account changed during model refresh")
		}
		account.Models, account.ModelsUpdated = catalog, time.Now().UTC()
		auth.Accounts[auth.Active] = account
		return true, nil
	})
}
