const fs = require('node:fs');
const path = require('node:path');
let parser;
let traverse;
beforeAll(async () => {
  parser = await import('@babel/parser');
  const module = await import('@babel/traverse');
  traverse = module.default.default || module.default;
});
const manifest = require('../deploy-manifest.json');
const srcDir = path.join(__dirname, '../src');
// TODO(upstream-contract): keep schema keys in sync with the managed preflight.
const INDIRECT_ENV_MODULES = ['process', 'node:process', 'module', 'node:module'];
const ENV_GROUPS = ['required', 'required_production', 'optional', 'sdk_optional', 'forbidden_production'];

function javascriptFiles(directory) {
  return fs.readdirSync(directory, { withFileTypes: true }).flatMap(entry => {
    const file = path.join(directory, entry.name);
    return entry.isDirectory() ? javascriptFiles(file) : /\.(c|m)?js$/.test(entry.name) ? [file] : [];
  });
}

function propertyName(node) {
  if (!node.computed) return node.property.name;
  return node.property.type === 'StringLiteral' ? node.property.value : undefined;
}

function envReads(files, strict = true) {
  const names = new Set();
  for (const file of files) {
    const ast = parser.parse(fs.readFileSync(file, 'utf8'), { sourceType: 'unambiguous' });
    const member = memberPath => {
      const node = memberPath.node;
      const object = node.object;
      const property = propertyName(node);
      if (strict && ['process', 'globalThis', 'global', 'module'].includes(object?.name) && property === undefined) {
        throw new Error('Untracked dynamic process property');
      }
      if (strict && ['require', 'getBuiltinModule'].includes(property)
          && (memberPath.parent.type !== 'CallExpression' || memberPath.parent.callee !== node)) {
        throw new Error('Untracked module loader alias');
      }
      if (strict && property === 'process') {
        throw new Error('Untracked global process reference');
      }
      if (strict && property === 'env' && object?.name !== 'process') {
        throw new Error('Untracked environment object');
      }
      if (object?.name === 'process' && property === 'env') {
        const parent = memberPath.parent;
        const directRead = ['MemberExpression', 'OptionalMemberExpression'].includes(parent.type) && parent.object === node;
        const knownBootCall = file === path.join(srcDir, 'index.js') && parent.type === 'CallExpression'
          && parent.arguments[0] === node && ['missingProdKeys', 'missingKekRequiredKeys'].includes(parent.callee.name);
        if (strict && !directRead && !knownBootCall) throw new Error('Untracked environment alias or destructuring');
      }
      if (file === path.join(srcDir, 'boot-requirements.js') && object?.name === 'env' && !node.computed) names.add(node.property.name);
      if (!['MemberExpression', 'OptionalMemberExpression'].includes(object?.type) || object.object?.name !== 'process' || propertyName(object) !== 'env') return;
      const name = property;
      if (typeof name === 'string') names.add(name);
      else if (strict && (file !== path.join(srcDir, 'config.js') || memberPath.getFunctionParent()?.node.id?.name !== 'intEnv')) {
        throw new Error(`Untracked dynamic environment read in ${path.basename(file)}`);
      }
    };
    traverse(ast, {
      ReferencedIdentifier(reference) {
        if (!strict) return;
        if (reference.node.name === 'require') {
          const parent = reference.parentPath;
          if (parent.isMemberExpression() && propertyName(parent.node) === 'resolve'
              && parent.parentPath.isCallExpression() && parent.parent.callee === parent.node
              && parent.parent.arguments[0]?.type === 'StringLiteral') return;
          if (reference.parent.type !== 'CallExpression' || reference.parent.callee !== reference.node) {
            throw new Error('Untracked require alias');
          }
          return;
        }
        if (!['process', 'globalThis', 'global', 'module'].includes(reference.node.name)) return;
        const parent = reference.parent;
        if (!['MemberExpression', 'OptionalMemberExpression'].includes(parent.type) || parent.object !== reference.node) {
          throw new Error('Untracked process alias or destructuring');
        }
      },
      ImportDeclaration({ node }) {
        if (strict && INDIRECT_ENV_MODULES.includes(node.source.value)) {
          throw new Error('Untracked process module import');
        }
      },
      ImportExpression({ node }) {
        if (strict && (node.source.type !== 'StringLiteral'
            || INDIRECT_ENV_MODULES.includes(node.source.value))) {
          throw new Error('Untracked module import');
        }
      },
      MemberExpression: member,
      OptionalMemberExpression: member,
      CallExpression({ node }) {
        const callee = node.callee;
        const loader = callee?.name === 'require'
          || (['MemberExpression', 'OptionalMemberExpression'].includes(callee?.type)
            && ['require', 'getBuiltinModule'].includes(propertyName(callee)));
        if (strict && loader && (node.arguments[0]?.type !== 'StringLiteral'
            || INDIRECT_ENV_MODULES.includes(node.arguments[0].value))) {
          // discord.js does not export this handler; its literal package-relative path is pinned here.
          const trackedChunkHandler = file === path.join(srcDir, 'dispatch-probe.js')
            && fs.readFileSync(file, 'utf8').slice(node.start, node.end)
              === "require(path.join(path.dirname(require.resolve('discord.js')), 'client/websocket/handlers/GUILD_MEMBERS_CHUNK.js'))";
          if (!trackedChunkHandler) throw new Error('Untracked module import');
        }
        if (file === path.join(srcDir, 'config.js') && node.callee?.name === 'intEnv') {
          if (node.arguments[0]?.type !== 'StringLiteral') throw new Error('intEnv must name its environment key');
          names.add(node.arguments[0].value);
        }
      },
    });
  }
  return names;
}

test.each([
  'const { UNTRACKED } = process.env;',
  'const env = process.env; env.UNTRACKED;',
  'unknownHelper(process.env);',
  'process.env[unknownKey];',
  'process["env"][unknownKey];',
  'process?.env[unknownKey];',
  'const { env } = require("node:process"); env.UNTRACKED;',
  'globalThis.process.env.UNTRACKED;',
  'globalThis.process["env"].UNTRACKED;',
  'const { env } = process; env.UNTRACKED;',
  'const { env: e } = process; e.UNTRACKED;',
  'const p = process; p.env.UNTRACKED;',
  'Reflect.get(process, "env").UNTRACKED;',
  'import { env } from "node:process"; env.UNTRACKED;',
  'process[`env`].UNTRACKED;',
  'const k = "env"; process[k].UNTRACKED;',
  'process["e" + "nv"].UNTRACKED;',
  'const { env } = globalThis.process; env.UNTRACKED;',
  'const p = globalThis.process; const { env } = p; env.UNTRACKED;',
  'const { env } = global["process"]; env.UNTRACKED;',
  'const g = globalThis; const { env } = g.process; env.UNTRACKED;',
  'const key = "process"; const { env } = globalThis[key]; env.UNTRACKED;',
  'async function load() { const { env } = await import("node:process"); return env.UNTRACKED; } void load;',
  'const m = "node:process"; const { env } = require(m); env.UNTRACKED;',
  'const { env } = require(`node:process`); env.UNTRACKED;',
  'const r = require; const { env } = r("node:process"); env.UNTRACKED;',
  'const { env } = module.require("node:process"); env.UNTRACKED;',
  'const { env } = process.getBuiltinModule("process"); env.UNTRACKED;',
  'const { createRequire: cr } = require("node:module"); const r = cr(__filename); const { env } = r("node:process"); env.UNTRACKED;',
  'import { createRequire } from "node:module"; const r = createRequire(import.meta.url); const { env } = r("node:process"); env.UNTRACKED;',
  'async function load(m) { const { env } = await import(m); return env.UNTRACKED; } void load;',
  'const r = module.require; const { env } = r("node:process"); env.UNTRACKED;',

])('untracked environment access fails closed: %s', source => {
  const directory = fs.mkdtempSync(path.join(require('node:os').tmpdir(), 'discord-env-contract-'));
  const file = path.join(directory, 'config.js');
  try {
    fs.writeFileSync(file, source);
    expect(() => envReads([file])).toThrow(/Untracked/);
  } finally {
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

test('every runtime environment read is declared, and every app declaration has a real reader', () => {
  const reads = envReads(javascriptFiles(path.join(__dirname, '../src')));
  const entries = ENV_GROUPS.flatMap(group => manifest.env[group]);
  const declared = new Set(entries);
  expect(declared.size).toBe(entries.length);
  for (const [flag, required] of Object.entries(manifest.env.required_if_enabled)) {
    expect(declared.has(flag)).toBe(true);
    for (const name of required) expect(declared.has(name)).toBe(true);
  }
  for (const sdkName of manifest.env.sdk_optional) declared.delete(sdkName);
  for (const name of manifest.env.forbidden_production) {
    if (!reads.has(name)) declared.delete(name);
  }
  expect([...declared].sort()).toEqual([...reads].sort());
});

test('SDK environment exceptions have real readers in the installed Node SDK', () => {
  const sdkReads = envReads(javascriptFiles(path.dirname(require.resolve('@layervai/qurl/node'))), false);
  expect(manifest.env.sdk_optional).toEqual(['QURL_DEPLOYMENT']);
  for (const name of manifest.env.sdk_optional) expect(sdkReads.has(name)).toBe(true);
});

test('the manifest contains the boot required lists and supported roles', () => {
  const source = parser.parse(fs.readFileSync(path.join(__dirname, '../src/boot-requirements.js'), 'utf8'));
  const lists = {};
  let roles;
  traverse(source, {
    FunctionDeclaration({ node }) {
      if (!['bootRequired', 'prodRequired'].includes(node.id?.name)) return;
      const returned = node.body.body.find(statement => statement.type === 'ReturnStatement')?.argument;
      expect(returned?.type).toBe('ArrayExpression');
      lists[node.id.name] = returned.elements.map(element => element.value);
    },
    VariableDeclarator({ node }) {
      if (node.id?.name === 'VALID_PROCESS_ROLES') roles = node.init.arguments[0].elements.map(element => element.value);
    },
  });
  expect(manifest.env.required).toEqual(expect.arrayContaining(lists.bootRequired));
  expect(manifest.env.required_production).toEqual(expect.arrayContaining(lists.prodRequired));
  expect(manifest.roles).toEqual(roles);
});

test('the image bundles its contract and matches the configured port and health path', () => {
  const dockerfile = fs.readFileSync(path.join(__dirname, '../Dockerfile'), 'utf8');
  expect(dockerfile).toContain('COPY --chown=node:node deploy-manifest.json ./deploy-manifest.json');
  expect(dockerfile).toContain('ENV NODE_ENV=production');
  expect(dockerfile).toMatch(new RegExp(`^EXPOSE ${manifest.port}$`, 'm'));
  expect(dockerfile).toContain(`http://127.0.0.1:${manifest.port}${manifest.healthcheck.path}`);
  let port;
  traverse(parser.parse(fs.readFileSync(path.join(__dirname, '../src/config.js'), 'utf8')), {
    CallExpression({ node }) {
      if (node.callee?.name === 'intEnv' && node.arguments[0]?.value === 'PORT') port = node.arguments[1]?.value;
    },
  });
  expect(port).toBe(manifest.port);
  for (const file of ['server.js', 'gateway-health.js']) {
    const source = fs.readFileSync(path.join(__dirname, '../src', file), 'utf8');
    expect(source).toContain(`'${manifest.healthcheck.path}'`);
  }
});

test('conditional dependency flags use the same literal true rule as config', () => {
  const flags = new Map();
  traverse(parser.parse(fs.readFileSync(path.join(srcDir, 'config.js'), 'utf8')), {
    ObjectProperty({ node }) {
      if (Object.hasOwn(manifest.env.required_if_enabled, node.key.name)) flags.set(node.key.name, node.value);
    },
  });
  for (const flag of Object.keys(manifest.env.required_if_enabled)) {
    expect(flags.get(flag)).toMatchObject({
      type: 'BinaryExpression', operator: '===', right: { type: 'StringLiteral', value: 'true' },
      left: { type: 'MemberExpression', property: { name: flag }, object: { type: 'MemberExpression', object: { name: 'process' }, property: { name: 'env' } } },
    });
  }
});

// QURL_DEPLOYMENT is an SDK/preflight requirement; the app boot helper does not read it.
test('detect deployment prerequisites cover its actual boot requirements', () => {
  const { missingDetectCommandKeys } = require('../src/boot-requirements');
  expect(manifest.env.required_if_enabled.DETECT_COMMAND_ENABLED).toEqual(
    expect.arrayContaining(missingDetectCommandKeys({ DETECT_COMMAND_ENABLED: true }))
  );
});
