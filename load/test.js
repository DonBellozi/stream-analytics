import http from 'k6/http';
import { check } from 'k6';
import { Counter, Rate } from 'k6/metrics';
import exec from 'k6/execution';

const mode = __ENV.MODE || 'ingest';
const rate = Number(__ENV.RATE || 1100);
const duration = __ENV.DURATION || '2m';
const base = __ENV.TARGET || 'http://stream:8080';
const hits = new Rate('report_cache_hits');
const success = new Counter('stream_successes');
const thresholds = {
    checks: ['rate>=0.99'],
    http_req_failed: ['rate<=0.01'],
    http_req_duration: ['p(95)<50'],
    dropped_iterations: ['count==0'],
    stream_successes: ['rate>=' + (rate >= 1000 ? 1000 : rate * 0.96)],
};
if (mode === 'hit') thresholds.report_cache_hits = ['rate>0.98'];
if (mode === 'bypass') thresholds.report_cache_hits = ['rate==0'];

export const options = {
    scenarios: {
        fixed_rate: {
            executor: 'constant-arrival-rate',
            rate, timeUnit: '1s', duration,
            preAllocatedVUs: rate >= 1000 ? 240 : 80,
            maxVUs: 240,
            gracefulStop: '3s',
        },
    },
    thresholds,
};

export default function () {
    let response;
    if (mode === 'ingest') {
        const index = exec.scenario.iterationInTest;
        const data = {
            timestamp: new Date().toISOString(),
            cpu: 42,
            rps: 94 + index % 13 + (index % 97 === 0 ? 46 : 0),
        };
        response = http.post(base + '/metrics', JSON.stringify(data), {
            headers: { 'Content-Type': 'application/json' },
        });
    } else {
        response = http.get(base + '/analyze' + (mode === 'bypass' ? '?cache=off' : ''));
        hits.add(response.headers['X-Cache'] === 'HIT');
    }
    if (check(response, { '200 response': r => r.status === 200 })) success.add(1);
}
