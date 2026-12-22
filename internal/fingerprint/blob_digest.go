package fingerprint

import (
	"crypto/sha1" //nolint:gosec // Git's object id, compared with the index, not a security check.
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"github.com/chsotelo/testcache/internal/cache"
)

// blobIDPrefix keys the stat-cache entries that hold a file's git blob id and digest.
const blobIDPrefix = "gitblob"

// cachedDigest returns the SHA-256 of a regular file, from the blob table when git has the
// file unmodified since before the snapshot.
func (h *Hasher) cachedDigest(absPath string, info os.FileInfo) (string, error) {
	blob, clean := h.cleanGitBlob(absPath)
	if !clean || info == nil || !h.git.SnapshotCovers(info.ModTime()) || !h.git.SnapshotCovers(cache.ChangeTime(info)) {
		return h.files.HashFile(absPath)
	}
	if digest, ok := h.files.LookupBlobDigest(blob); ok {
		return digest, nil
	}
	both, err := h.files.HashFileTransformed(absPath, blobIDPrefix, func(data []byte) (string, error) {
		return blobIDAndDigest(data, len(blob)), nil
	})
	if err != nil {
		return "", err
	}
	id, digest, ok := strings.Cut(both, " ")
	if !ok {
		return "", fmt.Errorf("malformed blob digest entry for %s", absPath)
	}
	// The table pairs a blob with its content, never with what a checkout made of it: a
	// filtered or converted file does not hash to its own blob id.
	if id == blob {
		h.files.StoreBlobDigest(blob, digest)
	}
	return digest, nil
}

// blobIDAndDigest returns "<git blob id> <sha256>" for data. idLen tells which object format
// the repository uses.
func blobIDAndDigest(data []byte, idLen int) string {
	id := sha1.New() //nolint:gosec // See the import.
	if idLen == hex.EncodedLen(sha256.Size) {
		id = sha256.New()
	}
	fmt.Fprintf(id, "blob %d\x00", len(data))
	_, _ = id.Write(data)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(id.Sum(nil)) + " " + hex.EncodeToString(sum[:])
}
