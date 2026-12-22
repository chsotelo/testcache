package cache

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chsotelo/testcache/internal/runlog"
)

const (
	// envKeyFile holds the random key environment values are hashed with.
	envKeyFile    = "env.key"
	envKeySize    = 32
	envHashPrefix = "hmac:"
	envHashBytes  = 16
)

// HashEnvValue turns the value of an environment variable into what records keep instead of
// it: values are often secrets and are never written to disk. A keyed hash, so that a record
// copied without the key file cannot be searched for a guessed value. It returns "" when no
// key can be read or created; a record then says only whether the variable was set.
func (s *Store) HashEnvValue(value string) string {
	s.envKeyOnce.Do(func() {
		key, err := loadEnvKey(filepath.Join(s.BaseDir, envKeyFile))
		if err != nil {
			s.Log.With(runlog.ComponentCache).Warn(runlog.EventCacheWriteFailed,
				"could not set up the key for environment hashes", runlog.AttrError, err)
			return
		}
		s.envKey = key
	})
	if len(s.envKey) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, s.envKey)
	_, _ = mac.Write([]byte(value))
	return envHashPrefix + hex.EncodeToString(mac.Sum(nil)[:envHashBytes])
}

// loadEnvKey reads the key, creating it first if there is none. The new key is linked into
// place, which fails rather than replace one another process created meanwhile.
func loadEnvKey(path string) ([]byte, error) {
	key, err := readPrivate(path)
	if err == nil && len(key) == envKeySize {
		return key, nil
	}
	if err == nil {
		// Cut short by a power loss: nothing hashed with it can be compared any more.
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove damaged env key: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read env key: %w", err)
	}
	fresh := make([]byte, envKeySize)
	if _, err := rand.Read(fresh); err != nil {
		return nil, fmt.Errorf("generate env key: %w", err)
	}
	tmp := fmt.Sprintf("%s.%d", filepath.Join(filepath.Dir(path), atomicTempPrefix+envKeyFile), os.Getpid())
	if err := WriteFileAtomic(tmp, fresh, filePerm); err != nil {
		return nil, fmt.Errorf("write env key: %w", err)
	}
	defer func() { _ = os.Remove(tmp) }()
	if err := os.Link(tmp, path); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("publish env key: %w", err)
	}
	stored, err := readPrivate(path)
	if err != nil || len(stored) != envKeySize {
		return nil, fmt.Errorf("read back env key: %w", errors.Join(err, errors.New("unexpected size")))
	}
	return stored, nil
}
