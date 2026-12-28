package faults_test

import (
	"fmt"
	"strings"
	"testing"
)

// cachedThenBroken is the check for a project whose extra tests pass: cold and warm runs
// pass, and a broken source still fails.
func cachedThenBroken(p *project) result {
	p.t.Helper()
	if plain := p.plain(); plain.code != 0 {
		p.t.Fatalf("plain vitest does not pass\n%s", plain.tail())
	}
	p.same(0, "cold run")
	warm := p.same(0, "warm run")
	restore := p.breakSource()
	p.same(1, "broken source")
	restore()
	return warm
}

func TestHugeAndBinaryOutput(t *testing.T) {
	parallel(t)
	p := newProject(t)
	megabytes := 12
	if long() {
		megabytes = 48
	}
	p.write("tests/loud.test.ts", fmt.Sprintf(`import { expect, it } from 'vitest';
import { add } from '../src/usedByA.js';

it('is loud', () => {
  const line = 'x'.repeat(1 << 20);
  for (let i = 0; i < %d; i++) console.log(line);
  console.log('ansi \\x1b[31mred\\x1b[0m bell \\x07 nul \\x00 cr \\r lone \\u{d800} clear \\x1b[2J');
  process.stdout.write(Buffer.from([0xff, 0xfe, 0xc3, 0x28, 0x0a]));
  expect(add(1, 1)).toBe(2);
});
`, megabytes))
	warm := cachedThenBroken(p)
	t.Logf("the warm run printed %d bytes for %d MB of logs: %.300q", len(warm.out), megabytes, warm.tail())
}

func TestOddFileNames(t *testing.T) {
	parallel(t)
	p := newProject(t)
	names := map[string]string{
		"spaces":  "with some spaces",
		"quotes":  `it's "quoted"`,
		"newline": "two\nlines",
		"nfc":     "caf\xc3\xa9",
		"nfd":     "cafe\xcc\x81-decomposed",
		"long":    strings.Repeat("n", 200),
		"shell":   "$(x) y ;&|",
		"glob":    "[id] {a,b} (group)",
	}
	for kind, name := range names {
		p.write("src/"+name+".ts", fmt.Sprintf("export const %sValue = 1;\n", kind))
		p.write("tests/"+name+".test.ts", fmt.Sprintf(`import { expect, it } from 'vitest';
import { %sValue } from %q;

it(%q, () => expect(%sValue).toBe(1));
`, kind, "../src/"+name, kind, kind))
	}
	cachedThenBroken(p)
	for kind, name := range names {
		path := "src/" + name + ".ts"
		p.write(path, fmt.Sprintf("export const %sValue = 2;\n", kind))
		if got := p.tc(); got.code != 1 {
			t.Errorf("%s: an edit of %q was not seen, exit %d\n%s", kind, path, got.code, got.tail())
		}
		p.write(path, fmt.Sprintf("export const %sValue = 1;\n", kind))
	}
	p.same(0, "all sources restored")
}
