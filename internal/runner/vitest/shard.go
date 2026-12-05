package vitest

import (
	"crypto/sha1" //nolint:gosec // Vitest's shard order, not a security boundary.
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// shardSpec is `--shard <index>/<count>`: run the index-th of count parts of the selected files.
type shardSpec struct {
	index, count int
}

func (s shardSpec) active() bool { return s.count > 0 }

func (s shardSpec) String() string { return fmt.Sprintf("%d/%d", s.index, s.count) }

// parseShard accepts what Vitest accepts: two positive integers, index no greater than count.
func parseShard(val string) (shardSpec, bool) {
	idx, cnt, ok := strings.Cut(val, "/")
	if !ok {
		return shardSpec{}, false
	}
	index, err1 := strconv.Atoi(idx)
	count, err2 := strconv.Atoi(cnt)
	if err1 != nil || err2 != nil || index < 1 || count < 1 || index > count {
		return shardSpec{}, false
	}
	return shardSpec{index: index, count: count}, true
}

// shardItem is one file as Vitest's sequencer sees it: its path, and the project root the
// path is relative to. Two projects that share a file are two items.
type shardItem struct {
	file     string
	projRoot string
	project  string
}

// ownedByShard returns the files of shard s among items, cut the way Vitest's default
// sequencer cuts them: sorted by the SHA-1 of their path from the project root, then split
// into count consecutive ranges. Every shard of a run discovers the same files and applies
// the same cut, whatever each one has cached, so together they cover each file exactly once
// and each holds the files it would hold without tc. ok is false when Vitest would refuse
// the split (more shards than files), which tc then leaves to Vitest.
func ownedByShard(items []shardItem, s shardSpec, vitestVersion string) (owned []shardItem, ok bool) {
	if s.count > len(items) {
		return nil, false
	}
	type keyed struct {
		item shardItem
		hash string
	}
	all := make([]keyed, 0, len(items))
	for _, it := range items {
		root := it.projRoot
		if root == "" {
			root = it.file
		}
		sum := sha1.Sum([]byte("/" + relSlashPath(root, it.file))) //nolint:gosec // see import.
		all = append(all, keyed{item: it, hash: hex.EncodeToString(sum[:])})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].hash < all[j].hash })
	start, end := shardRange(len(all), s, vitestMajor(vitestVersion))
	for _, k := range all[start:end] {
		owned = append(owned, k.item)
	}
	return owned, true
}

// shardRange is calculateShardRange of Vitest 4 and later, which spreads the remainder over
// the first shards, and the equal ceil(n/count) ranges of Vitest 3.
func shardRange(n int, s shardSpec, major int) (start, end int) {
	if major > 0 && major < 4 {
		size := (n + s.count - 1) / s.count
		return min(size*(s.index-1), n), min(size*s.index, n)
	}
	base, rem := n/s.count, n%s.count
	if rem >= s.index {
		return (base + 1) * (s.index - 1), (base + 1) * s.index
	}
	start = rem*(base+1) + (s.index-rem-1)*base
	return start, start + base
}

func vitestMajor(version string) int {
	major, _, _ := strings.Cut(version, ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return 0
	}
	return n
}

// applyShard keeps the selected pairs that belong to the shard. Pairs outside it are neither
// replayed nor run here: another shard owns them. A project whose root is already known is
// hashed from that root, which is what Vitest's sequencer hashes.
func applyShard(disc DiscoveryResult, projRoot string, s shardSpec, vitestVersion string, scope projectScope) DiscoveryResult {
	all := append(append([]discoveredTarget(nil), disc.Cacheable...), disc.ExcludedByTC...)
	items := make([]shardItem, len(all))
	for i, t := range all {
		items[i] = shardItem{file: t.File, projRoot: shardRoot(projRoot, t.ProjectName, scope), project: t.ProjectName}
	}
	owned, ok := ownedByShard(items, s, vitestVersion)
	if !ok {
		disc.Cacheable, disc.ExcludedByTC = nil, nil
		return disc
	}
	mine := make(map[string]struct{}, len(owned))
	for _, it := range owned {
		mine[it.project+"\x00"+it.file] = struct{}{}
	}
	disc.Cacheable = keepOwned(disc.Cacheable, mine)
	disc.ExcludedByTC = keepOwned(disc.ExcludedByTC, mine)
	return disc
}

func shardRoot(projRoot, projectName string, scope projectScope) string {
	if id, ok := scope.lookup(projectName); ok && id.root != "" {
		return id.root
	}
	return projRoot
}

func keepOwned(targets []discoveredTarget, mine map[string]struct{}) []discoveredTarget {
	var out []discoveredTarget
	for _, t := range targets {
		if _, ok := mine[t.ProjectName+"\x00"+t.File]; ok {
			out = append(out, t)
		}
	}
	return out
}
