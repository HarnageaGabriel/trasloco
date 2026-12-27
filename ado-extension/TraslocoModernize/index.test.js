'use strict';

const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const test = require('node:test');
const {buildArguments, confinePath, download, loggingEscape, resultForExit, validateArchiveEntries, validateArtifactStagingDirectory, validateDownloadUrl, validateVersion, verifyArchiveChecksum} = require('./index');
const {EventEmitter} = require('node:events');
const {Readable} = require('node:stream');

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

test('accepts only approved HTTPS download redirects', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'trasloco-download-'));
  const calls = [];
  const get = (url, callback) => {
    calls.push(url);
    const response = calls.length === 1
      ? Object.assign(Readable.from([]), {statusCode: 302, headers: {location: 'https://objects.githubusercontent.com/archive'}})
      : Object.assign(Readable.from(['safe']), {statusCode: 200, headers: {}});
    process.nextTick(() => callback(response));
    return new EventEmitter();
  };
  await download('https://github.com/archive', path.join(dir, 'archive'), get);
  assert.deepEqual(calls, ['https://github.com/archive', 'https://objects.githubusercontent.com/archive']);
  await assert.rejects(download('https://github.com/archive', path.join(dir, 'bad'), (url, callback) => {
    const response = Object.assign(Readable.from([]), {statusCode: 302, headers: {location: 'http://github.com/nope'}});
    const request = new EventEmitter();
    process.nextTick(() => callback(response));
    return request;
  }), /https and an approved GitHub host/);
  assert.throws(() => validateDownloadUrl('https://user:pass@github.com/archive'));
  assert.throws(() => validateDownloadUrl('https://evil.example/archive'));
  fs.rmSync(dir, {recursive: true, force: true});
});

test('validates archive entries before extraction', () => {
  assert.equal(validateArchiveEntries(['trasloco', 'LICENSE'], 'trasloco'), true);
  for (const entry of ['/tmp/trasloco', '../trasloco', 'nested/trasloco', 'C:\\tmp\\trasloco', 'other', {name: 'trasloco', type: 'symbolic link'}, {name: 'trasloco', type: 'hard link'}]) {
    assert.throws(() => validateArchiveEntries([entry], 'trasloco'));
  }
});

test('escapes logging data and validates artifact paths', () => {
  const escaped = loggingEscape('##vso[task.complete]\r\nunsafe');
  assert.equal(escaped.includes('##vso['), false);
  assert.equal(escaped.includes('\r'), false);
  assert.equal(escaped.includes('\n'), false);
  assert.equal(validateArtifactStagingDirectory(path.resolve('artifacts')), path.resolve('artifacts'));
  for (const value of ['', 'relative', 'C:\\bad\npath', '/safe/##bad']) assert.throws(() => validateArtifactStagingDirectory(value));
});

test('maps trasloco exit codes to Azure task results', () => {
  assert.equal(resultForExit(0, 'true'), 'Succeeded');
  assert.equal(resultForExit(5, 'false'), 'SucceededWithIssues');
  assert.equal(resultForExit(5, 'true'), 'Failed');
  assert.equal(resultForExit(64, 'false'), 'Failed');
  assert.equal(resultForExit(1, 'false'), 'Failed');
});

test('confines paths to the working directory', () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'trasloco-root-'));
  fs.mkdirSync(path.join(root, 'nested'));
  assert.equal(confinePath(root, 'nested'), path.join(root, 'nested'));
  assert.throws(() => confinePath(root, '..'));
  fs.rmSync(root, {recursive: true, force: true});
});
