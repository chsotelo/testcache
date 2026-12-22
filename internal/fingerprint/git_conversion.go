package fingerprint

import (
	"bytes"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

// conversionSettings is what git's configuration says about how a working file may differ
// from its blob while "git status" calls it unmodified.
type conversionSettings struct {
	// config is true when a setting converts content or weakens the change detection.
	config bool
	// attributeFiles are the attribute files that live outside the work tree.
	attributeFiles []string
}

func loadConversionSettings(repoRoot string) conversionSettings {
	var s conversionSettings
	// Exit status 1 means no such setting, which leaves the output empty.
	out, _ := exec.Command("git", "-C", repoRoot, "config", "-z", "--get-regexp",
		`^core\.(autocrlf|eol|attributesfile|checkstat|trustctime)$`).Output()
	global := defaultAttributesFile()
	for _, rec := range bytes.Split(out, []byte{0}) {
		key, value, _ := strings.Cut(string(rec), "\n")
		lower := strings.ToLower(value)
		switch strings.ToLower(key) {
		case "core.autocrlf":
			s.config = s.config || (lower != "false" && lower != "no" && lower != "off" && lower != "0")
		case "core.eol":
			s.config = s.config || lower == "crlf"
		case "core.checkstat":
			s.config = s.config || lower == "minimal"
		case "core.trustctime":
			s.config = s.config || lower == "false"
		case "core.attributesfile":
			global = expandHome(value)
		}
	}
	s.attributeFiles = []string{global}
	info, err := exec.Command("git", "-C", repoRoot, "rev-parse", "--git-path", "info/attributes").Output()
	if err != nil {
		s.config = true
		return s
	}
	p := strings.TrimSpace(string(info))
	if !filepath.IsAbs(p) {
		p = filepath.Join(repoRoot, p)
	}
	s.attributeFiles = append(s.attributeFiles, p)
	return s
}

func defaultAttributesFile() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "git", "attributes")
	}
	return expandHome("~/.config/git/attributes")
}

func expandHome(p string) string {
	rest, ok := strings.CutPrefix(p, "~/")
	if !ok {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, rest)
}

// converts reports whether the configuration or any attribute file of the repository, its
// tracked ones and the new ones status lists, converts file content.
func (s conversionSettings) converts(repoRoot string, tracked map[string]string, dirty map[string]struct{}) bool {
	if s.config {
		return true
	}
	files := append([]string{filepath.Join(repoRoot, ".gitattributes")}, s.attributeFiles...)
	add := func(rel string) {
		if path.Base(rel) == ".gitattributes" {
			files = append(files, filepath.Join(repoRoot, filepath.FromSlash(rel)))
		}
	}
	for rel := range tracked {
		add(rel)
	}
	for rel := range dirty {
		add(rel)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			if isAbsent(err) {
				continue
			}
			return true
		}
		if attributesConvert(data) {
			return true
		}
	}
	return false
}

// attributesConvert reports an attribute that makes checkout or check-in change bytes.
// "text" and "eol" count whatever their value: a file rewritten with other line endings is
// normalized on check-in and reported unmodified.
func attributesConvert(data []byte) bool {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		for _, attr := range fields[1:] {
			name, _, _ := strings.Cut(attr, "=")
			switch name {
			case "text", "eol", "crlf", "filter", "ident", "working-tree-encoding":
				return true
			}
		}
	}
	return false
}
