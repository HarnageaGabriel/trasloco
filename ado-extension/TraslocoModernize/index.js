'use strict';

const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const {execFile} = require('node:child_process');
const https = require('node:https');

const REPOSITORY = 'HarnageaGabriel/trasloco';
const SEMVER = /^v(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)$/;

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
  if (!['text', 'json', 'sarif'].includes(input.format)) throw new Error('format must be text, json, or sarif');
  if (!['true', 'false'].includes(input.failOnFindings) || !['true', 'false'].includes(input.strict)) {
    throw new Error('fail-on-findings and strict must be true or false');
  }
  const args = ['modernize', '--format', input.format];
  if (input.failOnFindings === 'true') args.push('--check');
  if (input.strict === 'true') args.push('--strict');
  return args.concat(['--', scanPath]);
}

function download(url, destination) {
  return new Promise((resolve, reject) => {
    const request = https.get(url, (response) => {
      if (response.statusCode >= 300 && response.statusCode < 400 && response.headers.location) {
        response.resume();
        return download(new URL(response.headers.location, url).toString(), destination).then(resolve, reject);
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
      const extracted = await run('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', 'Expand-Archive -LiteralPath $args[0] -DestinationPath $args[1]', archivePath, bin]);
      if (extracted.code !== 0) throw new Error(extracted.stderr || 'archive extraction failed');
    } else {
      const extracted = await run('tar', ['-xzf', archivePath, '-C', bin]);
      if (extracted.code !== 0) throw new Error(extracted.stderr || 'archive extraction failed');
    }
    const executable = path.join(bin, osName === 'windows' ? 'trasloco.exe' : 'trasloco');
    const result = await run(executable, buildArguments(input, scanPath));
    if (input.format !== 'text') {
      const staging = process.env.BUILD_ARTIFACTSTAGINGDIRECTORY;
      if (!staging) throw new Error('Build.ArtifactStagingDirectory is not available');
      fs.mkdirSync(staging, {recursive: true});
      const report = path.join(staging, `trasloco-modernize.${input.format}`);
      fs.writeFileSync(report, result.stdout);
      console.log(`##vso[artifact.upload containerfolder=trasloco;artifactname=trasloco-modernize;]${report}`);
    } else if (result.stdout) process.stdout.write(result.stdout);
    if (result.stderr) process.stderr.write(result.stderr);
    const failed = result.code !== 0;
    console.log(`##vso[task.complete result=${failed ? 'Failed' : 'Succeeded'};]trasloco modernize exited ${result.code}`);
    if (failed) process.exitCode = 1;
  } finally { fs.rmSync(work, {recursive: true, force: true}); }
}

module.exports = {archiveFor, buildArguments, confinePath, validateVersion, verifyArchiveChecksum};
if (require.main === module) main().catch((error) => { console.error(error.message); console.log('##vso[task.complete result=Failed;]trasloco modernize failed'); process.exitCode = 1; });
