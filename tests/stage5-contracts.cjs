const assert = require('node:assert/strict');
const path = require('node:path');
const parser = require('@apidevtools/swagger-parser');
const Ajv = require('ajv');
const addFormats = require('ajv-formats');

async function run() {
  const contracts = path.join(__dirname, '../contracts/openapi');
  const [publicAPI] = await Promise.all([
    parser.validate(path.join(contracts, 'development-plan.json')),
    parser.validate(path.join(contracts, 'development-internal.yaml')),
  ]);
  const routes = Object.entries(publicAPI.paths).map(([template, operations]) => ({
    template, pattern: new RegExp('^' + template.replace(/\{[^}]+\}/g, '[^/]+') + '$'), operations,
  }));
  const ajv = new Ajv({ strict: false, allErrors: true });
  addFormats(ajv);
  ajv.addFormat('int64', { type: 'number', validate: Number.isSafeInteger });
  ajv.addFormat('binary', true);
  const fetch = globalThis.fetch;
  const observed = new Set();
  let count = 0;
  globalThis.fetch = async (url, options) => {
    const response = await fetch(url, options);
    const pathname = new URL(url).pathname;
    const method = (options?.method ?? 'GET').toLowerCase();
    const route = routes.find(({ pattern }) => pattern.test(pathname));
    if (!route) return response;

    const label = method + ' ' + route.template + ' ' + response.status;
    const media = response.headers.get('content-type')?.split(';')[0];
    const schema = route.operations[method]?.responses[response.status]?.content?.[media]?.schema;
    assert(schema, label + ': undocumented response media type ' + media);
    const validate = ajv.compile(schema);
    const body = media === 'application/json' ? await response.clone().json() : await response.clone().text();
    assert(validate(body), label + ': ' + ajv.errorsText(validate.errors));
    if (response.status >= 400) assert.equal(body.correlation_id, response.headers.get('x-request-id'), label);
    observed.add(label);
    count++;
    return response;
  };
  process.on('beforeExit', () => {
    assert(count > 0, 'No Development responses captured');
    console.log('Stage 5 OpenAPI: ' + count + ' responses, ' + observed.size + ' operation/status combinations');
  });
  require('./stage5.cjs');
}

run().catch(error => { console.error(error.message); process.exitCode = 1; });
