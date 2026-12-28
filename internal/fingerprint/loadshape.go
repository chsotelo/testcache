package fingerprint

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A module a test loads without using matters only through what loading it does. Its load
// shape is the normalized source with the bodies of functions emptied: none of them ran, or
// the module would count as executed.

const (
	loadCachePrefix = "load-v1-" + NormalizeVersion
	loadHashPrefix  = loadCachePrefix + ":"
)

// LoadShape returns what of a JS or TS source runs, or is checked, when it is merely loaded.
// ok is false for every other kind of file and for a source that cannot be read with
// certainty: the whole content counts then.
func LoadShape(path string, src []byte) (shape []byte, ok bool) {
	ext := sourceExt(strings.ToLower(filepath.Ext(path)))
	if ext == extCSS || !IsNormalizableExt(path) {
		return nil, false
	}
	res := NormalizeSource(path, src)
	if !res.OK {
		return nil, false
	}
	return blankBodies(res.Data, ext), true
}

// HashLoad hashes the load shape of the module at absPath, or its raw bytes when it has none.
func (h *Hasher) HashLoad(absPath string) (string, error) {
	info, tag, done, err := resolveNonRegularHash(absPath)
	if done || err != nil {
		return tag, err
	}
	ext := sourceExt(strings.ToLower(filepath.Ext(absPath)))
	if !h.normalize || ext == extCSS || !IsNormalizableExt(absPath) {
		return h.hashRawFile(absPath, info)
	}
	var digest string
	if h.files != nil {
		digest, err = h.files.HashFileTransformed(absPath, loadCachePrefix, func(data []byte) (string, error) {
			return loadDigest(absPath, data), nil
		})
	} else {
		var data []byte
		if data, err = os.ReadFile(absPath); err == nil {
			digest = loadDigest(absPath, data)
		}
	}
	switch {
	case err == nil:
		return digest, nil
	case isAbsent(err):
		return string(hashMissing), nil
	default:
		return "", fmt.Errorf("read %s: %w", absPath, err)
	}
}

func loadDigest(absPath string, data []byte) string {
	prefix := loadHashPrefix
	shape, ok := LoadShape(absPath, data)
	if !ok {
		prefix, shape = rawHashPrefix, data
	}
	sum := sha256.Sum256(shape)
	return prefix + hex.EncodeToString(sum[:])
}
