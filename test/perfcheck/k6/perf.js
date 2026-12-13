// The load of the flagd-minimal vs released flagd checkup (#399). One run is one MODE at fixed arrival rates; run.sh
// runs it against both servers with the same environment.
//
// MODE=eval    KIND=rpc-bool|rpc-targeting|connect-bool|ofrep-single|ofrep-bulk at RATE per second
// MODE=fetch   FetchAllFlags at RATE per second
// MODE=streams STREAMS SyncFlags streams held for the run; run.sh's changer stamps the flag file
// MODE=mixed   rpc-targeting at RPC_RATE, ofrep-single at OFREP_RATE and STREAMS streams at once, with the changer
//
// Every rate scenario runs WARMUP then DURATION seconds at the same rate; only requests started after the warm-up are
// recorded (tag phase:m). Environment: HOST, EVAL_PORT, SYNC_PORT, OFREP_PORT, PROTOSET, WARMUP, DURATION, VUS,
// SUMMARY (the JSON file handleSummary writes). Console lines (run.sh sends them to a file): "START <ms>" when the
// scenarios start, "PROP <stamp> <ms>" for each stamped update a stream receives, "FIRST <ms>" per stream.
import http from 'k6/http';
import exec from 'k6/execution';
import { Rate, Trend, Counter } from 'k6/metrics';
import { Client, Stream, StatusOK } from 'k6/net/grpc';

const MODE = __ENV.MODE;
const KIND = __ENV.KIND || '';
const HOST = __ENV.HOST || '127.0.0.1';
const EVAL = `${HOST}:${__ENV.EVAL_PORT || 8013}`;
const SYNC = `${HOST}:${__ENV.SYNC_PORT || 8015}`;
const OFREP = `http://${HOST}:${__ENV.OFREP_PORT || 8016}/ofrep/v1/evaluate/flags`;
const CONNECT = `http://${EVAL}/flagd.evaluation.v2.Service/ResolveBoolean`;
const WARMUP = Number(__ENV.WARMUP || 5);
const DURATION = Number(__ENV.DURATION || 10);
const VUS = Number(__ENV.VUS || 50);
const STREAMS = Number(__ENV.STREAMS || 0);

const failed = {
  rpc: new Rate('failed_rpc'), ofrep: new Rate('failed_ofrep'), fetch: new Rate('failed_fetch'),
  connect: new Rate('failed_connect'),
};
const firstPayload = new Trend('first_payload_ms');
const propagation = new Trend('propagation_ms');
const updates = new Counter('updates');
const streamErrors = new Counter('stream_errors');

const rpcClient = new Client();
const syncClient = new Client();
rpcClient.loadProtoset(__ENV.PROTOSET);
syncClient.loadProtoset(__ENV.PROTOSET);
let rpcConnected = false;
let syncConnected = false;

// 1024 evaluation contexts, a quarter of them matching the targeting rule.
const contexts = Array.from({ length: 1024 }, (_, i) => ({
  targetingKey: `user-${i}`,
  email: i % 4 === 0 ? `user-${i}@example.com` : `user-${i}@example.org`,
}));
const ofrepBodies = contexts.map((c) => JSON.stringify({ context: c }));
const ctxOf = () => exec.scenario.iterationInTest % contexts.length;

const rate = (r, fn) => ({
  executor: 'constant-arrival-rate', rate: r, timeUnit: '1s', duration: `${WARMUP + DURATION}s`,
  preAllocatedVUs: VUS, maxVUs: 4 * VUS, exec: fn, gracefulStop: '5s',
});
const held = { executor: 'per-vu-iterations', vus: Math.max(1, STREAMS), iterations: 1,
  maxDuration: `${WARMUP + DURATION + 30}s`, exec: 'streams' };

function scenarios() {
  switch (MODE) {
    case 'eval': return { load: rate(Number(__ENV.RATE), 'evaluate') };
    case 'fetch': return { load: rate(Number(__ENV.RATE), 'fetch') };
    case 'streams': return { streams: held };
    case 'mixed': {
      const s = {
        rpc: rate(Number(__ENV.RPC_RATE), 'mixedRpc'),
        ofrep: rate(Number(__ENV.OFREP_RATE), 'mixedOfrep'),
      };
      if (STREAMS > 0) s.streams = held;
      return s;
    }
    default: throw new Error(`unknown MODE ${MODE}`);
  }
}

// The thresholds only make k6 keep the phase:m submetrics for handleSummary; they never fail.
const recorded = ['grpc_req_duration{phase:m,api:rpc}', 'grpc_req_duration{phase:m,api:fetch}',
  'http_req_duration{phase:m,api:ofrep}', 'http_req_duration{phase:m,api:connect}'];
export const options = {
  scenarios: scenarios(),
  thresholds: Object.fromEntries(recorded.map((m) => [m, ['max>=0']])),
  summaryTrendStats: ['p(50)', 'p(95)', 'p(99)', 'max', 'count'],
  discardResponseBodies: false,
};

export function setup() {
  const start = Date.now();
  console.log(`START ${start}`);
  return { measureFrom: start + WARMUP * 1000, end: start + (WARMUP + DURATION) * 1000 };
}

const phase = (data) => (Date.now() >= data.measureFrom ? 'm' : 'w');

function rpcCall(data, method, req) {
  if (!rpcConnected) { rpcClient.connect(EVAL, { plaintext: true }); rpcConnected = true; }
  const p = phase(data);
  const res = rpcClient.invoke(`flagd.evaluation.v2.Service/${method}`, req, { tags: { phase: p, api: 'rpc' } });
  if (p === 'm') failed.rpc.add(res.status !== StatusOK);
}

function httpCall(data, proto, url, body) {
  const p = phase(data);
  const res = http.post(url, body, { headers: { 'Content-Type': 'application/json' }, tags: { phase: p, api: proto } });
  if (p === 'm') failed[proto].add(res.status !== 200);
}

export function evaluate(data) {
  const i = ctxOf();
  switch (KIND) {
    case 'rpc-bool': return rpcCall(data, 'ResolveBoolean', { flagKey: 'static-00000' });
    case 'rpc-targeting': return rpcCall(data, 'ResolveBoolean', { flagKey: 'targeted', context: contexts[i] });
    case 'connect-bool': return httpCall(data, 'connect', CONNECT, JSON.stringify({ flagKey: 'static-00000' }));
    case 'ofrep-single': return httpCall(data, 'ofrep', `${OFREP}/targeted`, ofrepBodies[i]);
    case 'ofrep-bulk': return httpCall(data, 'ofrep', OFREP, ofrepBodies[i]);
    default: throw new Error(`unknown KIND ${KIND}`);
  }
}

export function mixedRpc(data) {
  rpcCall(data, 'ResolveBoolean', { flagKey: 'targeted', context: contexts[ctxOf()] });
}

export function mixedOfrep(data) {
  httpCall(data, 'ofrep', `${OFREP}/targeted`, ofrepBodies[ctxOf()]);
}

export function fetch(data) {
  if (!syncConnected) { syncClient.connect(SYNC, { plaintext: true }); syncConnected = true; }
  const p = phase(data);
  const res = syncClient.invoke('flagd.sync.v1.FlagSyncService/FetchAllFlags', {}, { tags: { phase: p, api: 'fetch' } });
  if (p === 'm') failed.fetch.add(res.status !== StatusOK || !res.message || !res.message.flagConfiguration);
}

const stampRe = /"t(\d{13})"/;

// streams holds one SyncFlags stream for the whole run. The first payload is the flag set at connect time; every later
// payload carries the stamp the changer wrote, so the arrival time minus the stamp is the propagation time.
export async function streams(data) {
  syncClient.connect(SYNC, { plaintext: true });
  const stream = new Stream(syncClient, '/flagd.sync.v1.FlagSyncService/SyncFlags', null);
  const opened = Date.now();
  let first = true;
  let closing = false;
  stream.on('data', (m) => {
    const now = Date.now();
    if (first) {
      first = false;
      firstPayload.add(now - opened);
      console.log(`FIRST ${now - opened}`);
      return;
    }
    const s = stampRe.exec(m.flagConfiguration);
    const stamp = s ? Number(s[1]) : 0;
    if (stamp === 0) return;
    updates.add(1);
    propagation.add(now - stamp);
    console.log(`PROP ${stamp} ${now - stamp}`);
  });
  stream.on('error', (e) => { if (!closing) { streamErrors.add(1); console.error(`stream error: ${e && e.message}`); } });
  stream.write({});
  await new Promise((resolve) => setTimeout(resolve, Math.max(0, data.end - Date.now())));
  closing = true;
  syncClient.close();
}

function trend(m) {
  if (!m) return null;
  const v = m.values;
  return { p50: v['p(50)'], p95: v['p(95)'], p99: v['p(99)'], max: v.max, count: v.count };
}

export function handleSummary(data) {
  const m = data.metrics;
  const out = { mode: MODE, kind: KIND, duration_s: DURATION, protocols: {} };
  for (const [proto, metric] of [['rpc', 'grpc_req_duration'], ['fetch', 'grpc_req_duration'],
    ['ofrep', 'http_req_duration'], ['connect', 'http_req_duration']]) {
    const t = trend(m[`${metric}{phase:m,api:${proto}}`]);
    if (!t || !t.count) continue;
    const f = m[`failed_${proto}`];
    out.protocols[proto] = { ...t, rps: t.count / DURATION, error_rate: f ? f.values.rate : 0 };
  }
  out.dropped_iterations = m.dropped_iterations ? m.dropped_iterations.values.count : 0;
  if (STREAMS > 0) {
    out.streams = {
      count: STREAMS,
      first_payload: trend(m.first_payload_ms),
      propagation: trend(m.propagation_ms),
      updates: m.updates ? m.updates.values.count : 0,
      errors: m.stream_errors ? m.stream_errors.values.count : 0,
    };
  }
  return { [__ENV.SUMMARY]: JSON.stringify(out) };
}
