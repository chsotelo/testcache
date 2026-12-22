package fingerprint

import (
	"os"
	"regexp"
	"strings"
)

// NodeOptionsKey is the variable Node reads its own flags from. They can change what any test
// sees, so it is part of every key.
const NodeOptionsKey = "NODE_OPTIONS"

// tcPreloadOption matches the flag tc's own integration adds to NODE_OPTIONS: with and without
// it a test sees the same Node.
var tcPreloadOption = regexp.MustCompile(`(?:--require|-r)(?:=|\s+)(?:"[^"]*testcache/node-preload\.cjs"|\S*testcache/node-preload\.cjs)`)

// nodeOptionsPair is NODE_OPTIONS without tc's own preload; unset when nothing else is in it.
func nodeOptionsPair() EnvPair {
	value := strings.Join(strings.Fields(tcPreloadOption.ReplaceAllString(os.Getenv(NodeOptionsKey), " ")), " ")
	return EnvPair{Key: NodeOptionsKey, Value: value, Set: value != ""}
}
