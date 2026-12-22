// Edits of a source file. The oracle requires that two of them share a hash only when they
// also compile to the same code.

// At most this many literals of one file are edited one by one.
const MAX_EDITS = 60;

// CSS keeps the conservative rule: any '@' or '#'.
function isMeaningfulCommentText(val) {
  return val.startsWith('!') || val.includes('@') || val.includes('#');
}

// Mirrors docTags and hashDirectives in internal/fingerprint/comment_pragma.go.
const DOC_TAGS = new Set(('param arg argument returns return type typedef template typeparam property prop callback ' +
  'example deprecated see link linkcode linkplain throws exception description desc summary remarks default ' +
  'defaultvalue since version author todo private public protected internal readonly override abstract async ' +
  'constant const enum function func method class constructor extends augments implements interface member ' +
  'memberof module namespace name inheritdoc ignore kind static this yields yield fires emits event listens ' +
  'requires file fileoverview overview global inner instance access alias satisfies import category beta alpha ' +
  'experimental sealed virtual copyright ts-check ts-nocheck ts-ignore ts-expect-error').split(' '));
const HASH_DIRECTIVES = ['__', ' sourceMappingURL', 'sourceMappingURL', ' sourceURL', 'sourceURL'];

function isMeaningfulJsCommentText(val) {
  if (val.startsWith('!')) return true;
  for (let i = 0; i < val.length; i++) {
    if (val[i] === '@') {
      if (i > 0 && /[A-Za-z0-9_-]/.test(val[i - 1])) continue;
      let j = i + 1;
      while (j < val.length && /[A-Za-z0-9_-]/.test(val[j])) j++;
      if (j === i + 1 || !DOC_TAGS.has(val.slice(i + 1, j).toLowerCase())) return true;
      i = j - 1;
    } else if (val[i] === '#' && HASH_DIRECTIVES.some((d) => val.startsWith(d, i + 1))) {
      return true;
    }
  }
  return false;
}

function collectNodes(Visitor, program) {
  const found = { noWsRanges: [], literals: [], types: [], statements: program?.body ?? [], ident: null };
  // "at" is where a character can be added inside the literal, so that it stays one.
  const literal = (node, at) => found.literals.push({ start: node.start, at });
  const type = (node) => found.types.push(node);
  new Visitor({
    TemplateLiteral(node) {
      found.noWsRanges.push([node.start, node.end]);
    },
    TemplateElement(node) {
      literal(node, node.end);
    },
    Literal(node) {
      if (typeof node.value === 'string') {
        found.noWsRanges.push([node.start, node.end]);
        literal(node, node.end - 1);
      } else if (node.regex) {
        literal(node, node.start + node.regex.pattern.length + 1);
      }
    },
    JSXText(node) {
      const text = node.value.trimEnd();
      if (text !== '') literal(node, node.start + text.length);
    },
    Identifier(node) {
      if (!found.ident && node.end > node.start && /^[A-Za-z_$][A-Za-z0-9_$]*$/.test(node.name)) found.ident = node;
    },
    TSTypeAliasDeclaration: type,
    TSInterfaceDeclaration: type,
    ImportDeclaration(node) {
      if (node.importKind === 'type') type(node);
    },
  }).visit(program);
  return found;
}

function splice(src, start, end, text) {
  return src.slice(0, start) + text + src.slice(end);
}

// A {/* ... */} child on its own line after every JSX text that holds a line break.
function insertJsxLineComments(src, program, Visitor) {
  const at = [];
  new Visitor({
    JSXText(node) {
      const nl = src.slice(node.start, node.end).indexOf('\n');
      if (nl >= 0) at.push(node.start + nl + 1);
    },
  }).visit(program);
  if (at.length === 0) return null;
  return at.sort((a, b) => b - a).reduce((out, pos) => splice(out, pos, pos, '{/* oracle-jsx */}\n'), src);
}

// Removes the lines that hold nothing but a {/* ... */} child. It needs no parse tree, so it
// also covers files only the more lenient compilers accept.
function removeJsxCommentLines(src) {
  return src.replace(/^[ \t]*\{[ \t]*\/\*(?:(?!\*\/)[^\n])*\*\/[ \t]*\}[ \t]*\n/gm, '');
}

function removeNormalComments(src, comments) {
  const normal = comments.filter((c) => !isMeaningfulJsCommentText(c.value)).sort((a, b) => a.start - b.start);
  if (normal.length === 0) return null;
  let out = '';
  let prev = 0;
  for (const c of normal) {
    if (c.start < prev) continue;
    out += src.slice(prev, c.start);
    out += c.value.includes('\n') || c.value.includes('\r') ? '\n' : ' ';
    prev = c.end;
  }
  return out + src.slice(prev);
}

function shebangLength(src) {
  return src.startsWith('#!') ? src.indexOf('\n') + 1 : 0;
}

function insertSafeComments(src, statements) {
  const head = shebangLength(src);
  if (statements.length === 0) return `${src.slice(0, head)}/* oracle-head */\n${src.slice(head)}\n// oracle-tail\n`;
  const firstStart = Math.max(head, statements[0].start);
  return `${src.slice(0, firstStart)}/* oracle-head */ ${src.slice(firstStart)}\n// oracle-tail\n`;
}

function mutateMultilineWhitespace(src, noWsRanges) {
  let out = '';
  for (let i = 0; i < src.length; i++) {
    const breaks = src[i] === '\n' && !noWsRanges.some(([s, e]) => i >= s && i < e);
    out += breaks ? '\n  \n' : src[i];
  }
  return out;
}

// Removing a type-only statement, one at a time and all together: what stood around it must
// not start to read as one expression under the same hash.
function typeRemovals(src, found) {
  // The "export" before a declaration goes with it.
  const types = found.map((n) => ({ start: src.slice(0, n.start).replace(/export[ \t]+$/, '').length, end: n.end }));
  const variants = types.slice(0, MAX_EDITS).map((n, i) => ({ name: `rm_type_${i}`, code: splice(src, n.start, n.end, '') }));
  if (types.length > 1) {
    const all = [...types].sort((a, b) => b.start - a.start).reduce((out, n) => splice(out, n.start, n.end, ''), src);
    variants.push({ name: 'rm_types', code: all });
  }
  return variants;
}

// A type-only statement on its own line before every top-level statement and at the end.
function typeInsertions(src, statements) {
  const positions = [...statements.map((s) => s.start), src.length].filter((p) => p >= shebangLength(src));
  return positions.slice(0, MAX_EDITS).map((pos, i) => {
    const lead = pos === 0 || src[pos - 1] === '\n' ? '' : '\n';
    const decl = i % 2 === 0 ? `type OracleT${i} = string` : `interface OracleI${i} {\n  a: 1\n}`;
    return { name: `add_type_${i}`, code: splice(src, pos, pos, `${lead}${decl}\n`) };
  });
}

function literalMutations(src, literals) {
  return literals.slice(0, MAX_EDITS).map((n, i) => ({ name: `mut_literal_${i}`, code: splice(src, n.at, n.at, 'x') }));
}

export function generateJsVariants(filename, src, parsed, Visitor) {
  const variants = [{ name: 'orig', code: src }];
  const add = (name, code) => {
    if (code !== null && code !== src) variants.push({ name, code });
  };
  const found = collectNodes(Visitor, parsed.program);
  add('rm_comments', removeNormalComments(src, parsed.comments || []));
  add('ins_comments', insertSafeComments(src, found.statements));
  add('rm_jsx_comment_lines', removeJsxCommentLines(src));
  add('ins_jsx_comments', insertJsxLineComments(src, parsed.program, Visitor));
  add('ws_multiline', mutateMultilineWhitespace(src, found.noWsRanges));
  if (src.startsWith('#!')) {
    add('comment_before_shebang', `// oracle\n${src}`);
    add('line_before_shebang', `\n${src}`);
  }
  if (found.ident) add('mut_ident', splice(src, found.ident.end, found.ident.end, '_ov'));
  variants.push(...literalMutations(src, found.literals), ...typeRemovals(src, found.types));
  if (/\.(tsx?|mts|cts)$/i.test(filename)) variants.push(...typeInsertions(src, found.statements));
  return variants;
}

export function generateCssVariants(src) {
  const variants = [
    { name: 'orig', code: src },
    { name: 'ins_comments', code: `/* oracle-css-head */\n${src}\n/* oracle-css-tail */` },
  ];
  const noComments = src.replace(/\/\*[\s\S]*?\*\//g, (m) => {
    const body = m.slice(2, -2);
    if (isMeaningfulCommentText(body)) return m;
    return body.includes('\n') ? '\n' : ' ';
  });
  if (noComments !== src) variants.push({ name: 'rm_comments', code: noComments });
  if (src.includes('\n')) variants.push({ name: 'ws_multiline', code: src.replace(/\n/g, '\n  \n') });
  return variants;
}
