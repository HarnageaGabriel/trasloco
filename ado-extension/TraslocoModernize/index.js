'use strict';

const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const {execFile} = require('node:child_process');
const https = require('node:https');

const REPOSITORY = 'HarnageaGabriel/trasloco';
const SEMVER = /^v(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)$/;
const DOWNLOAD_HOSTS = new Set(['github.com', 'objects.githubusercontent.com', 'release-assets.githubusercontent.com']);
const MAX_REDIRECTS = 5;
const MAX_ARCHIVE_BYTES = 100 * 1024 * 1024;
const MAX_CHECKSUM_BYTES = 1024 * 1024;

function validateVersion(version) {
  if (!SEMVER.test(version)) throw new Error('version must be an exact vMAJOR.MINOR.PATCH tag');
  return version;
}

function archiveFor(version, platform = process.platform, architecture = process.arch) {
  const osName = platform === 'win32' ? 'windows' : platform === 'darwin' ? 'darwin' : platform === 'linux' ? 'linux' : null;
  const arch = architecture === 'x64' ? 'amd64' : architecture === 'arm64' ? 'arm64' : null;
  if (!osName || !arch) throw new Error('unsupported agent OS or architecture');
  const filename = `trasloco_${version.slice(1)}_${osName}_${arch}.${osName === 'windows' ? 'zip' : 'tar.gz'}`;
  return {filename, osName};
}

async function verifyArchiveChecksum(archivePath, checksums, archiveName, fsModule = fs) {
  const matches = checksums.split(/\r?\n/).filter((line) => {
    const match = /^([0-9a-fA-F]{64})\s+(\*?)(\S+)$/.exec(line.trim());
    return match && match[3] === archiveName;
  });
  if (matches.length !== 1) throw new Error(`checksums.txt has no unique SHA-256 entry for ${archiveName}`);
  const expected = /^([0-9a-fA-F]{64})/.exec(matches[0])[1].toLowerCase();
  const hash = crypto.createHash('sha256');
  await new Promise((resolve, reject) => {
    const input = fsModule.createReadStream(archivePath);
    input.on('data', (chunk) => hash.update(chunk));
    input.on('end', resolve);
    input.on('error', reject);
  });
  const actual = hash.digest('hex');
  if (actual !== expected) throw new Error(`SHA-256 verification failed for ${archiveName}`);
  return true;
}

function confinePath(root, requested, fsModule = fs) {
  if (!requested || requested.startsWith('-')) throw new Error('path must be a non-empty repository path');
  const rootPath = fsModule.realpathSync(root);
  const resolved = fsModule.realpathSync(path.resolve(rootPath, requested));
  if (resolved !== rootPath && !resolved.startsWith(`${rootPath}${path.sep}`)) {
    throw new Error('path must be inside the repository or working directory');
  }
  return resolved;
}

function buildArguments(input, scanPath) {
  if (!['text', 'sarif'].includes(input.format)) throw new Error('format must be text or sarif');
  if (!['true', 'false'].includes(input.failOnFindings) || !['true', 'false'].includes(input.strict)) {
    throw new Error('fail-on-findings and strict must be true or false');
  }
  const args = ['modernize', '--format', input.format];
  if (input.failOnFindings === 'true') args.push('--check');
  if (input.strict === 'true') args.push('--strict');
  return args.concat(['--', scanPath]);
}

function validateDownloadUrl(value) {
  const parsed = new URL(value);
  if (parsed.protocol !== 'https:' || parsed.username || parsed.password || !DOWNLOAD_HOSTS.has(parsed.hostname.toLowerCase())) {
    throw new Error('downloads must use https and an approved GitHub host without userinfo');
  }
  return parsed;
}

function download(url, destination, httpGet = https.get, redirects = 0, maxBytes = MAX_ARCHIVE_BYTES, fsModule = fs) {
  let parsed;
  try { parsed = validateDownloadUrl(url); } catch (error) { return Promise.reject(error); }
  if (redirects > MAX_REDIRECTS) return Promise.reject(new Error('download exceeded the redirect limit'));
  return new Promise((resolve, reject) => {
    const request = httpGet(parsed.toString(), (response) => {
      if (response.statusCode >= 300 && response.statusCode < 400 && response.headers.location) {
        response.resume();
        let next;
        try { next = new URL(response.headers.location, parsed).toString(); } catch (error) { return reject(error); }
        return download(next, destination, httpGet, redirects + 1, maxBytes, fsModule).then(resolve, reject);
      }
      if (response.statusCode !== 200) { response.resume(); return reject(new Error(`download failed with HTTP ${response.statusCode}`)); }
      const output = fsModule.createWriteStream(destination);
      let bytes = 0;
      let settled = false;
      const fail = (error) => {
        if (settled) return;
        settled = true;
        response.destroy();
        output.destroy();
        output.once('close', () => { try { fsModule.rmSync(destination, {force: true}); } catch {} reject(error); });
      };
      response.on('data', (chunk) => {
        bytes += chunk.length;
        if (bytes > maxBytes) fail(new Error(`download exceeded ${maxBytes} bytes`));
      });
      response.pipe(output);
      output.on('finish', () => { if (!settled) { settled = true; output.close(resolve); } });
      output.on('error', fail);
      response.on('error', fail);
    });
    request.on('error', reject);
  });
}

function validateArchiveEntries(entries, expectedBinary) {
  const allowed = new Set([expectedBinary, 'LICENSE', 'README']);
  for (const entry of entries) {
    const name = typeof entry === 'string' ? entry : entry.name;
    const type = typeof entry === 'string' ? '' : entry.type;
    if (type && !/^(?:regular|file|-)$/i.test(type)) throw new Error('archive contains a non-regular entry');
    if (!name || name.startsWith('/') || /^[A-Za-z]:[\\/]/.test(name) || name.split(/[\\/]/).includes('..') || !allowed.has(name)) {
      throw new Error(`archive contains an unsafe entry: ${name}`);
    }
  }
  if (!entries.some((entry) => (typeof entry === 'string' ? entry : entry.name) === expectedBinary)) {
    throw new Error(`archive does not contain ${expectedBinary}`);
  }
  return true;
}

function validateTarVerboseListing(listing, expectedBinary) {
  const lines = listing.split(/\r?\n/).filter(Boolean);
  if (!lines.length || lines.some((line) => line[0] !== '-')) throw new Error('archive contains a non-regular entry');
  if (!lines.some((line) => line.trim().split(/\s+/).pop() === expectedBinary)) throw new Error(`archive does not contain ${expectedBinary}`);
  return true;
}

function minimalEnv(source = process.env, platform = process.platform) {
  const allowed = new Set(['PATH', 'HOME', 'USERPROFILE', 'TEMP', 'TMP', 'TMPDIR', 'LANG', 'LC_ALL', 'LC_CTYPE', 'LC_MESSAGES']);
  if (platform === 'win32') { allowed.add('SystemRoot'); allowed.add('ComSpec'); }
  return Object.fromEntries(Object.entries(source).filter(([key]) => allowed.has(key) || (key.startsWith('LC_') && key.length > 3)));
}

function loggingEscape(value) {
  return String(value).replace(/%/g, '%25').replace(/\r/g, '%0D').replace(/\n/g, '%0A')
    .replace(/##vso\[/g, '%23%23vso%5B');
}

function validateArtifactStagingDirectory(value) {
  if (!value || /[\x00-\x1f\x7f]/.test(value) || value.includes('##') || (!path.isAbsolute(value) && !path.win32.isAbsolute(value))) {
    throw new Error('Build.ArtifactStagingDirectory must be an absolute path without control characters or ##');
  }
  return value;
}

function loggingPropertyEscape(value) {
  return loggingEscape(value).replace(/;/g, '%3B').replace(/\]/g, '%5D');
}

function resultForExit(code, failOnFindings) {
  if (code === 0) return 'Succeeded';
  if (code === 5 && failOnFindings !== 'true') return 'SucceededWithIssues';
  return 'Failed';
}

function run(file, args, execFileImpl = execFile, env = minimalEnv()) {
  return new Promise((resolve) => execFileImpl(file, args, {encoding: 'utf8', maxBuffer: 32 * 1024 * 1024, env}, (error, stdout = '', stderr = '') => {
    resolve({code: error ? error.code : 0, stdout, stderr});
  }));
}

async function main(deps = {}) {
  const env = deps.env || process.env;
  const fsModule = deps.fs || fs;
  const osModule = deps.os || os;
  const platform = deps.platform || process.platform;
  const httpGet = deps.httpGet || https.get;
  const execFileImpl = deps.execFile || execFile;
  const childEnv = deps.childEnv || minimalEnv(env, platform);
  const input = {
    path: env.INPUT_PATH || '.', format: env.INPUT_FORMAT || 'text',
    failOnFindings: env['INPUT_FAIL-ON-FINDINGS'] || 'true', strict: env.INPUT_STRICT || 'true',
    version: env.INPUT_VERSION || ''
  };
  const version = validateVersion(input.version);
  const scanPath = confinePath(env.BUILD_SOURCESDIRECTORY || process.cwd(), input.path, fsModule);
  const {filename, osName} = archiveFor(version, platform);
  const work = deps.work || fsModule.mkdtempSync(path.join(osModule.tmpdir(), 'trasloco-'));
  try {
    const base = `https://github.com/${REPOSITORY}/releases/download/${version}`;
    const archivePath = path.join(work, filename);
    const checksumsPath = path.join(work, 'checksums.txt');
    await download(`${base}/${filename}`, archivePath, httpGet, 0, MAX_ARCHIVE_BYTES, fsModule);
    await download(`${base}/checksums.txt`, checksumsPath, httpGet, 0, MAX_CHECKSUM_BYTES, fsModule);
    await verifyArchiveChecksum(archivePath, fsModule.readFileSync(checksumsPath, 'utf8'), filename, fsModule);
    const bin = path.join(work, 'bin');
    fsModule.mkdirSync(bin);
    if (osName === 'windows') {
      const listed = await run('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', '[IO.Compression.ZipFile]::OpenRead($args[0]).Entries | ForEach-Object { $_.FullName }', archivePath], execFileImpl, childEnv);
      if (listed.code !== 0) throw new Error('archive listing failed');
      validateArchiveEntries(listed.stdout.split(/\r?\n/).filter(Boolean), 'trasloco.exe');
      const extracted = await run('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', '$z=[IO.Compression.ZipFile]::OpenRead($args[0]); $e=$z.Entries | Where-Object FullName -eq $args[2]; if (-not $e) { throw "missing binary" }; $o=[IO.File]::Create((Join-Path $args[1] $args[2])); try { $e.Open().CopyTo($o) } finally { $o.Dispose(); $z.Dispose() }', archivePath, bin, 'trasloco.exe'], execFileImpl, childEnv);
      if (extracted.code !== 0) throw new Error(extracted.stderr || 'archive extraction failed');
    } else {
      const listed = await run('tar', ['-tzf', archivePath], execFileImpl, childEnv);
      if (listed.code !== 0) throw new Error('archive listing failed');
      validateArchiveEntries(listed.stdout.split(/\r?\n/).filter(Boolean), 'trasloco');
      const details = await run('tar', ['-tvzf', archivePath], execFileImpl, childEnv);
      if (details.code !== 0) throw new Error('archive listing failed');
      validateTarVerboseListing(details.stdout, 'trasloco');
      const extracted = await run('tar', ['-xzf', archivePath, '-C', bin, '--no-same-owner', '--', 'trasloco'], execFileImpl, childEnv);
      if (extracted.code !== 0) throw new Error(extracted.stderr || 'archive extraction failed');
    }
    const executable = path.join(bin, osName === 'windows' ? 'trasloco.exe' : 'trasloco');
    const stat = fsModule.lstatSync(executable);
    if (!stat.isFile() || (osName !== 'windows' && (stat.mode & 0o111) === 0)) throw new Error('downloaded binary is not an executable regular file');
    const result = await run(executable, buildArguments(input, scanPath), execFileImpl, childEnv);
    if (input.format !== 'text') {
      const staging = env.BUILD_ARTIFACTSTAGINGDIRECTORY;
      validateArtifactStagingDirectory(staging);
      fsModule.mkdirSync(staging, {recursive: true});
      const report = path.join(staging, `trasloco-modernize.${input.format}`);
      fsModule.writeFileSync(report, result.stdout);
      console.log(`##vso[artifact.upload containerfolder=trasloco;artifactname=trasloco-modernize;]${loggingEscape(report)}`);
    } else if (result.stdout) process.stdout.write(loggingEscape(result.stdout));
    if (result.stderr) process.stderr.write(loggingEscape(result.stderr));
    const resultName = resultForExit(result.code, input.failOnFindings);
    console.log(`##vso[task.complete result=${loggingPropertyEscape(resultName)};]${loggingEscape(`trasloco modernize exited ${result.code}`)}`);
    if (resultName === 'Failed') process.exitCode = 1;
  } finally { fsModule.rmSync(work, {recursive: true, force: true}); }
}

module.exports = {archiveFor, buildArguments, confinePath, download, loggingEscape, main, minimalEnv, resultForExit, run, validateArchiveEntries, validateArtifactStagingDirectory, validateDownloadUrl, validateTarVerboseListing, validateVersion, verifyArchiveChecksum};
if (require.main === module && !process.env.NODE_TEST_CONTEXT) main().catch((error) => { console.error(loggingEscape(error.message)); console.log('##vso[task.complete result=Failed;]trasloco modernize failed'); process.exitCode = 1; });
