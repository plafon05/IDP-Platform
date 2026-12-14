/* Isolated integration fixture. Every token and authorization code is synthetic. */
const { createHash, generateKeyPairSync, randomUUID, sign } = require('node:crypto');
const { readFileSync } = require('node:fs');
const { createServer } = require('node:https');
const { join } = require('node:path');

const port = 18443;
const issuer = 'https://localhost:' + port;
const origin = 'http://localhost:8081';
const clientId = 'stage3-spa';
const audience = 'stage3-api';
const redirectUri = origin + '/oidc/callback';
const directory = process.env.STAGE3_FIXTURE_DIR;
const { privateKey, publicKey } = generateKeyPairSync('rsa', { modulusLength: 2048 });
const keys = [{ ...publicKey.export({ format: 'jwk' }), alg: 'RS256', kid: 'fixture', use: 'sig' }];
const requests = new Map();
const codes = new Map();

function jwt(type, target, subject, claims) {
  const now = Math.floor(Date.now() / 1000);
  const encode = value => Buffer.from(JSON.stringify(value)).toString('base64url');
  const payload = { iss: issuer, sub: subject, aud: target, iat: now, exp: now + 300, ...claims };
  const body = encode({ alg: 'RS256', typ: type, kid: 'fixture' }) + '.' + encode(payload);
  return body + '.' + sign('RSA-SHA256', Buffer.from(body), privateKey).toString('base64url');
}

const server = createServer({
  key: readFileSync(join(directory, 'fixture.key')),
  cert: readFileSync(join(directory, 'fixture.crt')),
}, async (request, response) => {
  const url = new URL(request.url, issuer);
  const query = url.searchParams;
  response.setHeader('Access-Control-Allow-Origin', origin);
  response.setHeader('Cache-Control', 'no-store');
  function json(status, value) {
    response.writeHead(status, { 'Content-Type': 'application/json' });
    response.end(JSON.stringify(value));
  }
  if (request.method === 'OPTIONS') {
    response.writeHead(204, { 'Access-Control-Allow-Headers': 'content-type', 'Access-Control-Allow-Methods': 'GET, POST' });
    return response.end();
  }
  if (url.pathname === '/.well-known/openid-configuration') {
    return json(200, { issuer, authorization_endpoint: issuer + '/authorize', token_endpoint: issuer + '/token', jwks_uri: issuer + '/jwks' });
  }
  if (url.pathname === '/jwks') return json(200, { keys });
  if (url.pathname === '/hris/changes') {
    if (request.headers.authorization !== 'Bearer fixture-hris-token') return json(401, {});
    if (query.get('cursor') === 'fixture-end') return json(200, { records: [], next_cursor: '', has_more: false });
    return json(200, { next_cursor: 'fixture-end', has_more: false, records: [
      { record_id: 'eng-1', target: 'ORGANIZATION', external_id: 'eng', version: 1, name: 'Stage 3 Engineering' },
      { record_id: 'dev-1', target: 'EMPLOYEE', external_id: 'dev', version: 1, name: 'Stage 3 HRIS Developer',
        email: 'hris-developer@example.test', department_id: 'eng', position_code: 'dev',
        qualification_code: 'senior', hire_key: 'first-hire', employed: true },
    ] });
  }
  if (url.pathname === '/authorize') {
    if (query.get('client_id') !== clientId || query.get('redirect_uri') !== redirectUri ||
        query.get('response_type') !== 'code' || query.get('code_challenge_method') !== 'S256' ||
        !query.get('state') || !query.get('nonce') || !query.get('code_challenge')) return json(400, { error: 'invalid_request' });
    const flow = randomUUID();
    requests.set(flow, query);
    response.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
    return response.end(`<a href="/complete?flow=${flow}&user=linked">Linked employee</a><br><a href="/complete?flow=${flow}&user=unlinked">Unlinked employee</a><br><a href="/complete?flow=${flow}&user=bad-nonce">Invalid nonce</a><br><a href="/complete?flow=${flow}&user=bad-state">Invalid state</a>`);
  }
  if (url.pathname === '/complete') {
    const flow = query.get('flow');
    const authorization = requests.get(flow);
    requests.delete(flow);
    if (!authorization) return json(400, { error: 'invalid_request' });
    const code = randomUUID();
    const user = query.get('user');
    codes.set(code, { authorization, user });
    const result = new URL(redirectUri);
    result.searchParams.set('code', code);
    result.searchParams.set('state', user === 'bad-state' ? randomUUID() : authorization.get('state'));
    response.writeHead(302, { Location: result.toString() });
    return response.end();
  }
  if (url.pathname === '/token' && request.method === 'POST') {
    let body = '';
    for await (const chunk of request) body += chunk;
    const token = new URLSearchParams(body);
    const grant = codes.get(token.get('code'));
    codes.delete(token.get('code'));
    const challenge = createHash('sha256').update(token.get('code_verifier') || '').digest('base64url');
    if (!grant || token.get('grant_type') !== 'authorization_code' || token.get('client_id') !== clientId ||
        token.get('redirect_uri') !== redirectUri || grant.authorization.get('code_challenge') !== challenge) {
      return json(400, { error: 'invalid_grant' });
    }
    const subject = grant.user === 'unlinked' ? 'fixture-unlinked' : 'fixture-linked';
    return json(200, {
      access_token: jwt('at+jwt', audience, subject, { client_id: clientId, jti: randomUUID() }),
      id_token: jwt('JWT', clientId, subject, {
        nonce: grant.user === 'bad-nonce' ? randomUUID() : grant.authorization.get('nonce'),
        email: 'hr@example.test',
      }),
      token_type: 'Bearer',
      expires_in: 300,
    });
  }
  json(404, { error: 'not_found' });
});

server.listen(port, '0.0.0.0', () => console.log('OIDC test provider ready'));
