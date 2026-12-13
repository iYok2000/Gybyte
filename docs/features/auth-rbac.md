# Auth and RBAC

> Synced with code: 2026-12-14.

## Purpose

Email + password login for juristic-person staff. The Go API owns sessions; the browser holds an HttpOnly cookie.

## Files

| Layer | Path |
|---|---|
| Service, middleware, roles | `apps/api/internal/auth/auth.go` |
| Village guard | `apps/api/internal/dashboard/dashboard.go` (`villageAccess`) |
| Wiring | `apps/api/internal/app/app.go` |
| Web | `apps/web/app/login/`, `apps/web/proxy.ts`, `apps/web/lib/api.ts`, `apps/web/components/top-bar.tsx` |

## API

| Method | Path | Body / result |
|---|---|---|
| POST | `/api/v1/auth/login` | `{email, password}` → 200 `{user}` + `Set-Cookie`; 401 `invalid_credentials`; 429 `too_many_attempts`; 400 `invalid_request` |
| POST | `/api/v1/auth/logout` | 204, deletes the session row and clears the cookie |
| GET | `/api/v1/auth/me` | `{user: {id, organization_id, email, display_name, org_role}}` |

## Sessions

- Token: 32 random bytes (base64url) in cookie `SESSION_COOKIE_NAME` (`gb_session`): `HttpOnly`, `SameSite=Lax`, `Path=/`, `Secure` when `COOKIE_SECURE` (default on in production), `Max-Age = SESSION_TTL` (7 days).
- DB stores only `SHA-256(token)` in `user_sessions` with `expires_at`, IP and user agent. Expiry is absolute; `last_seen_at` refreshes at most every 5 minutes.
- Passwords: bcrypt cost 12, minimum 10 characters (`auth.HashPassword`).
- Unknown email still runs a bcrypt compare against a dummy hash to keep timing flat. Disabled users get `invalid_credentials`.
- Rate limit: 10 attempts per IP+email per 15 minutes (Redis `login:{ip}:{email}`), reset on success.
- `auth.login` writes `audit_logs`.

## CSRF

`OriginGuard` on every browser route: non-GET/HEAD/OPTIONS requests need `Origin` in `ALLOWED_ORIGINS`, else 403 `bad_origin`. Combined with `SameSite=Lax`. The webhook route is outside this group.

## Roles

| `users.org_role` | Access |
|---|---|
| `owner`, `admin` | manager of every village in their organization |
| `staff` | only villages in `village_members`, with `role ∈ {manager, viewer}` |

`auth.VillageRole` resolves the role. `villageAccess(min)` validates the UUID, returns 404 when the user has no access (no tenant enumeration), 403 when a viewer calls a manager route, and stores the village and role in the Gin context.

## Web

- The browser calls `/api/v1/*` on the web origin. `next.config.ts` rewrites it to `API_ORIGIN`, so the cookie is first-party.
- `proxy.ts` (Next 16 replacement for middleware) on `/dashboard/:path*` only checks that the cookie exists and redirects to `/login?next=…`.
- `lib/api.ts` sends any 401 (except `/auth/*`) to `/login?next=…` with a full navigation.
- After login, `next` is honored only when it starts with `/dashboard`.

## Gaps

- No user management UI, password reset, or invitation flow. Users are created with `cmd/seed` or SQL.
- No MFA. No cleanup job for expired sessions.
