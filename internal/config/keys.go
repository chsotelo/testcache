package config

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// clamped is a number setting that saturates instead of overflowing or failing to parse.
type clamped int64

// UnmarshalJSON accepts any JSON number.
func (c *clamped) UnmarshalJSON(data []byte) error {
	text := string(data)
	if text == "null" {
		return nil
	}
	if n, err := strconv.ParseInt(text, 10, 64); err == nil {
		*c = clamped(n)
		return nil
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil && !math.IsInf(f, 0) {
		return fmt.Errorf("%s is not a number", text)
	}
	switch {
	case f >= math.MaxInt64:
		*c = math.MaxInt64
	case f <= math.MinInt64:
		*c = math.MinInt64
	default:
		*c = clamped(f)
	}
	return nil
}

// unknownKeyWarnings names the keys of a config file that no setting reads: a misspelled
// "exclude" would otherwise cache the files it was meant to keep out. Keys starting with "$"
// (such as "$schema") are left alone.
func unknownKeyWarnings(path string, data []byte) []string {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return nil
	}
	known := knownKeys()
	var out []string
	for key := range keys {
		if strings.HasPrefix(key, "$") || slices.ContainsFunc(known, func(k string) bool { return strings.EqualFold(k, key) }) {
			continue
		}
		out = append(out, fmt.Sprintf("%s: unknown key %q is ignored (did you mean %q?)", path, key, closest(key, known)))
	}
	slices.Sort(out)
	return out
}

// knownKeys reads the settings off rawConfig, so a new field is known without listing it here.
func knownKeys() []string {
	t := reflect.TypeFor[rawConfig]()
	var out []string
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			out = append(out, name)
		}
	}
	return out
}

func closest(word string, candidates []string) string {
	best, bestDistance := "", math.MaxInt
	for _, c := range candidates {
		if d := editDistance(strings.ToLower(word), strings.ToLower(c)); d < bestDistance {
			best, bestDistance = c, d
		}
	}
	return best
}

// editDistance is the Levenshtein distance between a and b.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		diagonal := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := diagonal
			if a[i-1] != b[j-1] {
				cost++
			}
			diagonal = row[j]
			row[j] = min(cost, row[j]+1, row[j-1]+1)
		}
	}
	return row[len(b)]
}
