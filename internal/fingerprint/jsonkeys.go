package fingerprint

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// A test that imports a tracked JSON file depends on the keys it read, not on the whole file.
// Such a dependency travels as "<path>\x00json\x00<reads>" wherever a plain path does, so
// every check made on a dependency is also made on it. No file name can contain a NUL.
const jsonReadsMark = "\x00json\x00"

// The two ways a worker can look at a JSON value. A read is the operation followed by the
// path from the root of the file, as a JSON array: g["menu","title"] or k["menu"].
const (
	jsonReadGet  = 'g'
	jsonReadKeys = 'k'
)

// JoinJSONReads returns the dependency on the given reads of a JSON file.
func JoinJSONReads(path string, reads []string) string {
	encoded, _ := json.Marshal(reads)
	return path + jsonReadsMark + string(encoded)
}

// SplitJSONReads returns the file behind a dependency and, when it is a partial one, the
// reads it stands for.
func SplitJSONReads(dep string) (path string, reads []string, partial bool) {
	path, encoded, found := strings.Cut(dep, jsonReadsMark)
	if !found || json.Unmarshal([]byte(encoded), &reads) != nil {
		return path, nil, false
	}
	return path, reads, true
}

// jsonNode is a parsed JSON value that keeps the order of its keys and its numbers as written.
type jsonNode struct {
	object, array bool
	scalar        string
	keys          []string
	children      map[string]*jsonNode
}

// HashJSONReads hashes what the reads of a JSON file return today. A file that is missing or
// is not valid JSON is hashed whole.
func (h *Hasher) HashJSONReads(absPath string, reads []string) (string, error) {
	doc, err := h.jsonDocument(absPath)
	if err != nil || doc == nil {
		return h.HashDependency(absPath)
	}
	sum := sha256.New()
	writeField(sum, "root", doc.describe())
	for _, read := range reads {
		answer, err := doc.answer(read)
		if err != nil {
			return "", fmt.Errorf("%s: %w", absPath, err)
		}
		writeField(sum, "read", read)
		writeField(sum, "answer", answer)
	}
	return "json:" + hex.EncodeToString(sum.Sum(nil)), nil
}

// jsonDocument parses a file once per Hasher: the tests of a suite mostly read the same one.
// It returns nil for a file that is absent or does not parse.
func (h *Hasher) jsonDocument(absPath string) (*jsonNode, error) {
	h.jsonMu.Lock()
	defer h.jsonMu.Unlock()
	if doc, ok := h.jsonDocs[absPath]; ok {
		return doc, nil
	}
	data, err := os.ReadFile(absPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var doc *jsonNode
	if err == nil {
		doc = parseJSONDocument(data)
	}
	if h.jsonDocs == nil {
		h.jsonDocs = make(map[string]*jsonNode)
	}
	h.jsonDocs[absPath] = doc
	return doc, nil
}

func parseJSONDocument(data []byte) *jsonNode {
	// The decoder turns bytes and escapes it cannot represent into U+FFFD, which would make
	// different files answer a read alike. Such a file is hashed whole.
	if !utf8.Valid(data) || hasLoneSurrogate(data) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	dec.UseNumber()
	doc, err := parseJSONNode(dec)
	if err != nil {
		return nil
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil
	}
	return doc
}

func parseJSONNode(dec *json.Decoder) (*jsonNode, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return &jsonNode{scalar: fmt.Sprintf("%T:%v", tok, tok)}, nil
	}
	node := &jsonNode{object: delim == '{', array: delim == '[', children: make(map[string]*jsonNode)}
	for i := 0; dec.More(); i++ {
		key := strconv.Itoa(i)
		if node.object {
			name, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, _ = name.(string)
		}
		child, err := parseJSONNode(dec)
		if err != nil {
			return nil, err
		}
		if _, dup := node.children[key]; !dup {
			node.keys = append(node.keys, key)
		}
		node.children[key] = child
	}
	_, err = dec.Token()
	return node, err
}

// describe is what reading the value shows: a scalar in full, and only the kind of an object
// or an array, whose contents are separate reads.
func (n *jsonNode) describe() string {
	switch {
	case n == nil:
		return "absent"
	case n.object:
		return "object"
	case n.array:
		return "array"
	default:
		return n.scalar
	}
}

func (n *jsonNode) answer(read string) (string, error) {
	var path []string
	if read == "" || json.Unmarshal([]byte(read[1:]), &path) != nil {
		return "", fmt.Errorf("unknown JSON read %q", read)
	}
	node := n
	for i, key := range path {
		if node == nil {
			break
		}
		if node.array && key == "length" && i == len(path)-1 {
			return strconv.Itoa(len(node.keys)), nil
		}
		node = node.children[key]
	}
	switch read[0] {
	case jsonReadGet:
		return node.describe(), nil
	case jsonReadKeys:
		if node == nil {
			return node.describe(), nil
		}
		keys, err := json.Marshal(node.keys)
		return node.describe() + string(keys), err
	default:
		return "", fmt.Errorf("unknown JSON read %q", read)
	}
}

// hasLoneSurrogate reports an escape for half of a surrogate pair. JavaScript keeps it; Go
// does not.
func hasLoneSurrogate(data []byte) bool {
	for i := 0; i+1 < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		r, ok := unicodeEscape(data, i)
		if !ok {
			i++ // Skip the escaped byte: an escaped backslash does not start an escape.
			continue
		}
		i += 5
		if !utf16.IsSurrogate(r) {
			continue
		}
		low, ok := unicodeEscape(data, i+1)
		if !ok || utf16.DecodeRune(r, low) == utf8.RuneError {
			return true
		}
		i += 6
	}
	return false
}

func unicodeEscape(data []byte, i int) (rune, bool) {
	if i+6 > len(data) || data[i] != '\\' || data[i+1] != 'u' {
		return 0, false
	}
	n, err := strconv.ParseUint(string(data[i+2:i+6]), 16, 32)
	return rune(n), err == nil
}
