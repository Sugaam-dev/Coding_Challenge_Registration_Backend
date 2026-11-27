import http from "k6/http";
import { check, sleep } from "k6";

const BASE_URL = __ENV.BASE_URL || "http://localhost:8080/api/v1";

export const options = {
  scenarios: {
    public_visitors_100: {
      executor: "constant-vus",
      vus: 100,
      duration: "30s",
      exec: "browsePublic",
    },
    registration_ramp_250: {
      executor: "ramping-vus",
      startVUs: 0,
      stages: [
        { duration: "15s", target: 250 },
        { duration: "30s", target: 250 },
        { duration: "15s", target: 0 },
      ],
      startTime: "35s",
      exec: "browseAndCSRF",
    },
    stress_1000: {
      executor: "ramping-vus",
      startVUs: 0,
      stages: [
        { duration: "20s", target: 500 },
        { duration: "20s", target: 1000 },
        { duration: "20s", target: 0 },
      ],
      startTime: "100s",
      exec: "browsePublic",
    },
  },
  thresholds: {
    http_req_failed: ["rate<0.02"],
    http_req_duration: ["p(95)<500", "p(99)<1200"],
  },
};

export function browsePublic() {
  const res1 = http.get(`${BASE_URL}/events/current`);
  check(res1, { "event 200": (r) => r.status === 200 });

  const res2 = http.get(`${BASE_URL}/challenges/medicine`);
  check(res2, { "challenge 200": (r) => r.status === 200 });
  sleep(0.5);
}

export function browseAndCSRF() {
  const csrfRes = http.get(`${BASE_URL}/auth/csrf`);
  check(csrfRes, { "csrf 200": (r) => r.status === 200 });
  sleep(0.5);
}
