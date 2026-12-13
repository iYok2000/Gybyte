-- 000001_init_mvp_v1
-- Multi-Tenant Village Fee & Slip Reconciliation SaaS, MVP v1.
--
-- Tenant isolation rules:
--   * Every tenant-owned table carries village_id NOT NULL.
--   * Parent tables expose UNIQUE (village_id, id) and children reference parents through
--     composite foreign keys (village_id, <parent>_id). A row can therefore never point at a
--     row that belongs to another village, even if application code passes a wrong id.
--   * Status columns use text + CHECK instead of PostgreSQL enums so values can be added
--     in later migrations without ALTER TYPE.

CREATE EXTENSION IF NOT EXISTS citext;

CREATE OR REPLACE FUNCTION set_updated_at() RETURNS trigger AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- ---------------------------------------------------------------------------
-- Organizations, users, sessions
-- ---------------------------------------------------------------------------

CREATE TABLE organizations (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name        text NOT NULL,
    -- single_village     = juristic person managing one village (1 org : 1 village)
    -- management_company = property management company (1 org : many villages)
    kind        text NOT NULL CHECK (kind IN ('single_village', 'management_company')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    email            citext NOT NULL UNIQUE,
    password_hash    text NOT NULL,
    display_name     text NOT NULL,
    -- owner/admin: every village in the organization. staff: only villages in village_members.
    org_role         text NOT NULL CHECK (org_role IN ('owner', 'admin', 'staff')),
    status           text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    last_login_at    timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX users_organization_id_idx ON users (organization_id);

-- Opaque session tokens. Only the SHA-256 of the cookie value is stored.
CREATE TABLE user_sessions (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash    bytea NOT NULL UNIQUE,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_seen_at  timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL,
    ip            inet,
    user_agent    text
);
CREATE INDEX user_sessions_user_id_idx ON user_sessions (user_id);
CREATE INDEX user_sessions_expires_at_idx ON user_sessions (expires_at);

-- ---------------------------------------------------------------------------
-- Villages and their configuration
-- ---------------------------------------------------------------------------

CREATE TABLE villages (
    id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id          uuid NOT NULL REFERENCES organizations (id) ON DELETE RESTRICT,
    name                     text NOT NULL,
    code                     text NOT NULL,
    timezone                 text NOT NULL DEFAULT 'Asia/Bangkok',
    status                   text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended')),
    -- NULL = use the platform default from env (REPLY_GROUP_MULTIPLIER, REPLY_DEGRADE_THRESHOLD,
    -- MATCH_GRACE_SECONDS). Per-village override because LINE has not published how group
    -- replies are counted.
    reply_group_multiplier   integer CHECK (reply_group_multiplier >= 1),
    reply_degrade_threshold  numeric(4, 3) CHECK (reply_degrade_threshold > 0 AND reply_degrade_threshold <= 1),
    match_grace_seconds      integer CHECK (match_grace_seconds BETWEEN 0 AND 45),
    -- PDPA notice the bot posts when it joins a group. NULL = platform default text.
    bot_notice_text          text,
    created_at               timestamptz NOT NULL DEFAULT now(),
    updated_at               timestamptz NOT NULL DEFAULT now(),
    UNIQUE (organization_id, code),
    UNIQUE (organization_id, id)
);

-- Explicit village access for org_role = 'staff'.
CREATE TABLE village_members (
    village_id  uuid NOT NULL REFERENCES villages (id) ON DELETE CASCADE,
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role        text NOT NULL CHECK (role IN ('manager', 'viewer')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (village_id, user_id)
);
CREATE INDEX village_members_user_id_idx ON village_members (user_id);

-- Bank accounts that receive common fees. Each one is also registered in EasySlip
-- (POST /v2/bank-accounts) so that matchAccount=true can match the receiver.
-- EasySlip's matchedAccount has no id, so the slip is tied to a village by
-- (bank_code, account_number); that pair is therefore unique across the platform.
CREATE TABLE village_bank_accounts (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    village_id           uuid NOT NULL REFERENCES villages (id) ON DELETE CASCADE,
    bank_code            text NOT NULL CHECK (bank_code ~ '^[0-9]{3}$'),
    account_number       text NOT NULL CHECK (account_number ~ '^[0-9]{6,15}$'),
    account_name         text NOT NULL,
    easyslip_account_id  text,
    is_active            boolean NOT NULL DEFAULT true,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (bank_code, account_number),
    UNIQUE (village_id, id)
);

-- ---------------------------------------------------------------------------
-- LINE integration
-- ---------------------------------------------------------------------------

-- One LINE Official Account (Messaging API channel) per village in MVP v1.
CREATE TABLE line_channels (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    village_id          uuid NOT NULL UNIQUE REFERENCES villages (id) ON DELETE CASCADE,
    channel_id          text NOT NULL UNIQUE,
    -- Webhook "destination" field. Used to route the single shared webhook endpoint.
    bot_user_id         text NOT NULL UNIQUE,
    -- AES-256-GCM(nonce || ciphertext) with DATA_ENCRYPTION_KEY. Used for x-line-signature
    -- verification and for issuing stateless channel access tokens.
    channel_secret_enc  bytea NOT NULL,
    status              text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (village_id, id)
);

CREATE TABLE line_groups (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    village_id       uuid NOT NULL,
    line_channel_id  uuid NOT NULL,
    group_id         text NOT NULL,
    status           text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive', 'left')),
    notice_sent_at   timestamptz,
    joined_at        timestamptz NOT NULL DEFAULT now(),
    left_at          timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (line_channel_id, group_id),
    UNIQUE (village_id, id),
    FOREIGN KEY (village_id, line_channel_id) REFERENCES line_channels (village_id, id) ON DELETE CASCADE
);

-- Idempotency log for LINE webhook events. Message text is never stored here (PDPA).
CREATE TABLE webhook_events (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    village_id        uuid NOT NULL,
    line_channel_id   uuid NOT NULL,
    webhook_event_id  text NOT NULL UNIQUE,
    event_type        text NOT NULL,
    message_type      text,
    source_type       text,
    source_group_id   text,
    line_user_id      text,
    message_id        text,
    event_timestamp   timestamptz NOT NULL,
    is_redelivery     boolean NOT NULL DEFAULT false,
    status            text NOT NULL DEFAULT 'queued'
                      CHECK (status IN ('queued', 'processed', 'ignored', 'failed')),
    status_reason     text,
    received_at       timestamptz NOT NULL DEFAULT now(),
    processed_at      timestamptz,
    FOREIGN KEY (village_id, line_channel_id) REFERENCES line_channels (village_id, id) ON DELETE CASCADE
);
CREATE INDEX webhook_events_village_received_idx ON webhook_events (village_id, received_at DESC);

-- ---------------------------------------------------------------------------
-- Houses, fee schedules, aliases
-- ---------------------------------------------------------------------------

CREATE TABLE fee_schedules (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    village_id      uuid NOT NULL REFERENCES villages (id) ON DELETE CASCADE,
    name            text NOT NULL,
    -- per_sq_wah: monthly due = round(rate * houses.area_sq_wah, 2)
    -- flat:       monthly due = rate
    method          text NOT NULL CHECK (method IN ('per_sq_wah', 'flat')),
    rate            numeric(12, 4) NOT NULL CHECK (rate >= 0),
    -- Houses without fee_schedule_id use the latest default schedule effective for the period.
    is_default      boolean NOT NULL DEFAULT false,
    effective_from  date NOT NULL,
    effective_to    date,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK (effective_to IS NULL OR effective_to >= effective_from),
    UNIQUE (village_id, id)
);
CREATE INDEX fee_schedules_village_default_idx ON fee_schedules (village_id, is_default, effective_from DESC);

CREATE TABLE houses (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    village_id       uuid NOT NULL REFERENCES villages (id) ON DELETE CASCADE,
    -- As written by the village, e.g. "99/12".
    house_no         text NOT NULL,
    -- Normalized key: Thai digits converted, whitespace removed, e.g. "99/12".
    house_no_key     text NOT NULL,
    -- Part after the last "/" ("12" for "99/12"); residents usually type only this part.
    sub_no_key       text NOT NULL,
    owner_name       text,
    area_sq_wah      numeric(10, 2) CHECK (area_sq_wah IS NULL OR area_sq_wah > 0),
    fee_schedule_id  uuid,
    status           text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (village_id, house_no_key),
    UNIQUE (village_id, id),
    FOREIGN KEY (village_id, fee_schedule_id) REFERENCES fee_schedules (village_id, id)
);
CREATE INDEX houses_village_sub_no_idx ON houses (village_id, sub_no_key);

-- Alias memory used by matching layers 2 and 3.
--   line_user_id: alias_key = LINE userId
--   sender_name:  alias_key = hex(HMAC-SHA256(PII_HASH_KEY, normalized sender name)); the
--                 plain name is never stored here, only a masked display hint.
CREATE TABLE house_aliases (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    village_id    uuid NOT NULL,
    house_id      uuid NOT NULL,
    alias_type    text NOT NULL CHECK (alias_type IN ('line_user_id', 'sender_name')),
    alias_key     text NOT NULL,
    display_hint  text,
    source        text NOT NULL CHECK (source IN ('admin_confirmed', 'auto_text')),
    hit_count     integer NOT NULL DEFAULT 1,
    last_seen_at  timestamptz NOT NULL DEFAULT now(),
    created_by    uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (village_id, alias_type, alias_key, house_id),
    FOREIGN KEY (village_id, house_id) REFERENCES houses (village_id, id) ON DELETE CASCADE
);
CREATE INDEX house_aliases_lookup_idx ON house_aliases (village_id, alias_type, alias_key);

-- ---------------------------------------------------------------------------
-- Slips, dues, allocations
-- ---------------------------------------------------------------------------

CREATE TABLE slip_transactions (
    id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    village_id               uuid NOT NULL,
    line_group_id            uuid,
    -- Webhook event of the image message. UNIQUE makes job retries idempotent.
    webhook_event_id         text NOT NULL UNIQUE,
    line_message_id          text NOT NULL,
    line_user_id             text,
    -- Kept as a reference for the dashboard and for quoting the slip in later replies.
    quote_token              text,
    qr_payload_hash          bytea NOT NULL,
    -- Bank transaction reference. Globally unique: one transfer can only pay one village once.
    -- NULL while unverified and for rows that duplicate an earlier slip.
    trans_ref                text UNIQUE,
    duplicate_of_id          uuid REFERENCES slip_transactions (id),
    storage_key              text NOT NULL,
    amount                   numeric(12, 2),
    transferred_at           timestamptz,
    sender_bank_code         text,
    -- Sender account name is PII: AES-GCM encrypted, plus an HMAC for alias matching.
    sender_name_enc          bytea,
    sender_name_hash         bytea,
    sender_account_masked    text,
    receiver_bank_code       text,
    receiver_account_masked  text,
    receiver_name            text,
    village_bank_account_id  uuid,
    verify_status            text NOT NULL DEFAULT 'pending'
                             CHECK (verify_status IN ('pending', 'verified', 'duplicate', 'not_found',
                                                      'account_mismatch', 'bank_pending', 'error')),
    match_status             text NOT NULL DEFAULT 'AWAITING_VERIFY'
                             CHECK (match_status IN ('AWAITING_VERIFY', 'AWAITING_TEXT', 'MATCHED',
                                                     'PENDING_HOUSE', 'NEEDS_REVIEW', 'REJECTED')),
    match_layer              text CHECK (match_layer IN ('text', 'line_user', 'sender_name', 'admin')),
    review_reason            text,
    -- Set when the bot asked for the house number; ask_message_id is the bot message id
    -- returned by the Reply API, so a resident replying to that message is linked to this slip.
    asked_at                 timestamptz,
    ask_message_id           text,
    event_timestamp          timestamptz NOT NULL,
    verified_at              timestamptz,
    matched_at               timestamptz,
    resolved_by              uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at               timestamptz NOT NULL DEFAULT now(),
    updated_at               timestamptz NOT NULL DEFAULT now(),
    UNIQUE (village_id, id),
    FOREIGN KEY (village_id, line_group_id) REFERENCES line_groups (village_id, id),
    FOREIGN KEY (village_id, village_bank_account_id) REFERENCES village_bank_accounts (village_id, id)
);
CREATE INDEX slip_transactions_queue_idx ON slip_transactions (village_id, match_status, created_at DESC);
CREATE INDEX slip_transactions_sender_idx ON slip_transactions (village_id, line_group_id, line_user_id, event_timestamp DESC);
CREATE INDEX slip_transactions_payload_idx ON slip_transactions (qr_payload_hash);

CREATE TABLE monthly_dues (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    village_id       uuid NOT NULL,
    house_id         uuid NOT NULL,
    -- First day of the billing month.
    period           date NOT NULL CHECK (EXTRACT(DAY FROM period) = 1),
    amount_due       numeric(12, 2) NOT NULL CHECK (amount_due >= 0),
    -- Denormalized SUM(payment_allocations.amount) for the dashboard; updated in the same
    -- transaction as every allocation.
    amount_paid      numeric(12, 2) NOT NULL DEFAULT 0 CHECK (amount_paid >= 0),
    status           text NOT NULL DEFAULT 'unpaid' CHECK (status IN ('unpaid', 'partial', 'paid', 'waived')),
    fee_schedule_id  uuid,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CHECK (amount_paid <= amount_due),
    UNIQUE (house_id, period),
    UNIQUE (village_id, id),
    FOREIGN KEY (village_id, house_id) REFERENCES houses (village_id, id) ON DELETE CASCADE,
    FOREIGN KEY (village_id, fee_schedule_id) REFERENCES fee_schedules (village_id, id)
);
CREATE INDEX monthly_dues_village_period_idx ON monthly_dues (village_id, period, status);

-- One slip can pay several houses and several months; a month can be paid by several slips.
-- kind = 'credit' records money left over after every due was paid (no monthly_due_id).
CREATE TABLE payment_allocations (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    village_id           uuid NOT NULL,
    slip_transaction_id  uuid NOT NULL,
    house_id             uuid NOT NULL,
    monthly_due_id       uuid,
    kind                 text NOT NULL CHECK (kind IN ('due', 'credit')),
    amount               numeric(12, 2) NOT NULL CHECK (amount > 0),
    allocated_by         uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    CHECK ((kind = 'due') = (monthly_due_id IS NOT NULL)),
    FOREIGN KEY (village_id, slip_transaction_id) REFERENCES slip_transactions (village_id, id) ON DELETE CASCADE,
    FOREIGN KEY (village_id, house_id) REFERENCES houses (village_id, id),
    FOREIGN KEY (village_id, monthly_due_id) REFERENCES monthly_dues (village_id, id)
);
CREATE INDEX payment_allocations_slip_idx ON payment_allocations (slip_transaction_id);
CREATE INDEX payment_allocations_house_idx ON payment_allocations (village_id, house_id);
CREATE INDEX payment_allocations_due_idx ON payment_allocations (monthly_due_id);

-- ---------------------------------------------------------------------------
-- LINE Reply API quota (rules effective 1 Feb 2027: 25,000 free messages / OA / month)
-- ---------------------------------------------------------------------------

CREATE TABLE quota_usages (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    village_id         uuid NOT NULL,
    line_channel_id    uuid NOT NULL,
    period             date NOT NULL CHECK (EXTRACT(DAY FROM period) = 1),
    units_used         integer NOT NULL DEFAULT 0 CHECK (units_used >= 0),
    units_limit        integer NOT NULL DEFAULT 25000 CHECK (units_limit > 0),
    reply_count        integer NOT NULL DEFAULT 0,
    skipped_count      integer NOT NULL DEFAULT 0,
    degraded_at        timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (line_channel_id, period),
    FOREIGN KEY (village_id, line_channel_id) REFERENCES line_channels (village_id, id) ON DELETE CASCADE
);

-- ---------------------------------------------------------------------------
-- Audit
-- ---------------------------------------------------------------------------

CREATE TABLE audit_logs (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    organization_id  uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    village_id       uuid REFERENCES villages (id) ON DELETE SET NULL,
    actor_type       text NOT NULL CHECK (actor_type IN ('user', 'system')),
    actor_user_id    uuid REFERENCES users (id) ON DELETE SET NULL,
    action           text NOT NULL,
    entity_type      text NOT NULL,
    entity_id        text,
    metadata         jsonb NOT NULL DEFAULT '{}'::jsonb,
    ip               inet,
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_logs_org_created_idx ON audit_logs (organization_id, created_at DESC);
CREATE INDEX audit_logs_village_created_idx ON audit_logs (village_id, created_at DESC);

-- ---------------------------------------------------------------------------
-- updated_at triggers
-- ---------------------------------------------------------------------------

DO $$
DECLARE
    t text;
BEGIN
    FOREACH t IN ARRAY ARRAY[
        'organizations', 'users', 'villages', 'village_bank_accounts', 'line_channels',
        'line_groups', 'fee_schedules', 'houses', 'slip_transactions', 'monthly_dues', 'quota_usages'
    ] LOOP
        EXECUTE format('CREATE TRIGGER %I_set_updated_at BEFORE UPDATE ON %I
                        FOR EACH ROW EXECUTE FUNCTION set_updated_at()', t, t);
    END LOOP;
END;
$$;
