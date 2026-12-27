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

function verifyArchiveChecksum(archivePath, checksums, archiveName) {
  const matches = checksums.split(/\r?\n/).filter((line) => {
    const match = /^([0-9a-fA-F]{64})\s+(\*?)(\S+)$/.exec(line.trim());
    return match && match[3] === archiveName;
  });
  if (matches.length !== 1) throw new Error(`checksums.txt has no unique SHA-256 entry for ${archiveName}`);
  const expected = /^([0-9a-fA-F]{64})/.exec(matches[0])[1].toLowerCase();
  const actual = crypto.createHash('sha256').update(fs.readFileSync(archivePath)).digest('hex');
  if (actual !== expected) throw new Error(`SHA-256 verification failed for ${archiveName}`);
  return true;
}

function confinePath(root, requested) {
  if (!requested || requested.startsWith('-')) throw new Error('path must be a non-empty repository path');
  const rootPath = fs.realpathSync(root);
  const resolved = fs.realpathSync(path.resolve(rootPath, requested));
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

function download(url, destination, httpGet = https.get, redirects = 0) {
  let parsed;
  try { parsed = validateDownloadUrl(url); } catch (error) { return Promise.reject(error); }
  if (redirects > MAX_REDIRECTS) return Promise.reject(new Error('download exceeded the redirect limit'));
  return new Promise((resolve, reject) => {
    const request = httpGet(parsed.toString(), (response) => {
      if (response.statusCode >= 300 && response.statusCode < 400 && response.headers.location) {
        response.resume();
        let next;
        try { next = new URL(response.headers.location, parsed).toString(); } catch (error) { return reject(error); }
        return download(next, destination, httpGet, redirects + 1).then(resolve, reject);
      }
      if (response.statusCode !== 200) { response.resume(); return reject(new Error(`download failed with HTTP ${response.statusCode}`)); }
      const output = fs.createWriteStream(destination);
      response.pipe(output);
      output.on('finish', () => output.close(resolve));
      output.on('error', reject);
    });
    request.on('error', reject);
  });
}

function validateArchiveEntries(entries, expectedBinary) {
  const allowed = new Set([expectedBinary, 'LICENSE', 'README']);
  for (const entry of entries) {
    const name = typeof entry === 'string' ? entry : entry.name;
    const type = typeof entry === 'string' ? '' : entry.type;
    if (type && /^(?:symbolic link|hard link|symlink|hardlink|l|h)$/i.test(type)) throw new Error('archive contains a link');
    if (!name || name.startsWith('/') || /^[A-Za-z]:[\\/]/.test(name) || name.split(/[\\/]/).includes('..') || !allowed.has(name)) {
      throw new Error(`archive contains an unsafe entry: ${name}`);
    }
  }
  if (!entries.some((entry) => (typeof entry === 'string' ? entry : entry.name) === expectedBinary)) {
    throw new Error(`archive does not contain ${expectedBinary}`);
  }
  return true;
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

function run(file, args) {
  return new Promise((resolve) => execFile(file, args, {encoding: 'utf8', maxBuffer: 32 * 1024 * 1024}, (error, stdout, stderr) => {
    resolve({code: error && typeof error.code === 'number' ? error.code : 0, stdout, stderr});
  }));
}

async function main() {
  const input = {
    path: process.env.INPUT_PATH || '.', format: process.env.INPUT_FORMAT || 'text',
    failOnFindings: process.env['INPUT_FAIL-ON-FINDINGS'] || 'true', strict: process.env.INPUT_STRICT || 'true',
    version: process.env.INPUT_VERSION || ''
  };
  const version = validateVersion(input.version);
  const scanPath = confinePath(process.env.BUILD_SOURCESDIRECTORY || process.cwd(), input.path);
  const {filename, osName} = archiveFor(version);
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'trasloco-'));
  try {
    const base = `https://github.com/${REPOSITORY}/releases/download/${version}`;
    const archivePath = path.join(work, filename);
    const checksumsPath = path.join(work, 'checksums.txt');
    await download(`${base}/${filename}`, archivePath);
    await download(`${base}/checksums.txt`, checksumsPath);
    verifyArchiveChecksum(archivePath, fs.readFileSync(checksumsPath, 'utf8'), filename);
    const bin = path.join(work, 'bin');
    fs.mkdirSync(bin);
    if (osName === 'windows') {
      const listed = await run('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', '[IO.Compression.ZipFile]::OpenRead($args[0]).Entries | ForEach-Object { $_.FullName }', archivePath]);
      if (listed.code !== 0) throw new Error('archive listing failed');
      validateArchiveEntries(listed.stdout.split(/\r?\n/).filter(Boolean), 'trasloco.exe');
      const extracted = await run('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', '$z=[IO.Compression.ZipFile]::OpenRead($args[0]); $e=$z.Entries | Where-Object FullName -eq $args[2]; if (-not $e) { throw "missing binary" }; $o=[IO.File]::Create((Join-Path $args[1] $args[2])); try { $e.Open().CopyTo($o) } finally { $o.Dispose(); $z.Dispose() }', archivePath, bin, 'trasloco.exe']);
      if (extracted.code !== 0) throw new Error(extracted.stderr || 'archive extraction failed');
    } else {
      const listed = await run('tar', ['-tzf', archivePath]);
      if (listed.code !== 0) throw new Error('archive listing failed');
      validateArchiveEntries(listed.stdout.split(/\r?\n/).filter(Boolean), 'trasloco');
      const details = await run('tar', ['-tvzf', archivePath]);
      if (details.code !== 0 || details.stdout.split(/\r?\n/).some((line) => /^[lh]/.test(line))) throw new Error('archive contains a link');
      const extracted = await run('tar', ['-xzf', archivePath, '-C', bin, '--no-same-owner', '--', 'trasloco']);
      if (extracted.code !== 0) throw new Error(extracted.stderr || 'archive extraction failed');
    }
    const executable = path.join(bin, osName === 'windows' ? 'trasloco.exe' : 'trasloco');
    const result = await run(executable, buildArguments(input, scanPath));
    if (input.format !== 'text') {
      const staging = process.env.BUILD_ARTIFACTSTAGINGDIRECTORY;
      validateArtifactStagingDirectory(staging);
      fs.mkdirSync(staging, {recursive: true});
      const report = path.join(staging, `trasloco-modernize.${input.format}`);
      fs.writeFileSync(report, result.stdout);
      console.log(`##vso[artifact.upload containerfolder=trasloco;artifactname=trasloco-modernize;]${loggingEscape(report)}`);
    } else if (result.stdout) process.stdout.write(loggingEscape(result.stdout));
    if (result.stderr) process.stderr.write(loggingEscape(result.stderr));
    const resultName = resultForExit(result.code, input.failOnFindings);
    console.log(`##vso[task.complete result=${loggingPropertyEscape(resultName)};]${loggingEscape(`trasloco modernize exited ${result.code}`)}`);
    if (resultName === 'Failed') process.exitCode = 1;
  } finally { fs.rmSync(work, {recursive: true, force: true}); }
}

module.exports = {archiveFor, buildArguments, confinePath, download, loggingEscape, resultForExit, validateArchiveEntries, validateArtifactStagingDirectory, validateDownloadUrl, validateVersion, verifyArchiveChecksum};
if (require.main === module && !process.env.NODE_TEST_CONTEXT) main().catch((error) => { console.error(loggingEscape(error.message)); console.log('##vso[task.complete result=Failed;]trasloco modernize failed'); process.exitCode = 1; });
