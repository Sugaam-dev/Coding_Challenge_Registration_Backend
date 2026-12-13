# All-India Innovation Code Challenge — Backend API

Authoritative Go REST API backend for the **All-India Innovation Code Challenge**, organised by **PMRG Solutions**. Built with **Go 1.24**, **Chi v5**, **PostgreSQL (`pgx/v5`)**, **Redis**, and **gofpdf**.

> **Separated Repository Architecture:** This repository contains only the **Backend API, SQL migrations, and automated tests**. The Next.js frontend and architecture docs live in [**Coding_Challenge_Registration**](https://github.com/Sugaam-dev/Coding_Challenge_Registration).

---

## Core Architecture & Features

- **Dual Authentication & Session Security**
  - Participant onboarding via Email OTP + Password auth (`HttpOnly` JWT access/refresh cookies with token rotation & reuse detection + double-submit `X-CSRF-Token`), mandatory mobile number on account creation/profile updates, and brute-force account lockouts (`failed_login_attempts`, `locked_until`).
  - Isolated Admin authentication & RBAC (`super_admin`, `event_manager`, `finance_manager`, `read_only_analyst`), plus Super Admin user/admin management (`admin_accounts_service.go`) with deletion impact previews (`delete-preview`) and force-delete.
  - JSON panic recovery (`RecoverJSON`), standardized `404`/`405`/validation errors, and sliding-window rate limiting per IP & email (backed by Redis via Docker in both local dev and production, with automatic in-memory fallback if Redis is unreachable).
- **Admin-Controlled Registration Payment Gate & Seat Priority**
  - Configurable `payment_approval_required` flag per event (defaults to `TRUE`).
  - Registrations save as `UNDER_REVIEW` (`payment_unlocked = FALSE`) with `payment_readiness`, `fee_commitment_accepted`, and server-computed `intent_score` (`0–100`).
  - Pre-activation Seat Priority workflow (`willing_to_pay`: `PENDING | YES | NO`, `willingness_requested_at`) with live demand & revenue forecasting.
  - Individual & bulk (`MaxBulkRegistrationsPerBatch = 100`) Admin controls: `enable_payment`, `extend_deadline`, `request_willingness`, `revoke_payment`, `waitlist`, and `reject` with dynamic `payment_due_at` deadlines + automatic 15-minute & lazy expiry sweeps (`PAYMENT_EXPIRED`).
- **Authoritative Pricing & Automatic GST Engine**
  - Admin configures Stage 1 & Stage 2 **Base Fees (INR)** and event **GST Rate (%)** (`0–28%`, default `18%`).
  - Backend computes and snapshots `initial_base_fee_inr`, `initial_gst_inr`, `initial_fee_inr`, `selection_base_fee_inr`, `selection_gst_inr`, `selection_fee_inr`, and `total_amount` on every registration (`ResolveRegistrationTierBreakdown`) — client-sent amounts are never trusted.
- **Branded GST Tax Invoice PDF Generator (`internal/services/pdf_service.go`)**
  - Generates downloadable PDFs (`GET /api/v1/registrations/{id}/pdf`) with embedded company logo ([pmrglogo1.png](internal/services/assets/pmrglogo1.png)), `TAX INVOICE` / `OFFICIAL PAYMENT RECEIPT` classification, `INV-<REG_CODE>`, SAC code, Supplier GSTIN/Address/State, Place of Supply, automatic **CGST+SGST** (intra-state) vs **IGST** (inter-state) breakdown, settlement refs, and squad roster.
- **Payment Processing**
  - Supports development payment simulator (`dummy`, strictly blocked when `APP_ENV=production`) and **Cashfree** order creation, status verification, HMAC webhook verification, idempotency keys, and Admin reconciliation.
- **3-Tier Priority Email & Durable Outbox Engine (`internal/notifications/service.go`, `azure.go`)**
  - Supports **`EMAIL_PROVIDER=azure`** (Microsoft Graph OAuth2 `sendMail` via `AZURE_TENANT_ID`, `AZURE_CLIENT_ID`, `AZURE_CLIENT_SECRET`, `MAIL_SENDER`), **`smtp`** (StartTLS Port `587`), and **`console`** (local dev).
  - **PostgreSQL Transactional Outbox Sweeper:** Persists every email (`priority`, `attempts`, `max_attempts`, `next_attempt_at`) and automatically recovers/retries missed or throttled emails across restarts.
  - **Tier 1 (3 workers, 3 quick attempts):** OTP verification, password reset alerts, finance mismatch/webhook alerts.
  - **Tier 2 (2 workers, 2 quick attempts):** Payment receipts, confirmed registrations, payment unlock notices, application acknowledgements, submission receipts, inquiry alerts.
  - **Tier 3 (1 paced worker @ 150ms interval):** Seat priority invitations, announcements, reminders, and expiry updates.

---

## Directory Structure

```text
.
├── internal/                      # Private application packages
│   ├── auth/                      # JWT signing/verification, password hashing, CSRF & cookie helpers
│   ├── config/                    # Strict env configuration loader & production safety guards
│   ├── database/                  # PostgreSQL pool, embedded migration runner, Redis / Memory CacheStore
│   ├── handlers/                  # HTTP handlers (auth, public, registration, payment, admin, analytics)
│   ├── httputil/                  # JSON/error responses, trusted proxy IP extraction
│   ├── middleware/                # CORS, CSRF, rate limiters, auth guards, metrics & structured logging
│   ├── models/                    # Domain structs (Event, Registration, Payment, Submission, etc.)
│   ├── notifications/             # 3-tier SMTP worker pool & HTML/plain-text transactional templates
│   ├── payments/                  # Provider interface (Dummy & Cashfree)
│   ├── routes/                    # Chi router & RBAC route groups (/api/v1)
│   └── services/                  # Business logic, account management, GST calculator, PDF Tax Invoice generator (+ assets/)
├── migrations/                    # Embedded PostgreSQL SQL migrations (001 through 016)
├── tests/                         # Unit tests, k6 load script, and API integration test suite
├── .dockerignore                  # Excludes secrets, git metadata, and local binaries from Docker context
├── .env.example                   # Complete environment variable template
├── docker-compose.yml             # Docker Compose (Postgres + Redis for local dev; Backend + Redis for prod w/ Supabase)
├── Dockerfile                     # Multi-stage Alpine production image
├── go.mod / go.sum
└── main.go                        # Server entrypoint, DI wiring, background expiry ticker, graceful shutdown
```

---

## Quick Start (Local Development)

### Prerequisites
- **Go 1.24+**
- **Docker Desktop / Docker Compose** (runs **PostgreSQL 16** on `127.0.0.1:5433` and **Redis 7** on `127.0.0.1:6379` for local development)

### 1. Start PostgreSQL & Redis with Docker (Local Dev)
```powershell
docker compose up -d postgres redis
```
This exposes PostgreSQL on `127.0.0.1:5433` (avoiding collisions with any host Postgres on `5432`) and Redis on `127.0.0.1:6379`, matching `DATABASE_URL` and `REDIS_URL` in `.env` / `.env.example`.

### 2. Configure Environment Variables
```powershell
Copy-Item .env.example .env
```
Key variables in `.env`:
- **Database & Cache:** `DATABASE_URL` (local Docker Postgres in dev, Supabase Session Pooler in production), `REDIS_URL=redis://localhost:6379/0` (backed by the Docker `redis` service above)
- **CORS & Cookies:** `FRONTEND_URL=http://localhost:3000`, `ALLOWED_ORIGINS=http://localhost:3000`, `COOKIE_SECURE=false`, `COOKIE_SAMESITE=lax`
- **Payments:** `PAYMENT_PROVIDER=dummy`, `ENABLE_DUMMY_PAYMENT_SIMULATION=true` (or `cashfree` credentials)
- **Email:** `EMAIL_PROVIDER=console` in local dev, `EMAIL_PROVIDER=azure` (Microsoft Graph), or `EMAIL_PROVIDER=smtp` with Port `587` (`STARTTLS`) credentials (`SMTP_HOST`, `SMTP_PORT=587`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM_EMAIL`, `SMTP_FROM_NAME`)
- **Tax Invoice Metadata (Optional):** `INVOICE_COMPANY_NAME`, `INVOICE_COMPANY_ADDRESS`, `INVOICE_SUPPLIER_STATE`, `INVOICE_GSTIN`, `INVOICE_SAC_CODE=998596`
- **Admin Bootstrap:** `BOOTSTRAP_ADMIN_EMAIL` (single or comma-separated), `BOOTSTRAP_ADMIN_PASSWORD`, `BOOTSTRAP_ADMIN_NAME`, or `BOOTSTRAP_ADMINS` (`email|password|name|role` comma-separated) — idempotently creates any missing `.env` admins on startup, and all active admins receive role-targeted alert emails (`super_admin`, `event_manager`, `finance_manager`).

### 3. Run Migrations & Server
PostgreSQL migrations (`migrations/001..016`) run **automatically on server startup**:
```powershell
go mod tidy
go run .
```
Health check: `GET http://localhost:8080/api/v1/health`

### 4. Build & Run Tests
```powershell
# Compile all packages
go build ./...

# Run unit tests (integration_api_test.go runs automatically when TEST_DATABASE_URL is set)
go test -count=1 ./...
```

---

## Production / VPS Deployment (Docker Compose)

1. Set `APP_ENV=production`, `ENABLE_DUMMY_PAYMENT_SIMULATION=false`, and strong 32+ character `JWT_ACCESS_SECRET` & `CSRF_SECRET` in `.env`.
2. Provide your managed PostgreSQL `DATABASE_URL` (`sslmode=require`) in `.env` (`REDIS_URL` is automatically wired to `redis://redis:6379/0` inside `docker-compose.yml`).
3. Set `FRONTEND_URL=https://challenge.yourdomain.com`, `ALLOWED_ORIGINS=https://challenge.yourdomain.com`, `COOKIE_DOMAIN=.yourdomain.com`, `COOKIE_SECURE=true`, `COOKIE_SAMESITE=lax`.
4. Configure `EMAIL_PROVIDER=azure` or `EMAIL_PROVIDER=smtp` using a transactional relay with verified domain **SPF/DKIM/DMARC** DNS records.
5. Configure your real company `INVOICE_GSTIN`, `INVOICE_COMPANY_ADDRESS`, `INVOICE_SUPPLIER_STATE`, and `INVOICE_SAC_CODE` for compliant GST Tax Invoices.
6. Launch only `redis` and `backend` in Docker behind Nginx TLS termination (so production uses your Supabase `DATABASE_URL` instead of local Docker Postgres):
```bash
docker compose up -d --build backend redis
```
