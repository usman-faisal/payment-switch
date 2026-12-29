create schema payments;
create schema ledger;

create table payments.merchants (
  id text primary key,
  webhook_url text not null,
  webhook_secret text not null
);

create sequence payments.trace_number maxvalue 999999 cycle;

create table payments.payments (
  id uuid primary key default gen_random_uuid(),
  merchant_id text not null references payments.merchants (id),
  idempotency_key text not null,
  request_hash bytea not null,
  reference text not null unique,
  trace_number int not null,
  amount bigint not null check (amount > 0),
  currency text not null,
  card_last4 text not null,
  status text not null default 'pending'
    check (status in ('pending', 'approved', 'declined', 'reversing', 'reversed')),
  response_code text,
  reverse_after timestamptz not null,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  unique (merchant_id, idempotency_key)
);

create index payments_unsettled on payments.payments (reverse_after)
  where status in ('pending', 'reversing');

create index payments_by_merchant on payments.payments (merchant_id, created_at desc, id desc);

create table payments.outbox (
  id uuid primary key default gen_random_uuid(),
  aggregatetype text not null,
  aggregateid text not null,
  type text not null,
  payload jsonb not null,
  traceparent text not null default ''
);

create publication payment_outbox for table payments.outbox with (publish = 'insert');

create table ledger.processed_events (
  event_id uuid primary key,
  processed_at timestamptz not null default now()
);

create table ledger.entries (
  id bigint generated always as identity primary key,
  event_id uuid not null references ledger.processed_events (event_id),
  payment_id uuid not null,
  account text not null,
  amount bigint not null check (amount <> 0),
  currency text not null
);

create index entries_account on ledger.entries (account);
