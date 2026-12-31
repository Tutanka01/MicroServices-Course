// E2/P1: 50 virtual users on the public API (list, campaign, job status, login), through the gateway.
// Under the per-IP limit of the gateway (100 requests/s): every virtual user shares one address here.
import http from 'k6/http';
import { check, sleep } from 'k6';

const users = JSON.parse(open(__ENV.USERS));
const base = __ENV.BASE;

export const options = {
  insecureSkipTLSVerify: true, // self-signed certificate of the gateway
  scenarios: { users: { executor: 'constant-vus', vus: 50, duration: __ENV.DURATION || '60s' } },
  thresholds: { http_req_duration: ['p(95)<500'], http_req_failed: ['rate<0.01'] },
  summaryTrendStats: ['med', 'p(95)', 'p(99)', 'max'],
};

export default function () {
  const user = users[(__VU - 1) % users.length];
  const auth = { headers: { Authorization: `Bearer ${user.token}` } };
  const get = (path, name) =>
    check(http.get(base + path, { ...auth, tags: { name } }), { 200: (r) => r.status === 200 });
  get('/api/v1/campaigns', 'list');
  sleep(0.4 + Math.random() * 0.5);
  get(`/api/v1/campaigns/${user.campaign}`, 'campaign');
  sleep(0.4 + Math.random() * 0.5);
  get(`/api/v1/campaigns/${user.campaign}/jobs/${user.job}`, 'job');
  sleep(0.4 + Math.random() * 0.5);
  if (Math.random() < 0.1) {
    http.post(`${base}/api/v1/auth/login`, JSON.stringify({ email: user.email, password: user.password }),
      { headers: { 'Content-Type': 'application/json' }, tags: { name: 'login' } });
  }
}
