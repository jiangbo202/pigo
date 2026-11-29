package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"time"
)

type cachedCatalog struct {
	Version int        `json:"version"`
	Models  []Metadata `json:"models"`
}

func (s *Session) cachePath(source Discovery) string {
	sum := sha256.Sum256([]byte(source.Provider.ID + "\x00" + source.Scope))
	return filepath.Join(s.cache, fmt.Sprintf("%x.json", sum))
}

func (s *Session) readCache(source Discovery) []Metadata {
	path := s.cachePath(source)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1<<20 {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	var cache cachedCatalog
	if err := json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&cache); err != nil || cache.Version != 1 {
		return nil
	}
	p := source.Provider
	p.Models = cache.Models
	if _, err := s.base.WithProviders("cache", p); err != nil {
		return nil
	}
	return cache.Models
}

// Refresh replaces each successful discovery as a whole. Failures leave that
// provider's last successful catalog in place.
func (s *Session) Refresh(ctx context.Context) error {
	if !s.mu.TryLock() {
		return errors.New("model refresh already active")
	}
	defer s.mu.Unlock()
	next := maps.Clone(s.dynamic)
	modified := map[string]bool{}
	var failures error
	for _, source := range s.sources {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		items, err := source.Discover(ctx)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		cancel()
		if err == nil {
			p := source.Provider
			p.Models = items
			if len(items) > 4096 {
				err = errors.New("model discovery exceeds catalog limit")
			} else {
				_, err = s.base.WithProviders("discovery", p)
			}
		}
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("refresh %s: %w", source.Provider.ID, err))
			continue
		}
		next[source.Provider.ID] = append([]Metadata(nil), items...)
		modified[source.Provider.ID] = true
	}
	if len(modified) == 0 {
		return failures
	}
	r, err := s.registry(next)
	if err != nil {
		return errors.Join(failures, err)
	}
	if err := s.core.SetRegistry(r); err != nil {
		return errors.Join(failures, err)
	}
	s.dynamic = next
	for _, source := range s.sources {
		if modified[source.Provider.ID] {
			failures = errors.Join(failures, s.saveCache(source, next[source.Provider.ID]))
		}
	}
	return failures
}

func (s *Session) saveCache(source Discovery, models []Metadata) error {
	if err := os.MkdirAll(s.cache, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.cache, ".catalog-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(cachedCatalog{Version: 1, Models: models})
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), s.cachePath(source))
}
