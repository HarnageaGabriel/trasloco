'use strict';

const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const test = require('node:test');
const {buildArguments, confinePath, validateVersion, verifyArchiveChecksum} = require('./index');

test('validates exact release versions', () => {
  assert.equal(validateVersion('v1.2.3'), 'v1.2.3');
  for (const version of ['1.2.3', 'v1', 'v1.2', 'v01.2.3', 'v1.2.3-rc1']) assert.throws(() => validateVersion(version));
});

test('verifies exactly one checksum entry', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'trasloco-test-'));
  const file = path.join(dir, 'archive');
  const data = 'release archive';
  fs.writeFileSync(file, data);
  const hash = crypto.createHash('sha256').update(data).digest('hex');
  assert.equal(verifyArchiveChecksum(file, `${hash}  archive\n`, 'archive'), true);
  assert.throws(() => verifyArchiveChecksum(file, `${hash}  archive\n${hash}  archive\n`, 'archive'));
  assert.throws(() => verifyArchiveChecksum(file, `${'0'.repeat(64)}  archive\n`, 'archive'));
  fs.rmSync(dir, {recursive: true, force: true});
});

test('builds argv without shell interpolation', () => {
  assert.deepEqual(buildArguments({format: 'sarif', failOnFindings: 'true', strict: 'false'}, 'C:\\repo\\$(unsafe)'),
    ['modernize', '--format', 'sarif', '--check', '--', 'C:\\repo\\$(unsafe)']);
});

test('confines paths to the working directory', () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'trasloco-root-'));
  fs.mkdirSync(path.join(root, 'nested'));
  assert.equal(confinePath(root, 'nested'), path.join(root, 'nested'));
  assert.throws(() => confinePath(root, '..'));
  fs.rmSync(root, {recursive: true, force: true});
});
