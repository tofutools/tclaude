// undeclared-names.cjs -- lists names that a script uses and neither declares nor imports.
// Such a name throws only when its line runs, which may be a click that no test makes.
//
// Run by undeclared-names.test.mjs as `node --expose-internals undeclared-names.cjs FILE...`: it
// reads the code with the parser that is part of Node, so nothing has to be installed. It prints
// a JSON list of { file, line, name }.

const { readFileSync } = require('node:fs');
const { parse } = require('internal/deps/acorn/acorn/dist/acorn');

const isNode = (value) => typeof value?.type === 'string';
const isFunction = (node) => /Function/.test(node.type);

// children are the nodes directly in a node.
function children(node) {
  return Object.values(node).flat().filter(isNode);
}

// bound are the names that a pattern declares: `a`, `{ a, b: c }`, `[a, ...b]`, `a = 1`.
function bound(pattern) {
  switch (pattern?.type) {
    case 'Identifier': return [pattern.name];
    case 'ObjectPattern': return pattern.properties.flatMap((property) => bound(property.value || property.argument));
    case 'ArrayPattern': return pattern.elements.flatMap(bound);
    case 'RestElement': return bound(pattern.argument);
    case 'AssignmentPattern': return bound(pattern.left);
    default: return [];
  }
}

const names = (declaration) => declaration.declarations.flatMap(({ id }) => bound(id));

// vars are the names of the `var`s in a function, however deep in its blocks.
function vars(node) {
  return children(node).flatMap((child) => {
    if (isFunction(child)) return [];
    return [...(child.type === 'VariableDeclaration' && child.kind === 'var' ? names(child) : []), ...vars(child)];
  });
}

// declared are the names that hold in all of a node.
function declared(node) {
  if (isFunction(node)) {
    return [...node.params.flatMap(bound), ...vars(node), ...(node.type === 'FunctionExpression' && node.id ? [node.id.name] : []),
      ...(node.type === 'ArrowFunctionExpression' ? [] : ['arguments'])];
  }
  switch (node.type) {
    case 'Program': return [...vars(node), ...inBlock(node.body)];
    case 'BlockStatement': case 'StaticBlock': return inBlock(node.body);
    case 'SwitchStatement': return inBlock(node.cases.flatMap((one) => one.consequent));
    case 'ForStatement': return inBlock([node.init]);
    case 'ForInStatement': case 'ForOfStatement': return inBlock([node.left]);
    case 'CatchClause': return bound(node.param);
    case 'ClassExpression': return node.id ? [node.id.name] : [];
    default: return [];
  }
}

function inBlock(statements) {
  return statements.flatMap((statement) => {
    const it = statement?.type.startsWith('Export') && statement.declaration ? statement.declaration : statement;
    switch (it?.type) {
      case 'VariableDeclaration': return names(it);
      case 'FunctionDeclaration': case 'ClassDeclaration': return it.id ? [it.id.name] : [];
      case 'ImportDeclaration': return it.specifiers.map(({ local }) => local.name);
      default: return [];
    }
  });
}

// used are the children of a node in which a name is one that is used: not the b of `a.b` or
// `{ b: 1 }`, a label, or what another module calls it.
function used(node) {
  switch (node.type) {
    case 'MemberExpression': return node.computed ? [node.object, node.property] : [node.object];
    case 'Property': case 'MethodDefinition': case 'PropertyDefinition': return [node.computed && node.key, node.value].filter(isNode);
    case 'LabeledStatement': return [node.body];
    case 'BreakStatement': case 'ContinueStatement': case 'ImportDeclaration': case 'ExportAllDeclaration': case 'MetaProperty': return [];
    case 'ExportNamedDeclaration': return node.source ? [] : children(node);
    case 'ExportSpecifier': return [node.local];
    // It may ask whether there is such a name.
    case 'UnaryExpression': return node.operator === 'typeof' && node.argument.type === 'Identifier' ? [] : [node.argument];
    default: return children(node);
  }
}

function undeclared(source, file) {
  // A plain script has no import or export, and reads the same as a module.
  const tree = parse(source, { ecmaVersion: 'latest', sourceType: 'module', locations: true, allowHashBang: true });
  const found = [];
  const walk = (node, scopes) => {
    if (node.type === 'Identifier') {
      if (!scopes.some((scope) => scope.has(node.name))) found.push({ file, line: node.loc.start.line, name: node.name });
      return;
    }
    const own = declared(node);
    const inner = own.length ? [new Set(own), ...scopes] : scopes;
    for (const child of used(node)) walk(child, inner);
  };
  walk(tree, []);
  return found;
}

console.log(JSON.stringify(process.argv.slice(2).flatMap((file) => undeclared(readFileSync(file, 'utf8'), file))));
